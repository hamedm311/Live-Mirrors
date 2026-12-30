package node_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/api"
	"livemirror/internal/nginxconf"
	"livemirror/internal/node"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

// testServer is a LiveMirror server without nginx: reloads are counted.
type testServer struct {
	*api.Server
	t     *testing.T
	dir   string
	sites string
	mux   *http.ServeMux // the routes of the admin socket
	log   *bytes.Buffer
}

func newServer(t *testing.T, name string) *testServer {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ts := &testServer{t: t, dir: dir, sites: filepath.Join(dir, "sites"), log: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(io.MultiWriter(ts.log, testWriter{t, name}), nil))
	ngx := nginxconf.Settings{SitesDir: ts.sites, BackupDir: filepath.Join(dir, "bk"), KeepBackups: 2,
		TestCmd:   []string{"sh", "-c", "! grep -rn REJECT " + ts.sites},
		ReloadCmd: []string{"sh", "-c", "echo reload >> " + filepath.Join(dir, "reloads")}, Resolver: "8.8.8.8",
		TrustedCA: "/etc/ca-" + name + ".crt", LogDir: "/var/log/nginx", AcmeRoot: "/var/www/acme",
		ListenHTTP: []string{"80"}, ListenHTTPS: []string{"443"}, NotifySocket: "/run/livemirror/notify.sock"}
	q := queue.New(queue.Config{}, st, nil, log)

	// The root helpers, without root: import keeps the files under certDir.
	certDir := filepath.Join(dir, "certs")
	helper := filepath.Join(dir, "helper")
	os.WriteFile(helper, []byte(`#!/bin/sh
set -e
case $1 in
import) mkdir -p `+certDir+`/$2; cat > `+certDir+`/in
  sed -n '/BEGIN CERT/,/END CERT/p' `+certDir+`/in > `+certDir+`/$2/fullchain.pem
  sed -n '/BEGIN .*KEY/,/END .*KEY/p' `+certDir+`/in > `+certDir+`/$2/privkey.pem;;
remove) rm -r `+certDir+`/$2;;
create) mkdir -p "$2";;
esac
`), 0o755)
	agent, err := node.NewAgent(ctx, node.AgentDeps{Store: st, Queue: q, Nginx: ngx, Certs: []string{helper}, RootHelper: []string{helper},
		CertDir: certDir, Version: "v1.0.0", Log: log, PanelURL: func() string { return "https://" + name + ":8686/" }})
	if err != nil {
		t.Fatal(err)
	}
	ngx.AcmeUpstream = agent.PrimaryIP
	agent.Nginx = ngx
	mgr := node.NewManager(node.ManagerDeps{Store: st, Queue: q, Nginx: ngx, Version: "v1.0.0", Log: log, Hostname: name})
	q.OnReload = nil
	ts.Server = api.New(api.Deps{Store: st, Queue: q, Log: log, Nginx: ngx, Applier: nginxconf.NewApplier(ngx), Nodes: mgr, Agent: agent, Version: "v1.0.0"})
	agent.Host = ts.Server
	if err := agent.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	ts.mux = http.NewServeMux()
	ts.Register(ts.mux)
	ts.RegisterLocal(ts.mux)
	return ts
}

type testWriter struct {
	t    *testing.T
	name string
}

func (w testWriter) Write(b []byte) (int, error) {
	if w.t.Context().Err() == nil {
		w.t.Logf("%s: %s", w.name, bytes.TrimSpace(b))
	}
	return len(b), nil
}

func (ts *testServer) do(want int, method, path string, body any) map[string]any {
	ts.t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	}
	ts.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		ts.t.Fatalf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func (ts *testServer) site(id string) string {
	b, _ := os.ReadFile(filepath.Join(ts.sites, nginxconf.FileName(id)))
	return string(b)
}

func (ts *testServer) reloads() int {
	b, _ := os.ReadFile(filepath.Join(ts.dir, "reloads"))
	return bytes.Count(b, []byte("\n"))
}

func writeCert(t *testing.T, dir, name string) (cert, key string) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(k)
	cert, key = filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600)
	return cert, key
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// connect makes b a node of a, like an installation does over SSH.
func connect(t *testing.T, a, b *testServer, dataDir string) (string, int) {
	t.Helper()
	port := freePort(t)
	csr := b.do(200, "POST", "/api/v1/node/csr", nil)["csr"].(string)
	id, join, err := a.Nodes.Invite(t.Context(), "127.0.0.1", port, dataDir, []byte(csr))
	if err != nil {
		t.Fatal(err)
	}
	join.PrimaryIP = "192.0.2.77" // corrected by the first connection
	b.do(200, "POST", "/api/v1/node/join", join)
	return id, port
}

