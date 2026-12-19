package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func helperScript(t *testing.T, body string) []string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{p}
}

func TestRunCertHelper(t *testing.T) {
	s := &Server{Deps: Deps{CertHelper: helperScript(t, `echo "Saving debug log"
echo "cert=/etc/letsencrypt/live/primary/fullchain.pem"
echo "key=/etc/letsencrypt/live/primary/privkey.pem"
echo "not_after=Mar 19 10:11:12 2099 GMT"
`)}}
	info, _, err := s.runCertHelper(context.Background(), "info", "a.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if info.Cert != "/etc/letsencrypt/live/primary/fullchain.pem" || info.Key != "/etc/letsencrypt/live/primary/privkey.pem" {
		t.Fatalf("paths: %+v", info)
	}
	if info.NotAfter.Year() != 2099 || info.DaysLeft < 365 {
		t.Fatalf("expiry: %+v", info)
	}
}

func TestRunCertHelperFailure(t *testing.T) {
	s := &Server{Deps: Deps{CertHelper: helperScript(t, "echo 'Challenge failed for domain a.example.com' >&2\nexit 1\n")}}
	_, out, err := s.runCertHelper(context.Background(), "issue", "a.example.com")
	if err == nil || !strings.Contains(out, "Challenge failed") {
		t.Fatalf("err=%v out=%q", err, out)
	}
	s = &Server{Deps: Deps{CertHelper: helperScript(t, "echo nothing useful\n")}}
	if _, _, err := s.runCertHelper(context.Background(), "info", "a.example.com"); err == nil {
		t.Fatal("missing paths not reported")
	}
	s = &Server{}
	if _, _, err := s.runCertHelper(context.Background(), "info", "x"); err == nil {
		t.Fatal("unconfigured helper not reported")
	}
}
