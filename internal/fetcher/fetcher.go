// Package fetcher downloads one origin file into a mirror root safely:
// the data goes to a .part file, is resumed with Range/If-Range after
// interruptions, is length-checked, and only then is atomically renamed into
// place. nginx therefore never sees a partial file.
package fetcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

type Config struct {
	UserAgent      string
	ConnectTimeout time.Duration
	HeaderTimeout  time.Duration
	StallTimeout   time.Duration
}

type Fetcher struct {
	cfg    Config
	client *http.Client
}

func New(cfg Config) *Fetcher {
	dialer := &net.Dialer{Timeout: cfg.ConnectTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   cfg.ConnectTimeout,
		ResponseHeaderTimeout: cfg.HeaderTimeout,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true, // store exactly the bytes the origin serves
	}
	return &Fetcher{cfg: cfg, client: &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to unsupported scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}}
}

type Request struct {
	URL      string
	Dest     string // final absolute path inside the mirror root
	TmpDir   string // <root>/.lm-tmp (same filesystem as Dest)
	MaxSize  int64  // 0 = unlimited
	Progress func(done, total int64)
	// Limiters throttle the transfer (global, per mirror); all must allow it.
	Limiters []*rate.Limiter
	// Reserve is called once the size is known with the bytes still to be
	// written; an error aborts the download (e.g. quota or disk full).
	Reserve func(need int64) error
}

// NewLimiter builds a byte-rate limiter usable in Request.Limiters
// (nil for unlimited).
func NewLimiter(bytesPerSec int64) *rate.Limiter {
	if bytesPerSec <= 0 {
		return nil
	}
	burst := min(max(bytesPerSec/4, 16<<10), 256<<10)
	return rate.NewLimiter(rate.Limit(bytesPerSec), int(burst))
}

type Result struct {
	Size         int64
	ETag         string
	LastModified time.Time
	ContentType  string
	SHA256       string
	Resumed      bool
	HTTPStatus   int
}

// Error is a classified download failure. Permanent errors are not retried.
type Error struct {
	Permanent  bool
	HTTPStatus int
	Err        error
}

func (e *Error) Error() string {
	if e.HTTPStatus != 0 {
		return fmt.Sprintf("HTTP %d: %v", e.HTTPStatus, e.Err)
	}
	return e.Err.Error()
}
func (e *Error) Unwrap() error { return e.Err }

// NewError classifies err for the queue (used by Reserve callbacks).
func NewError(permanent bool, err error) error { return &Error{Permanent: permanent, Err: err} }

func permanent(status int, format string, a ...any) error {
	return &Error{Permanent: true, HTTPStatus: status, Err: fmt.Errorf(format, a...)}
}
func transient(status int, format string, a ...any) error {
	return &Error{HTTPStatus: status, Err: fmt.Errorf(format, a...)}
}

var (
	errRestart = errors.New("partial file can not be resumed")
	errStalled = errors.New("download stalled")
)

type partMeta struct {
	URL          string `json:"url"`
	ETag         string `json:"etag"`
	LastModified string `json:"last_modified"`
}

// PartPaths returns the temp file names used for dest.
func PartPaths(tmpDir, dest string) (part, meta string) {
	sum := sha256.Sum256([]byte(dest))
	base := filepath.Join(tmpDir, hex.EncodeToString(sum[:16]))
	return base + ".part", base + ".meta"
}

func (f *Fetcher) Fetch(ctx context.Context, r Request) (*Result, error) {
	if err := os.MkdirAll(r.TmpDir, 0o755); err != nil {
		return nil, transient(0, "create temp dir: %w", err)
	}
	partPath, metaPath := PartPaths(r.TmpDir, r.Dest)

	var offset int64
	var meta partMeta
	if st, err := os.Stat(partPath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
		if m, err := readMeta(metaPath); err == nil && m.URL == r.URL && validator(m) != "" {
			offset, meta = st.Size(), m
		}
	}
	if offset == 0 {
		os.Remove(partPath)
		os.Remove(metaPath)
	}

	res, err := f.download(ctx, r, partPath, metaPath, offset, meta)
	if errors.Is(err, errRestart) {
		os.Remove(partPath)
		os.Remove(metaPath)
		if offset == 0 {
			return nil, transient(0, "origin returned an unusable range response")
		}
		res, err = f.download(ctx, r, partPath, metaPath, 0, partMeta{})
		if errors.Is(err, errRestart) {
			err = transient(0, "origin returned an unusable range response")
		}
	}
	if err != nil {
		return nil, err
	}
	res.Resumed = offset > 0 && res.Resumed

	if err := finalize(partPath, r.Dest, res); err != nil {
		return nil, err
	}
	os.Remove(metaPath)
	return res, nil
}

