package model

import (
	"testing"
	"time"
)

func TestCheckRulePatterns(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"repomd.xml", "/almalinux/9/BaseOS/x86_64/os/repodata/repomd.xml", true},
		{"repomd.xml", "/repomd.xml", true},
		{"repomd.xml", "/a/repomd.xml.asc", false},
		{"repomd.xml*", "/a/repomd.xml.asc", true},
		{"repomd.xml", "/repomd.xml/a", false},
		{"repodata/*.xml", "/a/b/repodata/repomd.xml", true},
		{"repodata/*.xml", "/repodata/repomd.xml", true},
		{"repodata/*.xml", "/xrepodata/repomd.xml", false},
		{"repodata/*.xml", "/repodata/x/repomd.xml", false},
		{"repodata/*.xml", "/repomd.xml", false},
		{"*/repodata/*", "/os/repodata/a", true},
		{"*/repodata/*", "/repodata/a", false},
		{"repodata/", "/a/repodata/x/y", true},
		{"repodata/", "/repodata/y", true},
		{"repodata/", "/a/xrepodata/y", false},
		{"/a/", "/a/x/y", true},
		{"/a/", "/b/a/x", false},
		{"/a/*/c", "/a/b/c", true},
		{"/a/*/c", "/x/a/b/c", false},
	}
	for _, c := range cases {
		if got := (CheckRule{Match: []string{"nothing", c.pat}}).Matches(c.path); got != c.want {
			t.Errorf("%q on %q: %v", c.pat, c.path, got)
		}
	}
}

func TestDecide(t *testing.T) {
	hour, day := Duration(time.Hour), Duration(24*time.Hour)
	six := Duration(6 * time.Hour)
	m := Mirror{ID: "alma", RevalidateAfter: day, Rules: []Rule{{Match: "/iso/", NoStore: true}, {Match: "*.asc", Revalidate: &six}}}
	rule := func(mut func(*CheckRule), pats ...string) CheckRule {
		r := CheckRule{ID: "r1", Match: pats, Every: hour, Enabled: true}
		if mut != nil {
			mut(&r)
		}
		return r
	}
	all := rule(nil, "repomd.xml", "*.asc", "*.iso")
	never := rule(func(r *CheckRule) { r.Every = 0 }, "*.xml")
	cases := map[string]struct {
		rules []CheckRule
		path  string
		every Duration
		own   bool
		rule  int
	}{
		"applies":                      {[]CheckRule{all}, "/x/repomd.xml", hour, false, 0},
		"other files keep the default": {[]CheckRule{all}, "/x/a.rpm", day, false, -1},
		"the mirror's own rule wins":   {[]CheckRule{all}, "/x/a.asc", six, true, 0},
		"override":                     {[]CheckRule{rule(func(r *CheckRule) { r.Override = true }, "*.asc")}, "/x/a.asc", hour, false, 0},
		"first match decides":          {[]CheckRule{never, all}, "/x/repomd.xml", 0, false, 0},
		"a later override does not":    {[]CheckRule{all, rule(func(r *CheckRule) { r.Override = true }, "*")}, "/x/a.asc", six, true, 0},
		"disabled":                     {[]CheckRule{rule(func(r *CheckRule) { r.Enabled = false }, "*"), all}, "/repomd.xml", hour, false, 1},
		"another mirror":               {[]CheckRule{rule(func(r *CheckRule) { r.Mirrors = []string{"epel"} }, "*")}, "/repomd.xml", day, false, -1},
		"this mirror":                  {[]CheckRule{rule(func(r *CheckRule) { r.Mirrors = []string{"epel", "alma"} }, "*")}, "/repomd.xml", hour, false, 0},
		"left out":                     {[]CheckRule{rule(func(r *CheckRule) { r.Except = []string{"alma"} }, "*")}, "/repomd.xml", day, false, -1},
	}
	for name, c := range cases {
		d := m.Decide(c.rules, c.path)
		if d.Revalidate != c.every.D() || d.Own != c.own || d.Rule != c.rule || d.NoStore {
			t.Errorf("%s: %+v", name, d)
		}
	}
	// A file that is not stored stays that way, whatever the rules say.
	if d := m.Decide([]CheckRule{rule(func(r *CheckRule) { r.Override = true }, "*")}, "/iso/a.iso"); !d.NoStore {
		t.Errorf("no_store was overruled: %+v", d)
	}
}

func TestNormalizeCheckRules(t *testing.T) {
	ok, err := NormalizeCheckRules([]CheckRule{
		{Match: []string{" repomd.xml ", "", "repomd.xml"}, Every: Duration(time.Hour)},
		{ID: "r1", Match: []string{"*.db"}, Mirrors: []string{"arch", " arch"}},
		{Match: []string{"Release"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ok[0].Match) != 1 || ok[0].Match[0] != "repomd.xml" || len(ok[1].Mirrors) != 1 {
		t.Errorf("not cleaned: %+v", ok)
	}
	if ok[0].ID != "r2" || ok[1].ID != "r1" || ok[2].ID != "r3" {
		t.Errorf("ids %s %s %s", ok[0].ID, ok[1].ID, ok[2].ID)
	}
	for name, r := range map[string]CheckRule{
		"no pattern":    {Every: Duration(time.Hour)},
		"bad pattern":   {Match: []string{"[a"}},
		"too often":     {Match: []string{"a"}, Every: Duration(time.Second)},
		"negative":      {Match: []string{"a"}, Every: Duration(-time.Hour)},
		"both scopes":   {Match: []string{"a"}, Mirrors: []string{"aa"}, Except: []string{"bb"}},
		"bad mirror id": {Match: []string{"a"}, Mirrors: []string{"../x"}},
		"bad id":        {ID: "A B", Match: []string{"a"}},
		"name":          {Name: "a\nb", Match: []string{"a"}},
	} {
		if _, err := NormalizeCheckRules([]CheckRule{r}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	twice := CheckRule{ID: "x", Match: []string{"a"}}
	if _, err := NormalizeCheckRules([]CheckRule{twice, twice}); err == nil {
		t.Error("duplicate id accepted")
	}
}
