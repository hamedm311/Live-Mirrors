package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"livemirror/internal/model"
)

func TestListDir(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, id := range []string{"a", "b"} {
		if err := s.CreateMirror(ctx, &model.Mirror{ID: id, Domains: []string{id + ".example.com"},
			Origin: "https://o.example.com", Root: "/tmp/" + id, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	disk := map[string]DiskFile{}
	for p, size := range map[string]int64{
		"/top.txt": 1, "/el/9/a.rpm": 10, "/el/10/b.rpm": 20, "/el/10/c.rpm": 5, "/el/10/deep/d.rpm": 7,
		"/el/readme": 2, "/el-old/x": 100, "/el0/x": 3, "/el.txt": 4, "/پوشه/فایل.txt": 6, "/50%_/z": 8,
	} {
		disk[p] = DiskFile{Size: size, ModTime: time.Unix(1, 0)}
	}
	ttl := func(string) time.Duration { return time.Hour }
	if _, err := s.ReconcileFiles(ctx, "a", disk, ttl); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileFiles(ctx, "b", map[string]DiskFile{"/el/other": {Size: 999}}, ttl); err != nil {
		t.Fatal(err)
	}

	check := func(f FileFilter, folders, files []string, treeBytes int64) DirListing {
		t.Helper()
		f.MirrorID = "a"
		l, err := s.ListDir(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var gotD, gotF []string
		for _, d := range l.Folders {
			gotD = append(gotD, d.Path)
		}
		for _, x := range l.Files {
			gotF = append(gotF, x.Path)
		}
		if !slices.Equal(gotD, folders) || !slices.Equal(gotF, files) || l.TreeBytes != treeBytes {
			t.Fatalf("%+v: folders %q files %q bytes %d", f, gotD, gotF, l.TreeBytes)
		}
		return l
	}
	check(FileFilter{Dir: "/"}, []string{"/50%_/", "/el/", "/el-old/", "/el0/", "/پوشه/"}, []string{"/el.txt", "/top.txt"}, 166)
	l := check(FileFilter{Dir: "/el/"}, []string{"/el/9/", "/el/10/"}, []string{"/el/readme"}, 44)
	if d := l.Folders[1]; d.Files != 3 || d.Bytes != 32 || d.Name != "10" {
		t.Fatalf("folder totals: %+v", d)
	}
	check(FileFilter{Dir: "/el/", Sort: "size"}, []string{"/el/10/", "/el/9/"}, []string{"/el/readme"}, 44)
	check(FileFilter{Dir: "/el/10/", Sort: "size", Order: "asc"}, []string{"/el/10/deep/"}, []string{"/el/10/c.rpm", "/el/10/b.rpm"}, 32)
	check(FileFilter{Dir: "/پوشه/"}, nil, []string{"/پوشه/فایل.txt"}, 6)
	check(FileFilter{Dir: "/nope/"}, nil, nil, 0)

	// Pages run over folders and files together, with full counts on each.
	for off, want := range map[int][2][]string{
		0: {{"/el/9/", "/el/10/"}, nil}, 1: {{"/el/10/"}, {"/el/readme"}}, 2: {nil, {"/el/readme"}}, 3: {nil, nil},
	} {
		l := check(FileFilter{Dir: "/el/", Limit: 2, Offset: off}, want[0], want[1], 44)
		if l.FolderCount != 2 || l.FileCount != 1 {
			t.Fatalf("counts at %d: %+v", off, l)
		}
	}

	// The flat list below a folder, and a search in it.
	files, n, err := s.ListFiles(ctx, FileFilter{MirrorID: "a", Dir: "/el/", Search: ".rpm", Sort: "path"})
	if err != nil || n != 4 || files[0].Path != "/el/10/b.rpm" {
		t.Fatalf("flat: %d %v %v", n, files, err)
	}
}

func BenchmarkListDirRoot(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "db.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateMirror(ctx, &model.Mirror{ID: "a", Domains: []string{"a.example.com"}, Origin: "https://o.example.com", Root: "/tmp/a"}); err != nil {
		b.Fatal(err)
	}
	disk := map[string]DiskFile{}
	for i := range 200000 {
		disk["/pool/"+string(rune('a'+i%26))+"/pkg/file_"+time.Unix(int64(i), 0).UTC().Format("20060102150405")+".deb"] = DiskFile{Size: 1}
	}
	if _, err := s.ReconcileFiles(ctx, "a", disk, func(string) time.Duration { return 0 }); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := s.ListDir(ctx, FileFilter{MirrorID: "a", Dir: "/"}); err != nil {
			b.Fatal(err)
		}
	}
}

// After the update, files that were kept although gone on the origin are asked
// for again right away; all others keep their schedule.
func TestKeptGoneFilesAreDue(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateMirror(ctx, &model.Mirror{ID: "a", Domains: []string{"a.example.com"},
		Origin: "https://o.example.com", Root: "/tmp/a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	ttl := func(string) time.Duration { return time.Hour }
	if _, err := s.ReconcileFiles(ctx, "a", map[string]DiskFile{"/gone": {}, "/gone410": {}, "/off": {}, "/err": {}, "/ok": {}}, ttl); err != nil {
		t.Fatal(err)
	}
	now, later := time.Now(), time.Now().Add(20*time.Hour)
	for p, r := range map[string]struct {
		next time.Time
		msg  string
	}{
		"/gone": {later, "HTTP 404 on origin; local copy kept"}, "/gone410": {later, "HTTP 410 on origin; local copy kept"},
		"/off": {time.Time{}, "HTTP 404 on origin; local copy kept"}, "/err": {later, "HTTP 503: origin error"}, "/ok": {later, ""},
	} {
		if err := s.RecordCheck(ctx, "a", p, now, r.next, r.msg); err != nil {
			t.Fatal(err)
		}
	}
	// Back to schema 8.
	for _, q := range []string{`DELETE FROM schema_migrations WHERE version > 8`, `DROP INDEX files_locked`,
		`ALTER TABLE files DROP COLUMN locked_at`, `ALTER TABLE files DROP COLUMN edited_at`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = Open(ctx, db); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	due, err := s.DueChecks(ctx, time.Now().Add(time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range due {
		got = append(got, f.Path)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"/gone", "/gone410"}) {
		t.Fatalf("due: %v", got)
	}
}
