package api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateHelperConfinement(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "cln.sh")
	os.WriteFile(good, []byte("#!/bin/sh\n"), 0o755)
	notExec := filepath.Join(dir, "plain")
	os.WriteFile(notExec, []byte("x"), 0o644)
	outside := filepath.Join(t.TempDir(), "evil.sh")
	os.WriteFile(outside, []byte("#!/bin/sh\n"), 0o755)

	s := &Server{Deps: Deps{OriginAuthDir: dir}}
	if err := s.validateHelper([]string{good}); err != nil {
		t.Errorf("helper inside dir rejected: %v", err)
	}
	for name, cmd := range map[string][]string{
		"empty":        {},
		"relative":     {"cln.sh"},
		"outside":      {outside},
		"not-exec":     {notExec},
		"escape":       {filepath.Join(dir, "..", "evil.sh")},
		"missing":      {filepath.Join(dir, "nope.sh")},
		"dir-as-exe":   {dir},
		"not-absolute": {"./cln.sh"},
	} {
		if err := s.validateHelper(cmd); err == nil {
			t.Errorf("%s: expected rejection for %v", name, cmd)
		}
	}
}
