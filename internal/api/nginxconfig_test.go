package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/nginxconf"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func TestNginxConfigEdit(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sites, root := filepath.Join(dir, "sites"), filepath.Join(dir, "files")
	os.MkdirAll(sites, 0o755)
	os.MkdirAll(root, 0o755)
	ngx := nginxconf.Settings{SitesDir: sites, BackupDir: filepath.Join(dir, "bk"), KeepBackups: 2,
		// "nginx" refuses any file with the word REJECT.
		TestCmd:   []string{"sh", "-c", "! grep -rn REJECT " + sites},
		ReloadCmd: []string{"true"}, Resolver: "8.8.8.8", TrustedCA: "/etc/ca.crt", LogDir: "/var/log/nginx",
		AcmeRoot: "/var/www/acme", ListenHTTP: []string{"80"}, NotifySocket: "/run/livemirror/notify.sock"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := queue.New(queue.Config{}, st, nil, log)
	ap := nginxconf.NewApplier(ngx)
	ap.OnFailure = func(stage, _ string) { t.Errorf("alert for a failed %s", stage) }
	s := New(Deps{Store: st, Queue: q, Log: log, Nginx: ngx, Applier: ap})

	must := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		code, out := call(t, s, method, path, body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		return out
	}
	file := func() string { b, _ := os.ReadFile(filepath.Join(sites, "da.conf")); return string(b) }
	const base = "/api/v1/mirrors/da"
	must(201, "POST", "/api/v1/mirrors", map[string]any{"id": "da", "domains": []string{"da.example.com", "db.example.com"},
		"origin": "https://o.example.com", "root": root})
	generated := file()
	view := must(200, "GET", base+"/nginx/config", nil)
	if view["custom"] != false || view["config"] != generated {
		t.Fatalf("view: %v", view)
	}

	edited := strings.Replace(generated, "tcp_nopush on;", "tcp_nopush on;\n    add_header X-Test yes;", 1)
	put := func(want int, conf string) map[string]any {
		t.Helper()
		return must(want, "PUT", base+"/nginx/config", map[string]any{"nginx_config": conf})
	}
	must(200, "POST", base+"/nginx/check", map[string]any{"nginx_config": edited})
	if file() != generated {
		t.Fatal("a check changed the live file")
	}
	put(200, edited)
	custom := file()
	if !strings.Contains(custom, "X-Test") || strings.Contains(custom, "DO NOT EDIT") {
		t.Fatalf("not applied:\n%s", custom)
	}

	// Refused edits, by the rules or by nginx, leave everything as it was.
	put(400, strings.Replace(edited, "tcp_nopush on;", "include /etc/shadow;", 1))
	if out := put(400, strings.Replace(edited, "X-Test yes", "X-Test REJECT", 1)); !strings.Contains(out["detail"].(string), "REJECT") {
		t.Fatalf("nginx output missing: %v", out)
	}
	if m, _ := st.GetMirror(ctx, "da"); file() != custom || m.NginxConf != custom || !m.CustomNginx {
		t.Fatal("a refused edit changed the configuration")
	}

	// Other settings keep the edit and mark it as outdated.
	must(200, "PATCH", base, map[string]any{"max_bandwidth": 1 << 20})
	if v := must(200, "GET", base+"/nginx/config", nil); v["outdated"] != false {
		t.Fatal("outdated without a relevant change")
	}
	must(200, "PATCH", base, map[string]any{"origin": "https://new.example.com"})
	if v := must(200, "GET", base+"/nginx/config", nil); v["outdated"] != true || v["custom"] != true || file() != custom {
		t.Fatalf("after an origin change: %v", v)
	}
	if out := must(409, "PATCH", base, map[string]any{"domains": []string{"da.example.com"}}); !strings.Contains(out["error"].(string), "custom nginx configuration") {
		t.Fatalf("domain change: %v", out)
	}

	// Reverting, and saving the generated text unchanged, both mean automatic.
	must(200, "DELETE", base+"/nginx/config", nil)
	generated = file()
	if !strings.Contains(generated, "new.example.com") || strings.Contains(generated, "X-Test") {
		t.Fatal("not reverted")
	}
	put(200, generated)
	if m, _ := st.GetMirror(ctx, "da"); m.CustomNginx || file() != generated {
		t.Fatal("an unchanged configuration was stored as custom")
	}

	// A disabled mirror is still tested, but not served.
	must(200, "PATCH", base, map[string]any{"enabled": false})
	put(400, strings.Replace(generated, "tcp_nopush on;", "add_header X REJECT;", 1))
	put(200, strings.Replace(generated, "tcp_nopush on;", "add_header X ok;", 1))
	if file() != "" {
		t.Fatal("a disabled mirror got a server block")
	}
	if code, _ := call(t, s, http.MethodGet, "/api/v1/mirrors/nope/nginx/config", nil); code != 404 {
		t.Fatalf("unknown mirror: %d", code)
	}
}
