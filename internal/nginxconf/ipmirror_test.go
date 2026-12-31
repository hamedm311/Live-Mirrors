package nginxconf

import (
	"strings"
	"testing"

	"livemirror/internal/model"
)

func TestIPMirror(t *testing.T) {
	s := settings(t, []string{"true"})
	s.PanelSocket = "/run/livemirror/panel.sock"
	m, off := mirror(), mirror()
	off.ID, off.Domains, off.Root, off.Enabled = "off", []string{"off.example.com"}, "/mnt/off", false
	p := model.PanelSite{Domain: "lms.example.com", TLSCert: "/etc/c.pem", TLSKey: "/etc/k.pem"}
	render := func(m model.Mirror, ip string) (string, string) {
		t.Helper()
		files, err := RenderAll(s, []model.Mirror{m, off}, p, ip)
		if err != nil {
			t.Fatal(err)
		}
		return string(files[FileName(m.ID)]), string(files[PanelFile])
	}
	plain, panel := render(m, "")
	if strings.Contains(plain, ipNames) || strings.Contains(panel, "$host ~") {
		t.Fatal("IP names without being asked")
	}
	for _, id := range []string{"off", "gone"} { // answers nothing, so nothing changes
		if a, b := render(m, id); a != plain || b != panel {
			t.Errorf("%s changed the configuration", id)
		}
	}
	got, panelIP := render(m, m.ID)
	if want := strings.Replace(plain, strings.Join(m.Domains, " ")+";", strings.Join(m.Domains, " ")+ipNames+";", 1); got != want || got == plain {
		t.Errorf("generated:\n%s", got)
	}
	if !strings.Contains(panelIP, "$host ~") {
		t.Error("the panel still answers on the IP")
	}

	// Hand-edited: every server block, whatever the layout.
	m.NginxConf = "server { listen 80; server_name a.example.com # ; no\n ; return 301 https://$host$request_uri; }\n" +
		"server {\n  listen 443;\n  server_name \"a.example.com\"\n    b.example.com;\n  location / { return 204; }\n}\n"
	got, _ = render(m, m.ID)
	if strings.Count(got, ipNames+";") != 2 || strings.ReplaceAll(got, ipNames, "") != m.NginxConf {
		t.Errorf("custom:\n%s", got)
	}
}
