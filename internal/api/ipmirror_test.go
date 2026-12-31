package api

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/nginxconf"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func TestIPMirrorSetting(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sites, broken := filepath.Join(dir, "sites"), filepath.Join(dir, "broken")
	ngx := nginxconf.Settings{SitesDir: sites, BackupDir: filepath.Join(dir, "bk"), KeepBackups: 2,
		TestCmd: []string{"sh", "-c", "! test -e " + broken}, ReloadCmd: []string{"true"}, Resolver: "8.8.8.8", TrustedCA: "/etc/ca.crt",
		LogDir: "/var/log/nginx", AcmeRoot: "/var/www/acme", ListenHTTP: []string{"80"}, NotifySocket: "/run/livemirror/notify.sock"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Store: st, Queue: queue.New(queue.Config{}, st, nil, log), Log: log, Nginx: ngx, Applier: nginxconf.NewApplier(ngx)})
	must := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		code, out := call(t, s, method, path, body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		return out
	}
	onIP := func(id string) bool {
		b, _ := os.ReadFile(filepath.Join(sites, id+".conf"))
		return strings.Contains(string(b), "[0-9.]+$")
	}
	for _, id := range []string{"aa", "bb"} {
		root := filepath.Join(dir, "files", id)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		must(201, "POST", "/api/v1/mirrors", map[string]any{"id": id, "domains": []string{id + ".example.com"},
			"origin": "https://o.example.com", "root": root})
	}
	const path = "/api/v1/ip-mirror"
	if v := must(200, "GET", path, nil); v["mirror"] != "" {
		t.Fatalf("%v", v)
	}
	if v := must(200, "PUT", path, map[string]any{"mirror": "aa"}); v["mirror"] != "aa" || v["active"] != true || v["https"] != false || !onIP("aa") {
		t.Fatalf("%v", v)
	}
	must(200, "PUT", path, map[string]any{"mirror": "bb"})
	if onIP("aa") || !onIP("bb") {
		t.Fatal("two mirrors on the IP, or the wrong one")
	}
	must(404, "PUT", path, map[string]any{"mirror": "nope"})
	must(400, "PUT", path, map[string]any{})

	// nginx refuses: setting and files stay.
	if err := os.WriteFile(broken, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	must(502, "PUT", path, map[string]any{"mirror": "aa"})
	if v := must(200, "GET", path, nil); v["mirror"] != "bb" || onIP("aa") || !onIP("bb") {
		t.Fatalf("after a refused change: %v", v)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}

	must(200, "PATCH", "/api/v1/mirrors/bb", map[string]any{"enabled": false})
	if v := must(200, "GET", path, nil); v["mirror"] != "bb" || v["active"] != false {
		t.Fatalf("disabled: %v", v)
	}
	must(409, "PUT", path, map[string]any{"mirror": "bb"})
	must(200, "PATCH", "/api/v1/mirrors/bb", map[string]any{"enabled": true})
	if !onIP("bb") {
		t.Fatal("not back on the IP after enabling")
	}
	// A new mirror of the same name starts without it.
	must(200, "DELETE", "/api/v1/mirrors/bb", nil)
	if id, _ := st.IPMirror(ctx); id != "" {
		t.Fatalf("still %q", id)
	}
	must(200, "PUT", path, map[string]any{"mirror": "aa"})
	if must(200, "PUT", path, map[string]any{"mirror": ""}); onIP("aa") {
		t.Fatal("still on the IP")
	}
}
