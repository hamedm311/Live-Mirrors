package nginxconf

import (
	"strings"
	"testing"

	"livemirror/internal/model"
)

func TestRenderPanel(t *testing.T) {
	s := settings(t, []string{"true"})
	s.PanelSocket = "/run/livemirror/panel.sock"

	// Before the certificate: only the ACME challenge, never the panel over HTTP.
	b, err := RenderPanel(s, model.PanelSite{Domain: "LMS.Example.com."}, false)
	if err != nil {
		t.Fatal(err)
	}
	txt := string(b)
	for _, want := range []string{"server_name lms.example.com;", "/.well-known/acme-challenge/", "return 404;"} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(txt, "proxy_pass") || strings.Contains(txt, "ssl") {
		t.Errorf("panel must not be proxied without TLS:\n%s", txt)
	}

	p := model.PanelSite{Domain: "lms.example.com", TLSCert: "/etc/letsencrypt/live/lms.example.com/fullchain.pem",
		TLSKey: "/etc/letsencrypt/live/lms.example.com/privkey.pem"}
	b, err = RenderPanel(s, p, false)
	if err != nil {
		t.Fatal(err)
	}
	txt = string(b)
	for _, want := range []string{
		"return 301 https://$host$request_uri;",
		"listen 443 ssl;",
		`ssl_certificate     "/etc/letsencrypt/live/lms.example.com/fullchain.pem";`,
		"proxy_pass http://unix:/run/livemirror/panel.sock;",
		"proxy_set_header X-Real-IP $remote_addr;",
		"proxy_set_header Host $host;",
		"Strict-Transport-Security",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q", want)
		}
	}

	files, err := RenderAll(s, []model.Mirror{mirror()}, p, "")
	if err != nil || files[PanelFile] == nil || files[FileName("directadmin")] == nil {
		t.Fatalf("RenderAll: %v %v", err, len(files))
	}
	// A mirror may not serve the panel domain.
	p.Domain = "directadmin.hostbaran.com"
	if _, err := RenderAll(s, []model.Mirror{mirror()}, p, ""); err == nil {
		t.Error("expected a domain clash error")
	}
	// Bad input is refused.
	for _, bad := range []model.PanelSite{{Domain: "lms.example.com;evil"}, {Domain: "x.example.com", TLSCert: "/a b", TLSKey: "/k"},
		{Domain: "x.example.com", TLSCert: "/a"}} {
		if _, err := RenderPanel(s, bad, false); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	s.PanelSocket = ""
	if _, err := RenderPanel(s, p, false); err == nil {
		t.Error("accepted an empty proxy socket")
	}
}
