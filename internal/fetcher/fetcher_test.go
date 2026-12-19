package fetcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newFetcher() *Fetcher {
	return New(Config{UserAgent: "test", ConnectTimeout: 5 * time.Second, HeaderTimeout: 5 * time.Second, StallTimeout: 5 * time.Second})
}

var payload = bytes.Repeat([]byte("0123456789abcdef"), 64*1024) // 1 MiB

func serveFile(t *testing.T) *httptest.Server {
	mod := time.Date(2025, 1, 31, 0, 0, 17, 0, time.UTC)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/services/ioncube_14.4.0/file.tar.gz", "/dir with space/a+b.bin":
			w.Header().Set("ETag", `"abc123"`)
			http.ServeContent(w, r, "file", mod, bytes.NewReader(payload))
		case "/gone":
			http.NotFound(w, r)
		case "/boom":
			w.WriteHeader(503)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestFetchFull(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	dest := filepath.Join(root, "services/ioncube_14.4.0/file.tar.gz")
	res, err := newFetcher().Fetch(context.Background(), Request{URL: srv.URL + "/services/ioncube_14.4.0/file.tar.gz",
		Dest: dest, TmpDir: filepath.Join(root, ".lm-tmp")})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) || res.Size != int64(len(payload)) {
		t.Fatalf("content mismatch: %d bytes", len(got))
	}
	st, _ := os.Stat(dest)
	if !st.ModTime().Equal(time.Date(2025, 1, 31, 0, 0, 17, 0, time.UTC)) {
		t.Errorf("mtime not taken from Last-Modified: %v", st.ModTime())
	}
	if st.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", st.Mode())
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".lm-tmp"))
	if len(entries) != 0 {
		t.Errorf("temp dir not cleaned: %v", entries)
	}
}

func TestFetchEscapedPath(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	dest := filepath.Join(root, "dir with space/a+b.bin")
	if _, err := newFetcher().Fetch(context.Background(), Request{URL: srv.URL + "/dir%20with%20space/a+b.bin",
		Dest: dest, TmpDir: filepath.Join(root, ".lm-tmp")}); err != nil {
		t.Fatal(err)
	}
}

