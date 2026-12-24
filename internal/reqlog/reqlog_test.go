package reqlog

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const jwt = "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJleHAiOjF9.c2lnbmF0dXJl"

func open(t *testing.T, file string, retention time.Duration, maxRows int64) *Log {
	t.Helper()
	l, err := Open(t.Context(), file, retention, maxRows, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func list(t *testing.T, l *Log, f Filter) Page {
	t.Helper()
	p, err := l.List(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFilterPagingAndLive(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "r.db"), time.Hour, 1000)
	add := func(ip, mirror, path string, hit bool) {
		l.Add(Entry{IP: ip, MirrorID: mirror, Method: "GET", Path: path, Status: 200, Hit: hit, Bytes: 10})
	}
	add("10.0.0.1", "cloudlinux", "/a.rpm", true)
	add("10.0.0.1", "mariadb", "/b.rpm", false)
	add("10.0.0.10", "cloudlinux", "/c.rpm", false)
	add("::ffff:10.0.0.1", "cloudlinux", "/d.rpm", false)
	l.Flush(t.Context())

	for name, c := range map[string]struct {
		f    Filter
		want string
	}{
		"all, newest first": {Filter{}, "/d.rpm /c.rpm /b.rpm /a.rpm"},
		"exact ip":          {Filter{IP: "10.0.0.1"}, "/d.rpm /b.rpm /a.rpm"},
		"ip prefix":         {Filter{IP: "10.0.0."}, "/d.rpm /c.rpm /b.rpm /a.rpm"},
		"ip and mirror":     {Filter{IP: "10.0.0.1", MirrorID: "cloudlinux"}, "/d.rpm /a.rpm"},
		"local only":        {Filter{IP: "10.0.0.1", Source: "hit"}, "/a.rpm"},
		"origin only":       {Filter{Source: "miss"}, "/d.rpm /c.rpm /b.rpm"},
		"path":              {Filter{Search: "c.r"}, "/c.rpm"},
		"not an ip":         {Filter{IP: "' OR 1=1"}, ""},
	} {
		var got []string
		for _, e := range list(t, l, c.f).Entries {
			got = append(got, e.Path)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: got %v, want %s", name, got, c.want)
		}
	}

	p := list(t, l, Filter{Limit: 2})
	if !p.More || len(p.Entries) != 2 {
		t.Fatalf("first page: %+v", p)
	}
	before := p.Entries[1].ID
	if p2 := list(t, l, Filter{Limit: 2, Before: &before}); p2.More || len(p2.Entries) != 2 || p2.Entries[0].Path != "/b.rpm" {
		t.Fatalf("second page: %+v", p2)
	}
	add("10.0.0.1", "cloudlinux", "/new.rpm", true)
	l.Flush(t.Context())
	if n := list(t, l, Filter{After: &p.Cursor}); len(n.Entries) != 1 || n.Entries[0].Path != "/new.rpm" || n.Cursor <= p.Cursor {
		t.Fatalf("live: %+v", n)
	}
	s, err := l.Summary(t.Context(), Filter{IP: "10.0.0.1"})
	if err != nil || s != (Summary{Hits: 2, Misses: 2, HitBytes: 20, MissBytes: 20}) {
		t.Fatalf("summary %+v %v", s, err)
	}
}

func TestStatusFilter(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "r.db"), time.Hour, 1000)
	for _, c := range []int{200, 206, 304, 404, 401, 502} {
		l.Add(Entry{Path: "/x", Status: c})
	}
	l.Flush(t.Context())
	for in, want := range map[string]int{"": 6, "ok": 3, "error": 3, "4xx": 2, "5xx": 1, "404": 1, "403": 0} {
		lo, hi, err := ParseStatus(in)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(list(t, l, Filter{StatusMin: lo, StatusMax: hi}).Entries); n != want {
			t.Errorf("%q: %d entries, want %d", in, n, want)
		}
	}
	for _, bad := range []string{"abc", "9xx", "40", "4x4", "4040"} {
		if _, _, err := ParseStatus(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestStripTokens(t *testing.T) {
	for in, want := range map[string]string{
		"/alt-php-els/" + jwt + "/rpm/x.rpm": "/alt-php-els/rpm/x.rpm",
		"/" + jwt:                            "/",
		"/p/" + jwt[5:] + "/x.rpm":           "/p/x.rpm", // cut off, still usable
		"/services/ioncube.tar.gz":           "/services/ioncube.tar.gz",
		"/pkg/1.2.3/a.b.c":                   "/pkg/1.2.3/a.b.c",
	} {
		if got := StripTokens(in); got != want {
			t.Errorf("StripTokens(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrune(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "r.db"), time.Hour, 3)
	l.Add(Entry{At: time.Now().Add(-2 * time.Hour), Path: "/old"})
	for _, p := range []string{"/1", "/2", "/3", "/4", "/5"} {
		l.Add(Entry{Path: p})
	}
	l.Flush(t.Context())
	l.prune(t.Context())
	if p := list(t, l, Filter{}); len(p.Entries) != 3 || p.Entries[2].Path != "/3" {
		t.Fatalf("%+v", p.Entries)
	}
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	line := func(at time.Time, ip, req, status, cache string) string {
		return ip + ` - [` + at.Format("02/Jan/2006:15:04:05 -0700") + `] "h" "` + req + ` HTTP/1.1" ` + status +
			` 123 "-" "Wget \x22up=1 rt=9" cache=` + cache + ` up=200, 200 rt=0.250 urt=0.100, 0.150` + "\n"
	}
	now := time.Now()
	cur := line(now.Add(-time.Minute), "1.1.1.1", "GET /new%20file.rpm?token=x", "200", "MISS, MISS") +
		line(now.Add(-time.Minute), "1.1.1.1", "GET /redirected", "301", "-") +
		line(now.Add(time.Minute), "1.1.1.1", "GET /already-live", "200", "HIT") + "garbage\n"
	if err := os.WriteFile(filepath.Join(dir, "livemirror-a-b.access.log"), []byte(cur), 0o600); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Create(filepath.Join(dir, "livemirror-els.access.log.2.gz"))
	gz := gzip.NewWriter(f)
	io.WriteString(gz, line(now.Add(-2*time.Hour), "2.2.2.2", "HEAD /els/"+jwt+"/x.rpm", "200", "HIT")+
		line(now.Add(-100*time.Hour), "2.2.2.2", "GET /expired", "200", "HIT"))
	gz.Close()
	f.Close()

	l := open(t, filepath.Join(dir, "r.db"), 24*time.Hour, 1000)
	l.Add(Entry{Path: "/live"})
	l.Flush(t.Context())
	n, done, err := l.Import(t.Context(), dir, 100)
	if err != nil || !done || n != 2 {
		t.Fatalf("n=%d done=%v err=%v", n, done, err)
	}
	e := list(t, l, Filter{}).Entries
	if len(e) != 3 || e[0].Path != "/live" {
		t.Fatalf("%+v", e)
	}
	if x := e[1]; x.Path != "/new file.rpm" || x.Hit || x.MirrorID != "a-b" || x.Bytes != 123 || x.DurationMS != 250 || x.ID != -1 {
		t.Errorf("%+v", x)
	}
	if x := e[2]; x.Path != "/els/x.rpm" || !x.Hit || x.MirrorID != "els" || x.Method != "HEAD" || x.IP != "2.2.2.2" {
		t.Errorf("%+v", x)
	}
	if _, done, err := l.Import(t.Context(), dir, 100); done || err != nil {
		t.Fatalf("second import: done=%v err=%v", done, err)
	}
	// Ids keep growing after a restart with only imported history below them.
	l.Close()
	l = open(t, filepath.Join(dir, "r.db"), 24*time.Hour, 1000)
	l.Add(Entry{Path: "/after-restart"})
	l.Flush(t.Context())
	if e := list(t, l, Filter{}).Entries; len(e) != 4 || e[0].Path != "/after-restart" {
		t.Fatalf("%+v", e)
	}
}
