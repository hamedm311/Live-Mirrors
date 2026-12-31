// Package panel serves the LiveMirror web panel: static single-page app,
// login (password + optional TOTP), server-side sessions, CSRF protection,
// audit log, and the admin API behind authentication.
package panel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"livemirror/internal/api"
	"livemirror/internal/logring"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

//go:embed web
var webFS embed.FS

const (
	keyUser        = "admin_user"
	keyPassword    = "admin_password_hash"
	keyTOTP        = "admin_totp_secret"
	keyTOTPPending = "admin_totp_pending"

	cookieSession = "lm_session"
	cookieCSRF    = "lm_csrf"
	headerCSRF    = "X-CSRF-Token"

	MinPasswordLen = 10
)

type Config struct {
	Listen      string
	TLS         string // self-signed | files | off
	TLSCert     string
	TLSKey      string
	Allow       []string
	SessionTTL  time.Duration
	IdleTimeout time.Duration
	StateDir    string         // where the self-signed certificate is kept
	Info        map[string]any // static facts for the system page
	Alerts      interface{ FiringCount() int }
}

type Server struct {
	cfg     Config
	st      *store.Store
	api     *api.Server
	q       *queue.Manager
	ring    *logring.Ring
	log     *slog.Logger
	version string
	assets  string // content hash of the embedded assets, for cache busting
	started time.Time

	allow    []*net.IPNet
	apiMux   http.Handler
	limiter  *loginLimiter
	lastTOTP atomic.Uint64 // last accepted TOTP step (replay protection)
	secure   bool
	certFile string
	hkOnce   sync.Once
}

func New(cfg Config, st *store.Store, apiSrv *api.Server, q *queue.Manager, ring *logring.Ring,
	log *slog.Logger, version string) (*Server, error) {
	s := &Server{cfg: cfg, st: st, api: apiSrv, q: q, ring: ring, log: log, version: version, assets: assetHash(),
		started: time.Now(), limiter: newLoginLimiter(), secure: cfg.TLS != "off"}
	for _, a := range cfg.Allow {
		if !strings.Contains(a, "/") {
			if strings.Contains(a, ":") {
				a += "/128"
			} else {
				a += "/32"
			}
		}
		_, n, err := net.ParseCIDR(a)
		if err != nil {
			return nil, fmt.Errorf("panel.allow: %w", err)
		}
		s.allow = append(s.allow, n)
	}
	mux := http.NewServeMux()
	apiSrv.Register(mux)
	s.apiMux = apiSrv.Middleware(mux)
	return s, nil
}

// ---------------------------------------------------------------- serving