// validator returns the If-Range value usable for resuming, or "".
func validator(m partMeta) string {
	if m.ETag != "" && !strings.HasPrefix(m.ETag, "W/") {
		return m.ETag
	}
	return m.LastModified
}

func (f *Fetcher) download(parent context.Context, r Request, partPath, metaPath string,
	offset int64, meta partMeta) (*Result, error) {

	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, permanent(0, "build request: %w", err)
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		req.Header.Set("If-Range", validator(meta))
	}

	resp, err := f.client.Do(req)
	if err != nil {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, transient(0, "request failed: %w", err)
	}
	defer resp.Body.Close()

	var start int64
	total := int64(-1)
	switch {
	case resp.StatusCode == http.StatusOK:
		start, total = 0, resp.ContentLength
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		s, t, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || s != offset {
			return nil, errRestart
		}
		start, total = offset, t
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		return nil, errRestart
	default:
		return nil, classifyStatus(resp.StatusCode)
	}
	if r.MaxSize > 0 && total > r.MaxSize {
		return nil, permanent(resp.StatusCode, "file size %d exceeds the mirror limit %d", total, r.MaxSize)
	}
	if r.Reserve != nil && total >= 0 {
		if err := r.Reserve(total - start); err != nil {
			var fe *Error
			if errors.As(err, &fe) {
				return nil, err
			}
			return nil, transient(0, "%w", err)
		}
	}

	flags := os.O_WRONLY | os.O_CREATE
	if start == 0 {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	fh, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return nil, transient(0, "open temp file: %w", err)
	}
	closeFH := func() { fh.Close() }

	res := &Result{
		ETag:        resp.Header.Get("ETag"),
		ContentType: resp.Header.Get("Content-Type"),
		HTTPStatus:  resp.StatusCode,
		Resumed:     start > 0,
	}
	lmHeader := resp.Header.Get("Last-Modified")
	if t, err := http.ParseTime(lmHeader); err == nil {
		res.LastModified = t
	}
	if err := writeMeta(metaPath, partMeta{URL: r.URL, ETag: res.ETag, LastModified: lmHeader}); err != nil {
		closeFH()
		return nil, transient(0, "write temp metadata: %w", err)
	}

	stall := time.AfterFunc(f.cfg.StallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()

	done := start
	if r.Progress != nil {
		r.Progress(done, total)
	}
	chunk := 256 << 10
	var limiters []*rate.Limiter
	for _, l := range r.Limiters {
		if l != nil {
			limiters = append(limiters, l)
			chunk = min(chunk, l.Burst())
		}
	}
	buf := make([]byte, chunk)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(f.cfg.StallTimeout)
			for _, l := range limiters {
				if werr := l.WaitN(ctx, n); werr != nil {
					closeFH()
					if parent.Err() != nil {
						return nil, parent.Err()
					}
					return nil, transient(0, "rate limiter: %w", werr)
				}
			}
			stall.Reset(f.cfg.StallTimeout)
			if _, werr := fh.Write(buf[:n]); werr != nil {
				closeFH()
				return nil, transient(0, "write temp file: %w", werr)
			}
			done += int64(n)
			if r.MaxSize > 0 && done > r.MaxSize {
				closeFH()
				os.Remove(partPath)
				os.Remove(metaPath)
				return nil, permanent(resp.StatusCode, "file exceeds the mirror size limit %d", r.MaxSize)
			}
			if r.Progress != nil {
				r.Progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			closeFH()
			if parent.Err() != nil {
				return nil, parent.Err()
			}
			if errors.Is(context.Cause(ctx), errStalled) {
				return nil, transient(0, "no data received for %s", f.cfg.StallTimeout)
			}
			return nil, transient(0, "read body: %w", rerr)
		}
	}
	if err := fh.Sync(); err != nil {
		closeFH()
		return nil, transient(0, "sync temp file: %w", err)
	}
	if err := fh.Close(); err != nil {
		return nil, transient(0, "close temp file: %w", err)
	}
	if total >= 0 && done != total {
		return nil, transient(0, "incomplete download: got %d of %d bytes", done, total)
	}
	res.Size = done
	return res, nil
}

