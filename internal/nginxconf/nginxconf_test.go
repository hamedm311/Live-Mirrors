package nginxconf

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/model"
)

func settings(t *testing.T, testCmd []string) Settings {
	dir := t.TempDir()
	return Settings{
		SitesDir: filepath.Join(dir, "sites"), BackupDir: filepath.Join(dir, "backups"), KeepBackups: 2,
		TestCmd: testCmd, ReloadCmd: []string{"true"}, Resolver: "8.8.8.8",
		TrustedCA: "/etc/pki/tls/certs/ca-bundle.crt", LogDir: "/var/log/nginx", AcmeRoot: "/var/www/livemirror-acme",
		ListenHTTP: []string{"80", "[::]:80"}, ListenHTTPS: []string{"443"}, NotifySocket: "/run/livemirror/notify.sock",
	}
}

func mirror() model.Mirror {
	return model.Mirror{ID: "directadmin", Domains: []string{"directadmin.hostbaran.com"},
		Origin: "https://files.directadmin.com", Root: "/mnt/directadmin", Enabled: true}
}

func TestRender(t *testing.T) {
	b, err := Render(settings(t, []string{"true"}), mirror())
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"server_name directadmin.hostbaran.com;",
		`root "/mnt/directadmin";`,
		"try_files $uri @livemirror_origin;",
		"error_page 301 302 303 307 308 = @livemirror_redirect;",
		"location @livemirror_redirect {",
		"proxy_pass $lm_redirect;",
		`set $lm_origin "https://files.directadmin.com";`,
		"proxy_pass $lm_origin$request_uri;",
		`proxy_ssl_name "files.directadmin.com";`,
		"syslog:server=unix:/run/livemirror/notify.sock",
		"nohostname livemirror_notify;",
		"location ^~ /.lm-tmp/",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(s, "ssl_certificate") {
		t.Error("no TLS expected without certificate")
	}
	m := mirror()
	m.TLSCert, m.TLSKey = "/etc/letsencrypt/live/x/fullchain.pem", "/etc/letsencrypt/live/x/privkey.pem"
	b, _ = Render(settings(t, []string{"true"}), m)
	if !strings.Contains(string(b), "listen 443 ssl;") {
		t.Error("TLS listener missing")
	}
}

func TestApplyAndRollback(t *testing.T) {
	ctx := context.Background()
	s := settings(t, []string{"true"})
	a := NewApplier(s)
	files, _ := RenderAll(s, []model.Mirror{mirror()}, model.PanelSite{}, "")
	res, err := a.Apply(ctx, files, false)
	if err != nil || !res.Changed {
		t.Fatal(res, err)
	}
	if res, _ := a.Apply(ctx, files, false); res.Changed {
		t.Error("identical config must not reload")
	}

	// A failing `nginx -t` must restore the previous files.
	bad := settings(t, []string{"sh", "-c", "echo 'nginx: [emerg] broken'; exit 1"})
	bad.SitesDir, bad.BackupDir = s.SitesDir, s.BackupDir
	m2 := mirror()
	m2.ID, m2.Domains, m2.Root = "other", []string{"other.example.com"}, "/mnt/other"
	files2, _ := RenderAll(bad, []model.Mirror{mirror(), m2}, model.PanelSite{}, "")
	_, err = NewApplier(bad).Apply(ctx, files2, false)
	var ae *ApplyError
	if !errors.As(err, &ae) || ae.Stage != "test" || !strings.Contains(ae.Output, "broken") {
		t.Fatalf("want test failure, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.SitesDir, "other.conf")); !os.IsNotExist(err) {
		t.Error("rollback did not remove the new file")
	}
	if _, err := os.Stat(filepath.Join(s.SitesDir, "directadmin.conf")); err != nil {
		t.Error("rollback lost the previous file")
	}
	// Disabled mirrors and removals delete the server block.
	if _, err := a.Apply(ctx, map[string][]byte{}, false); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.SitesDir, "*.conf")); len(left) != 0 {
		t.Errorf("left over %v", left)
	}
}

func TestRenderOriginAuth(t *testing.T) {
	s := settings(t, []string{"true"})
	s.ProxySocket = "/run/livemirror/proxy.sock"
	m := mirror()
	m.OriginAuth = &model.OriginAuth{TokenPrefixes: []string{"/alt-php-els", "/alt-ruby-els"}, Command: []string{"/opt/livemirror/token-helpers/cln.sh"}}
	b, err := Render(s, m)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{
		"location ^~ /alt-php-els/ {",
		`rewrite "^/alt-php-els/[^/]+(/.*)?$" "/alt-php-els$1" break;`,
		"location ^~ /alt-ruby-els/ {",
		`rewrite "^/alt-ruby-els/[^/]+(/.*)?$" "/alt-ruby-els$1" break;`,
		"set $lm_orig $uri;",
		"try_files $lm_orig $uri @livemirror_auth;",
		"location @livemirror_auth {",
		"proxy_pass http://unix:/run/livemirror/proxy.sock;",
		`proxy_set_header X-LiveMirror-Mirror "directadmin";`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered config missing %q", want)
		}
	}
	// The license key/secret must never appear in the generated config.
	if strings.Contains(out, "token-helpers/cln.sh") {
		// the command is fine to show as a comment? we do not render it; assert absent
		t.Errorf("helper command leaked into nginx config")
	}

	// Without a proxy socket, a token mirror can not be rendered.
	s.ProxySocket = ""
	if _, err := Render(s, m); err == nil {
		t.Error("expected error rendering origin-auth mirror without a proxy socket")
	}
}

