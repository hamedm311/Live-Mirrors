package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBlockedFor(t *testing.T) {
	base := t.TempDir()
	os.Chmod(filepath.Dir(base), 0o755) // t.TempDir() creates it 0700
	os.Chmod(base, 0o755)
	root := filepath.Join(base, "a", "b")
	os.MkdirAll(root, 0o755)
	uid := 99999 // a user that owns nothing here
	gids := map[int]bool{99999: true}
	if p := blockedFor(root, uid, gids); p != "" {
		t.Fatalf("open tree blocked at %s", p)
	}
	os.Chmod(filepath.Join(base, "a"), 0o750)
	if p := blockedFor(root, uid, gids); p != filepath.Join(base, "a") {
		t.Fatalf("closed parent not found: %q", p)
	}
	os.Chmod(filepath.Join(base, "a"), 0o711) // traverse only is enough for parents
	os.Chmod(root, 0o711)                     // but the root itself must be listable
	if p := blockedFor(root, uid, gids); p != root {
		t.Fatalf("unreadable root not found: %q", p)
	}
	// Group access counts when nginx is in the directory's group.
	os.Chmod(root, 0o750)
	gid := os.Getgid()
	if p := blockedFor(root, uid, map[int]bool{gid: true}); p != "" {
		t.Fatalf("group access ignored: %q", p)
	}
}

func TestContainsWord(t *testing.T) {
	out := "abrt\t1.4\nlivemirror\t1.0\nlivemirrorx\t1.0"
	if !containsWord(out, "livemirror") || containsWord("livemirrorx 1.0", "livemirror") {
		t.Fatal("containsWord")
	}
}

func TestNginxUserRe(t *testing.T) {
	for conf, want := range map[string]string{
		"user nginx;\nworker_processes auto;":                "nginx",
		"# comment\nuser www-data;\npid /run/nginx.pid;":     "www-data",
		"  user  www-data www-data ;\n":                      "www-data",
		"#user nobody;\nevents {}\n":                         "",
		"worker_processes 1;\nuser_agent_foo on;\nuser web;": "web",
	} {
		got := ""
		if m := nginxUserRe.FindStringSubmatch(conf); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", conf, got, want)
		}
	}
}