// ListenAndServe runs the panel until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	hs := &http.Server{
		Addr:              s.cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	s.startHousekeeping(ctx)

	switch s.cfg.TLS {
	case "off":
		s.log.Warn("panel is served without TLS", "listen", s.cfg.Listen)
		err = hs.Serve(ln)
	default:
		certFile, keyFile := s.cfg.TLSCert, s.cfg.TLSKey
		if s.cfg.TLS == "self-signed" {
			if certFile, keyFile, err = selfSigned(s.cfg.StateDir); err != nil {
				ln.Close()
				return fmt.Errorf("self-signed certificate: %w", err)
			}
		}
		s.certFile = certFile
		s.log.Info("panel listening", "urls", s.URLs(), "tls", s.cfg.TLS, "fingerprint_sha256", fingerprint(certFile))
		err = hs.ServeTLS(ln, certFile, keyFile)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// URLs lists the addresses the panel can be reached at, the panel domain
// (when it has a certificate) first.
func (s *Server) URLs() []string {
	var out []string
	if u := s.site().URL(); u != "" {
		out = append(out, u)
	}
	host, port, err := net.SplitHostPort(s.cfg.Listen)
	if err != nil {
		return out
	}
	scheme := "https"
	if s.cfg.TLS == "off" {
		scheme = "http"
	}
	var hosts []string
	if host == "" || host == "0.0.0.0" || host == "::" {
		for _, ip := range localIPs() {
			if ip.To4() != nil {
				hosts = append(hosts, ip.String())
			}
		}
	} else {
		hosts = []string{host}
	}
	for _, h := range hosts {
		out = append(out, scheme+"://"+net.JoinHostPort(h, port)+"/")
	}
	return out
}

func (s *Server) startHousekeeping(ctx context.Context) {
	s.hkOnce.Do(func() { go s.housekeeping(ctx) })
}

func (s *Server) housekeeping(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		_ = s.st.PurgeSessions(ctx, time.Now(), s.cfg.IdleTimeout)
		s.limiter.prune()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /assets/", s.static)
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/assets/favicon.svg", http.StatusMovedPermanently)
	})

	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.authed(s.logout))
	mux.HandleFunc("GET /api/v1/auth/me", s.authed(s.me))
	mux.HandleFunc("POST /api/v1/auth/password", s.authed(s.changePassword))
	mux.HandleFunc("POST /api/v1/auth/totp/setup", s.authed(s.totpSetup))
	mux.HandleFunc("POST /api/v1/auth/totp/enable", s.authed(s.totpEnable))
	mux.HandleFunc("POST /api/v1/auth/totp/disable", s.authed(s.totpDisable))
	mux.HandleFunc("GET /api/v1/auth/sessions", s.authed(s.sessions))
	mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.authed(s.revokeSession))
	mux.HandleFunc("POST /api/v1/auth/sessions/revoke-others", s.authed(s.revokeOthers))

	mux.HandleFunc("GET /api/v1/live", s.authed(s.live))
	mux.HandleFunc("GET /api/v1/logs", s.authed(s.logs))
	mux.HandleFunc("GET /api/v1/audit", s.authed(s.audit))
	mux.HandleFunc("GET /api/v1/system", s.authed(s.system))

	// Everything else of the admin API, behind authentication + audit.
	mux.Handle("/api/v1/", s.authed(s.audited(s.apiMux.ServeHTTP)))
	// Changes nothing and is asked for while typing: not worth an audit entry.
	mux.HandleFunc("POST /api/v1/check-rules/preview", s.authed(s.apiMux.ServeHTTP))
	// These carry the password of another server.
	mux.HandleFunc("POST /api/v1/nodes", s.authed(s.audited(s.overTLS(s.apiMux.ServeHTTP))))
	mux.HandleFunc("POST /api/v1/nodes/{id}/setup", s.authed(s.audited(s.overTLS(s.apiMux.ServeHTTP))))
	return s.securityHeaders(s.ipFilter(mux))
}

// overTLS refuses requests that came over plain HTTP (panel.tls = off). The
// panel domain is always HTTPS.
func (s *Server) overTLS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.secure && r.Context().Value(proxiedKey{}) == nil {
			writeErr(w, http.StatusBadRequest, "this panel is open over plain HTTP: open it over HTTPS before sending the password of a server")
			return
		}
		next(w, r)
	}
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; "+
			"font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		if r.RemoteAddr == "" || r.RemoteAddr == "@" {
			return "local" // admin unix socket (CLI)
		}
		return r.RemoteAddr
	}
	return host
}

func (s *Server) ipFilter(next http.Handler) http.Handler {
	if len(s.allow) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := net.ParseIP(clientIP(r))
		for _, n := range s.allow {
			if ip != nil && n.Contains(ip) {
				next.ServeHTTP(w, r)
				return
			}
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	})
}

// ---------------------------------------------------------------- static

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	b, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "panel assets missing", http.StatusInternalServerError)
		return
	}
	b = bytes.ReplaceAll(b, []byte("{{VERSION}}"), []byte(s.assets))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	sub, _ := fs.Sub(webFS, "web")
	name := strings.TrimPrefix(r.URL.Path, "/assets/")
	if name == "" || strings.Contains(name, "..") || name == "index.html" {
		http.NotFound(w, r)
		return
	}
	f, err := sub.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f.Close()
	w.Header().Set("Cache-Control", "public, max-age=604800")
	http.ServeFileFS(w, r, sub, name)
}