func finalize(partPath, dest string, res *Result) error {
	sum, err := hashFile(partPath)
	if err != nil {
		return transient(0, "hash temp file: %w", err)
	}
	res.SHA256 = sum
	if err := os.Chmod(partPath, 0o644); err != nil {
		return transient(0, "chmod: %w", err)
	}
	if !res.LastModified.IsZero() {
		// nginx derives Last-Modified/ETag from mtime: keep the origin's value.
		_ = os.Chtimes(partPath, res.LastModified, res.LastModified)
	}
	dir := filepath.Dir(dest)
	var err2 error
	for range 3 { // an eviction may prune the (empty) directory in between
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return permanent(0, "create directory %s: %w", dir, err)
		}
		if err2 = os.Rename(partPath, dest); err2 == nil || !errors.Is(err2, os.ErrNotExist) {
			break
		}
	}
	if err2 != nil {
		return permanent(0, "move into place: %w", err2)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func hashFile(p string) (string, error) {
	fh, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func classifyStatus(code int) error {
	switch {
	case code == http.StatusRequestTimeout || code == http.StatusTooEarly ||
		code == http.StatusTooManyRequests || code >= 500:
		return transient(code, "origin error")
	case code == http.StatusNotFound || code == http.StatusGone:
		return permanent(code, "not found on origin")
	case code == http.StatusUnauthorized || code == http.StatusForbidden ||
		code == http.StatusUnavailableForLegalReasons:
		return permanent(code, "access denied by origin")
	default:
		return permanent(code, "unexpected origin response")
	}
}

// parseContentRange parses "bytes START-END/TOTAL" (TOTAL may be "*").
func parseContentRange(h string) (start, total int64, ok bool) {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "bytes ") {
		return 0, 0, false
	}
	rangePart, totalPart, found := strings.Cut(h[len("bytes "):], "/")
	if !found {
		return 0, 0, false
	}
	s, _, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	total = -1
	if totalPart != "*" {
		if total, err = strconv.ParseInt(totalPart, 10, 64); err != nil {
			return 0, 0, false
		}
	}
	return start, total, true
}

func readMeta(p string) (partMeta, error) {
	var m partMeta
	b, err := os.ReadFile(p)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

func writeMeta(p string, m partMeta) error {
	b, _ := json.Marshal(m)
	return os.WriteFile(p, b, 0o644)
}

// Known is what we stored about a file, used to revalidate it.
type Known struct {
	ETag         string
	LastModified time.Time
	Size         int64
}

type CheckResult struct {
	Changed      bool
	Gone         bool // 404/410 on the origin
	HTTPStatus   int
	ETag         string
	LastModified time.Time
	Size         int64 // -1 when unknown
}

// Check asks the origin whether a stored file changed, transferring at most
// one byte: a conditional GET (If-None-Match / If-Modified-Since) combined
// with Range: bytes=0-0, so an unchanged file costs a 304 and a changed one
// reveals its new size via Content-Range.
func (f *Fetcher) Check(ctx context.Context, url string, k Known) (*CheckResult, error) {
	ctx, cancel := context.WithTimeout(ctx, f.cfg.HeaderTimeout+f.cfg.ConnectTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, permanent(0, "build request: %w", err)
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Range", "bytes=0-0")
	if k.ETag != "" {
		req.Header.Set("If-None-Match", k.ETag)
	}
	if !k.LastModified.IsZero() {
		req.Header.Set("If-Modified-Since", k.LastModified.UTC().Format(http.TimeFormat))
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, transient(0, "request failed: %w", err)
	}
	// Never read the body: a server ignoring Range would send the whole file.
	resp.Body.Close()

	res := &CheckResult{HTTPStatus: resp.StatusCode, Size: -1, ETag: resp.Header.Get("ETag")}
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		res.LastModified = t
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		return res, nil
	case http.StatusOK:
		res.Size = resp.ContentLength
	case http.StatusPartialContent:
		if _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok {
			res.Size = total
		}
	case http.StatusRequestedRangeNotSatisfiable: // empty file on the origin
		res.Size = 0
	case http.StatusNotFound, http.StatusGone:
		res.Gone = true
		return res, nil
	default:
		return nil, classifyStatus(resp.StatusCode)
	}
	res.Changed = changed(k, res)
	return res, nil
}

func changed(k Known, r *CheckResult) bool {
	if k.Size >= 0 && r.Size >= 0 && k.Size != r.Size {
		return true
	}
	strip := func(e string) string { return strings.TrimPrefix(e, "W/") }
	if k.ETag != "" && r.ETag != "" {
		return strip(k.ETag) != strip(r.ETag)
	}
	if !k.LastModified.IsZero() && !r.LastModified.IsZero() {
		return !k.LastModified.Equal(r.LastModified)
	}
	return false // no validator to compare and same (or unknown) size
}
