package panel

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"livemirror/internal/model"
)

func TestServeProxy(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Allow = []string{"203.0.113.0/24"} })
	g, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	if err != nil {
		t.Skip("no group for the test process:", err)
	}
	sock := filepath.Join(t.TempDir(), "panel.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.s.ServeProxy(ctx, sock, g.Name) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	var fi os.FileInfo
	for i := 0; i < 100; i++ {
		if fi, err = os.Stat(sock); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o660 {
		t.Errorf("socket mode %04o, want 0660", fi.Mode().Perm())
	}
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
	get := func(realIP string) int {
		req, _ := http.NewRequest(http.MethodGet, "http://lms.example.com/", nil)
		if realIP != "" {
			req.Header.Set("X-Real-IP", realIP)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	// The allow list sees the client address reported by nginx.
	if c := get("203.0.113.7"); c != http.StatusOK {
		t.Errorf("allowed client: %d", c)
	}
	if c := get("198.51.100.1"); c != http.StatusForbidden {
		t.Errorf("client outside the allow list: %d", c)
	}
	// No (or a forged, unparsable) address: refused.
	for _, ip := range []string{"", "203.0.113.7, 1.2.3.4", "not-an-ip"} {
		if c := get(ip); c != http.StatusBadRequest {
			t.Errorf("X-Real-IP %q: %d", ip, c)
		}
	}
	// A group that does not exist never yields a world-writable socket.
	if err := e.s.ServeProxy(ctx, filepath.Join(t.TempDir(), "x.sock"), "no-such-group-lm"); err == nil ||
		!strings.Contains(err.Error(), "group") {
		t.Errorf("expected a group error, got %v", err)
	}
}

func TestURLsPanelDomain(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.st.SetPanelSite(context.Background(), model.PanelSite{Domain: "lms.example.com"}); err != nil {
		t.Fatal(err)
	}
	if u := e.s.URLs(); len(u) > 0 && strings.Contains(u[0], "lms.example.com") {
		t.Errorf("domain listed before it has a certificate: %v", u)
	}
	if err := e.st.SetPanelSite(context.Background(), model.PanelSite{Domain: "lms.example.com",
		TLSCert: "/etc/letsencrypt/live/lms.example.com/fullchain.pem", TLSKey: "/etc/letsencrypt/live/lms.example.com/privkey.pem"}); err != nil {
		t.Fatal(err)
	}
	if u := e.s.URLs(); len(u) == 0 || u[0] != "https://lms.example.com/" {
		t.Errorf("URLs = %v", u)
	}
}