// assetHash fingerprints the embedded web files so browsers fetch new
// app.js/app.css after every rebuild even when the version is unchanged.
func assetHash() string {
	h := sha256.New()
	_ = fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := webFS.ReadFile(p)
		h.Write([]byte(p))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// ---------------------------------------------------------------- JSON

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------- sessions

type ctxKey struct{}

func sessionFrom(ctx context.Context) *store.Session {
	ss, _ := ctx.Value(ctxKey{}).(*store.Session)
	return ss
}

func (s *Server) currentSession(r *http.Request) (*store.Session, error) {
	c, err := r.Cookie(cookieSession)
	if err != nil || c.Value == "" {
		return nil, store.ErrNotFound
	}
	ss, err := s.st.GetSession(r.Context(), sha256Hex([]byte(c.Value)))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if now.After(ss.ExpiresAt) || now.Sub(ss.LastSeenAt) > s.cfg.IdleTimeout {
		_ = s.st.DeleteSession(r.Context(), ss.ID)
		return nil, store.ErrNotFound
	}
	if now.Sub(ss.LastSeenAt) > time.Minute {
		_ = s.st.TouchSession(r.Context(), ss.ID, now, clientIP(r))
	}
	return &ss, nil
}

// authed requires a valid session, and for state-changing requests a CSRF
// token matching the CSRF cookie plus a same-origin Origin header.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ss, err := s.currentSession(r)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.csrfOK(r) {
				writeErr(w, http.StatusForbidden, "csrf check failed, reload the page")
				return
			}
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, ss)))
	}
}

func (s *Server) csrfOK(r *http.Request) bool {
	c, err := r.Cookie(cookieCSRF)
	h := r.Header.Get(headerCSRF)
	if err != nil || c.Value == "" || h == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(h)) != 1 {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		if !strings.HasSuffix(o, "://"+r.Host) {
			return false
		}
	}
	return true
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, httpOnly bool, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: httpOnly, Secure: s.secure,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *Server) auditLog(r *http.Request, action, target, detail string, ok bool) {
	if err := s.st.AddAudit(context.WithoutCancel(r.Context()), store.AuditEntry{IP: clientIP(r), Action: action,
		Target: target, Detail: detail, OK: ok}); err != nil {
		s.log.Warn("audit log", "err", err)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	code int
	body bytes.Buffer
}

func (r *statusRecorder) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }
func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.code >= 400 && r.body.Len() < 1024 {
		r.body.Write(b[:min(len(b), 1024-r.body.Len())])
	}
	return r.ResponseWriter.Write(b)
}

// audited records every state-changing admin API call.
func (s *Server) audited(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next(w, r)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec := &statusRecorder{ResponseWriter: w, code: 200}
		next(rec, r)
		detail := redactSecrets(body)
		if len(detail) > 2000 {
			detail = detail[:2000] + "…"
		}
		if rec.code >= 400 {
			var e struct{ Error string }
			if json.Unmarshal(rec.body.Bytes(), &e) == nil && e.Error != "" {
				detail = strings.TrimSpace(detail + " → " + e.Error)
			}
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		s.auditLog(r, r.Method+" "+path, path, detail, rec.code < 400)
	}
}

// redactSecrets hides credentials (alert channel tokens, SMTP passwords...)
// before a request body is written to the audit log.
func redactSecrets(body []byte) string {
	var v any
	if len(body) == 0 {
		return ""
	}
	if json.Unmarshal(body, &v) != nil {
		return fmt.Sprintf("(%d bytes, not JSON)", len(body)) // may hold a password
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && (strings.ToLower(k) == "nginx_config" || strings.ToLower(k) == "content") {
					// Long, and a configuration or an edited file may hold credentials.
					t[k] = fmt.Sprintf("(%d lines)", strings.Count(s, "\n")+1)
					continue
				}
				switch strings.ToLower(k) {
				case "password", "bot_token", "secret", "token", "new", "current":
					if val != nil && val != "" { // also when it is not a string
						t[k] = "***"
						continue
					}
				}
				t[k] = walk(val)
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return x
	}
	b, err := json.Marshal(walk(v))
	if err != nil {
		return ""
	}
	return string(b)
}

