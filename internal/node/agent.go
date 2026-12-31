package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/certs"
	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/originauth"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

const (
	identityKey = "node.identity" // settings key: this server is a node
	stateKey    = "node.state"

	importedCerts = "/etc/letsencrypt/livemirror-node"
	helperDir     = "/usr/local/libexec/livemirror/"

	headerMirror = "X-LiveMirror-Mirror"
	headerFile   = "X-LiveMirror-File"
	trailerSum   = "X-LiveMirror-SHA256"
)

// Host applies a configuration to this server (implemented by the admin API,
// which serialises it with every other change).
type Host interface {
	// ApplyMirrors makes mirrors the complete configuration: nginx first,
	// then the database.
	ApplyMirrors(ctx context.Context, mirrors []model.Mirror) error
	// ApplyCheckRules makes rules the complete set of check rules.
	ApplyCheckRules(ctx context.Context, rules []model.CheckRule) error
	// Rerender generates the nginx configuration again and reloads nginx.
	Rerender(ctx context.Context) error
}

// AgentDeps is what the agent of a node works with.
type AgentDeps struct {
	Store    *store.Store
	Queue    *queue.Manager
	Tokens   *originauth.Manager // nil when origin authentication is off
	Alerts   *alerts.Engine
	Nginx    nginxconf.Settings
	Certs    certs.Helper
	Version  string
	PanelURL func() string
	Log      *slog.Logger

	// For tests; empty uses the real ones.
	RootHelper   []string
	UpdateHelper []string
	CertDir      string
}

// Agent is the node's end of the channel. On a server that is not a node it
// does nothing.
type Agent struct {
	AgentDeps
	Host Host // set before Start

	started time.Time
	applyMu sync.Mutex // one configuration change at a time

	mu      sync.RWMutex
	id      *identity
	cert    *tls.Certificate
	state   agentState
	pending *pendingKey
	ctx     context.Context
	stop    context.CancelFunc
}

type identity struct {
	JoinRequest
	Key      string    `json:"key"`
	JoinedAt time.Time `json:"joined_at"`
}

type agentState struct {
	Revision  string    `json:"revision"`
	AppliedAt time.Time `json:"applied_at,omitzero"`
	Primary   string    `json:"primary,omitempty"`
	PanelURL  string    `json:"panel_url,omitempty"`
	Name      string    `json:"name,omitempty"`
	// Version applied it. Another one may understand more of the
	// configuration, so it asks for it again (see serveStatus).
	Version string `json:"version,omitempty"`
}

type pendingKey struct {
	key []byte
	at  time.Time
}

// Membership describes this server's role for its own panel and CLI.
type Membership struct {
	Managed   bool      `json:"managed"`
	ID        string    `json:"id,omitempty"`
	Name      string    `json:"name,omitempty"`
	Primary   string    `json:"primary,omitempty"`
	PrimaryIP string    `json:"primary_ip,omitempty"`
	PanelURL  string    `json:"panel_url,omitempty"`
	Port      int       `json:"port,omitempty"`
	JoinedAt  time.Time `json:"joined_at,omitzero"`
	AppliedAt time.Time `json:"applied_at,omitzero"`
	NotAfter  time.Time `json:"channel_not_after,omitzero"`
}

func NewAgent(ctx context.Context, d AgentDeps) (*Agent, error) {
	if len(d.RootHelper) == 0 {
		d.RootHelper = []string{"sudo", "-n", helperDir + "livemirror-root"}
	}
	if len(d.UpdateHelper) == 0 {
		d.UpdateHelper = []string{"sudo", "-n", helperDir + "livemirror-node-update"}
	}
	if d.CertDir == "" {
		d.CertDir = importedCerts
	}
	a := &Agent{AgentDeps: d, started: time.Now()}
	raw, ok, err := d.Store.GetSetting(ctx, identityKey)
	if err != nil || !ok {
		return a, err
	}
	var id identity
	if err := json.Unmarshal([]byte(raw), &id); err != nil {
		return nil, fmt.Errorf("stored node identity: %w", err)
	}
	pair, err := tls.X509KeyPair([]byte(id.Cert), []byte(id.Key))
	if err != nil {
		return nil, fmt.Errorf("stored node identity: %w", err)
	}
	a.id, a.cert = &id, &pair
	if raw, ok, _ := d.Store.GetSetting(ctx, stateKey); ok {
		_ = json.Unmarshal([]byte(raw), &a.state)
	}
	if d.Tokens != nil {
		d.Tokens.SetExternal(true)
	}
	return a, nil
}