func TestNodeFollowsPrimary(t *testing.T) {
	a, b := newServer(t, "alpha"), newServer(t, "beta")
	dataDir := filepath.Join(b.dir, "data")
	root := filepath.Join(a.dir, "files")
	os.MkdirAll(root, 0o755)
	cert, key := writeCert(t, a.dir, "da.example.com")

	// What b had before belongs to nobody after it joined.
	os.MkdirAll(filepath.Join(b.dir, "old"), 0o755)
	b.do(201, "POST", "/api/v1/mirrors", map[string]any{"id": "old", "domains": []string{"old.example.com"},
		"origin": "https://o.example.com", "root": filepath.Join(b.dir, "old")})

	a.do(201, "POST", "/api/v1/mirrors", map[string]any{"id": "da", "domains": []string{"da.example.com"},
		"origin": "https://o.example.com", "root": root, "tls_cert": cert, "tls_key": key, "max_bandwidth": 100000})
	id, port := connect(t, a, b, dataDir)

	sync := func() map[string]any {
		t.Helper()
		return a.do(200, "POST", "/api/v1/nodes/"+id+"/sync", nil)
	}
	v := sync()
	if v["state"] != "online" || v["in_sync"] != true || v["warnings"] != nil {
		t.Fatalf("after the first sync: %v", v)
	}
	list, err := b.Store.ListMirrors(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("mirrors of the node: %v %v", list, err)
	}
	m := list[0]
	if m.ID != "da" || m.MaxBandwidth != 100000 || m.Root != filepath.Join(dataDir, "da") || !strings.HasPrefix(m.TLSCert, b.dir) {
		t.Fatalf("mirror of the node: %+v", m)
	}
	conf := b.site("da")
	for _, want := range []string{m.TLSCert, m.Root, "/etc/ca-beta.crt", "proxy_pass http://127.0.0.1;"} {
		if !strings.Contains(conf, want) {
			t.Errorf("site of the node lacks %q", want)
		}
	}
	if strings.Contains(conf, a.dir) || b.site("old") != "" {
		t.Error("the node serves paths of the primary server or its old mirror")
	}
	if strings.Contains(a.site("da"), "proxy_pass http://127.0.0.1") {
		t.Error("the primary server forwards challenges")
	}

	// Nothing to do: no reload.
	n := b.reloads()
	sync()
	if b.reloads() != n {
		t.Error("an unchanged configuration was applied again")
	}

	// A renewed certificate reaches the node and nginx reads it.
	writeCert(t, a.dir, "da.example.com")
	sync()
	want, _ := os.ReadFile(cert)
	got, _ := os.ReadFile(m.TLSCert)
	if !bytes.Equal(want, got) || b.reloads() != n+1 {
		t.Errorf("renewed certificate: same=%v reloads=%d", bytes.Equal(want, got), b.reloads()-n)
	}

	// A hand-edited configuration is translated to the paths of the node.
	text := strings.Replace(a.site("da"), "tcp_nopush on;", "tcp_nopush on;\n    add_header X-Test yes;", 1)
	a.do(200, "PUT", "/api/v1/mirrors/da/nginx/config", map[string]any{"nginx_config": text})
	sync()
	conf = b.site("da")
	if !strings.Contains(conf, "X-Test") || !strings.Contains(conf, m.Root) || strings.Contains(conf, root) || strings.Contains(conf, a.dir) {
		t.Errorf("custom configuration on the node:\n%s", conf)
	}

	// Changes are refused on the node, with the way to the primary server.
	out := b.do(409, "PATCH", "/api/v1/mirrors/da", map[string]any{"max_bandwidth": 1})
	if out["code"] != "managed" {
		t.Errorf("managed node: %v", out)
	}
	b.do(409, "DELETE", "/api/v1/mirrors/da", nil)
	b.do(409, "POST", "/api/v1/nodes", map[string]any{"ip": "192.0.2.1", "user": "root", "password": "x"})

	// A configuration the node's nginx refuses is reported and undone there.
	bad := strings.Replace(text, "X-Test yes", "X-Test \"no\"", 1)
	a.do(200, "PUT", "/api/v1/mirrors/da/nginx/config", map[string]any{"nginx_config": bad})
	os.WriteFile(filepath.Join(b.dir, "deny"), nil, 0o644)
	before := b.site("da")
	b.Applier = nginxconf.NewApplier(func() nginxconf.Settings {
		s := b.Nginx
		s.TestCmd = []string{"sh", "-c", "echo broken here; exit 1"}
		return s
	}())
	out = a.do(502, "POST", "/api/v1/nodes/"+id+"/sync", nil)
	if !strings.Contains(fmt.Sprint(out["detail"]), "broken here") || b.site("da") != before {
		t.Errorf("refused by nginx: %v", out)
	}
	b.Applier = nginxconf.NewApplier(b.Nginx)
	sync()

	// Check rules of the primary hold on the node, which can not change them.
	rules := map[string]any{"rules": []any{map[string]any{"match": []string{"repomd.xml"}, "every": "1h", "enabled": true}}}
	a.do(200, "PUT", "/api/v1/check-rules", rules)
	sync()
	mirrors, err := b.Store.ListMirrors(t.Context())
	if err != nil || len(mirrors) != 1 || mirrors[0].Policy("/x/repomd.xml").Revalidate != time.Hour {
		t.Fatalf("the check rule did not reach the node: %+v %v", mirrors, err)
	}
	b.do(409, "PUT", "/api/v1/check-rules", rules)

	// After an update the node asks for the configuration again: the version
	// before may have ignored a part of it.
	if err := b.Store.SetCheckRules(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	b.Agent.Version = "v1.0.1"
	if v := sync(); v["in_sync"] != true {
		t.Fatalf("after an update of the node: %v", v)
	}
	if got, _ := b.Store.CheckRules(t.Context()); len(got) != 1 {
		t.Errorf("the check rules were not sent again after an update: %v", got)
	}

	// Cached files.
	files := map[string]string{"/a.txt": "alpha", "/dir/b.bin": strings.Repeat("b", 300_000)}
	for p, body := range files {
		full := filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
		mod := time.Now().Add(-time.Hour).Round(time.Second)
		os.Chtimes(full, mod, mod)
		if err := a.Store.PutFile(t.Context(), "da", p, store.FileMeta{Size: int64(len(body)), LastModified: mod}); err != nil {
			t.Fatal(err)
		}
	}
	a.do(200, "POST", "/api/v1/nodes/"+id+"/copy", map[string]any{"rate": 0})
	deadline := time.Now().Add(10 * time.Second)
	var cp map[string]any
	for time.Now().Before(deadline) {
		if cp = a.do(200, "GET", "/api/v1/nodes/"+id, nil)["copy"].(map[string]any); cp["finished_at"] != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cp["state"] != "done" || cp["files_done"] != 2.0 {
		t.Fatalf("copy: %v", cp)
	}
	for p, body := range files {
		got, err := os.ReadFile(filepath.Join(m.Root, p))
		if err != nil || string(got) != body {
			t.Errorf("%s on the node: %v, %d bytes", p, err, len(got))
		}
	}

	// Nobody else gets in: no certificate, another CA, another node's certificate.
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	other := newServer(t, "gamma")
	connect(t, a, other, dataDir)
	for name, cfg := range map[string]*tls.Config{
		"no certificate": {InsecureSkipVerify: true},
		"another node":   {InsecureSkipVerify: true, Certificates: []tls.Certificate{other.Agent.Certificate()}},
	} {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}, Timeout: 5 * time.Second}
		if resp, err := c.Get("https://" + addr + "/v1/status"); err == nil {
			t.Errorf("%s: got in, HTTP %d", name, resp.StatusCode)
		}
	}

	// Removing the node leaves an independent server that goes on serving.
	out = a.do(200, "DELETE", "/api/v1/nodes/"+id, nil)
	if out["detached"] != true || b.Agent.Managed() || b.site("da") == "" {
		t.Errorf("after removal: %v managed=%v", out, b.Agent.Managed())
	}
	if strings.Contains(b.site("da"), "proxy_pass http://127.0.0.1;") {
		t.Error("challenges still go to the former primary server")
	}
	b.do(200, "PATCH", "/api/v1/mirrors/da", map[string]any{"max_bandwidth": 50000})
	if raw, ok, _ := b.Store.GetSetting(t.Context(), "node.identity"); ok {
		t.Errorf("identity left behind: %d bytes", len(raw))
	}
}

