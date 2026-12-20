package originauth

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"livemirror/internal/model"
)

func makeJWT(exp time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d,"x":1}`, exp.Unix())))
	return "eyJ0eXAiOiJKV1QifQ." + payload + ".c2ln"
}

func testManager(t *testing.T, run func(ctx context.Context, p *provider) (string, error)) (*Manager, *time.Time) {
	t.Helper()
	now := time.Now()
	clk := &now
	m := New(Config{StateDir: t.TempDir(), clock: func() time.Time { return *clk }, run: run}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return m, clk
}

func TestRefreshAndExpiry(t *testing.T) {
	var now time.Time
	tok := ""
	m := New(Config{clock: func() time.Time { return now }, run: func(context.Context, *provider) (string, error) {
		return tok, nil
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now = time.Unix(1_000_000, 0)
	p := newProvider(m, "x", Spec{Command: []string{"/bin/true"}})

	tok = makeJWT(now.Add(time.Hour))
	wait := p.refresh()
	got, err := p.token()
	if err != nil || got != tok {
		t.Fatalf("token after refresh = %q, %v", got, err)
	}
	// refresh_at = exp - min(5m, life/10) = exp - 5m; wait ~ 55m.
	if wait < 50*time.Minute || wait > time.Hour {
		t.Fatalf("wait = %s, want ~55m", wait)
	}
	// Still valid just before expiry.
	now = now.Add(59 * time.Minute)
	if _, err := p.token(); err != nil {
		t.Fatalf("token before expiry: %v", err)
	}
	// Expired after exp, even without a refresh.
	now = now.Add(2 * time.Minute)
	if _, err := p.token(); err == nil {
		t.Fatal("expired token still served")
	}
}

func TestRefreshBackoffKeepsValidToken(t *testing.T) {
	var now time.Time
	fail := false
	m := New(Config{clock: func() time.Time { return now }, run: func(context.Context, *provider) (string, error) {
		if fail {
			return "", fmt.Errorf("boom")
		}
		return makeJWT(now.Add(time.Hour)), nil
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now = time.Unix(2_000_000, 0)
	p := newProvider(m, "x", Spec{Command: []string{"/bin/true"}})
	p.refresh()

	fail = true
	w1 := p.refresh()
	w2 := p.refresh()
	if w1 != 60*time.Second || w2 != 120*time.Second {
		t.Fatalf("backoff = %s, %s want 60s,120s", w1, w2)
	}
	// Token is still valid, so it keeps being served during backoff.
	if _, err := p.token(); err != nil {
		t.Fatalf("valid token dropped during backoff: %v", err)
	}
	// Once it expires, a failing refresh clears it.
	now = now.Add(2 * time.Hour)
	p.refresh()
	if _, err := p.token(); err == nil {
		t.Fatal("expired token served after failures")
	}
}

func TestRejectBadToken(t *testing.T) {
	m, _ := testManager(t, func(context.Context, *provider) (string, error) { return "not-a-jwt", nil })
	p := newProvider(m, "x", Spec{Command: []string{"/bin/true"}})
	p.refresh()
	if _, err := p.token(); err == nil {
		t.Fatal("non-JWT accepted")
	}
}

func TestRunHelperRealExec(t *testing.T) {
	m := New(Config{StateDir: t.TempDir(), Timeout: 10 * time.Second}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dir := filepath.Join(m.cfg.StateDir, "cl")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	jwt := makeJWT(time.Now().Add(time.Hour))
	os.WriteFile(filepath.Join(dir, "token.txt"), []byte(jwt+"\n"), 0o600)
	script := filepath.Join(dir, "helper.sh")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$LIVEMIRROR_TOKEN_SECRET\" > seen-secret\n"+
		"[ -f license.key ] && echo yes > seen-keyfile\ncat token.txt\n"), 0o755)

	p := newProvider(m, "cl", Spec{Command: []string{script}, Secret: "CLADMIN-SECRET"})
	if err := p.refresh(); false {
		_ = err
	}
	p.refresh()
	got, err := p.token()
	if err != nil || got != jwt {
		t.Fatalf("token = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "seen-secret")); string(b) != "CLADMIN-SECRET" {
		t.Fatalf("secret seen by helper = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "seen-keyfile")); err != nil {
		t.Fatal("license.key was not written for the helper")
	}
	// license.key must be owner-only.
	if fi, err := os.Stat(filepath.Join(dir, "license.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("license.key mode = %v, %v", fi.Mode().Perm(), err)
	}
}

func TestSetFingerprintReuse(t *testing.T) {
	runs := 0
	m, _ := testManager(t, func(context.Context, *provider) (string, error) {
		runs++
		return makeJWT(time.Now().Add(time.Hour)), nil
	})
	auth := &model.OriginAuth{TokenPrefixes: []string{"/p"}, Command: []string{"/bin/true"}}
	m.Set("x", auth, "key1")
	m.Set("x", auth, "key1") // same spec: no new provider
	time.Sleep(50 * time.Millisecond)
	m.mu.Lock()
	n := len(m.providers)
	m.mu.Unlock()
	if n != 1 {
		t.Fatalf("providers = %d, want 1", n)
	}
	m.Set("x", nil, "") // removal
	m.mu.Lock()
	n = len(m.providers)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("providers after removal = %d, want 0", n)
	}
	m.Close()
}