// ---------------------------------------------------------------- login

type loginLimiter struct {
	mu sync.Mutex
	m  map[string]*loginState
}

type loginState struct {
	fails       int
	first       time.Time
	lockedUntil time.Time
}

const (
	maxFails    = 5
	failWindow  = 15 * time.Minute
	lockoutTime = 15 * time.Minute
)

func newLoginLimiter() *loginLimiter { return &loginLimiter{m: map[string]*loginState{}} }

func (l *loginLimiter) blocked(ip string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st := l.m[ip]; st != nil && time.Now().Before(st.lockedUntil) {
		return time.Until(st.lockedUntil)
	}
	return 0
}

func (l *loginLimiter) fail(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	st := l.m[ip]
	if st == nil || now.Sub(st.first) > failWindow {
		st = &loginState{first: now}
		l.m[ip] = st
	}
	st.fails++
	if st.fails >= maxFails {
		st.lockedUntil = now.Add(lockoutTime)
		st.fails, st.first = 0, now
		return true
	}
	return false
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	delete(l.m, ip)
	l.mu.Unlock()
}

func (l *loginLimiter) prune() {
	l.mu.Lock()
	now := time.Now()
	for ip, st := range l.m {
		if now.After(st.lockedUntil) && now.Sub(st.first) > failWindow {
			delete(l.m, ip)
		}
	}
	l.mu.Unlock()
}

// dummyHash keeps the timing of unknown-user logins equal to real ones.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("livemirror-timing"), bcrypt.DefaultCost)

func (s *Server) credentials(ctx context.Context) (user, hash, totp string, err error) {
	user, _, err = s.st.GetSetting(ctx, keyUser)
	if err != nil {
		return
	}
	hash, _, err = s.st.GetSetting(ctx, keyPassword)
	if err != nil {
		return
	}
	totp, _, err = s.st.GetSetting(ctx, keyTOTP)
	return
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if d := s.limiter.blocked(ip); d > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed logins, try again in %d minutes", int(d.Minutes())+1))
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	user, hash, totpSecret, err := s.credentials(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if hash == "" {
		writeErr(w, http.StatusServiceUnavailable, "panel admin is not configured: run `sudo livemirror panel passwd` on the server")
		return
	}
	userOK := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Username)), []byte(user)) == 1
	h := []byte(hash)
	if !userOK {
		h = dummyHash
	}
	passOK := bcrypt.CompareHashAndPassword(h, []byte(in.Password)) == nil && userOK
	// needCode is only revealed once the password was right, so the response
	// never tells a guesser whether two-factor login is on.
	needCode := passOK && totpSecret != ""
	if needCode {
		if strings.TrimSpace(in.Code) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "two-factor code required", "totp_required": true})
			return
		}
		step, ok := verifyTOTP(totpSecret, in.Code, time.Now())
		if !ok || step <= s.lastTOTP.Load() {
			passOK = false
		} else {
			s.lastTOTP.Store(step)
		}
	}
	if !passOK {
		locked := s.limiter.fail(ip)
		s.auditLog(r, "login", in.Username, "invalid credentials", false)
		s.log.Warn("panel login failed", "ip", ip, "user", in.Username, "locked", locked)
		msg := "invalid username, password or code"
		if locked {
			msg = "too many failed logins, try again in 15 minutes"
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": msg, "totp_required": needCode})
		return
	}
	s.limiter.reset(ip)

	token := randomToken(32)
	now := time.Now()
	ss := store.Session{ID: sha256Hex([]byte(token)), CreatedAt: now, LastSeenAt: now,
		ExpiresAt: now.Add(s.cfg.SessionTTL), IP: ip, UserAgent: truncate(r.UserAgent(), 300)}
	if err := s.st.CreateSession(r.Context(), ss); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.setCookie(w, cookieSession, token, true, int(s.cfg.SessionTTL.Seconds()))
	s.setCookie(w, cookieCSRF, randomToken(24), false, int(s.cfg.SessionTTL.Seconds()))
	s.auditLog(r, "login", user, "", true)
	s.log.Info("panel login", "ip", ip, "user", user)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if ss := sessionFrom(r.Context()); ss != nil {
		_ = s.st.DeleteSession(r.Context(), ss.ID)
	}
	s.setCookie(w, cookieSession, "", true, -1)
	s.setCookie(w, cookieCSRF, "", false, -1)
	s.auditLog(r, "logout", "", "", true)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	user, _, totp, _ := s.credentials(r.Context())
	ss := sessionFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "totp_enabled": totp != "", "version": s.version, "node": s.api.NodeInfo(),
		"session": map[string]any{"id": ss.ID[:12], "expires_at": ss.ExpiresAt, "created_at": ss.CreatedAt}})
}

