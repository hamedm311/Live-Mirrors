package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/store"
)

func panelDomainServer(t *testing.T, helper string) (*Server, nginxconf.Settings) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ngx := nginxconf.Settings{
		SitesDir: filepath.Join(dir, "sites"), BackupDir: filepath.Join(dir, "bk"), KeepBackups: 2,
		TestCmd: []string{"true"}, ReloadCmd: []string{"true"}, Resolver: "8.8.8.8",
		TrustedCA: "/etc/pki/tls/certs/ca-bundle.crt", LogDir: "/var/log/nginx", AcmeRoot: "/var/www/livemirror-acme",
		ListenHTTP: []string{"80"}, ListenHTTPS: []string{"443"}, NotifySocket: "/run/livemirror/notify.sock",
		PanelSocket: "/run/livemirror/panel.sock",
	}
	os.MkdirAll(ngx.SitesDir, 0o755)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Store: st, Log: log, Nginx: ngx, Applier: nginxconf.NewApplier(ngx), CertHelper: helperScript(t, helper)})
	return s, ngx
}

func call(t *testing.T, s *Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestPanelDomain(t *testing.T) {
	s, ngx := panelDomainServer(t, `case "$1" in
issue) [ "$2" = lms.example.com ] || exit 1;;
esac
echo "cert=/etc/letsencrypt/live/lms.example.com/fullchain.pem"
echo "key=/etc/letsencrypt/live/lms.example.com/privkey.pem"
echo "not_after=Mar 19 10:11:12 2099 GMT"
`)
	conf := filepath.Join(ngx.SitesDir, nginxconf.PanelFile)

	code, out := call(t, s, http.MethodPut, "/api/v1/panel/domain", map[string]any{"domain": "LMS.example.com", "force": true})
	if code != http.StatusOK || out["url"] != "https://lms.example.com/" {
		t.Fatalf("set: %d %v", code, out)
	}
	b, err := os.ReadFile(conf)
	if err != nil || !strings.Contains(string(b), "proxy_pass http://unix:/run/livemirror/panel.sock;") {
		t.Fatalf("server block: %v\n%s", err, b)
	}

	// A mirror can not take the panel domain.
	code, out = call(t, s, http.MethodPost, "/api/v1/mirrors", map[string]any{"id": "xx", "domains": []string{"lms.example.com"},
		"origin": "https://origin.example.com", "root": filepath.Join(t.TempDir(), "root")})
	if code != http.StatusConflict {
		t.Errorf("mirror with the panel domain: %d %v", code, out)
	}

	// Failed issuance: the previous state (lms.example.com) is restored.
	code, out = call(t, s, http.MethodPut, "/api/v1/panel/domain", map[string]any{"domain": "other.example.com", "force": true})
	if code != http.StatusBadGateway {
		t.Fatalf("failing certbot: %d %v", code, out)
	}
	if p, _ := s.Store.PanelSite(context.Background()); p.Domain != "lms.example.com" || p.TLSCert == "" {
		t.Errorf("not restored: %+v", p)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "server_name lms.example.com;") {
		t.Errorf("server block not restored:\n%s", b)
	}

	// Without force, a domain that does not point here is refused before certbot.
	code, _ = call(t, s, http.MethodPut, "/api/v1/panel/domain", map[string]any{"domain": "nonexistent.invalid"})
	if code != http.StatusBadRequest {
		t.Errorf("dns check: %d", code)
	}

	code, out = call(t, s, http.MethodDelete, "/api/v1/panel/domain", nil)
	if code != http.StatusOK || out["removed"] != "lms.example.com" {
		t.Fatalf("delete: %d %v", code, out)
	}
	if _, err := os.Stat(conf); !os.IsNotExist(err) {
		t.Errorf("server block still present: %v", err)
	}
	if p, _ := s.Store.PanelSite(context.Background()); p != (model.PanelSite{}) {
		t.Errorf("setting kept: %+v", p)
	}
}
