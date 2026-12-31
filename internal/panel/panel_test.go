package panel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/api"
	"livemirror/internal/logring"
	"livemirror/internal/store"
)

func TestTOTPRFC6238(t *testing.T) {
	// RFC 6238 appendix B, SHA1, T=59s -> 94287082 (8 digits) -> 287082 (6 digits).
	if got := totpAt([]byte("12345678901234567890"), 59/30); got != "287082" {
		t.Fatalf("totpAt = %s, want 287082", got)
	}
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	now := time.Unix(59, 0)
	for _, skew := range []time.Duration{0, 30 * time.Second, -30 * time.Second} {
		if _, ok := verifyTOTP(secret, "287082", now.Add(skew)); !ok {
			t.Errorf("code rejected with skew %v", skew)
		}
	}
	if _, ok := verifyTOTP(secret, "287082", now.Add(90*time.Second)); ok {
		t.Error("code accepted three steps later")
	}
	if _, ok := verifyTOTP(secret, "28708", now); ok {
		t.Error("short code accepted")
	}
	if !strings.HasPrefix(totpURI("ABC", "admin@host", "LiveMirror"), "otpauth://totp/LiveMirror:admin@host?") {
		t.Error("bad otpauth uri")
	}
}

type env struct {
	t   *testing.T
	s   *Server
	st  *store.Store
	h   http.Handler
	ip  string
	jar map[string]string
}

func newEnv(t *testing.T, mut func(*Config)) *env {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := Config{Listen: "127.0.0.1:0", TLS: "self-signed", SessionTTL: time.Hour, IdleTimeout: time.Hour}
	if mut != nil {
		mut(&cfg)
	}
	s, err := New(cfg, st, api.New(api.Deps{Store: st, Log: log, Version: "test"}), nil, logring.New(10), log, "test")
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, s: s, st: st, h: s.Handler(), ip: "192.0.2.10", jar: map[string]string{}}
}

type jsonRaw string

func (j jsonRaw) MarshalJSON() ([]byte, error) { return []byte(j), nil }

type reqOpt struct {
	csrf   bool
	origin string
}