func (s *Server) checkPassword(ctx context.Context, password string) bool {
	_, hash, _, err := s.credentials(ctx)
	return err == nil && hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !s.checkPassword(r.Context(), in.Current) {
		s.auditLog(r, "password change", "", "wrong current password", false)
		writeErr(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if err := s.setPassword(r.Context(), "", in.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	n, _ := s.st.DeleteSessions(r.Context(), sessionFrom(r.Context()).ID)
	s.auditLog(r, "password change", "", fmt.Sprintf("%d other sessions revoked", n), true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked_sessions": n})
}

// setPassword validates and stores the admin password (and username if set).
func (s *Server) setPassword(ctx context.Context, user, password string) error {
	if len([]rune(password)) < MinPasswordLen {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLen)
	}
	if len(password) > 72 {
		return errors.New("password must be at most 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	if user != "" {
		if err := s.st.SetSetting(ctx, keyUser, user); err != nil {
			return err
		}
	}
	return s.st.SetSetting(ctx, keyPassword, string(hash))
}

// ---------------------------------------------------------------- TOTP

func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request) {
	user, _, _, _ := s.credentials(r.Context())
	secret := newTOTPSecret()
	if err := s.st.SetSetting(r.Context(), keyTOTPPending, secret); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	host, _ := os.Hostname()
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret,
		"uri": totpURI(secret, user+"@"+host, "LiveMirror")})
}

func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	pending, ok, _ := s.st.GetSetting(r.Context(), keyTOTPPending)
	if !ok {
		writeErr(w, http.StatusBadRequest, "start the setup first")
		return
	}
	step, valid := verifyTOTP(pending, in.Code, time.Now())
	if !valid {
		writeErr(w, http.StatusBadRequest, "the code is not valid; check the time on your phone")
		return
	}
	s.lastTOTP.Store(step)
	_ = s.st.SetSetting(r.Context(), keyTOTP, pending)
	_ = s.st.DeleteSetting(r.Context(), keyTOTPPending)
	s.auditLog(r, "2fa enabled", "", "", true)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !s.checkPassword(r.Context(), in.Password) {
		s.auditLog(r, "2fa disable", "", "wrong password", false)
		writeErr(w, http.StatusForbidden, "password is wrong")
		return
	}
	_ = s.st.DeleteSetting(r.Context(), keyTOTP)
	s.auditLog(r, "2fa disabled", "", "", true)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- sessions API

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListSessions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	cur := sessionFrom(r.Context()).ID
	type view struct {
		store.Session
		Current bool `json:"current"`
	}
	out := make([]view, 0, len(list))
	for _, ss := range list {
		v := view{Session: ss, Current: ss.ID == cur}
		v.ID = ss.ID[:16] // never expose the full lookup key
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) {
	prefix := r.PathValue("id")
	list, _ := s.st.ListSessions(r.Context())
	for _, ss := range list {
		if len(prefix) == 16 && strings.HasPrefix(ss.ID, prefix) {
			_ = s.st.DeleteSession(r.Context(), ss.ID)
			s.auditLog(r, "session revoked", prefix, ss.IP, true)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	writeErr(w, http.StatusNotFound, "session not found")
}

func (s *Server) revokeOthers(w http.ResponseWriter, r *http.Request) {
	n, err := s.st.DeleteSessions(r.Context(), sessionFrom(r.Context()).ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.auditLog(r, "sessions revoked", "", fmt.Sprintf("%d sessions", n), true)
	writeJSON(w, http.StatusOK, map[string]int64{"revoked": n})
}

// ---------------------------------------------------------------- live data

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	counts, err := s.st.JobCounts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"time":           time.Now(),
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
		"active":         s.q.Active(),
		"counters":       s.q.Counters().Snapshot(),
		"jobs":           counts,
		"alerts_firing":  s.firingAlerts(),
	})
}

func (s *Server) firingAlerts() int {
	if s.cfg.Alerts == nil {
		return 0
	}
	return s.cfg.Alerts.FiringCount()
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(q.Get("level"))); err != nil {
		lvl = slog.LevelInfo
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	writeJSON(w, http.StatusOK, s.ring.Query(lvl, q.Get("q"), limit))
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	list, total, err := s.st.ListAudit(r.Context(), limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "entries": list})
}

