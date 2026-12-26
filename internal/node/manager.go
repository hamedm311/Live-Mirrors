package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/certs"
	"livemirror/internal/nginxconf"
	"livemirror/internal/originauth"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

const (
	pollEvery    = 30 * time.Second
	kickDelay    = 1500 * time.Millisecond // several changes in a row are sent once
	missesDown   = 3
	persistEvery = 5 * time.Minute
	updateLimit  = 15 * time.Minute
)

// Node states in the database.
const (
	stateInstalling = "installing"
	stateActive     = "active"
	stateFailed     = "failed"
)

// ManagerDeps is what the primary's side works with.
type ManagerDeps struct {
	Store    *store.Store
	Queue    *queue.Manager
	Tokens   *originauth.Manager // nil when origin authentication is off
	Alerts   *alerts.Engine      // may be nil
	Nginx    nginxconf.Settings
	Certs    certs.Helper
	Version  string
	Releases Releases
	// Settings are the daemon settings a new node starts with (JSON for
	// "livemirror config merge").
	Settings []byte
	PanelURL func() string
	Log      *slog.Logger
	Hostname string
}

// Manager installs nodes and keeps them identical to this server.
type Manager struct {
	ManagerDeps
	ctx context.Context

	mu    sync.Mutex
	ca    *CA
	lives map[string]*live

	certMu sync.Mutex
	certs  map[string]certEntry
}

// live is what is known about a node since the daemon started.
type live struct {
	syncMu sync.Mutex // one synchronisation at a time
	kick   chan struct{}
	stop   context.CancelFunc // of the watcher

	// Below: guarded by Manager.mu.
	client    *client
	addr      string
	status    *Status
	seen      time.Time
	persisted time.Time
	misses    int
	lastErr   string // why the node does not answer
	syncErr   string // why it could not be brought in line
	warnings  []Warning
	revision  string // of this server when it was last in line
	settled   bool   // online or known to be offline
	copy      *copyJob
	setup     *setup
	update    *updateState
}

type updateState struct {
	Version string    `json:"version"`
	Since   time.Time `json:"since"`
	Failed  bool      `json:"failed,omitempty"`
}

func NewManager(d ManagerDeps) *Manager {
	return &Manager{ManagerDeps: d, lives: map[string]*live{}, certs: map[string]certEntry{}}
}

// Start watches the nodes until ctx ends.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx = ctx
	list, err := m.Store.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range list {
		if n.State == stateInstalling {
			// The password is gone with the previous process.
			n.State, n.Error = stateFailed, "interrupted"
			if err := m.Store.SaveNode(ctx, &n); err != nil {
				return err
			}
		}
		if n.State == stateActive {
			m.watch(n.ID)
			if parseOptions(n).CopyPending {
				_ = m.StartCopy(ctx, n.ID, nil)
			}
		}
	}
	return nil
}

// Changed is called after every change of the configuration here.
func (m *Manager) Changed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, lv := range m.lives {
		lv.poke()
	}
}

func (lv *live) poke() {
	select {
	case lv.kick <- struct{}{}:
	default:
	}
}

func (m *Manager) live(id string) *live {
	m.mu.Lock()
	defer m.mu.Unlock()
	lv := m.lives[id]
	if lv == nil {
		lv = &live{kick: make(chan struct{}, 1)}
		m.lives[id] = lv
	}
	return lv
}

func (m *Manager) authority(ctx context.Context, create bool) (*CA, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ca == nil {
		ca, err := loadCA(ctx, m.Store, create)
		if err != nil || ca == nil {
			if err == nil {
				err = errors.New("the certificate authority of the nodes is missing from the database")
			}
			return nil, err
		}
		m.ca = ca
	}
	return m.ca, nil
}

// client returns the channel to a node.
func (m *Manager) client(ctx context.Context, lv *live, n store.Node) (*client, error) {
	ca, err := m.authority(ctx, false)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	addr := fmt.Sprint(n.IP, " ", n.Port)
	if lv.client == nil || lv.addr != addr {
		if lv.client != nil {
			lv.client.close()
		}
		lv.client, lv.addr = newClient(ca, n.ID, n.IP, n.Port), addr
	}
	return lv.client, nil
}

