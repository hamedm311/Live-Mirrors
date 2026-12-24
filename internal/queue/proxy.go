package queue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path"
	"strconv"
	"strings"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/reqlog"
)

// Origin-auth mirrors can not be proxied straight from nginx, because the token
// nginx would need sits in the request path and changes every few hours. Their
// misses are routed to this handler instead: it inserts the current token,
// fetches from the origin (following redirects), streams the file to the
// client, and queues the background download that saves it under the token-free
// cache path. HITs are still served by nginx from disk.

const proxyUserAgentFallback = "LiveMirror"

func (m *Manager) proxyClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// ProxyHandler serves origin-auth misses. nginx reaches it over a unix socket.
func (m *Manager) ProxyHandler() http.Handler {
	client := m.proxyClient()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.serveProxy(client, w, r)
	})
}

func (m *Manager) serveProxy(client *http.Client, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mir, ok := m.proxyMirror(r)
	if !ok || mir.OriginAuth == nil {
		// nginx should only route origin-auth mirrors here.
		http.Error(w, "not an origin-auth mirror", http.StatusBadGateway)
		return
	}
	start := time.Now()
	rec := &countingWriter{ResponseWriter: w}
	w = rec
	// nginx has already stripped the client's token segment (see the rewrite in
	// the generated server block), so the path we receive is the canonical,
	// token-free cache path. We must not strip again.
	canonical := r.URL.Path
	logPath := canonical
	defer func() {
		if m.OnRequest != nil {
			m.OnRequest(reqlog.Entry{At: time.Now(), MirrorID: mir.ID, IP: r.Header.Get("X-Real-IP"), Method: r.Method,
				Path: logPath, Status: rec.status(), Bytes: rec.n, DurationMS: time.Since(start).Milliseconds()})
		}
	}()
	// The path as the client sent it; trusted only when it really is the
	// unstripped form of what nginx passed on.
	orig, hasOrig := originalPath(r)
	if c, ok := mir.OriginAuth.Canonical(orig); !hasOrig || !ok || c != canonical {
		orig, hasOrig = canonical, false
	}

	var resp *http.Response
	if mir.OriginAuth.Auto() {
		// In automatic mode the stripped segment may not have been a token at
		// all: public products (e.g. /alt-common/rpm/...) carry none. nginx
		// passes the path as the client sent it; try that without a token when
		// the product is public or not yet known.
		if hasOrig {
			resp = m.tryPublic(client, r, mir, orig)
			if resp != nil {
				canonical = orig
			}
		}
	}
	if resp == nil {
		// Clients send their token either in the path (/product/<TOKEN>/rpm/..)
		// or as HTTP Basic credentials with a token-free path
		// (/product/rpm/..). In the second form nginx stripped a real segment,
		// so unless the stripped segment has the shape of a token, the path as
		// sent is tried first and the stripped one only if the origin has no
		// such file. Either way the cache path is the token-free one.
		cands := []string{canonical}
		if hasOrig {
			if seg := mir.OriginAuth.TokenOf(orig); seg != "" && !model.ValidToken(seg) {
				cands = []string{orig, canonical}
				logPath = orig
			}
		}
		for i, c := range cands {
			origin, err := m.fetchURL(mir, c)
			if err != nil {
				m.log.Warn("origin-auth proxy: no token", "mirror", mir.ID)
				http.Error(w, "origin authentication is temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			var ok bool
			if resp, ok = m.proxyDo(client, w, r, mir, origin, c); !ok {
				return
			}
			canonical = c
			if resp.StatusCode != http.StatusNotFound || i == len(cands)-1 {
				break
			}
			resp.Body.Close()
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		logPath = canonical // where it was found; a 404 is logged as sent
	}

	copyProxyHeaders(w.Header(), resp.Header)
	w.Header().Set("X-LiveMirror-Cache", "MISS")
	w.WriteHeader(resp.StatusCode)
	n, _ := io.Copy(w, resp.Body)

	m.recordMiss(mir.ID, n)
	if r.Method == http.MethodGet && resp.StatusCode == http.StatusOK &&
		!strings.HasSuffix(canonical, "/") && !mir.Policy(canonical).NoStore {
		if _, err := m.Enqueue(context.WithoutCancel(r.Context()), mir.ID, canonical, EnqueueOptions{Reason: ReasonMiss, ClientIP: r.Header.Get("X-Real-IP")}); err != nil {
			m.log.Debug("origin-auth proxy: miss not queued", "mirror", mir.ID, "path", canonical, "err", err)
		}
	}
}

// proxyDo sends the client's GET/HEAD to an origin URL. On failure it has
// already answered the client and returns false.
func (m *Manager) proxyDo(client *http.Client, w http.ResponseWriter, r *http.Request, mir model.Mirror, origin, logPath string) (*http.Response, bool) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, origin, nil)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return nil, false
	}
	req.Header.Set("User-Agent", m.cfg.proxyUA())
	req.Header.Set("Accept-Encoding", "identity")
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Accept"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if r.Context().Err() == nil {
			m.log.Warn("origin-auth proxy: origin request failed", "mirror", mir.ID, "path", logPath, "err", err)
			http.Error(w, "bad gateway", http.StatusBadGateway)
		}
		return nil, false
	}
	return resp, true
}