func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	host, _ := os.Hostname()
	info := map[string]any{
		"version":        s.version,
		"go":             runtime.Version(),
		"hostname":       host,
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
		"panel_urls":     s.URLs(),
		"panel_tls":      s.cfg.TLS,
		"goroutines":     runtime.NumGoroutine(),
	}
	if s.certFile != "" {
		info["panel_cert_sha256"] = fingerprint(s.certFile)
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	info["memory_bytes"] = ms.Sys
	for k, v := range s.cfg.Info {
		info[k] = v
	}
	writeJSON(w, http.StatusOK, info)
}

// ---------------------------------------------------------------- CLI routes

// RegisterAdmin adds the routes the CLI uses over the local admin socket
// (root only): set the admin account, disable 2FA, revoke sessions.
func (s *Server) RegisterAdmin(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/panel/status", func(w http.ResponseWriter, r *http.Request) {
		user, hash, totp, _ := s.credentials(r.Context())
		sessions, _ := s.st.ListSessions(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"configured": hash != "", "user": user, "totp_enabled": totp != "",
			"urls": s.URLs(), "tls": s.cfg.TLS, "sessions": len(sessions), "cert_sha256": fingerprint(s.certFile),
			"domain": s.site().Domain})
	})
	mux.HandleFunc("POST /api/v1/panel/admin", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := decode(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid request")
			return
		}
		in.Username = strings.TrimSpace(in.Username)
		if in.Username == "" {
			in.Username, _, _ = s.st.GetSetting(r.Context(), keyUser)
		}
		if in.Username == "" {
			in.Username = "admin"
		}
		if len(in.Username) > 64 || strings.ContainsAny(in.Username, " \t\r\n") {
			writeErr(w, http.StatusBadRequest, "invalid username")
			return
		}
		if err := s.setPassword(r.Context(), in.Username, in.Password); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		n, _ := s.st.DeleteSessions(r.Context(), "")
		s.auditLog(r, "admin credentials set (cli)", in.Username, fmt.Sprintf("%d sessions revoked", n), true)
		writeJSON(w, http.StatusOK, map[string]any{"user": in.Username, "revoked_sessions": n})
	})
	mux.HandleFunc("POST /api/v1/panel/totp/disable", func(w http.ResponseWriter, r *http.Request) {
		_ = s.st.DeleteSetting(r.Context(), keyTOTP)
		s.auditLog(r, "2fa disabled (cli)", "", "", true)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/panel/sessions/revoke", func(w http.ResponseWriter, r *http.Request) {
		n, _ := s.st.DeleteSessions(r.Context(), "")
		s.auditLog(r, "sessions revoked (cli)", "", fmt.Sprintf("%d sessions", n), true)
		writeJSON(w, http.StatusOK, map[string]int64{"revoked": n})
	})
}