// saw records an answer of a node.
func (m *Manager) saw(lv *live, st *Status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lv.status, lv.seen, lv.misses, lv.lastErr, lv.settled = st, time.Now(), 0, "", true
	if u := lv.update; u != nil {
		if st.Version == u.Version {
			lv.update = nil
		} else if past := time.Since(u.Since); past > updateLimit || past > 3*time.Second && st.Update == "failed" {
			u.Failed = true
		}
	}
}

// ------------------------------------------------------------------ watching

func (m *Manager) watch(id string) {
	lv := m.live(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if lv.stop != nil {
		return
	}
	ctx, stop := context.WithCancel(m.ctx)
	lv.stop = stop
	go func() {
		t := time.NewTimer(0)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-lv.kick:
				select {
				case <-ctx.Done():
					return
				case <-time.After(kickDelay):
				}
				select {
				case <-lv.kick:
				default:
				}
			}
			m.round(ctx, lv, id)
			t.Reset(m.nextRound(lv))
		}
	}()
}

// nextRound is short while a node updates itself: someone is waiting for it.
func (m *Manager) nextRound(lv *live) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lv.update != nil && !lv.update.Failed {
		return pollEvery / 6
	}
	return pollEvery
}

// round looks at a node once and corrects what differs.
func (m *Manager) round(ctx context.Context, lv *live, id string) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil || n.State != stateActive {
		return
	}
	warnings, err := m.sync(ctx, lv, n, func(string, string) {})
	if ctx.Err() != nil {
		return
	}
	m.record(lv, n, warnings, err)
	if err == nil {
		m.renewChannel(ctx, lv, n)
		if !lv.setupRunning(m) {
			m.firstCopy(ctx, n)
		}
	}
	m.persist(ctx, lv, n)
	m.evaluate(ctx)
}

// record keeps the result of a synchronisation.
func (m *Manager) record(lv *live, n store.Node, warnings []Warning, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var down *unreachableError
	if errors.As(err, &down) {
		lv.misses++
		lv.lastErr = down.Error()
		if lv.misses == missesDown {
			lv.settled = true
			m.Log.Warn("node does not answer", "node", n.Name, "ip", n.IP, "err", lv.lastErr)
		}
		return
	}
	text := ""
	if err != nil {
		text = err.Error()
	}
	if text != lv.syncErr {
		if text != "" {
			m.Log.Warn("node is not in line with this server", "node", n.Name, "err", text)
		} else {
			m.Log.Info("node is in line with this server again", "node", n.Name)
		}
	}
	lv.syncErr = text
	if err == nil {
		lv.warnings = warnings
	}
}

func (m *Manager) renewChannel(ctx context.Context, lv *live, n store.Node) {
	m.mu.Lock()
	end := time.Time{}
	if lv.status != nil {
		end = lv.status.Channel
	}
	m.mu.Unlock()
	if end.IsZero() || time.Until(end) > renewBefore {
		return
	}
	ca, err := m.authority(ctx, false)
	if err != nil {
		return
	}
	c, err := m.client(ctx, lv, n)
	if err == nil {
		err = c.renew(ctx, ca, n.ID)
		c.close() // the next connection sees the new certificate
	}
	m.Log.Info("channel certificate of node renewed", "node", n.Name, "err", err)
}

// persist stores the last status now and then: it is what the panel shows
// for a node that is away after a restart.
func (m *Manager) persist(ctx context.Context, lv *live, n store.Node) {
	m.mu.Lock()
	due := lv.status != nil && lv.misses == 0 && time.Since(lv.persisted) > persistEvery
	var b []byte
	seen := lv.seen
	if due {
		b, _ = json.Marshal(lv.status)
		lv.persisted = time.Now()
	}
	m.mu.Unlock()
	if due {
		m.modify(ctx, n.ID, func(n *store.Node) { n.Status, n.LastSeenAt = string(b), seen })
	}
}

// modify changes a stored node.
func (m *Manager) modify(ctx context.Context, id string, change func(*store.Node)) (store.Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return n, err
	}
	change(&n)
	if err := m.Store.SaveNode(ctx, &n); err != nil {
		m.Log.Warn("store node", "node", id, "err", err)
		return n, err
	}
	return n, nil
}

func parseOptions(n store.Node) options {
	var o options
	_ = json.Unmarshal([]byte(n.Options), &o)
	return o
}

func (o options) String() string {
	b, _ := json.Marshal(o)
	return string(b)
}

