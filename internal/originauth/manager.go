// Package originauth runs a per-mirror helper command that produces a
// short-lived origin token (a JWT), caches it until shortly before it expires,
// and refreshes it in the background. The license key is handed to the helper
// through the environment and a working-directory file, never on the command
// line, and neither the key nor the token is ever logged.
package originauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"livemirror/internal/model"
)

// Spec is what a mirror needs to obtain a token. Two specs that compare equal
// (same command and secret) reuse the running provider.
type Spec struct {
	Command []string
	Secret  string
}

func (s Spec) fingerprint() string {
	h := sha256.New()
	for _, a := range s.Command {
		fmt.Fprintf(h, "%d:%s\x00", len(a), a)
	}
	h.Write([]byte{0})
	h.Write([]byte(s.Secret))
	return hex.EncodeToString(h.Sum(nil))
}

// Status is a redacted snapshot for the panel and doctor (no token, no secret).
type Status struct {
	Configured bool      `json:"configured"`
	HasToken   bool      `json:"has_token"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	LastOK     time.Time `json:"last_ok,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
}

type Config struct {
	// StateDir holds one working directory per mirror for the helper.
	StateDir string
	// Timeout bounds one helper run.
	Timeout time.Duration

	// Hooks for tests; nil uses the real implementations.
	clock func() time.Time
	run   func(ctx context.Context, p *provider) (string, error)
}

type Manager struct {
	cfg Config
	log *slog.Logger

	mu        sync.Mutex
	providers map[string]*provider
	// pushed is set while another server supplies the tokens (this server is a
	// node): no helper runs then.
	pushed map[string]pushedToken
}

type pushedToken struct {
	value    string
	expires  time.Time
	received time.Time
}

func New(cfg Config, log *slog.Logger) *Manager {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 90 * time.Second
	}
	if cfg.clock == nil {
		cfg.clock = time.Now
	}
	m := &Manager{cfg: cfg, log: log, providers: map[string]*provider{}}
	if cfg.run == nil {
		m.cfg.run = m.runHelper
	}
	return m
}

// Set creates, updates or removes the provider for a mirror. A nil auth (or one
// without a secret or command) removes it.
func (m *Manager) Set(mirrorID string, auth *model.OriginAuth, secret string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pushed != nil {
		return
	}
	if auth == nil || len(auth.Command) == 0 || secret == "" {
		if p := m.providers[mirrorID]; p != nil {
			p.stop()
			delete(m.providers, mirrorID)
		}
		return
	}
	spec := Spec{Command: append([]string(nil), auth.Command...), Secret: secret}
	if p := m.providers[mirrorID]; p != nil {
		if p.spec.fingerprint() == spec.fingerprint() {
			return // unchanged
		}
		p.stop()
	}
	p := newProvider(m, mirrorID, spec)
	m.providers[mirrorID] = p
	p.start()
}

// Keep removes every provider whose mirror is not in ids (deleted mirrors).
func (m *Manager) Keep(ids map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range m.providers {
		if !ids[id] {
			p.stop()
			delete(m.providers, id)
		}
	}
}

// Token returns the current token for a mirror, or an error when none is
// available yet or the configuration is missing.
func (m *Manager) Token(mirrorID string) (string, error) {
	m.mu.Lock()
	p, external := m.providers[mirrorID], m.pushed != nil
	tok := m.pushed[mirrorID]
	m.mu.Unlock()
	if external {
		switch {
		case tok.value == "":
			return "", errors.New("the primary server has not sent an origin token yet")
		case !m.cfg.clock().Before(tok.expires):
			return "", errors.New("the origin token of the primary server expired")
		}
		return tok.value, nil
	}
	if p == nil {
		return "", errors.New("origin authentication is not configured for this mirror")
	}
	return p.token()
}

// Status returns a redacted snapshot for a mirror.
func (m *Manager) Status(mirrorID string) Status {
	m.mu.Lock()
	p, external := m.providers[mirrorID], m.pushed != nil
	tok := m.pushed[mirrorID]
	m.mu.Unlock()
	if external {
		if tok.value == "" {
			return Status{Configured: true}
		}
		return Status{Configured: true, HasToken: m.cfg.clock().Before(tok.expires), ExpiresAt: tok.expires, LastOK: tok.received}
	}
	if p == nil {
		return Status{}
	}
	return p.status()
}

// SetExternal switches between running the helpers here (off) and tokens that
// another server pushes (on).
func (m *Manager) SetExternal(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if on == (m.pushed != nil) {
		return
	}
	if !on {
		m.pushed = nil
		return
	}
	for id, p := range m.providers {
		p.stop()
		delete(m.providers, id)
	}
	m.pushed = map[string]pushedToken{}
}

// Push stores the token another server obtained for a mirror.
func (m *Manager) Push(mirrorID, token string, expires time.Time) error {
	if !model.ValidToken(token) {
		return errors.New("not a JWT token")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pushed == nil {
		return errors.New("tokens are obtained by this server itself")
	}
	m.pushed[mirrorID] = pushedToken{value: token, expires: expires, received: m.cfg.clock()}
	return nil
}

// Close stops every provider.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range m.providers {
		p.stop()
		delete(m.providers, id)
	}
}

type provider struct {
	m    *Manager
	id   string
	spec Spec

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	tok       string
	expiresAt time.Time
	refreshAt time.Time
	lastOK    time.Time
	lastErr   string
	failures  int
}

func newProvider(m *Manager, id string, spec Spec) *provider {
	ctx, cancel := context.WithCancel(context.Background())
	return &provider{m: m, id: id, spec: spec, ctx: ctx, cancel: cancel, done: make(chan struct{})}
}

