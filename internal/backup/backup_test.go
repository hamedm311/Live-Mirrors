package backup

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"livemirror/internal/store"
)

func TestBackupAndPrune(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "lm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSetting(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	bdir := filepath.Join(dir, "backups")
	m := New(st, bdir, time.Hour, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// A copy made by hand must survive pruning.
	os.MkdirAll(bdir, 0o750)
	os.WriteFile(filepath.Join(bdir, "livemirror.db.pre-upgrade"), []byte("x"), 0o640)
	// Older scheduled backups.
	for _, n := range []string{"livemirror-20200101-000000.db", "livemirror-20210101-000000.db"} {
		os.WriteFile(filepath.Join(bdir, n), []byte("old"), 0o640)
	}
	info, err := m.Now(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := m.List()
	if len(list) != 2 || list[0].Name != info.Name || list[1].Name != "livemirror-20210101-000000.db" {
		t.Fatalf("prune kept %+v", list)
	}
	if _, err := os.Stat(filepath.Join(bdir, "livemirror.db.pre-upgrade")); err != nil {
		t.Fatal("hand-made copy was removed")
	}
	if st, _ := os.Stat(info.Path); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
	// The backup is a working database with the same content.
	b, err := store.Open(ctx, info.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if v, ok, _ := b.GetSetting(ctx, "k"); !ok || v != "v" {
		t.Fatalf("backup content: %q %v", v, ok)
	}
	if res, err := b.Check(ctx); err != nil || res != "ok" {
		t.Fatalf("integrity: %q %v", res, err)
	}
}