func (e *env) do(method, path string, body any, o reqOpt) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(method, "https://panel.test"+path, r)
	req.RemoteAddr = e.ip + ":4444"
	for k, v := range e.jar {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	if o.csrf {
		req.Header.Set(headerCSRF, e.jar[cookieCSRF])
	}
	if o.origin != "" {
		req.Header.Set("Origin", o.origin)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(e.jar, c.Name)
		} else {
			e.jar[c.Name] = c.Value
		}
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func (e *env) login(user, pass, code string) (*httptest.ResponseRecorder, map[string]any) {
	return e.do("POST", "/api/v1/auth/login", map[string]string{"username": user, "password": pass, "code": code}, reqOpt{})
}

func TestLoginSessionAndCSRF(t *testing.T) {
	e := newEnv(t, nil)
	if rec, _ := e.login("admin", "whatever-123", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured login: %d", rec.Code)
	}
	if err := e.s.setPassword(context.Background(), "admin", "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := e.s.setPassword(context.Background(), "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without session: %d", rec.Code)
	}
	if rec, _ := e.do("GET", "/api/v1/mirrors", nil, reqOpt{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin api without session: %d", rec.Code)
	}
	if rec, _ := e.login("admin", "wrong password!", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	if rec, _ := e.login("root", "correct horse battery", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong user: %d", rec.Code)
	}
	rec, body := e.login("admin", "correct horse battery", "")
	if rec.Code != http.StatusOK || body["user"] != "admin" {
		t.Fatalf("login: %d %v", rec.Code, body)
	}
	if e.jar[cookieSession] == "" || e.jar[cookieCSRF] == "" {
		t.Fatal("cookies not set")
	}
	for _, c := range rec.Result().Cookies() {
		if !c.Secure || c.SameSite != http.SameSiteStrictMode || (c.Name == cookieSession) != c.HttpOnly {
			t.Errorf("cookie %s flags: secure=%v samesite=%v httponly=%v", c.Name, c.Secure, c.SameSite, c.HttpOnly)
		}
	}
	// The token is stored hashed only.
	if _, err := e.st.GetSession(context.Background(), e.jar[cookieSession]); err == nil {
		t.Error("raw session token found in the database")
	}
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != http.StatusOK {
		t.Fatalf("me: %d", rec.Code)
	}
	if rec, _ := e.do("GET", "/api/v1/mirrors", nil, reqOpt{}); rec.Code != http.StatusOK {
		t.Fatalf("mirrors via panel: %d %s", rec.Code, rec.Body)
	}
	// State-changing calls need the CSRF header and a same-origin Origin.
	if rec, _ := e.do("POST", "/api/v1/auth/logout", nil, reqOpt{}); rec.Code != http.StatusForbidden {
		t.Fatalf("logout without csrf: %d", rec.Code)
	}
	if rec, _ := e.do("POST", "/api/v1/auth/logout", nil, reqOpt{csrf: true, origin: "https://evil.test"}); rec.Code != http.StatusForbidden {
		t.Fatalf("logout cross-origin: %d", rec.Code)
	}
	// Mutations through the admin API are audited, failures included.
	if rec, _ := e.do("POST", "/api/v1/mirrors", map[string]any{"bogus": 1}, reqOpt{csrf: true, origin: "https://panel.test"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad create: %d", rec.Code)
	}
	list, _, err := e.st.ListAudit(context.Background(), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sawLogin, sawCreate bool
	for _, a := range list {
		sawLogin = sawLogin || (a.Action == "login" && a.OK)
		sawCreate = sawCreate || (a.Action == "POST mirrors" && !a.OK && strings.Contains(a.Detail, "bogus"))
	}
	if !sawLogin || !sawCreate {
		t.Fatalf("audit log incomplete: %+v", list)
	}
	if rec, _ := e.do("POST", "/api/v1/auth/logout", nil, reqOpt{csrf: true, origin: "https://panel.test"}); rec.Code != http.StatusOK {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout: %d", rec.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.s.setPassword(context.Background(), "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFails; i++ {
		e.login("admin", "nope-nope-nope", "")
	}
	if rec, _ := e.login("admin", "correct horse battery", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked IP could log in: %d", rec.Code)
	}
	e.ip = "192.0.2.11"
	if rec, _ := e.login("admin", "correct horse battery", ""); rec.Code != http.StatusOK {
		t.Fatalf("other IP: %d", rec.Code)
	}
}

func TestTOTPLogin(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	if err := e.s.setPassword(ctx, "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	secret := newTOTPSecret()
	if err := e.st.SetSetting(ctx, keyTOTP, secret); err != nil {
		t.Fatal(err)
	}
	rec, body := e.login("admin", "correct horse battery", "")
	if rec.Code != http.StatusUnauthorized || body["totp_required"] != true {
		t.Fatalf("missing code: %d %v", rec.Code, body)
	}
	// Wrong password must not reveal that 2FA is on.
	if _, body := e.login("admin", "wrong wrong wrong", "123456"); body["totp_required"] == true {
		t.Fatal("totp_required leaked for a wrong password")
	}
	key, _ := b32.DecodeString(secret)
	code := totpAt(key, uint64(time.Now().Unix()/30))
	if rec, _ := e.login("admin", "correct horse battery", code); rec.Code != http.StatusOK {
		t.Fatalf("valid code: %d", rec.Code)
	}
	if rec, _ := e.login("admin", "correct horse battery", code); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed code accepted: %d", rec.Code)
	}
}

func TestStaticAndHeaders(t *testing.T) {
	e := newEnv(t, nil)
	rec, _ := e.do("GET", "/", nil, reqOpt{})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/assets/app.js?v="+e.s.assets) {
		t.Fatalf("index: %d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("csp: %q", csp)
	}
	for path, want := range map[string]int{
		"/assets/app.js": 200, "/assets/app.css": 200, "/assets/fonts/Vazirmatn.woff2": 200,
		"/assets/index.html": 404, "/assets/": 404, "/assets/nope.js": 404,
	} {
		if rec, _ := e.do("GET", path, nil, reqOpt{}); rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
	rec, _ = e.do("GET", "/assets/app.js", nil, reqOpt{})
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("app.js content type %q", ct)
	}
}

func TestIPAllowList(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Allow = []string{"10.0.0.0/8", "192.0.2.99"} })
	if rec, _ := e.do("GET", "/", nil, reqOpt{}); rec.Code != http.StatusForbidden {
		t.Fatalf("outside allow list: %d", rec.Code)
	}
	e.ip = "192.0.2.99"
	if rec, _ := e.do("GET", "/", nil, reqOpt{}); rec.Code != http.StatusOK {
		t.Fatalf("allowed ip: %d", rec.Code)
	}
	if _, err := New(Config{Allow: []string{"not-an-ip"}}, e.st, api.New(api.Deps{}), nil, nil, nil, ""); err == nil {
		t.Fatal("invalid allow entry accepted")
	}
}

func TestSelfSignedCertificate(t *testing.T) {
	dir := t.TempDir()
	cert, key, err := selfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fp := fingerprint(cert); len(fp) < 64 {
		t.Fatalf("fingerprint %q", fp)
	}
	cert2, _, err := selfSigned(dir)
	if err != nil || cert2 != cert || fingerprint(cert2) != fingerprint(cert) {
		t.Fatalf("certificate was not reused: %v", err)
	}
	_ = key
}

func TestAuditHidesPasswords(t *testing.T) {
	for _, body := range []string{
		`{"ip":"203.0.113.5","user":"root","password":"S3cret-pw"}`,
		`{"ip":"203.0.113.5","Password":"S3cret-pw"}`,
		`{"nodes":[{"password":"S3cret-pw"}]}`,
		`{"password":"S3cret-pw"`, // cut off
		`password=S3cret-pw`,
	} {
		if got := redactSecrets([]byte(body)); strings.Contains(got, "S3cret") || got == "" {
			t.Errorf("%s was logged as %s", body, got)
		}
	}
	if got := redactSecrets([]byte(`{"path":"/a.repo","content":"key=S3cret\nx"}`)); strings.Contains(got, "S3cret") || !strings.Contains(got, "/a.repo") {
		t.Errorf("edited file in the audit log: %s", got)
	}
	if got := redactSecrets([]byte(`{"password":13579}`)); strings.Contains(got, "13579") {
		t.Errorf("a number was logged as %s", got)
	}
	if got := redactSecrets([]byte(`{"ip":"203.0.113.5","password":""}`)); !strings.Contains(got, "203.0.113.5") {
		t.Errorf("the rest is missing: %s", got)
	}
}
