package queue

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/model"
)

type fakeTokens struct {
	tok string
	err error
}

func (f fakeTokens) Token(string) (string, error) { return f.tok, f.err }

const oaToken = "eyJ0eXAiOiJKV1QifQ.eyJleHAiOjk5OTk5OTk5OTl9.sig"

// setupAuth builds an env whose origin requires the token as the first path
// segment under /alt-php-els (CloudLinux/TuxCare style).
func setupAuth(t *testing.T, tokens TokenProvider) (*env, *[]string) {
	var seen []string
	e := setupWith(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		// The origin only serves paths carrying our token.
		want := "/alt-php-els/" + oaToken + "/"
		if !strings.HasPrefix(r.URL.Path, want) {
			http.Error(w, "Username/Password Authentication Failed.", http.StatusUnauthorized)
			return
		}
		w.Write([]byte("PAYLOAD:" + strings.TrimPrefix(r.URL.Path, want)))
	}, nil, func(m *model.Mirror) {
		m.OriginAuth = &model.OriginAuth{TokenPrefixes: []string{"/alt-php-els"}, Command: []string{"/x/helper"}}
		m.OriginAuthSecret = "CLADMIN-KEY"
	})
	e.q.SetTokenProvider(tokens)
	return e, &seen
}

func TestProxyInsertsTokenAndStrips(t *testing.T) {
	e, seen := setupAuth(t, fakeTokens{tok: oaToken})
	h := e.q.ProxyHandler()

	// nginx strips the client token before proxying, so the handler receives the
	// canonical (token-free) path.
	req := httptest.NewRequest(http.MethodGet, "/alt-php-els/rpm/el/10/x.rpm", nil)
	req.Host = "directadmin.hostbaran.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, body=%q", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "PAYLOAD:rpm/el/10/x.rpm" {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if rec.Header().Get("X-LiveMirror-Cache") != "MISS" {
		t.Errorf("missing MISS header")
	}
	// The origin must have been asked with OUR token inserted after the prefix.
	if len(*seen) == 0 || !strings.Contains((*seen)[0], "/alt-php-els/"+oaToken+"/rpm/el/10/x.rpm") {
		t.Fatalf("origin saw %v", *seen)
	}

	// The background download saves under the token-free canonical path.
	canonical := "/alt-php-els/rpm/el/10/x.rpm"
	waitStatus(t, e.st, canonical, model.JobDone)
	if _, err := os.Stat(filepath.Join(e.root, "alt-php-els/rpm/el/10/x.rpm")); err != nil {
		t.Fatalf("file not cached under canonical path: %v", err)
	}
}

func TestProxyNoTokenFails(t *testing.T) {
	e, _ := setupAuth(t, fakeTokens{err: io.EOF})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/alt-php-els/x/rpm/el/10/x.rpm", nil)
	req.Host = "directadmin.hostbaran.com"
	e.q.ProxyHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestProxyOriginErrorPassthrough(t *testing.T) {
	// A wrong token (origin 401) must reach the client, and nothing is cached.
	e, _ := setupAuth(t, fakeTokens{tok: "eyJ0eXAiOiJKV1QifQ.eyJleHAiOjk5OTk5OTk5OTl9.WRONG"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/alt-php-els/x/rpm/el/10/x.rpm", nil)
	req.Host = "directadmin.hostbaran.com"
	e.q.ProxyHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(e.root, "alt-php-els/rpm/el/10/x.rpm")); !os.IsNotExist(err) {
		t.Fatalf("file should not be cached on a 401: %v", err)
	}
}