// Managed reports whether another server configures this one.
func (a *Agent) Managed() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.id != nil
}

// PrimaryIP is the address of the primary server ("" when there is none).
func (a *Agent) PrimaryIP() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.id == nil {
		return ""
	}
	return a.id.PrimaryIP
}

func (a *Agent) Membership() Membership {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.id == nil {
		return Membership{}
	}
	m := Membership{Managed: true, ID: a.id.ID, Name: a.id.Name, Primary: a.id.Primary, PrimaryIP: a.id.PrimaryIP,
		Port: a.id.Port, JoinedAt: a.id.JoinedAt, AppliedAt: a.state.AppliedAt, PanelURL: a.state.PanelURL,
		NotAfter: a.cert.Leaf.NotAfter}
	if a.state.Name != "" {
		m.Name = a.state.Name
	}
	if a.state.Primary != "" {
		m.Primary = a.state.Primary
	}
	return m
}

// Start serves the channel while this server is a node, until ctx ends.
func (a *Agent) Start(ctx context.Context) error {
	a.mu.Lock()
	a.ctx = ctx
	a.mu.Unlock()
	return a.listen()
}

func (a *Agent) listen() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.id == nil || a.ctx == nil {
		return nil
	}
	if a.stop != nil {
		a.stop()
	}
	cfg, err := serverTLS([]byte(a.id.CA), func() *tls.Certificate {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.cert
	})
	if err != nil {
		return err
	}
	ln, err := listenRetry(net.JoinHostPort("", strconv.Itoa(a.id.Port)))
	if err != nil {
		return fmt.Errorf("node channel: %w", err)
	}
	ln = &limitListener{Listener: ln, slots: make(chan struct{}, maxConns)}
	ctx, stop := context.WithCancel(a.ctx)
	a.stop = stop
	hs := &http.Server{Handler: a.routes(), TLSConfig: cfg, ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
		// Port scans fail the handshake all the time: not worth a log line.
		ErrorLog: slog.NewLogLogger(a.Log.Handler(), slog.LevelDebug)}
	go func() {
		<-ctx.Done()
		ln.Close() // the port is free again at once
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
		_ = hs.Close()
	}()
	go func() {
		if err := hs.ServeTLS(ln, "", ""); ctx.Err() == nil && !errors.Is(err, http.ErrServerClosed) {
			a.Log.Error("node channel stopped", "err", err)
		}
	}()
	a.Log.Info("this server is a node, channel listening", "node", a.id.ID, "primary", a.id.Primary, "port", a.id.Port)
	return nil
}

// maxConns keeps strangers from using up the file descriptors of the daemon,
// which serves the mirrors too. The primary needs a handful.
const maxConns = 256

type limitListener struct {
	net.Listener
	slots chan struct{}
}

// Accept closes connections above the limit at once instead of queueing them.
func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &limitedConn{Conn: c, release: sync.OnceFunc(func() { <-l.slots })}, nil
		default:
			c.Close()
		}
	}
}

type limitedConn struct {
	net.Conn
	release func()
}

