package model

import "testing"

func TestNormalize(t *testing.T) {
	m := Mirror{ID: "DirectAdmin", Domains: []string{" DirectAdmin.HostBaran.com. ", "directadmin.hostbaran.com"},
		Origin: "https://files.directadmin.com/", Root: "/mnt/directadmin/"}
	if err := m.Normalize(); err != nil {
		t.Fatal(err)
	}
	if m.ID != "directadmin" || len(m.Domains) != 1 || m.Domains[0] != "directadmin.hostbaran.com" ||
		m.Origin != "https://files.directadmin.com" || m.Root != "/mnt/directadmin" || m.MaxConcurrency != 2 {
		t.Fatalf("%+v", m)
	}
	if u := m.FetchURL("/a b/c.tgz"); u != "https://files.directadmin.com/a%20b/c.tgz" {
		t.Fatal(u)
	}
	pref := Mirror{ID: "x1", Domains: []string{"a.example.com"}, Origin: "http://Mirror.Example.com:8080/pub/linux/", Root: "/srv/x1"}
	if err := pref.Normalize(); err != nil || pref.Origin != "http://mirror.example.com:8080/pub/linux" {
		t.Fatal(pref.Origin, err)
	}
}

func TestNormalizeRejects(t *testing.T) {
	base := func() Mirror {
		return Mirror{ID: "ok", Domains: []string{"a.example.com"}, Origin: "https://o.example.com", Root: "/mnt/ok"}
	}
	cases := map[string]func(*Mirror){
		"id":          func(m *Mirror) { m.ID = "-bad" },
		"domain":      func(m *Mirror) { m.Domains = []string{"bad domain"} },
		"domain$":     func(m *Mirror) { m.Domains = []string{"a$b.com"} },
		"scheme":      func(m *Mirror) { m.Origin = "ftp://o.example.com" },
		"query":       func(m *Mirror) { m.Origin = "https://o.example.com/?a=1" },
		"creds":       func(m *Mirror) { m.Origin = "https://u:p@o.example.com" },
		"originquote": func(m *Mirror) { m.Origin = `https://o.example.com/a";` },
		"root/":       func(m *Mirror) { m.Root = "/" },
		"rootmnt":     func(m *Mirror) { m.Root = "/mnt" },
		"rootetc":     func(m *Mirror) { m.Root = "/etc/nginx" },
		"rootrel":     func(m *Mirror) { m.Root = "mnt/x" },
		"rootspace":   func(m *Mirror) { m.Root = "/mnt/a b" },
		"tls":         func(m *Mirror) { m.TLSCert = "/etc/x.pem" },
	}
	for name, mut := range cases {
		m := base()
		mut(&m)
		if err := m.Normalize(); err == nil {
			t.Errorf("%s: accepted %+v", name, m)
		}
	}
}

func TestRules(t *testing.T) {
	ten := Duration(10 * 60e9)
	m := Mirror{ID: "x1", Domains: []string{"a.example.com"}, Origin: "https://o.example.com", Root: "/srv/x1",
		RevalidateAfter: DefaultRevalidate,
		Rules:           []Rule{{Match: "/latest/", NoStore: true}, {Match: "*.txt", Revalidate: &ten}, {Match: "/services/*/x.tgz", Revalidate: new(Duration)}}}
	if err := m.Normalize(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Policy{
		"/latest/a.tgz":       {NoStore: true, Revalidate: DefaultRevalidate.D()},
		"/a/versions.txt":     {Revalidate: ten.D()},
		"/services/all/x.tgz": {Revalidate: 0},
		"/services/a/b/x.tgz": {Revalidate: DefaultRevalidate.D()},
		"/other.tgz":          {Revalidate: DefaultRevalidate.D()},
	}
	for p, want := range cases {
		if got := m.Policy(p); got != want {
			t.Errorf("%s: %+v want %+v", p, got, want)
		}
	}
	r, err := ParseRule("*.txt:10m")
	if err != nil || r.Revalidate == nil || r.Revalidate.D().Minutes() != 10 {
		t.Fatal(r, err)
	}
	if r, err := ParseRule("/latest/:nostore"); err != nil || !r.NoStore {
		t.Fatal(r, err)
	}
	if d, err := ParseDuration("7d"); err != nil || d.D().Hours() != 168 {
		t.Fatal(d, err)
	}
	bad := m
	bad.Rules = []Rule{{Match: "[bad"}}
	if bad.Normalize() == nil {
		t.Error("bad pattern accepted")
	}
	bad.Rules, bad.RevalidateAfter = nil, Duration(5e9)
	if bad.Normalize() == nil {
		t.Error("revalidate below 1m accepted")
	}
}
