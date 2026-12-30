package queue

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/reqlog"
	"livemirror/internal/store"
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
		m.RevalidateAfter = model.Duration(time.Hour)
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

// setupAuto builds an automatic-mode env whose origin, like TuxCare, guards
// /alt-php-els/<TOKEN>/... but serves /alt-common/... openly.
func setupAuto(t *testing.T, public []string) (*env, *[]string) {
	var seen []string
	e := setupWith(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/alt-common/"):
			if strings.Contains(r.URL.Path, oaToken) || !strings.HasPrefix(r.URL.Path, "/alt-common/rpm/") {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte("COMMON:" + strings.TrimPrefix(r.URL.Path, "/alt-common/")))
		case strings.HasPrefix(r.URL.Path, "/alt-php-els/"+oaToken+"/") && !strings.HasPrefix(r.URL.Path, "/alt-php-els/"+oaToken+"/rpm/"):
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/alt-php-els/"+oaToken+"/"):
			w.Write([]byte("ELS:" + strings.TrimPrefix(r.URL.Path, "/alt-php-els/"+oaToken+"/")))
		default:
			http.Error(w, "Username/Password Authentication Failed.", http.StatusUnauthorized)
		}
	}, nil, func(m *model.Mirror) {
		m.OriginAuth = &model.OriginAuth{TokenSegment: 2, PublicPrefixes: public, Command: []string{"/x/helper"}}
		m.OriginAuthSecret = "CLADMIN-KEY"
	})
	e.q.SetTokenProvider(fakeTokens{tok: oaToken})
	return e, &seen
}

// autoGet sends what nginx sends in automatic mode: the stripped path, plus the
// client's original request URI in X-LiveMirror-Request.
func autoGet(e *env, canonical, original string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, canonical, nil)
	req.Host = "directadmin.hostbaran.com"
	req.Header.Set("X-LiveMirror-Request", original)
	rec := httptest.NewRecorder()
	e.q.ProxyHandler().ServeHTTP(rec, req)
	return rec
}

func TestProxyAutoPublicProduct(t *testing.T) {
	e, seen := setupAuto(t, nil)
	orig := "/alt-common/rpm/el/10/stable/x86_64/repodata/repomd.xml"
	rec := autoGet(e, "/alt-common/el/10/stable/x86_64/repodata/repomd.xml", orig)
	if rec.Code != 200 || rec.Body.String() != "COMMON:rpm/el/10/stable/x86_64/repodata/repomd.xml" {
		t.Fatalf("status=%d body=%q seen=%v", rec.Code, rec.Body.String(), *seen)
	}
	// Cached under the path as sent, fetched without a token.
	waitStatus(t, e.st, orig, model.JobDone)
	if _, err := os.Stat(filepath.Join(e.root, orig)); err != nil {
		t.Fatalf("public file not cached under its own path: %v", err)
	}
	for _, s := range *seen {
		if strings.Contains(s, oaToken) {
			t.Fatalf("public product fetched with a token: %v", *seen)
		}
	}
}