func (m *Manager) setOptions(id string, change func(*options)) {
	_, _ = m.modify(context.WithoutCancel(m.ctx), id, func(n *store.Node) {
		o := parseOptions(*n)
		change(&o)
		n.Options = o.String()
	})
}

// evaluate feeds the alert rules. A rule is evaluated for all nodes at once,
// so it waits until something is known about each of them: a restart of this
// daemon must not resolve an alert that is still true.
func (m *Manager) evaluate(ctx context.Context) {
	if m.Alerts == nil {
		return
	}
	list, err := m.Store.ListNodes(ctx)
	if err != nil {
		return
	}
	m.mu.Lock()
	var down, problems []alerts.Condition
	for _, n := range list {
		if n.State != stateActive {
			continue
		}
		lv := m.lives[n.ID]
		if lv == nil || !lv.settled {
			m.mu.Unlock()
			return
		}
		if lv.misses >= missesDown {
			down = append(down, alerts.Condition{Subject: n.ID, Title: "Node «" + n.Name + "» در دسترس نیست",
				Text: fmt.Sprintf("سرور %s به کانال ارتباطی (پورت %d) پاسخ نمی‌دهد: %s\nسایت‌های روی آن ممکن است هنوز کار کنند، اما تغییرات و گواهی‌های تازه به آن نمی‌رسد.",
					n.IP, n.Port, lv.lastErr)})
			continue
		}
		if lines := lv.problems(); len(lines) > 0 {
			problems = append(problems, alerts.Condition{Subject: n.ID, Title: "مشکل در Node «" + n.Name + "»",
				Text: strings.Join(lines, "\n")})
		}
	}
	m.mu.Unlock()
	m.Alerts.Evaluate(ctx, alerts.RuleNodeDown, down)
	m.Alerts.Evaluate(ctx, alerts.RuleNodeProblem, problems)
}

func (lv *live) problems() []string {
	var out []string
	if lv.syncErr != "" {
		out = append(out, "هماهنگی با سرور اصلی ناموفق بود: "+lv.syncErr)
	}
	for _, w := range lv.warnings {
		out = append(out, w.Mirror+": "+w.Text)
	}
	if lv.status != nil {
		for _, a := range lv.status.Alerts {
			out = append(out, a.Title)
		}
	}
	return out
}

// ------------------------------------------------------------------ panel

// View is a node for the panel.
type View struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	IP         string    `json:"ip"`
	Port       int       `json:"port"`
	State      string    `json:"state"` // installing | failed | connecting | online | offline
	Error      string    `json:"error,omitempty"`
	HostKey    string    `json:"host_key,omitempty"`
	User       string    `json:"user,omitempty"`
	SSHPort    int       `json:"ssh_port,omitempty"`
	DataDir    string    `json:"data_dir,omitempty"`
	Joined     bool      `json:"joined"` // the channel was set up: no password needed
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at,omitzero"`
	Status     *Status   `json:"status,omitempty"`
	// InSync: the node serves exactly this configuration.
	InSync    bool         `json:"in_sync"`
	SyncError string       `json:"sync_error,omitempty"`
	Warnings  []Warning    `json:"warnings,omitempty"`
	Setup     *SetupView   `json:"setup,omitempty"`
	Copy      *CopyState   `json:"copy,omitempty"`
	Update    *updateState `json:"update,omitempty"`
	CanUpdate bool         `json:"can_update"`
}

func (m *Manager) view(n store.Node) View {
	o := parseOptions(n)
	v := View{ID: n.ID, Name: n.Name, IP: n.IP, Port: n.Port, State: n.State, Error: n.Error, HostKey: n.HostKey,
		User: o.User, SSHPort: o.SSHPort, DataDir: o.DataDir, Joined: o.Joined, CreatedAt: n.CreatedAt, LastSeenAt: n.LastSeenAt}
	m.mu.Lock()
	defer m.mu.Unlock()
	lv := m.lives[n.ID]
	if lv != nil {
		v.Status, v.SyncError, v.Warnings, v.Copy, v.Setup = lv.status, lv.syncErr, lv.warnings, lv.copy.view(), lv.setup.view()
		if lv.update != nil {
			u := *lv.update
			v.Update = &u
		}
		if lv.seen.After(v.LastSeenAt) {
			v.LastSeenAt = lv.seen
		}
	}
	if v.Status == nil && n.Status != "" {
		var st Status
		if json.Unmarshal([]byte(n.Status), &st) == nil {
			v.Status = &st
		}
	}
	if n.State == stateActive {
		switch {
		case lv != nil && lv.misses >= missesDown:
			v.State, v.Error = "offline", lv.lastErr
		case lv != nil && !lv.seen.IsZero():
			v.State = "online"
			v.InSync = lv.syncErr == "" && lv.revision != "" && lv.status != nil && lv.status.Revision == lv.revision
		default:
			v.State = "connecting"
			if lv != nil {
				v.Error = lv.lastErr
			}
		}
		v.CanUpdate = v.State == "online" && v.Status != nil && v.Status.Version != m.Version && releaseRe.MatchString(m.Version) &&
			!newer(v.Status.Version, m.Version)
	}
	return v
}