func (p *provider) start() { go p.loop() }

func (p *provider) stop() {
	p.cancel()
	<-p.done
}

func (p *provider) loop() {
	defer close(p.done)
	for {
		wait := p.refresh()
		t := time.NewTimer(wait)
		select {
		case <-p.ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// refresh runs the helper once and returns how long to wait before the next run.
func (p *provider) refresh() time.Duration {
	ctx, cancel := context.WithTimeout(p.ctx, p.m.cfg.Timeout)
	defer cancel()
	out, err := p.m.cfg.run(ctx, p)
	now := p.m.cfg.clock()
	if err == nil {
		err = p.accept(out, now)
	}
	if err != nil {
		p.mu.Lock()
		p.failures++
		backoff := time.Duration(min(60<<min(p.failures-1, 6), 3600)) * time.Second
		p.lastErr = err.Error()
		expired := !p.expiresAt.IsZero() && !now.Before(p.expiresAt)
		if expired {
			p.tok = "" // a token we can no longer use
		}
		p.mu.Unlock()
		// Message only: never the helper's output, which may echo the secret.
		p.m.log.Warn("origin token refresh failed", "mirror", p.id, "attempt", p.failures)
		return backoff
	}
	p.mu.Lock()
	p.failures = 0
	p.lastErr = ""
	p.lastOK = now
	wait := p.refreshAt.Sub(now)
	validFor := p.expiresAt.Sub(now)
	p.mu.Unlock()
	if wait < time.Second {
		wait = time.Second
	}
	p.m.log.Info("origin token refreshed", "mirror", p.id, "valid_for", validFor.Round(time.Second).String())
	return wait
}

func (p *provider) accept(out string, now time.Time) error {
	tok := lastLine(out)
	if !model.ValidToken(tok) {
		return errors.New("helper did not print a JWT token")
	}
	exp, err := decodeExp(tok)
	if err != nil {
		return err
	}
	if !exp.After(now) {
		return errors.New("helper returned an already expired token")
	}
	life := exp.Sub(now)
	margin := life / 10
	if margin > 5*time.Minute {
		margin = 5 * time.Minute
	}
	p.mu.Lock()
	p.tok = tok
	p.expiresAt = exp
	p.refreshAt = exp.Add(-margin)
	p.mu.Unlock()
	return nil
}

func (p *provider) token() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tok == "" {
		if p.lastErr != "" {
			return "", fmt.Errorf("no origin token: %s", p.lastErr)
		}
		return "", errors.New("origin token not ready yet")
	}
	if !p.expiresAt.IsZero() && !p.m.cfg.clock().Before(p.expiresAt) {
		return "", errors.New("origin token expired")
	}
	return p.tok, nil
}

func (p *provider) status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Status{
		Configured: true,
		HasToken:   p.tok != "" && (p.expiresAt.IsZero() || p.m.cfg.clock().Before(p.expiresAt)),
		ExpiresAt:  p.expiresAt,
		LastOK:     p.lastOK,
		LastError:  p.lastErr,
	}
}

// maxHelperOut bounds how much of the helper's stdout is read.
const maxHelperOut = 32 * 1024

// runHelper runs the configured command with the license key supplied out of
// band, and returns its stdout. The working directory is per mirror so helpers
// that keep registration state (a systemid cache) do not collide.
func (m *Manager) runHelper(ctx context.Context, p *provider) (string, error) {
	dir := filepath.Join(m.cfg.StateDir, p.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("helper state dir: %w", err)
	}
	os.Chmod(dir, 0o700)
	keyFile := filepath.Join(dir, "license.key")
	if p.spec.Secret != "" {
		if err := os.WriteFile(keyFile, []byte(p.spec.Secret+"\n"), 0o600); err != nil {
			return "", fmt.Errorf("write license key: %w", err)
		}
		os.Chmod(keyFile, 0o600)
	} else {
		os.Remove(keyFile)
	}

	cmd := exec.CommandContext(ctx, p.spec.Command[0], p.spec.Command[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + pathEnv(),
		"HOME=" + dir,
		"LIVEMIRROR_MIRROR=" + p.id,
		"LIVEMIRROR_STATE_DIR=" + dir,
	}
	if p.spec.Secret != "" {
		cmd.Env = append(cmd.Env, "LIVEMIRROR_TOKEN_SECRET="+p.spec.Secret)
	}
	var stdout bytes.Buffer
	cmd.Stdout = &limitWriter{w: &stdout, n: maxHelperOut}
	cmd.Stderr = &limitWriter{n: 4096} // captured but discarded: may echo the secret
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("helper timed out after %s", m.cfg.Timeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("helper exited with code %d", ee.ExitCode())
		}
		return "", fmt.Errorf("helper could not run: %w", err)
	}
	return stdout.String(), nil
}

func pathEnv() string {
	if p := os.Getenv("PATH"); p != "" {
		return p
	}
	return "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/snap/bin"
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// decodeExp reads the exp claim from a JWT payload without verifying it.
func decodeExp(token string) (time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("token is not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, errors.New("token payload is not valid base64url")
	}
	var claims struct {
		Exp *float64 `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil || claims.Exp == nil {
		return time.Time{}, errors.New("token has no exp claim")
	}
	return time.Unix(int64(*claims.Exp), 0), nil
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	if len(p) > l.n {
		if l.w != nil {
			l.w.Write(p[:l.n])
		}
		l.n = 0
		return len(p), nil
	}
	l.n -= len(p)
	if l.w != nil {
		return l.w.Write(p)
	}
	return len(p), nil
}
