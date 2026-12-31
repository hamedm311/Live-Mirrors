package panel

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"livemirror/internal/api"
	"livemirror/internal/logring"
)

func TestPanelAllowList(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Allow = []string{"198.51.100.0/24"} })
	e.ip = "198.51.100.5"
	if err := e.s.setPassword(context.Background(), "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := e.login("admin", "correct horse battery", ""); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	change := func(want int, body string) map[string]any {
		t.Helper()
		var b any = jsonRaw(body)
		rec, out := e.do("POST", "/api/v1/panel/allow", b, reqOpt{csrf: true})
		if rec.Code != want {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		return out
	}
	open := func(ip string) int {
		e.t.Helper()
		was := e.ip
		defer func() { e.ip = was }()
		e.ip = ip
		rec, _ := e.do("GET", "/", nil, reqOpt{})
		if rec.Code == http.StatusForbidden && !strings.Contains(rec.Body.String(), ip) {
			t.Errorf("the refusal does not name %s: %s", ip, rec.Body)
		}
		return rec.Code
	}
	if open("203.0.113.9") != 403 || open("198.51.100.77") != 200 {
		t.Fatal("panel.allow of the config file is not enforced")
	}
	out := change(200, `{"add":[{"ip":" 203.0.113.9 ","note":"office"},{"ip":"2001:db8:1:2::5/64"},{"ip":"10.1.2.3/8"}]}`)
	if out["covered"] != true || len(out["entries"].([]any)) != 3 {
		t.Fatalf("%v", out)
	}
	for ip, want := range map[string]int{"203.0.113.9": 200, "203.0.113.10": 403, "[2001:db8:1:2:ffff::1]": 200,
		"[2001:db8:1:3::1]": 403, "10.255.0.1": 200, "[::ffff:203.0.113.9]": 200} {
		req := httptest.NewRequest("GET", "https://panel.test/", nil)
		req.RemoteAddr = ip + ":1"
		rec := httptest.NewRecorder()
		if e.h.ServeHTTP(rec, req); rec.Code != want {
			t.Errorf("%s: %d, want %d", ip, rec.Code, want)
		}
	}
	for _, bad := range []string{`{}`, `{"add":[{"ip":"1.2.3"}]}`, `{"add":[{"ip":"0.0.0.0/0"}]}`, `{"add":[{"ip":"::/0"}]}`,
		`{"add":[{"ip":"1.2.3.4","note":"a\nb"}]}`, `{"remove":["192.0.2.1"]}`, `{"add":[{"ip":"fe80::1%eth0"}]}`} {
		change(400, bad)
	}
	out = change(200, `{"add":[{"ip":"203.0.113.9","note":"home"}],"remove":["10.0.0.0/8"]}`)
	if l := out["entries"].([]any); len(l) != 2 || l[0].(map[string]any)["note"] != "home" {
		t.Fatalf("%v", out)
	}

	// The list survives a restart.
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	again, err := New(Config{TLS: "self-signed"}, e.st, api.New(api.Deps{Store: e.st, Log: log}), nil, logring.New(10), log, "test")
	if err != nil {
		t.Fatal(err)
	}
	if l := again.allow.Load(); !l.allows("203.0.113.9") || l.allows("198.51.100.5") {
		t.Error("stored list not loaded")
	}
	// A damaged list must not open the panel.
	if err := e.st.SetSetting(context.Background(), keyAllow, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{TLS: "self-signed"}, e.st, api.New(api.Deps{Store: e.st, Log: log}), nil, logring.New(10), log, "test"); err == nil {
		t.Error("started with a damaged list")
	}
}

// The panel refuses a list without the address of the admin who makes it; the
// local socket (CLI) does not, and is never filtered.
func TestPanelAllowLockout(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.s.setPassword(context.Background(), "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	e.login("admin", "correct horse battery", "")
	rec, _ := e.do("POST", "/api/v1/panel/allow", jsonRaw(`{"add":[{"ip":"203.0.113.9"}]}`), reqOpt{csrf: true})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), e.ip) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != 200 {
		t.Fatal("a refused change was applied")
	}
	if rec, _ := e.do("POST", "/api/v1/panel/allow", jsonRaw(`{"add":[{"ip":"203.0.113.9"}]}`), reqOpt{}); rec.Code != 403 {
		t.Fatalf("without CSRF token: %d", rec.Code)
	}
	admin := http.NewServeMux()
	e.s.RegisterAdmin(admin)
	local := func(body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "http://local/api/v1/panel/allow", strings.NewReader(body))
		req.RemoteAddr = "@"
		rec := httptest.NewRecorder()
		if admin.ServeHTTP(rec, req); rec.Code != 200 {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	local(`{"add":[{"ip":"203.0.113.9"}]}`)
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != 403 {
		t.Fatalf("an open session is not cut off: %d", rec.Code)
	}
	local(`{"add":[{"ip":"` + e.ip + `"}]}`)
	if rec, _ := e.do("GET", "/api/v1/auth/me", nil, reqOpt{}); rec.Code != 200 {
		t.Fatalf("after adding the address: %d", rec.Code)
	}
	rec, _ = e.do("POST", "/api/v1/panel/allow", jsonRaw(`{"remove":["`+e.ip+`","203.0.113.9"]}`), reqOpt{csrf: true})
	if rec.Code != 200 || !e.s.allow.Load().allows("192.0.2.200") {
		t.Fatalf("emptying the list: %d %s", rec.Code, rec.Body)
	}
}