func (c *limitedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// listenRetry gives a listener that is just being closed time to go away.
func listenRetry(addr string) (ln net.Listener, err error) {
	for range 20 {
		if ln, err = net.Listen("tcp", addr); err == nil {
			return ln, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}

// ------------------------------------------------------------------ joining

// Request makes the key of a new identity and returns the certificate
// request for it. The key stays in memory until Join.
func (a *Agent) Request() ([]byte, error) {
	csr, key, err := newRequest()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.pending = &pendingKey{key: key, at: time.Now()}
	a.mu.Unlock()
	return csr, nil
}

// Join turns this server into a node with the certificate the primary issued
// for the last Request.
func (a *Agent) Join(ctx context.Context, in JoinRequest) error {
	if !idRe.MatchString(in.ID) || net.ParseIP(in.PrimaryIP) == nil || in.Port < 1 || in.Port > 65535 {
		return errors.New("invalid join request")
	}
	pair, key, err := a.pendingPair(in)
	if err != nil {
		return err
	}
	id := &identity{JoinRequest: in, Key: string(key), JoinedAt: time.Now().UTC().Round(time.Second)}
	if err := a.saveIdentity(ctx, id); err != nil {
		return err
	}
	_ = a.Store.DeleteSetting(ctx, stateKey)
	a.mu.Lock()
	a.id, a.cert, a.state, a.pending = id, &pair, agentState{}, nil
	a.mu.Unlock()
	if a.Tokens != nil {
		a.Tokens.SetExternal(true)
	}
	a.Log.Info("joined as a node", "node", in.ID, "primary", in.Primary, "primary_ip", in.PrimaryIP)
	return a.listen()
}

func (a *Agent) pendingPair(in JoinRequest) (tls.Certificate, []byte, error) {
	a.mu.RLock()
	p := a.pending
	a.mu.RUnlock()
	if p == nil || time.Since(p.at) > time.Hour {
		return tls.Certificate{}, nil, errors.New("no certificate request is waiting for an answer")
	}
	pair, err := checkNodeCert([]byte(in.CA), []byte(in.Cert), p.key, in.ID)
	if err != nil {
		return pair, nil, fmt.Errorf("certificate of the primary server: %w", err)
	}
	return pair, p.key, nil
}

func (a *Agent) saveIdentity(ctx context.Context, id *identity) error {
	b, err := json.Marshal(id)
	if err != nil {
		return err
	}
	return a.Store.SetSetting(ctx, identityKey, string(b))
}

// Leave makes this an independent server again. Mirrors, files and
// certificates stay as they are.
func (a *Agent) Leave(ctx context.Context) error {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	if !a.Managed() {
		return errors.New("this server is not a node")
	}
	if err := errors.Join(a.Store.DeleteSetting(ctx, identityKey), a.Store.DeleteSetting(ctx, stateKey)); err != nil {
		return err
	}
	a.mu.Lock()
	old := a.id
	a.id, a.state = nil, agentState{}
	if a.stop != nil {
		// Let the answer to the primary out first.
		time.AfterFunc(time.Second, a.stop)
		a.stop = nil
	}
	a.mu.Unlock()
	if a.Tokens != nil {
		a.Tokens.SetExternal(false)
	}
	a.Log.Info("no longer a node", "node", old.ID, "primary", old.Primary)
	return a.moveChallenges(ctx, old.PrimaryIP, "")
}

// moveChallenges applies the mirrors again after the address of the primary
// server changed ("" = there is none any more).
func (a *Agent) moveChallenges(ctx context.Context, from, to string) error {
	list, err := a.Store.ListMirrors(ctx)
	if err != nil {
		return err
	}
	before, after := a.Nginx, a.Nginx
	before.AcmeUpstream = func() string { return from }
	after.AcmeUpstream = func() string { return to }
	for i := range list {
		m := &list[i]
		if m.NginxConf == "" {
			continue
		}
		was, err := nginxconf.Render(before, *m)
		if err != nil {
			return err
		}
		if m.NginxConf, err = a.Nginx.MoveChallenges(m.NginxConf, from, to); err != nil {
			return err
		}
		if m.NginxConfBase == nginxconf.Fingerprint(was) {
			now, err := nginxconf.Render(after, *m)
			if err != nil {
				return err
			}
			m.NginxConfBase = nginxconf.Fingerprint(now)
		}
	}
	return a.Host.ApplyMirrors(ctx, list)
}

// ------------------------------------------------------------------ channel

func (a *Agent) routes() http.Handler {
	mux := http.NewServeMux()
	small := func(h func(*http.Request) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
			// A change goes on when the connection breaks half way.
			out, err := h(r.WithContext(context.WithoutCancel(r.Context())))
			reply(w, out, err)
		}
	}
	mux.HandleFunc("GET /v1/status", small(a.serveStatus))
	mux.HandleFunc("PUT /v1/certificates/{id}", small(a.serveCertificate))
	mux.HandleFunc("PUT /v1/state", small(a.serveState))
	mux.HandleFunc("PUT /v1/tokens", small(a.serveTokens))
	mux.HandleFunc("POST /v1/files/missing", small(a.serveMissing))
	mux.HandleFunc("PUT /v1/files", a.serveFile)
	mux.HandleFunc("POST /v1/update", small(a.serveUpdate))
	mux.HandleFunc("POST /v1/identity/request", small(func(*http.Request) (any, error) {
		csr, err := a.Request()
		return csrAnswer{CSR: string(csr)}, err
	}))
	mux.HandleFunc("PUT /v1/identity", small(a.serveIdentity))
	mux.HandleFunc("POST /v1/detach", small(func(r *http.Request) (any, error) { return nil, a.Leave(r.Context()) }))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				a.Log.Error("node channel panic", "panic", v, "path", r.URL.Path)
				reply(w, nil, errors.New("internal error"))
			}
		}()
		if !a.Managed() {
			reply(w, nil, &channelError{Status: http.StatusGone, Msg: "this server is no longer a node"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type csrAnswer struct {
	CSR string `json:"csr"`
}

// channelError is an error with its HTTP status, on both ends of the channel.
type channelError struct {
	Status int    `json:"-"`
	Msg    string `json:"error"`
	Detail string `json:"detail,omitempty"`
}

func (e *channelError) Error() string {
	if e.Detail != "" {
		return e.Msg + "\n" + e.Detail
	}
	return e.Msg
}

func reply(w http.ResponseWriter, v any, err error) {
	code := http.StatusOK
	if err != nil {
		var ce *channelError
		if !errors.As(err, &ce) {
			ce = &channelError{Status: http.StatusUnprocessableEntity, Msg: err.Error()}
			var ae *nginxconf.ApplyError
			if errors.As(err, &ae) {
				ce.Msg, ce.Detail = "nginx "+ae.Stage+" failed on the node, its previous configuration was restored", ae.Output
			}
		}
		code, v = ce.Status, ce
	} else if v == nil {
		v = map[string]bool{"ok": true}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeBody ignores unknown fields: the primary may be newer.
func decodeBody(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return &channelError{Status: http.StatusBadRequest, Msg: "invalid request: " + err.Error()}
	}
	return nil
}

func (a *Agent) serveStatus(r *http.Request) (any, error) {
	ctx := r.Context()
	if a.applyMu.TryLock() { // otherwise a change is being applied right now
		a.followPrimary(r, true)
		a.applyMu.Unlock()
	}
	mirrors, err := a.Store.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := a.Store.Stats(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	s := Status{Revision: a.state.Revision, AppliedAt: a.state.AppliedAt, Channel: a.cert.Leaf.NotAfter}
	if a.state.Version != a.Version {
		s.Revision = ""
	}
	if a.id != nil {
		s.ID = a.id.ID
	}
	a.mu.RUnlock()
	s.Version, s.Now, s.Uptime = a.Version, time.Now(), int64(time.Since(a.started).Seconds())
	s.Certs, s.Mirrors, s.Alerts, s.Jobs = map[string]Cert{}, []MirrorInfo{}, []Alert{}, map[string]int{}
	var dirs []string
	for _, m := range mirrors {
		info := MirrorInfo{ID: m.ID, Domains: m.Domains, Enabled: m.Enabled}
		if st := stats[m.ID]; st != nil {
			info.Files, info.Bytes = int(st.Files), st.FilesBytes
			for k, n := range st.Jobs {
				s.Jobs[string(k)] += int(n)
			}
		}
		s.Mirrors = append(s.Mirrors, info)
		dirs = append(dirs, m.Root)
		if c, ok := a.certInPlace(m.ID); ok {
			s.Certs[m.ID] = c
		}
		if a.Tokens != nil && m.OriginAuth != nil {
			if t := a.Tokens.Status(m.ID); t.HasToken {
				if s.Tokens == nil {
					s.Tokens = map[string]time.Time{}
				}
				s.Tokens[m.ID] = t.ExpiresAt
			}
		}
	}
	s.System = readSystem(append(dirs, "/"))
	s.Update = updateUnit(ctx)
	s.Active = len(a.Queue.Active())
	if list, err := a.Store.Traffic(ctx, "", time.Now().Format("2006-01-02")); err == nil {
		for _, t := range list {
			s.Today.Hits += t.Hits
			s.Today.Misses += t.Misses
			s.Today.HitBytes += t.HitBytes
			s.Today.MissBytes += t.MissBytes
		}
	}
	if a.Alerts != nil {
		for _, al := range a.Alerts.Firing() {
			s.Alerts = append(s.Alerts, Alert{Rule: al.Rule, Subject: al.Subject, Severity: al.Severity,
				Title: al.Title, Message: al.Message, Since: al.StartedAt})
		}
	}
	if a.PanelURL != nil {
		s.PanelURL = a.PanelURL()
	}
	return s, nil
}

func (a *Agent) certPath(mirrorID string) string {
	return filepath.Join(a.CertDir, mirrorID, "fullchain.pem")
}

func (a *Agent) certInPlace(mirrorID string) (Cert, bool) {
	b, err := os.ReadFile(a.certPath(mirrorID))
	if err != nil {
		return Cert{}, false
	}
	t, err := certs.FileExpiry(a.certPath(mirrorID))
	return Cert{SHA256: Certificate{FullChain: string(b)}.SHA256(), NotAfter: t}, err == nil
}

var mirrorIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)

func (a *Agent) serveCertificate(r *http.Request) (any, error) {
	var in Certificate
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	if !mirrorIDRe.MatchString(id) {
		return nil, errors.New("invalid mirror id")
	}
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	old, _ := a.certInPlace(id)
	if err := runHelper(r.Context(), a.Certs, []byte(in.FullChain+in.Key), "import", id); err != nil {
		return nil, fmt.Errorf("store the certificate of %s: %w", id, err)
	}
	now, ok := a.certInPlace(id)
	if !ok || now.SHA256 != in.SHA256() {
		return nil, fmt.Errorf("the certificate of %s did not arrive intact", id)
	}
	if old.SHA256 != "" && old.SHA256 != now.SHA256 {
		// A renewal: nginx reads the files again.
		if err := a.Host.Rerender(r.Context()); err != nil {
			return nil, err
		}
	}
	a.Log.Info("certificate received", "mirror", id, "not_after", now.NotAfter)
	return now, nil
}

// runHelper runs a root helper with input on stdin. Its output is only used
// for the error: it never contains the input.
func runHelper(ctx context.Context, argv []string, input []byte, args ...string) error {
	if len(argv) == 0 {
		return errors.New("the helper is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], args...)...)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if text := strings.TrimSpace(string(out)); text != "" {
			return errors.New(text)
		}
	}
	return err
}

func (a *Agent) serveState(r *http.Request) (any, error) {
	var in Desired
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	a.followPrimary(r, false)
	list, err := a.localMirrors(r.Context(), in)
	if err != nil {
		return nil, err
	}
	before, err := a.Store.ListMirrors(r.Context())
	if err != nil {
		return nil, err
	}
	if err := a.Host.ApplyMirrors(r.Context(), list); err != nil {
		return nil, err
	}
	rules, err := model.NormalizeCheckRules(in.CheckRules)
	if err != nil {
		return nil, fmt.Errorf("check rules: %w", err)
	}
	if err := a.Host.ApplyCheckRules(r.Context(), rules); err != nil {
		return nil, fmt.Errorf("check rules: %w", err)
	}
	for _, old := range before {
		if _, ok := a.certInPlace(old.ID); ok && !hasMirror(list, old.ID) {
			if err := runHelper(r.Context(), a.Certs, nil, "remove", old.ID); err != nil {
				a.Log.Warn("remove the certificate of a deleted mirror", "mirror", old.ID, "err", err)
			}
		}
	}
	st := agentState{Revision: in.Revision, AppliedAt: time.Now().UTC().Round(time.Second),
		Primary: in.Primary, PanelURL: in.PanelURL, Name: in.Name, Version: a.Version}
	b, _ := json.Marshal(st)
	if err := a.Store.SetSetting(r.Context(), stateKey, string(b)); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.state = st
	a.mu.Unlock()
	a.Log.Info("configuration of the primary server applied", "mirrors", len(list), "revision", short(in.Revision))
	return map[string]string{"revision": in.Revision}, nil
}

func short(revision string) string { return revision[:min(12, len(revision))] }

func hasMirror(list []model.Mirror, id string) bool {
	for _, m := range list {
		if m.ID == id {
			return true
		}
	}
	return false
}

// followPrimary notes a new address of the primary server. The connection is
// authenticated, so its source address can be trusted.
// With apply the configuration in place is adapted.
func (a *Agent) followPrimary(r *http.Request, apply bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip, old := net.ParseIP(host), a.PrimaryIP()
	if err != nil || ip == nil || old == "" || ip.String() == old {
		return
	}
	a.mu.Lock()
	next := *a.id
	next.PrimaryIP = ip.String()
	a.id = &next
	a.mu.Unlock()
	if err := a.saveIdentity(r.Context(), &next); err != nil {
		a.Log.Warn("store the address of the primary server", "err", err)
	}
	a.Log.Info("the primary server has a new address", "ip", next.PrimaryIP)
	if !apply {
		return
	}
	if err := a.moveChallenges(r.Context(), old, next.PrimaryIP); err != nil {
		a.Log.Error("apply the new address of the primary server", "err", err)
	}
}

// localMirrors turns the primary's mirrors into mirrors of this server: own
// certificate files, storage directories and system paths.
func (a *Agent) localMirrors(ctx context.Context, in Desired) ([]model.Mirror, error) {
	out := make([]model.Mirror, 0, len(in.Mirrors))
	for _, ms := range in.Mirrors {
		from := ms.Mirror
		m := ms.Mirror
		m.OriginAuthSecret, m.TLSCert, m.TLSKey, m.NginxConf, m.NginxConfBase, m.CustomNginx = "", "", "", "", "", false
		if ms.CertSHA256 != "" {
			if c, ok := a.certInPlace(m.ID); !ok || c.SHA256 != ms.CertSHA256 {
				return nil, fmt.Errorf("the certificate of mirror %s is not on this node yet", m.ID)
			}
			m.TLSCert = a.certPath(m.ID)
			m.TLSKey = filepath.Join(filepath.Dir(m.TLSCert), "privkey.pem")
		}
		if in.DataDir != "" {
			m.Root = filepath.Join(in.DataDir, m.ID)
		}
		if err := m.Normalize(); err != nil {
			return nil, fmt.Errorf("mirror %s: %w", m.ID, err)
		}
		if ms.NginxConf != "" {
			text, err := a.Nginx.Translate(ms.NginxConf, in.Paths, from, m)
			if err != nil {
				return nil, err
			}
			if _, err := nginxconf.ValidateCustom(a.Nginx, m, text); err != nil {
				return nil, fmt.Errorf("custom nginx configuration of mirror %s: %w", m.ID, err)
			}
			if !ms.NginxOutdated {
				gen, err := nginxconf.Render(a.Nginx, m)
				if err != nil {
					return nil, err
				}
				m.NginxConfBase = nginxconf.Fingerprint(gen)
			}
			m.NginxConf, m.CustomNginx = text, true
		}
		if err := a.ensureRoot(ctx, m.Root); err != nil {
			return nil, fmt.Errorf("storage directory of mirror %s: %w", m.ID, err)
		}
		out = append(out, m)
	}
	return out, nil
}

// ensureRoot creates the storage directory of a mirror when it is missing or
// not ours yet.
func (a *Agent) ensureRoot(ctx context.Context, root string) error {
	if f, err := os.CreateTemp(root, ".lm-probe-*"); err == nil {
		f.Close()
		return os.Remove(f.Name())
	}
	return runHelper(ctx, a.RootHelper, nil, "create", root)
}

func (a *Agent) serveTokens(r *http.Request) (any, error) {
	var in map[string]Token
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	if a.Tokens == nil {
		return nil, errors.New("origin authentication is disabled on the node")
	}
	for id, t := range in {
		if err := a.Tokens.Push(id, t.Value, t.ExpiresAt); err != nil {
			return nil, fmt.Errorf("origin token of %s: %w", id, err)
		}
	}
	return nil, nil
}

type updateRequest struct {
	Version string `json:"version"`
}

func (a *Agent) serveUpdate(r *http.Request) (any, error) {
	var in updateRequest
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	if !releaseRe.MatchString(in.Version) {
		return nil, errors.New("only official releases can be installed")
	}
	a.Log.Info("update requested by the primary server", "version", in.Version)
	return nil, runHelper(r.Context(), a.UpdateHelper, nil, in.Version)
}

// updateUnit tells how the unit of livemirror-node-update is doing.
func updateUnit(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", "show", "-p", "ActiveState", "--value", "livemirror-node-update.service").Output()
	switch strings.TrimSpace(string(out)) {
	case "active", "activating", "deactivating":
		return "running"
	case "failed":
		return "failed"
	}
	return ""
}

type identityRequest struct {
	Cert string `json:"cert"`
}

// serveIdentity replaces the certificate of the channel (see Request).
func (a *Agent) serveIdentity(r *http.Request) (any, error) {
	var in identityRequest
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	a.mu.RLock()
	next := *a.id
	a.mu.RUnlock()
	next.Cert = in.Cert
	pair, key, err := a.pendingPair(next.JoinRequest)
	if err != nil {
		return nil, err
	}
	next.Key = string(key)
	if err := a.saveIdentity(r.Context(), &next); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.id, a.cert, a.pending = &next, &pair, nil
	a.mu.Unlock()
	a.Log.Info("channel certificate renewed", "not_after", pair.Leaf.NotAfter)
	return nil, nil
}

// ------------------------------------------------------------------ files

type missingRequest struct {
	Mirror string     `json:"mirror"`
	Files  []FileInfo `json:"files"`
}

type missingAnswer struct {
	Want []int `json:"want"`
}

// serveMissing answers which of the offered files this node lacks, by index.
func (a *Agent) serveMissing(r *http.Request) (any, error) {
	var in missingRequest
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	out := missingAnswer{Want: []int{}}
	for i, f := range in.Files {
		have, err := a.Store.GetFile(r.Context(), in.Mirror, f.Path)
		switch {
		case errors.Is(err, store.ErrNotFound):
			out.Want = append(out.Want, i)
		case err != nil:
			return nil, err
		case have.LockedAt != nil:
		case have.Size != f.Size && olderThan(have.LastModified, f.LastModified):
			out.Want = append(out.Want, i)
		}
	}
	return out, nil
}

// olderThan: a node fetches from the origin too, so its copy may be newer.
func olderThan(have *time.Time, offered time.Time) bool {
	return have == nil || !offered.IsZero() && have.Before(offered)
}

func (a *Agent) serveFile(w http.ResponseWriter, r *http.Request) {
	var info FileInfo
	raw, err := base64.StdEncoding.DecodeString(r.Header.Get(headerFile))
	if err == nil {
		err = json.Unmarshal(raw, &info)
	}
	if err != nil {
		reply(w, nil, &channelError{Status: http.StatusBadRequest, Msg: "invalid file description"})
		return
	}
	rc := http.NewResponseController(w)
	body := readerFunc(func(p []byte) (int, error) {
		_ = rc.SetReadDeadline(time.Now().Add(time.Minute)) // per read: a stalled upload ends
		return r.Body.Read(p)
	})
	err = a.Queue.Import(r.Context(), r.Header.Get(headerMirror), info.Path, store.FileMeta{Size: info.Size, ETag: info.ETag,
		LastModified: info.LastModified, ContentType: info.ContentType}, body, func() string { return r.Trailer.Get(trailerSum) })
	_ = rc.SetReadDeadline(time.Time{})
	switch {
	case errors.Is(err, queue.ErrNoSpace):
		err = &channelError{Status: http.StatusInsufficientStorage, Msg: err.Error()}
	case errors.Is(err, queue.ErrBusy), errors.Is(err, queue.ErrLocked):
		err = &channelError{Status: http.StatusConflict, Msg: err.Error()}
	}
	reply(w, nil, err)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