// The channel survives a restart of both daemons, and a node that is away is
// shown as such.
func TestNodeOffline(t *testing.T) {
	a, b := newServer(t, "alpha"), newServer(t, "beta")
	id, _ := connect(t, a, b, filepath.Join(b.dir, "data"))
	a.do(200, "POST", "/api/v1/nodes/"+id+"/sync", nil)
	if err := b.Agent.Leave(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond) // the port closes a second later
	for range 3 {
		a.do(502, "POST", "/api/v1/nodes/"+id+"/sync", nil)
	}
	if v := a.do(200, "GET", "/api/v1/nodes/"+id, nil); v["state"] != "offline" || v["status"] == nil {
		t.Errorf("away: %v %v", v["state"], v["error"])
	}
	a.do(502, "DELETE", "/api/v1/nodes/"+id, nil)
	if out := a.do(200, "DELETE", "/api/v1/nodes/"+id+"?force=1", nil); out["detached"] != false {
		t.Errorf("forced: %v", out)
	}
}

func TestAddNodeInput(t *testing.T) {
	a := newServer(t, "alpha")
	for code, in := range map[string]map[string]any{
		"ip":       {"ip": "example.com", "user": "root", "password": "x"},
		"self":     {"ip": "127.0.0.1", "user": "root", "password": "x"},
		"user":     {"ip": "192.0.2.9", "user": "root; id", "password": "x"},
		"password": {"ip": "192.0.2.9", "user": "root", "password": ""},
		"host_key": {"ip": "192.0.2.9", "user": "root", "password": "x", "host_key": "abc"},
		"data_dir": {"ip": "192.0.2.9", "user": "root", "password": "x", "data_dir": "/data/../etc"},
		"port":     {"ip": "192.0.2.9", "user": "root", "password": "x", "port": 80},
	} {
		out := a.do(400, "POST", "/api/v1/nodes", in)
		if out["code"] != code && !(code == "self" && out["code"] == "ip") {
			t.Errorf("%s: %v", code, out)
		}
	}
}
