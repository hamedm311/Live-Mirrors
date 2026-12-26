package nginxconf

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/model"
)

func customSettings(t *testing.T) (Settings, model.Mirror) {
	s := Settings{SitesDir: t.TempDir(), BackupDir: t.TempDir(), Resolver: "8.8.8.8",
		TestCmd: []string{"true"}, ReloadCmd: []string{"true"},
		TrustedCA: "/etc/ca.crt", LogDir: "/var/log/nginx", AcmeRoot: "/var/www/acme",
		ListenHTTP: []string{"80", "[::]:80"}, ListenHTTPS: []string{"443"},
		NotifySocket: "/run/livemirror/notify.sock", ProxySocket: "/run/livemirror/proxy.sock"}
	return s, model.Mirror{ID: "da", Domains: []string{"da.example.com", "db.example.com"}, Enabled: true,
		Origin: "https://origin.example.com", Root: "/mnt/da", TLSCert: "/etc/c.pem", TLSKey: "/etc/k.pem"}
}

func TestValidateCustomAcceptsGenerated(t *testing.T) {
	s, m := customSettings(t)
	auto, prefixed := m, m
	auto.OriginAuth = &model.OriginAuth{TokenSegment: 2, Command: []string{"/opt/x"}}
	prefixed.OriginAuth = &model.OriginAuth{TokenPrefixes: []string{"/alt-php"}, Command: []string{"/opt/x"}}
	for _, m := range []model.Mirror{m, auto, prefixed} {
		b, err := Render(s, m)
		if err != nil {
			t.Fatal(err)
		}
		if w, err := ValidateCustom(s, m, NormalizeCustom(string(b))); err != nil || len(w) > 0 {
			t.Errorf("generated config: warnings %v, error %v", w, err)
		}
	}
}

