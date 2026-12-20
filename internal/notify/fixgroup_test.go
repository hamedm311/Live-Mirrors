package notify

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestFixGroup(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	g, err := user.LookupGroupId(u.Gid)
	if err != nil {
		t.Skip(err)
	}
	p := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fixGroup(p, g.Name); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o660 {
		t.Fatalf("mode %v, want 0660", fi.Mode().Perm())
	}
	if err := fixGroup(p, ""); err != nil {
		t.Fatal(err)
	}
	if err := fixGroup(p, "no-such-group-livemirror"); err == nil {
		t.Fatal("unknown group accepted")
	}
}