// List returns all nodes, the oldest first.
func (m *Manager) List(ctx context.Context) ([]View, error) {
	list, err := m.Store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, n := range list {
		out = append(out, m.view(n))
	}
	return out, nil
}

func (m *Manager) Get(ctx context.Context, id string) (View, error) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return View{}, err
	}
	return m.view(n), nil
}

// Count is the number of nodes.
func (m *Manager) Count(ctx context.Context) int {
	list, _ := m.Store.ListNodes(ctx)
	return len(list)
}

// Error is a problem the panel explains to the admin by its code.
type Error struct {
	Code   string `json:"code"`
	Msg    string `json:"error"`
	Detail string `json:"detail,omitempty"`
	Status int    `json:"-"`
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Msg + ": " + e.Detail
	}
	return e.Msg
}

func refuse(status int, code, msg string) *Error { return &Error{Code: code, Msg: msg, Status: status} }

// Rename changes what the node is called here.
func (m *Manager) Rename(ctx context.Context, id, name string) (View, error) {
	name, err := cleanName(name)
	if err != nil {
		return View{}, err
	}
	n, err := m.modify(ctx, id, func(n *store.Node) { n.Name = name })
	if err != nil {
		return View{}, err
	}
	m.live(id).poke()
	return m.view(n), nil
}

func cleanName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 60 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", refuse(http.StatusBadRequest, "name", "نام Node باید ۱ تا ۶۰ حرف باشد")
	}
	return s, nil
}

func (m *Manager) active(ctx context.Context, id string) (store.Node, *live, error) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return n, nil, err
	}
	if n.State != stateActive {
		return n, nil, refuse(http.StatusConflict, "state", "نصب این Node کامل نشده است")
	}
	return n, m.live(id), nil
}

// Sync compares a node with this server now.
func (m *Manager) Sync(ctx context.Context, id string) (View, error) {
	n, lv, err := m.active(ctx, id)
	if err != nil {
		return View{}, err
	}
	m.certMu.Lock()
	clear(m.certs) // read the certificates again
	m.certMu.Unlock()
	warnings, err := m.sync(ctx, lv, n, func(string, string) {})
	m.record(lv, n, warnings, err)
	m.evaluate(ctx)
	var down *unreachableError
	if errors.As(err, &down) {
		return m.view(n), &Error{Status: http.StatusBadGateway, Code: "unreachable", Msg: "Node پاسخ نمی‌دهد", Detail: down.Error()}
	}
	if err != nil {
		return m.view(n), &Error{Status: http.StatusBadGateway, Code: "sync", Msg: "هماهنگی کامل نشد", Detail: err.Error()}
	}
	return m.view(n), nil
}

// StartCopy sends the cached files a node lacks. rate (bytes per second,
// 0 = unlimited) replaces the stored limit when given.
func (m *Manager) StartCopy(ctx context.Context, id string, rate *int64) error {
	n, lv, err := m.active(ctx, id)
	if err != nil {
		return err
	}
	if rate != nil && *rate < 0 {
		return refuse(http.StatusBadRequest, "rate", "سرعت نامعتبر است")
	}
	cctx, cancel := context.WithCancel(m.ctx)
	j := &copyJob{cancel: cancel, st: CopyState{State: "scanning", StartedAt: time.Now()}}
	m.mu.Lock()
	if lv.copy.running() {
		m.mu.Unlock()
		cancel()
		return refuse(http.StatusConflict, "busy", "کپی فایل‌ها در حال انجام است")
	}
	lv.copy = j
	m.mu.Unlock()
	limit := parseOptions(n).CopyRate
	if rate != nil {
		limit = *rate
	}
	m.setOptions(id, func(o *options) { o.Copy, o.CopyPending, o.CopyRate = false, true, limit })
	go func() {
		defer cancel()
		m.runCopy(cctx, lv, n, j, limit)
	}()
	return nil
}

