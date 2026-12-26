package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string { b, _ := os.ReadFile(path); return string(b) }

	write(`{"queue": {"workers": 2}, "log_level": "debug"}`)
	primary, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	primary.Queue.Workers = 9
	primary.Disk.MinFreePercent = 7
	changed, err := Merge(path, Shared(primary))
	if err != nil || !changed {
		t.Fatalf("merge: %v %v", changed, err)
	}
	got, err := Load(path)
	if err != nil || got.Queue.Workers != 9 || got.Disk.MinFreePercent != 7 || got.LogLevel != "debug" {
		t.Fatalf("after the merge: %+v %v", got, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode())
	}
	if changed, err := Merge(path, Shared(primary)); err != nil || changed {
		t.Errorf("the same settings again: %v %v", changed, err)
	}

	// What belongs to one machine is never taken over.
	before := read()
	if changed, err := Merge(path, []byte(`{"panel": {"listen": "0.0.0.0:1"}, "database": "/tmp/x"}`)); err != nil || changed || strings.Contains(read(), "0.0.0.0:1") {
		t.Errorf("foreign sections: %v %v", changed, err)
	}
	for _, bad := range []string{`{"queue": {"workers": -4}}`, `{"queue": {"no_such_key": 1}}`, `not json`} {
		if _, err := Merge(path, []byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if read() != before {
		t.Error("a refused change left the file different")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
