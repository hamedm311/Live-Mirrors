package monitor_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/fetcher"
	"livemirror/internal/metrics"
	"livemirror/internal/model"
	"livemirror/internal/monitor"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

type env struct {
	st   *store.Store
	q    *queue.Manager
	eng  *alerts.Engine
	mon  *monitor.Monitor
	code *atomic.Int32
	dir  string
}

func setup(t *testing.T) *env {
	t.Helper()
	code := &atomic.Int32{}
	code.Store(200)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(code.Load()))
	}))
	t.Cleanup(origin.Close)
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	root := filepath.Join(dir, "root")
	os.MkdirAll(root, 0o755)
	cert, key := writeCert(t, dir, 5*24*time.Hour)
	m := model.Mirror{ID: "da", Domains: []string{"da.example.com"}, Origin: origin.URL, Root: root, Enabled: true,
		TLSCert: cert, TLSKey: key}
	if err := m.Normalize(); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateMirror(ctx, &m); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := queue.New(queue.Config{Workers: 1, MaxAttempts: 1, NegativeTTL: time.Minute, RevalidateWorkers: 1,
		Disk: queue.DiskConfig{CheckInterval: time.Hour, EvictMinAge: time.Minute}}, st,
		fetcher.New(fetcher.Config{UserAgent: "t", ConnectTimeout: time.Second, HeaderTimeout: time.Second, StallTimeout: time.Second}), log)
	if err := q.ReloadMirrors(ctx); err != nil {
		t.Fatal(err)
	}
	eng, err := alerts.New(ctx, st, log, "h")
	if err != nil {
		t.Fatal(err)
	}
	return &env{st: st, q: q, eng: eng, mon: monitor.New(st, q, eng, nil, log), code: code, dir: dir}
}

func writeCert(t *testing.T, dir string, valid time.Duration) (string, string) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "da.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(valid)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	kb, _ := x509.MarshalECPrivateKey(k)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	return cert, key
}

func firing(e *env) map[string]string {
	out := map[string]string{}
	for _, a := range e.eng.Firing() {
		out[a.Rule+"|"+a.Subject] = a.Message
	}
	return out
}

func TestOriginProbe(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.mon.CheckNow(ctx)
	st, _ := e.mon.Status(ctx)
	if len(st) != 1 || st[0].Probe == nil || !st[0].Probe.Up {
		t.Fatalf("status: %+v", st)
	}
	e.code.Store(403) // reachable, just not listable
	e.mon.CheckNow(ctx)
	if st, _ := e.mon.Status(ctx); !st[0].Probe.Up {
		t.Fatal("403 counted as down")
	}
	e.code.Store(502)
	for i := 0; i < 2; i++ {
		e.mon.CheckNow(ctx)
	}
	if _, ok := firing(e)["origin_down|da"]; ok {
		t.Fatal("fired before 3 consecutive failures")
	}
	e.mon.CheckNow(ctx)
	if msg, ok := firing(e)["origin_down|da"]; !ok || !strings.Contains(msg, "HTTP 502") {
		t.Fatalf("origin_down not firing: %v", firing(e))
	}
	if st, _ := e.mon.Status(ctx); st[0].Probe.Failures != 3 || st[0].Probe.DownSince == nil {
		t.Fatalf("probe state: %+v", st[0].Probe)
	}
	e.code.Store(200)
	e.mon.CheckNow(ctx)
	if _, ok := firing(e)["origin_down|da"]; ok {
		t.Fatal("origin_down not resolved")
	}
}

func TestChecks(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	cfg := e.eng.Config()
	cfg.Rules.DiskLow.FreePercent = 99.99 // any real filesystem is "low"
	cfg.Rules.QueueBacklog.Count = 2
	if _, err := e.eng.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, p := range []string{"/a", "/b", "/c", "/d", "/e"} {
		_, id, err := e.st.Enqueue(ctx, "da", p, "miss", now, time.Minute, false, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.MarkFailed(ctx, id, "HTTP 500 from origin", 500); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"/q1", "/q2"} {
		if _, _, err := e.st.Enqueue(ctx, "da", p, "miss", now, time.Minute, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	e.mon.CheckNow(ctx)
	f := firing(e)
	if !strings.Contains(f["job_failures|da"], "5 دانلود") || !strings.Contains(f["job_failures|da"], "HTTP 500") {
		t.Errorf("job_failures: %q", f["job_failures|da"])
	}
	if !strings.Contains(f["disk_low|da"], "فضای آزاد") {
		t.Errorf("disk_low: %q", f["disk_low|da"])
	}
	if !strings.Contains(f["queue_backlog|da"], "2 فایل") {
		t.Errorf("queue_backlog: %q", f["queue_backlog|da"])
	}
	if !strings.Contains(f["cert_expiry|da"], "da.example.com") {
		t.Errorf("cert_expiry: %q", f["cert_expiry|da"])
	}
	st, _ := e.mon.Status(ctx)
	if st[0].Cert == nil || st[0].Cert.DaysLeft != 4 {
		t.Errorf("cert status: %+v", st[0].Cert)
	}

	// Metrics reflect the same state.
	b, err := metrics.Gather(ctx, metrics.Source{Version: "t", Started: now, Store: e.st, Queue: e.q, Monitor: e.mon, Alerts: e.eng})
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{
		`livemirror_jobs{mirror="da",status="failed"} 5`,
		`livemirror_jobs{mirror="da",status="queued"} 2`,
		`livemirror_origin_up{mirror="da"} 1`,
		`livemirror_alerts_firing{rule="cert_expiry",severity="warning"} 1`,
		`livemirror_build_info{version="t",goversion="`,
		"# TYPE livemirror_requests_total counter",
		`livemirror_certificate_expiry_timestamp_seconds{mirror="da"} `,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics missing %q", want)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		if f := strings.Fields(line); len(f) != 2 && !strings.Contains(line, `="`) {
			t.Errorf("malformed metric line %q", line)
		}
	}
}

func TestMetricsAuth(t *testing.T) {
	e := setup(t)
	h, err := metrics.Handler(metrics.Source{Version: "t", Started: time.Now(), Store: e.st, Queue: e.q},
		metrics.Config{Token: "tok", Allow: []string{"192.0.2.0/24"}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	do := func(ip, path, tok string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = ip + ":1"
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := do("198.51.100.1", "/metrics", "tok"); c != 403 {
		t.Errorf("outside allow list: %d", c)
	}
	if c := do("192.0.2.5", "/metrics", ""); c != 401 {
		t.Errorf("no token: %d", c)
	}
	if c := do("192.0.2.5", "/metrics", "tok"); c != 200 {
		t.Errorf("with token: %d", c)
	}
	if c := do("192.0.2.5", "/healthz", ""); c != 200 {
		t.Errorf("healthz: %d", c)
	}
}