func TestValidateCustomRules(t *testing.T) {
	s, m := customSettings(t)
	wrap := func(body string) string {
		return "server {\nlisten 80;\nserver_name da.example.com;\n" + body + "\n}\n"
	}
	for name, c := range map[string]struct{ conf, want string }{
		"redirect server": {wrap("return 301 https://$host$request_uri;"), ""},
		"http2":           {strings.Replace(wrap(""), "listen 80;", "listen 443 ssl http2;", 1), ""},
		"types":           {wrap("types { text/plain txt; }"), ""},
		"quoted braces":   {wrap(`add_header X "a}b;{c" always; if ($uri ~ "^/x{2}$") { return 404; }`), ""},
		"variable braces": {wrap("set $a ${host}x;"), ""},
		"alias":           {wrap("location /a/ { alias /mnt/da/b/; }"), ""},

		"values on lines": {wrap("gzip_types\n  text/plain\n  text/css;"), ""},

		"unclosed block":     {"server {\nlisten 80;\n", "line 1: the block opened here"},
		"extra brace":        {wrap("") + "}", `line 6: unexpected "}"`},
		"missing semicolon":  {wrap("sendfile on\n"), `line 4: "sendfile" is not terminated`},
		"semicolon, more":    {wrap("tcp_nopush on\nsendfile on;"), `line 4: "tcp_nopush" is not terminated`},
		"unclosed quote":     {wrap(`add_header X "a;`), "line 4: the quote opened here"},
		"after quote":        {wrap(`add_header "X"y;`), "line 4: unexpected"},
		"empty":              {" \n", "is empty"},
		"comments only":      {"# x\n", "no server block"},
		"top level":          {"map $a $b { default 1; }\n", "only server blocks"},
		"include":            {wrap("include /etc/shadow;"), `"include"`},
		"quoted include":     {wrap(`"include" /etc/shadow;`), `"include"`},
		"include in types":   {wrap("types { include /etc/shadow; }"), `"include"`},
		"lua":                {wrap("content_by_lua_block { return 1; }"), "not allowed here"},
		"fastcgi":            {wrap("fastcgi_pass unix:/run/php.sock;"), "not allowed here"},
		"typo":               {wrap("sendfil on;"), `line 4: the directive "sendfil"`},
		"foreign domain":     {strings.Replace(wrap(""), "da.example.com", "other.com", 1), "not a domain of this mirror"},
		"no server_name":     {"server { listen 80; }", "needs listen and server_name"},
		"default_server":     {strings.Replace(wrap(""), "80;", "80 default_server;", 1), "default_server"},
		"ssl on http port":   {strings.Replace(wrap(""), "80;", "80 ssl;", 1), "would affect the other sites"},
		"plain on tls port":  {strings.Replace(wrap(""), "80;", "443;", 1), `needs "ssl"`},
		"other port":         {strings.Replace(wrap(""), "80;", "8080;", 1), "use one of: 80, [::]:80, 443"},
		"foreign root":       {wrap("root /etc;"), "storage directory"},
		"root prefix":        {wrap("root /mnt/data;"), "storage directory"},
		"root dots":          {wrap("root /mnt/da/../../etc;"), "storage directory"},
		"root variable":      {wrap("root /mnt/da/$arg_x;"), "variables are not allowed"},
		"alias escape":       {wrap("location /a { alias /mnt/da/; }"), `must end with "/"`},
		"rewrite dots":       {wrap("rewrite ^ /../../etc/passwd break;"), `".." is not allowed`},
		"access_log path":    {wrap("access_log /etc/cron.d/x;"), "access_log must be"},
		"error_log path":     {wrap("error_log /etc/cron.d/x;"), "error_log must be"},
		"notify format":      {wrap("access_log syslog:server=unix:/run/livemirror/notify.sock,tag=x combined;"), "livemirror_notify log format"},
		"unix proxy":         {wrap("location / { proxy_pass http://unix:/run/docker.sock; }"), "unix socket"},
		"relative cert path": {wrap("ssl_certificate engine:x:y;"), "absolute path"},
	} {
		_, err := ValidateCustom(s, m, c.conf)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	w, err := ValidateCustom(s, m, wrap("return 200;"))
	if err != nil || strings.Join(w, " ") != WarnNoNotify+" "+WarnNoTryFiles {
		t.Errorf("warnings: %v %v", w, err)
	}
}

func TestNormalizeCustomKeepsLines(t *testing.T) {
	s, m := customSettings(t)
	b, _ := Render(s, m)
	got := NormalizeCustom(strings.ReplaceAll(string(b), "\n", "\r\n"))
	if strings.Contains(got, "DO NOT EDIT") || strings.Contains(got, "\r") || !strings.HasPrefix(got, customHeader+"\n# mirror: da\n") {
		t.Errorf("header or line ends: %.200q", got)
	}
}

// The parser must agree with nginx on where directives and blocks end: a
// disagreement could hide a directive from the rules.
func TestParserAgreesWithNginx(t *testing.T) {
	bin, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx is not installed")
	}
	dir := t.TempDir()
	run := func(body string) (bool, string) {
		f := filepath.Join(dir, "n.conf")
		conf := "daemon off; pid " + dir + "/p; error_log stderr; events {}\nhttp { access_log off;\n" +
			"client_body_temp_path " + dir + "/a; proxy_temp_path " + dir + "/b; fastcgi_temp_path " + dir + "/c;\n" +
			"uwsgi_temp_path " + dir + "/d; scgi_temp_path " + dir + "/e;\nserver { listen 127.0.0.1:18080;\n" + body + "\n}\n}\n"
		os.WriteFile(f, []byte(conf), 0o644)
		out, err := exec.Command(bin, "-t", "-p", dir, "-c", f).CombinedOutput()
		return err == nil, string(out)
	}
	if ok, out := run(""); !ok {
		t.Skipf("nginx -t does not work here: %s", out)
	}
	for _, body := range []string{
		`add_header X "a;b}";`, `add_header X 'a"b';`, `add_header X a\;b;`, `add_header X a\ b;`, `add_header X "a\"; }";`,
		`add_header X a"b;`, `add_header X a#b;`, `add_header X #b` + "\n;", `add_header X "a"#b;`, `add_header X "a"b;`,
		`add_header X ${host};`, `add_header X x${host}y;`, `add_header X $host{;`, `add_header X a}b;`, `add_header X }`,
		`add_header X a{ }`, `;`, `{ }`, `add_header X "a`, `if ($host = "a") { return 200; }`, `if ($host = "a"){ return 200; }`,
		`if ($host = "a" ) { return 200; }`, `add_header "X" "a\\";`, `add_header "X" "a\";`, `add_header X \"a;`, `add_header X "";`,
		"add_header X\r\n a;", `location / { return 200 "}"; }`, `location ~ ^/a{2}$ { }`, `location ~ "^/a{2}$" { }`, `} server { listen 127.0.0.1:18081;`,
		`add_header X $;`, `add_header X "$"{;`, `add_header X '\'';`, `"add_header" X y;`, `add_h\eader X y;`,
	} {
		ok, out := run(body)
		_, perr := parseConf("http {\nserver {\n" + body + "\n}\n}\n")
		if (perr == nil) != ok {
			// nginx also rejects what parses well but means nothing, like
			// a block after add_header.
			if perr == nil && !strings.Contains(out, "unexpected") {
				continue
			}
			t.Errorf("%q: parser says %v, nginx: %s", body, perr, out)
		}
	}
}

func TestCheckAlwaysRestores(t *testing.T) {
	s, _ := customSettings(t)
	os.WriteFile(filepath.Join(s.SitesDir, "da.conf"), []byte("old"), 0o644)
	for _, cmd := range []string{"grep -q new " + s.SitesDir + "/da.conf", "echo broken; false"} {
		s.TestCmd = []string{"sh", "-c", cmd}
		s.ReloadCmd = []string{"touch", filepath.Join(s.BackupDir, "reloaded")}
		a := NewApplier(s)
		a.OnFailure = func(string, string) { t.Error("a check reported a failure event") }
		out, err := a.Check(context.Background(), map[string][]byte{"da.conf": []byte("new"), "x.conf": []byte("x")})
		if (err != nil) != (cmd[0] == 'e') || (err != nil && out != "broken") {
			t.Errorf("%s: %q %v", cmd, out, err)
		}
		cur, _ := a.Current()
		if len(cur) != 1 || string(cur["da.conf"]) != "old" {
			t.Errorf("not restored: %v", cur)
		}
	}
	if left, _ := os.ReadDir(s.BackupDir); len(left) > 0 {
		t.Error("a check reloaded nginx")
	}
}