func TestProxyAutoProtectedAndMixed(t *testing.T) {
	e, seen := setupAuto(t, nil)
	// Client token "ffff" (any value) on a guarded product.
	rec := autoGet(e, "/alt-php-els/rpm/el/9/x.rpm", "/alt-php-els/ffff/rpm/el/9/x.rpm")
	if rec.Code != 200 || rec.Body.String() != "ELS:rpm/el/9/x.rpm" {
		t.Fatalf("status=%d body=%q seen=%v", rec.Code, rec.Body.String(), *seen)
	}
	waitStatus(t, e.st, "/alt-php-els/rpm/el/9/x.rpm", model.JobDone)

	// The product is now known to need a token: no token-less attempt again.
	*seen = nil
	rec = autoGet(e, "/alt-php-els/rpm/el/9/y.rpm", "/alt-php-els/abc/rpm/el/9/y.rpm")
	if rec.Code != 200 {
		t.Fatalf("second: status=%d seen=%v", rec.Code, *seen)
	}
	if len(*seen) == 0 || !strings.Contains((*seen)[0], oaToken) {
		t.Fatalf("known guarded product should go straight to the token path: %v", *seen)
	}

	// A public product on the same mirror still works.
	rec = autoGet(e, "/alt-common/x.rpm", "/alt-common/rpm/x.rpm")
	if rec.Code != 200 || rec.Body.String() != "COMMON:rpm/x.rpm" {
		t.Fatalf("common: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestProxyAutoListedPublic(t *testing.T) {
	e, _ := setupAuto(t, []string{"/alt-common"})
	rec := autoGet(e, "/alt-common/x.rpm", "/alt-common/rpm/x.rpm")
	if rec.Code != 200 || rec.Body.String() != "COMMON:rpm/x.rpm" {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
	// A missing file on a listed public product is a plain 404, no token retry.
	rec = autoGet(e, "/alt-common/nothing", "/alt-common/zzz/nothing")
	if rec.Code != 404 {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestProxyAutoBadOriginalHeader(t *testing.T) {
	e, _ := setupAuto(t, nil)
	rec := autoGet(e, "/alt-php-els/rpm/el/9/x.rpm", "/alt-php-els/../../etc/passwd")
	if rec.Code != 200 || rec.Body.String() != "ELS:rpm/el/9/x.rpm" {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestMissRecordsClientIP(t *testing.T) {
	e, _ := setupAuto(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/alt-common/x.rpm", nil)
	req.Host = "directadmin.hostbaran.com"
	req.Header.Set("X-LiveMirror-Request", "/alt-common/rpm/x.rpm")
	req.Header.Set("X-Real-IP", "203.0.113.7")
	var logged []reqlog.Entry
	e.q.OnRequest = func(x reqlog.Entry) { logged = append(logged, x) }
	e.q.ProxyHandler().ServeHTTP(httptest.NewRecorder(), req)
	if len(logged) != 1 || logged[0].Path != "/alt-common/rpm/x.rpm" || logged[0].Status != 200 || logged[0].Hit ||
		logged[0].IP != "203.0.113.7" || logged[0].Bytes != int64(len("COMMON:rpm/x.rpm")) {
		t.Fatalf("logged %+v", logged)
	}
	waitStatus(t, e.st, "/alt-common/rpm/x.rpm", model.JobDone)
	jobs, _, err := e.st.ListJobs(t.Context(), store.JobFilter{Search: "203.0.113.7"})
	if err != nil || len(jobs) != 1 || jobs[0].ClientIP != "203.0.113.7" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
	if cleanIP("1.2.3.4<script>") != "" || cleanIP("::ffff:1.2.3.4") != "1.2.3.4" {
		t.Fatal("cleanIP")
	}
}

// A client that sends its token as HTTP Basic credentials requests a
// token-free path; nginx strips a real segment ("rpm"), and the proxy must
// fall back to the path as sent.
func TestProxyAutoTokenFreePath(t *testing.T) {
	e, seen := setupAuto(t, nil)
	rec := autoGet(e, "/alt-php-els/el/10/x.rpm", "/alt-php-els/rpm/el/10/x.rpm")
	if rec.Code != 200 || rec.Body.String() != "ELS:rpm/el/10/x.rpm" {
		t.Fatalf("status=%d body=%q seen=%v", rec.Code, rec.Body.String(), *seen)
	}
	waitStatus(t, e.st, "/alt-php-els/rpm/el/10/x.rpm", model.JobDone)
	if _, err := os.Stat(filepath.Join(e.root, "alt-php-els/rpm/el/10/x.rpm")); err != nil {
		t.Fatalf("not cached under the token-free path: %v", err)
	}

	// A JWT-shaped segment is a path token: only the stripped path is asked.
	*seen = nil
	var logged []string
	e.q.OnRequest = func(x reqlog.Entry) { logged = append(logged, fmt.Sprint(x.Status, " ", x.Path)) }
	autoGet(e, "/alt-php-els/nope.rpm", "/alt-php-els/deb/nope.rpm")
	if len(logged) != 1 || logged[0] != "404 /alt-php-els/deb/nope.rpm" {
		t.Fatalf("a 404 is logged as sent: %v", logged)
	}
	*seen = nil
	rec = autoGet(e, "/alt-php-els/rpm/el/10/y.rpm", "/alt-php-els/"+oaToken+"x/rpm/el/10/y.rpm")
	if rec.Code != 200 || len(*seen) != 1 {
		t.Fatalf("status=%d seen=%v", rec.Code, *seen)
	}
}

func TestProxyPrefixTokenFreePath(t *testing.T) {
	e, seen := setupAuth(t, fakeTokens{tok: oaToken})
	req := httptest.NewRequest(http.MethodGet, "/alt-php-els/el/10/x.rpm", nil)
	req.Host = "directadmin.hostbaran.com"
	req.Header.Set("X-LiveMirror-Request", "/alt-php-els/rpm/el/10/x.rpm")
	rec := httptest.NewRecorder()
	e.q.ProxyHandler().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "PAYLOAD:rpm/el/10/x.rpm" {
		t.Fatalf("status=%d body=%q seen=%v", rec.Code, rec.Body.String(), *seen)
	}
	waitStatus(t, e.st, "/alt-php-els/rpm/el/10/x.rpm", model.JobDone)
}

func TestPurgeMirror(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("DATA")) })
	ctx := t.Context()
	id := e.q.mirrorList()[0].ID
	for _, p := range []string{"/a/one.rpm", "/a/b/two.rpm"} {
		if _, err := e.q.Enqueue(ctx, id, p, EnqueueOptions{Reason: ReasonMiss}); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, e.st, p, model.JobDone)
	}
	// A file on disk that the database has never seen is purged too.
	if err := os.WriteFile(filepath.Join(e.root, "a", "stray.rpm"), []byte("xx"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := e.q.PurgeMirror(ctx, id)
	if err != nil || res.Deleted != 3 || res.Bytes != 10 || res.Skipped != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if ents, _ := os.ReadDir(e.root); len(ents) != 0 {
		var names []string
		for _, x := range ents {
			names = append(names, x.Name())
		}
		// only the hidden temp dir may remain
		if len(names) != 1 || !strings.HasPrefix(names[0], ".") {
			t.Fatalf("root not empty: %v", names)
		}
	}
	// The next request fetches the file again.
	if out, err := e.q.Enqueue(ctx, id, "/a/one.rpm", EnqueueOptions{Reason: ReasonMiss, Force: true}); err != nil || out == store.OutcomeExists {
		t.Fatalf("out=%v err=%v", out, err)
	}
	waitStatus(t, e.st, "/a/one.rpm", model.JobDone)
	if _, err := os.Stat(filepath.Join(e.root, "a/one.rpm")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.PurgeMirror(ctx, "nope"); err == nil {
		t.Fatal("unknown mirror should fail")
	}
}

// Revalidation of a token mirror must ask the origin with our token.
func TestRevalidateUsesToken(t *testing.T) {
	e, seen := setupAuth(t, fakeTokens{tok: oaToken})
	p := "/alt-php-els/rpm/el/10/x.rpm"
	if _, err := e.q.Enqueue(t.Context(), "da", p, EnqueueOptions{Reason: ReasonMiss}); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e.st, p, model.JobDone)
	*seen = nil
	f, err := e.st.GetFile(t.Context(), "da", p)
	if err != nil {
		t.Fatal(err)
	}
	e.q.checkFile(t.Context(), f)
	if len(*seen) == 0 || !strings.Contains((*seen)[0], oaToken) {
		t.Fatalf("revalidation went to %v", *seen)
	}
	if f, _ = e.st.GetFile(t.Context(), "da", p); f.CheckError != "" {
		t.Fatalf("check error: %q", f.CheckError)
	}
}

// In automatic mode a 404 for a URL with a token counts only when the origin
// says the same, or asks for a token, without one: a public product whose
// probe failed is asked with a token by mistake and answers 404 to that.
func TestGoneNeedsConfirmationWithToken(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plain int // GET without a token
		gone  bool
	}{
		{"guarded product", 401, true}, {"gone either way", 404, true},
		{"public file", 200, false}, {"origin in trouble", 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupWith(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.Contains(r.URL.Path, oaToken):
					w.WriteHeader(404)
				case r.Method == http.MethodHead:
					w.WriteHeader(503) // the probe says nothing
				default:
					w.WriteHeader(tc.plain)
				}
			}, nil, func(m *model.Mirror) {
				m.OriginAuth = &model.OriginAuth{Command: []string{"/x/helper"}}
				m.RevalidateAfter = model.Duration(time.Hour)
			})
			e.q.SetTokenProvider(fakeTokens{tok: oaToken})
			p := "/alt-common/rpm/el/10/x.rpm"
			file := filepath.Join(e.root, p)
			os.MkdirAll(filepath.Dir(file), 0o755)
			os.WriteFile(file, nil, 0o644)
			if _, err := e.q.Reconcile(t.Context(), "da"); err != nil {
				t.Fatal(err)
			}
			f, err := e.st.GetFile(t.Context(), "da", p)
			if err != nil {
				t.Fatal(err)
			}
			e.q.checkFile(t.Context(), f)
			if _, err := os.Stat(file); os.IsNotExist(err) != tc.gone {
				t.Fatalf("stat: %v, want gone=%v", err, tc.gone)
			}
		})
	}
}