// firstCopy starts the copy a new node was added with.
func (m *Manager) firstCopy(ctx context.Context, n store.Node) {
	if o := parseOptions(n); !o.Copy || o.CopyPending {
		return
	}
	if err := m.StartCopy(ctx, n.ID, nil); err != nil {
		m.Log.Warn("copy of cached files not started", "node", n.Name, "err", err)
	}
}

func (lv *live) setupRunning(m *Manager) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return lv.setup.running()
}

func (m *Manager) StopCopy(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lv := m.lives[id]; lv != nil && lv.copy.running() {
		lv.copy.cancel()
	}
}

// Update asks a node to install the version of this server.
func (m *Manager) Update(ctx context.Context, id string) error {
	n, lv, err := m.active(ctx, id)
	if err != nil {
		return err
	}
	if !m.view(n).CanUpdate {
		return refuse(http.StatusConflict, "update", "این Node نیازی به به‌روزرسانی ندارد، یا این سرور نسخهٔ رسمی اجرا نمی‌کند")
	}
	c, err := m.client(ctx, lv, n)
	if err != nil {
		return err
	}
	if err := c.update(ctx, m.Version); err != nil {
		return &Error{Status: http.StatusBadGateway, Code: "update", Msg: "Node به‌روزرسانی را شروع نکرد", Detail: err.Error()}
	}
	m.mu.Lock()
	lv.update = &updateState{Version: m.Version, Since: time.Now()}
	m.mu.Unlock()
	lv.poke()
	m.Log.Info("node update started", "node", n.Name, "version", m.Version)
	return nil
}

// Remove forgets a node. A node that answers becomes an independent server;
// with force one that does not answer is removed as well.
func (m *Manager) Remove(ctx context.Context, id string, force bool) (detached bool, err error) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return false, err
	}
	lv := m.live(id)
	if lv.setupRunning(m) {
		return false, refuse(http.StatusConflict, "busy", "نصب در حال انجام است؛ اول آن را متوقف کنید")
	}
	if parseOptions(n).Joined {
		c, err := m.client(ctx, lv, n)
		if err == nil {
			err = c.detach(ctx)
		}
		var ce *channelError
		detached = err == nil || errors.As(err, &ce) && ce.Status == http.StatusGone
		if !detached && !force {
			return false, &Error{Status: http.StatusBadGateway, Code: "unreachable", Msg: "Node پاسخ نمی‌دهد و از این سرور جدا نشد", Detail: err.Error()}
		}
	}
	if err := m.Store.DeleteNode(ctx, id); err != nil {
		return detached, err
	}
	m.mu.Lock()
	if lv.stop != nil {
		lv.stop()
	}
	if lv.copy.running() {
		lv.copy.cancel()
	}
	if lv.client != nil {
		lv.client.close()
	}
	delete(m.lives, id)
	m.mu.Unlock()
	m.Log.Info("node removed", "node", n.Name, "ip", n.IP, "detached", detached)
	m.evaluate(ctx)
	return detached, nil
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "n" + hex.EncodeToString(b)
}

// ownAddress reports whether ip belongs to this server.
func ownAddress(ip net.IP) bool {
	addrs, err := net.InterfaceAddrs()
	return err == nil && slices.ContainsFunc(addrs, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		return ok && n.IP.Equal(ip)
	})
}

// newer reports whether version a is a later release than b. Versions that
// are not releases can not be compared.
func newer(a, b string) bool {
	if !releaseRe.MatchString(a) || !releaseRe.MatchString(b) {
		return false
	}
	na, pa := splitVersion(a)
	nb, pb := splitVersion(b)
	if c := slices.Compare(na, nb); c != 0 {
		return c > 0
	}
	if pa == "" || pb == "" {
		return pa == "" && pb != "" // a release is newer than its candidates
	}
	if len(pa) != len(pb) {
		return len(pa) > len(pb) // rc10 after rc9
	}
	return pa > pb
}

func splitVersion(v string) (numbers []int, pre string) {
	v, pre, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	for _, p := range strings.Split(v, ".") {
		n := 0
		_, _ = fmt.Sscan(p, &n)
		numbers = append(numbers, n)
	}
	return numbers, pre
}