func TestRenderOriginAuthAuto(t *testing.T) {
	s := settings(t, []string{"true"})
	s.ProxySocket = "/run/livemirror/proxy.sock"
	m := mirror()
	m.OriginAuth = &model.OriginAuth{Command: []string{"/opt/livemirror/token-helpers/cln.sh"}} // no prefixes -> auto
	if err := m.Normalize(); err != nil {
		t.Fatal(err)
	}
	b, err := Render(s, m)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{
		`rewrite "^(/[^/]+)/[^/]+(/.*)$" "$1$2" break;`,
		"set $lm_orig $uri;",
		"try_files $lm_orig $uri @livemirror_auth;",
		"proxy_set_header X-LiveMirror-Request $request_uri;",
		"location @livemirror_auth {",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("auto config missing %q", want)
		}
	}
	if strings.Contains(out, "location ^~ /") && strings.Contains(out, "els/ {") {
		t.Errorf("auto mode should not render prefix locations")
	}
}

// On a normal server nothing about nodes shows: an update must not touch the
// generated files.
func TestRenderWithoutNode(t *testing.T) {
	m := model.Mirror{ID: "da", Domains: []string{"da.example.com"}, Origin: "https://o.example.com", Root: "/mnt/da", Enabled: true}
	s := Settings{Resolver: "8.8.8.8", AcmeRoot: "/var/www/acme", ListenHTTP: []string{"80"}, NotifySocket: "/run/n.sock", LogDir: "/var/log/nginx",
		TrustedCA: "/etc/ca.crt", ListenHTTPS: []string{"443"}}
	plain, err := Render(s, m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(plain), "}\n\n") || strings.HasSuffix(string(plain), "\n\n\n") { // as in every version before
		t.Errorf("end of file: %q", plain[len(plain)-20:])
	}
	if !strings.Contains(string(plain), "    location ^~ /.well-known/acme-challenge/ {\n        root \"/var/www/acme\";\n"+
		"        default_type text/plain;\n        try_files $uri =404;\n    }\n") {
		t.Errorf("challenge block:\n%s", plain)
	}
	s.AcmeUpstream = func() string { return "2001:db8::1" }
	onNode, err := Render(s, m)
	if err != nil || !strings.Contains(string(onNode), "proxy_pass http://[2001:db8::1];") {
		t.Fatalf("node: %v\n%s", err, onNode)
	}
	// A file of this server comes first: livemirror doctor checks with one.
	if !strings.Contains(string(onNode), "try_files $uri @livemirror_acme;") {
		t.Errorf("node challenge block:\n%s", onNode)
	}
	back, err := s.MoveChallenges(string(onNode), "2001:db8::1", "")
	if err != nil || back != string(plain) {
		t.Errorf("moved back: %v\n%s", err, back)
	}
}

func TestTranslate(t *testing.T) {
	there := Paths{TrustedCA: "/etc/ssl/a.crt", LogDir: "/var/log/nginx", AcmeRoot: "/var/www/acme", Resolver: "1.1.1.1"}
	s := Settings{TrustedCA: "/etc/pki/b.crt", LogDir: "/logs", AcmeRoot: "/var/www/acme", Resolver: "9.9.9.9"}
	from, to := model.Mirror{Root: "/mnt/a", TLSCert: "/mnt/a/tls.pem"}, model.Mirror{Root: "/data/a", TLSCert: "/node/tls.pem"}
	got, err := s.Translate("root /mnt/a; x /mnt/ab; y \"/mnt/a/x\"; c /mnt/a/tls.pem; ca /etc/ssl/a.crt; l /var/log/nginx/a.log; resolver 1.1.1.1 valid=1m; z 1.1.1.1;", there, from, to)
	want := "root /data/a; x /mnt/ab; y \"/data/a/x\"; c /node/tls.pem; ca /etc/pki/b.crt; l /logs/a.log; resolver 9.9.9.9 valid=1m; z 1.1.1.1;"
	if err != nil || got != want {
		t.Errorf("%v\n got %s\nwant %s", err, got, want)
	}
	// The challenges of a hand-edited file go to the primary server too.
	there.AcmeRoot = "/srv/acme"
	s.AcmeUpstream = func() string { return "192.0.2.1" }
	got, err = s.Translate(acmeBlock(siteData{AcmeRoot: "/srv/acme"}), there, from, to)
	if want := acmeBlock(siteData{AcmeRoot: "/var/www/acme", AcmeUpstream: "192.0.2.1"}); err != nil || got != want {
		t.Errorf("challenges: %v\n got %s\nwant %s", err, got, want)
	}
}