func TestFetchResume(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	tmp := filepath.Join(root, ".lm-tmp")
	dest := filepath.Join(root, "services/ioncube_14.4.0/file.tar.gz")
	url := srv.URL + "/services/ioncube_14.4.0/file.tar.gz"
	os.MkdirAll(tmp, 0o755)
	part, meta := PartPaths(tmp, dest)
	os.WriteFile(part, payload[:300000], 0o644)
	writeMeta(meta, partMeta{URL: url, ETag: `"abc123"`})

	res, err := newFetcher().Fetch(context.Background(), Request{URL: url, Dest: dest, TmpDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Resumed {
		t.Error("expected a resumed download")
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) {
		t.Fatal("resumed content mismatch")
	}
}

func TestFetchResumeValidatorChanged(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	tmp := filepath.Join(root, ".lm-tmp")
	dest := filepath.Join(root, "f")
	url := srv.URL + "/services/ioncube_14.4.0/file.tar.gz"
	os.MkdirAll(tmp, 0o755)
	part, meta := PartPaths(tmp, dest)
	os.WriteFile(part, []byte("stale data from an old version"), 0o644)
	writeMeta(meta, partMeta{URL: url, ETag: `"old-etag"`})

	res, err := newFetcher().Fetch(context.Background(), Request{URL: url, Dest: dest, TmpDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if res.Resumed {
		t.Error("If-Range mismatch must restart from zero")
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) {
		t.Fatal("content mismatch after restart")
	}
}

func TestFetchClassification(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	for _, tc := range []struct {
		path      string
		permanent bool
		status    int
	}{{"/gone", true, 404}, {"/boom", false, 503}} {
		_, err := newFetcher().Fetch(context.Background(), Request{URL: srv.URL + tc.path, Dest: filepath.Join(root, "x"), TmpDir: filepath.Join(root, ".lm-tmp")})
		var fe *Error
		if !errors.As(err, &fe) || fe.Permanent != tc.permanent || fe.HTTPStatus != tc.status {
			t.Errorf("%s: got %v", tc.path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "x")); !os.IsNotExist(err) {
		t.Error("failed download must not create the destination")
	}
}

func TestFetchTruncatedIsTransientAndResumable(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// Announce 1 MiB, send 100 KiB, then drop the connection.
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			w.Header().Set("ETag", `"abc123"`)
			w.WriteHeader(200)
			w.Write(payload[:100*1024])
			w.(http.Flusher).Flush()
			hj, _, _ := w.(http.Hijacker).Hijack()
			hj.Close()
			return
		}
		w.Header().Set("ETag", `"abc123"`)
		http.ServeContent(w, r, "f", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()
	root := t.TempDir()
	req := Request{URL: srv.URL + "/f", Dest: filepath.Join(root, "f"), TmpDir: filepath.Join(root, ".lm-tmp")}
	_, err := newFetcher().Fetch(context.Background(), req)
	var fe *Error
	if !errors.As(err, &fe) || fe.Permanent {
		t.Fatalf("expected transient error, got %v", err)
	}
	if _, err := os.Stat(req.Dest); !os.IsNotExist(err) {
		t.Fatal("partial file must not be visible at the destination")
	}
	res, err := newFetcher().Fetch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Resumed {
		t.Error("second attempt should resume")
	}
	got, _ := os.ReadFile(req.Dest)
	if !bytes.Equal(got, payload) {
		t.Fatal("content mismatch")
	}
}

func TestFetchMaxSize(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	_, err := newFetcher().Fetch(context.Background(), Request{URL: srv.URL + "/services/ioncube_14.4.0/file.tar.gz",
		Dest: filepath.Join(root, "f"), TmpDir: filepath.Join(root, ".lm-tmp"), MaxSize: 1000})
	var fe *Error
	if !errors.As(err, &fe) || !fe.Permanent || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
}

func TestParseContentRange(t *testing.T) {
	for in, want := range map[string][2]int64{"bytes 100-199/1000": {100, 1000}, "bytes 5-9/*": {5, -1}} {
		s, tot, ok := parseContentRange(in)
		if !ok || s != want[0] || tot != want[1] {
			t.Errorf("%q -> %d %d %v", in, s, tot, ok)
		}
	}
	if _, _, ok := parseContentRange("items 1-2/3"); ok {
		t.Error("accepted bad unit")
	}
}

func TestCheck(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	f := newFetcher()
	url := srv.URL + "/services/ioncube_14.4.0/file.tar.gz"
	lm := time.Date(2025, 1, 31, 0, 0, 17, 0, time.UTC)

	res, err := f.Check(context.Background(), url, Known{ETag: `"abc123"`, LastModified: lm, Size: int64(len(payload))})
	if err != nil || res.Changed || res.HTTPStatus != 304 {
		t.Fatalf("unchanged: %+v %v", res, err)
	}
	res, err = f.Check(context.Background(), url, Known{ETag: `"old"`, Size: int64(len(payload))})
	if err != nil || !res.Changed || res.Size != int64(len(payload)) {
		t.Fatalf("etag changed: %+v %v", res, err)
	}
	res, err = f.Check(context.Background(), url, Known{Size: 10})
	if err != nil || !res.Changed {
		t.Fatalf("size changed: %+v %v", res, err)
	}
	res, err = f.Check(context.Background(), srv.URL+"/gone", Known{Size: 1})
	if err != nil || !res.Gone {
		t.Fatalf("gone: %+v %v", res, err)
	}
	if _, err = f.Check(context.Background(), srv.URL+"/boom", Known{Size: 1}); err == nil {
		t.Fatal("5xx must be an error")
	}
}

func TestReserveRejects(t *testing.T) {
	srv := serveFile(t)
	defer srv.Close()
	root := t.TempDir()
	var need int64
	_, err := newFetcher().Fetch(context.Background(), Request{URL: srv.URL + "/services/ioncube_14.4.0/file.tar.gz",
		Dest: filepath.Join(root, "f"), TmpDir: filepath.Join(root, ".lm-tmp"),
		Reserve: func(n int64) error { need = n; return NewError(false, errors.New("disk full")) }})
	var fe *Error
	if !errors.As(err, &fe) || fe.Permanent || need != int64(len(payload)) {
		t.Fatalf("%v need=%d", err, need)
	}
}