// tryPublic fetches orig (the path as the client sent it) without a token when
// its product is public or unclassified. It returns the response to serve, or
// nil when the token path should be used instead.
func (m *Manager) tryPublic(client *http.Client, r *http.Request, mir model.Mirror, orig string) *http.Response {
	a := mir.OriginAuth
	prod := a.Product(orig)
	key := authKey(mir.ID, prod)
	listed := a.ListedPublic(orig)
	if !listed {
		if prod == "" {
			return nil
		}
		if pub, known := m.authClass.get(key); known && !pub {
			return nil
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, mir.FetchURL(orig), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", m.cfg.proxyUA())
	req.Header.Set("Accept-Encoding", "identity")
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Accept"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	tok, known := needsToken(resp.StatusCode)
	if known && !listed {
		m.authClass.set(key, !tok)
	}
	if listed || (known && !tok) {
		return resp
	}
	resp.Body.Close()
	return nil
}

// originalPath is the request path as the client sent it, before nginx
// stripped the token position (X-LiveMirror-Request carries $request_uri).
func originalPath(r *http.Request) (string, bool) {
	raw := r.Header.Get("X-LiveMirror-Request")
	if raw == "" {
		return "", false
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	p := path.Clean(u.Path)
	if strings.HasSuffix(u.Path, "/") && p != "/" {
		p += "/"
	}
	if strings.Contains(p, "..") || strings.ContainsRune(p, 0) {
		return "", false
	}
	return p, true
}

// countingWriter remembers what was answered, for the request log.
type countingWriter struct {
	http.ResponseWriter
	code int
	n    int64
}

func (c *countingWriter) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *countingWriter) Write(b []byte) (int, error) {
	if c.code == 0 {
		c.code = http.StatusOK
	}
	n, err := c.ResponseWriter.Write(b)
	c.n += int64(n)
	return n, err
}

// status is 499 (as in nginx) when the client left before any answer.
func (c *countingWriter) status() int {
	if c.code == 0 {
		return 499
	}
	return c.code
}

func (m *Manager) proxyMirror(r *http.Request) (model.Mirror, bool) {
	if id := r.Header.Get("X-LiveMirror-Mirror"); id != "" {
		if mir, ok := m.mirror(id); ok {
			return mir, true
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return m.mirrorByDomain(host)
}

// copyProxyHeaders copies the safe response headers, dropping anything that
// carries origin cookies, caching hints or HSTS to the client.
func copyProxyHeaders(dst, src http.Header) {
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges",
		"Last-Modified", "ETag", "Content-Disposition", "Date", "Expires", "Cache-Control"} {
		if v := src.Get(h); v != "" {
			dst.Set(h, v)
		}
	}
}

func (c Config) proxyUA() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return proxyUserAgentFallback
}

// ServeProxy serves origin-auth misses on a unix socket for nginx. Only members
// of group (the nginx group) may connect.
func (m *Manager) ServeProxy(ctx context.Context, path, group string) error {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if g, err := user.LookupGroup(group); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err = os.Chown(path, -1, gid); err == nil {
			err = os.Chmod(path, 0o660)
		}
		if err != nil {
			ln.Close()
			os.Remove(path)
			return fmt.Errorf("origin-auth proxy socket %s: can not give it to group %q: %w", path, group, err)
		}
	} else {
		ln.Close()
		os.Remove(path)
		return fmt.Errorf("origin-auth proxy socket %s: group %q: %w", path, group, err)
	}
	hs := &http.Server{Handler: m.ProxyHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	m.log.Info("origin-auth proxy socket listening", "socket", path, "group", group)
	err = hs.Serve(ln)
	os.Remove(path)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
