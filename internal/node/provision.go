package node

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/store"
	"livemirror/internal/units"
)

// The steps of an installation, in order. The panel names and draws them.
var stepIDs = []string{"connect", "check", "upload", "packages", "install", "channel", "close", "certs", "config", "verify"}

const (
	stepLogLines = 200
	secretsLife  = time.Hour
	setupMarker  = "/etc/livemirror/node-setup"
	setupLock    = "/run/livemirror-node-setup.lock"
)

// Step is one step of an installation.
type Step struct {
	ID    string   `json:"id"`
	State string   `json:"state"` // pending | running | done | warn | failed
	Note  string   `json:"note,omitempty"`
	Items []string `json:"items,omitempty"` // finished parts (domains...)
	Warn  []string `json:"warnings,omitempty"`
	Done  int64    `json:"done,omitempty"` // progress, when it can be measured
	Total int64    `json:"total,omitempty"`
	Log   []string `json:"log,omitempty"`

	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Facts is what the installation found out about the new server.
type Facts struct {
	OS       string `json:"os"`
	Kernel   string `json:"kernel"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
	CPUs     int    `json:"cpus"`
	Memory   int64  `json:"memory"`
	Disk     int64  `json:"disk"`
	DiskFree int64  `json:"disk_free"`
}

// Credentials open the panel of the new server. They are shown once.
type Credentials struct {
	URL      string `json:"url"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// SetupView is an installation for the panel.
type SetupView struct {
	State      string       `json:"state"` // running | done | failed | cancelled
	Code       string       `json:"code,omitempty"`
	Error      string       `json:"error,omitempty"`
	Detail     string       `json:"detail,omitempty"`
	Resumable  bool         `json:"resumable"` // goes on without the password
	Steps      []Step       `json:"steps"`
	Facts      *Facts       `json:"facts,omitempty"`
	Login      *Credentials `json:"login,omitempty"`
	StartedAt  time.Time    `json:"started_at"`
	FinishedAt *time.Time   `json:"finished_at,omitempty"`
}

type setup struct {
	mu     sync.Mutex
	v      SetupView
	steps  []*Step
	cur    *Step
	cancel context.CancelFunc
	secret string // the password, to keep it out of every message
}

func newSetup(cancel context.CancelFunc, secret string) *setup {
	s := &setup{cancel: cancel, secret: secret}
	s.v = SetupView{State: "running", StartedAt: time.Now()}
	for _, id := range stepIDs {
		s.steps = append(s.steps, &Step{ID: id, State: "pending"})
	}
	return s
}

func (s *setup) view() *SetupView {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.v
	v.Steps = make([]Step, len(s.steps))
	for i, st := range s.steps {
		v.Steps[i] = *st
		v.Steps[i].Log = slices.Clone(st.Log)
		v.Steps[i].Items = slices.Clone(st.Items)
		v.Steps[i].Warn = slices.Clone(st.Warn)
	}
	return &v
}

func (s *setup) running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v.State == "running"
}

func (s *setup) clean(text string) string {
	if len(s.secret) >= 4 {
		text = strings.ReplaceAll(text, s.secret, "***")
	}
	return text
}

// begin finishes the current step and starts the next one.
func (s *setup) begin(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil && s.cur.ID == id {
		return
	}
	s.finishLocked()
	now := time.Now()
	for _, st := range s.steps {
		if st.ID == id {
			*st = Step{ID: id, State: "running", StartedAt: &now}
			s.cur = st
		}
	}
}

func (s *setup) finishLocked() {
	if s.cur == nil {
		return
	}
	now := time.Now()
	s.cur.FinishedAt = &now
	s.cur.State = "done"
	if len(s.cur.Warn) > 0 {
		s.cur.State = "warn"
	}
	s.cur = nil
}

func (s *setup) edit(f func(*Step)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil {
		f(s.cur)
	}
}

func (s *setup) note(format string, a ...any) {
	s.edit(func(st *Step) { st.Note = s.clean(fmt.Sprintf(format, a...)) })
}

func (s *setup) warn(format string, a ...any) {
	s.edit(func(st *Step) { st.Warn = append(st.Warn, s.clean(fmt.Sprintf(format, a...))) })
}

func (s *setup) progress(done, total int64) {
	s.edit(func(st *Step) { st.Done, st.Total = done, total })
}

func (s *setup) item(text string) {
	s.edit(func(st *Step) {
		if text != "" && !slices.Contains(st.Items, text) {
			st.Items = append(st.Items, text)
		}
	})
}

func (s *setup) log(line string) {
	s.edit(func(st *Step) {
		st.Log = append(st.Log, s.clean(line))
		if n := len(st.Log); n > stepLogLines {
			st.Log = slices.Clone(st.Log[n-stepLogLines:])
		}
	})
}

// end closes the installation. The password is forgotten.
func (s *setup) end(err error, cancelled, resumable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.v.FinishedAt = &now
	if err == nil {
		s.finishLocked()
		s.v.State = "done"
	} else {
		s.v.State, s.v.Resumable = "failed", resumable
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: "internal", Msg: "این مرحله کامل نشد", Detail: err.Error()}
		}
		if cancelled {
			s.v.State, e = "cancelled", &Error{Code: "cancelled", Msg: "نصب متوقف شد"}
		}
		s.v.Code, s.v.Error, s.v.Detail = e.Code, s.clean(e.Msg), s.clean(e.Detail)
		if s.cur != nil {
			s.cur.State, s.cur.FinishedAt = "failed", &now
			s.cur = nil
		}
	}
	s.secret = ""
}

// setLogin keeps the login of the new panel until it was seen, an hour at most.
func (s *setup) setLogin(c *Credentials) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v.Login = c
	time.AfterFunc(secretsLife, s.forgetLogin)
}

func (s *setup) forgetLogin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v.Login = nil
}

// ------------------------------------------------------------------ requests

// AddRequest is what the admin enters for a new server.
type AddRequest struct {
	IP       string `json:"ip"`
	User     string `json:"user"`
	Password string `json:"password"`

	Name     string `json:"name,omitempty"`
	SSHPort  int    `json:"ssh_port,omitempty"`
	HostKey  string `json:"host_key,omitempty"`
	Port     int    `json:"port,omitempty"` // of the channel
	DataDir  string `json:"data_dir,omitempty"`
	Copy     *bool  `json:"copy,omitempty"`      // default true
	CopyRate *int64 `json:"copy_rate,omitempty"` // bytes per second, 0 = unlimited
	// Replace an existing LiveMirror installation on that server.
	Replace bool `json:"replace,omitempty"`
}

const defaultCopyRate = 30 << 20

var (
	userRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.@\\-]{0,63}$`)
	hostKeyRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	dataDirRe = regexp.MustCompile(`^(/[A-Za-z0-9._@+-]+)+$`)
)

func (in *AddRequest) login() (Login, error) {
	l := Login{User: strings.TrimSpace(in.User), Password: in.Password, Port: in.SSHPort, HostKey: strings.TrimSpace(in.HostKey)}
	if l.User == "" {
		l.User = "root"
	}
	if l.Port == 0 {
		l.Port = 22
	}
	switch {
	case !userRe.MatchString(l.User):
		return l, refuse(http.StatusBadRequest, "user", "نام کاربری نامعتبر است")
	case l.Password == "" || len(l.Password) > 1024 || strings.ContainsAny(l.Password, "\r\n\x00"):
		return l, refuse(http.StatusBadRequest, "password", "رمز سرور را وارد کنید")
	case l.Port < 1 || l.Port > 65535:
		return l, refuse(http.StatusBadRequest, "ssh_port", "پورت SSH نامعتبر است")
	case l.HostKey != "" && !hostKeyRe.MatchString(l.HostKey):
		return l, refuse(http.StatusBadRequest, "host_key", "اثر انگشت کلید سرور باید به شکل SHA256:… باشد")
	}
	return l, nil
}

// Add stores a new node and starts its installation.
func (m *Manager) Add(ctx context.Context, in AddRequest) (View, error) {
	l, err := in.login()
	if err != nil {
		return View{}, err
	}
	ip := net.ParseIP(strings.TrimSpace(in.IP))
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return View{}, refuse(http.StatusBadRequest, "ip", "آدرس IP نامعتبر است")
	}
	if ownAddress(ip) {
		return View{}, refuse(http.StatusBadRequest, "self", "این آدرسِ همین سرور است")
	}
	if in.Port == 0 {
		in.Port = DefaultPort
	}
	if in.Port < 1024 || in.Port > 65535 || in.Port == 8686 || in.Port == 9686 {
		return View{}, refuse(http.StatusBadRequest, "port", "پورت کانال باید بین 1024 و 65535 باشد و 8686 و 9686 نباشد")
	}
	in.DataDir = strings.TrimRight(strings.TrimSpace(in.DataDir), "/")
	if in.DataDir != "" && (!dataDirRe.MatchString(in.DataDir) || strings.Contains(in.DataDir+"/", "/../") || strings.Contains(in.DataDir+"/", "/./")) {
		return View{}, refuse(http.StatusBadRequest, "data_dir", "مسیر ذخیره‌سازی باید یک مسیر کامل و ساده باشد، مثل /data/mirrors")
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = ip.String()
	}
	name, err := cleanName(in.Name)
	if err != nil {
		return View{}, err
	}
	o := options{User: l.User, SSHPort: l.Port, DataDir: in.DataDir, Copy: in.Copy == nil || *in.Copy, CopyRate: defaultCopyRate}
	if in.CopyRate != nil {
		if *in.CopyRate < 0 {
			return View{}, refuse(http.StatusBadRequest, "rate", "سرعت کپی نامعتبر است")
		}
		o.CopyRate = *in.CopyRate
	}
	n := store.Node{ID: newID(), Name: name, IP: ip.String(), Port: in.Port, State: stateInstalling, Options: o.String(),
		HostKey: l.HostKey}
	if err := m.Store.SaveNode(ctx, &n); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return View{}, refuse(http.StatusConflict, "exists", "این سرور قبلا اضافه شده است")
		}
		return View{}, err
	}
	m.Log.Info("adding a node", "node", n.Name, "ip", n.IP, "user", l.User)
	if err := m.begin(n, m.installer(n.ID, l, in.Replace), l.Password); err != nil {
		return View{}, err
	}
	return m.Get(ctx, n.ID)
}

// Retry starts the installation of a failed node again. A node that joined
// already goes on over the channel; the login is only needed before that.
func (m *Manager) Retry(ctx context.Context, id string, in AddRequest) (View, error) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return View{}, err
	}
	o := parseOptions(n)
	if o.Joined {
		return m.Resume(ctx, id)
	}
	if n.State == stateActive {
		return View{}, refuse(http.StatusConflict, "state", "این Node نصب شده است")
	}
	if in.User == "" {
		in.User = o.User
	}
	if in.SSHPort == 0 {
		in.SSHPort = o.SSHPort
	}
	l, err := in.login()
	if err != nil {
		return View{}, err
	}
	if l.HostKey == "" {
		l.HostKey = n.HostKey // the server that answered the first time
	}
	if m.live(id).setupRunning(m) {
		return View{}, errBusy
	}
	o.User, o.SSHPort = l.User, l.Port
	n, err = m.modify(ctx, id, func(n *store.Node) {
		n.State, n.Error, n.Options, n.HostKey = stateInstalling, "", o.String(), l.HostKey
	})
	if err != nil {
		return View{}, err
	}
	if err := m.begin(n, m.installer(id, l, in.Replace), l.Password); err != nil {
		return View{}, err
	}
	return m.Get(ctx, id)
}

var errBusy = refuse(http.StatusConflict, "busy", "نصب این Node در حال انجام است")

type work func(context.Context, *live, *setup) error

func (m *Manager) installer(id string, l Login, replace bool) work {
	return func(ctx context.Context, lv *live, s *setup) error { return m.install(ctx, lv, s, id, &l, replace) }
}

// Resume goes on with a node that joined but was not completed.
func (m *Manager) Resume(ctx context.Context, id string) (View, error) {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return View{}, err
	}
	if !parseOptions(n).Joined {
		return View{}, refuse(http.StatusConflict, "login", "برای ادامه، نام کاربری و رمز سرور لازم است")
	}
	if err := m.begin(n, func(ctx context.Context, lv *live, s *setup) error { return m.complete(ctx, lv, s, id) }, ""); err != nil {
		return View{}, err
	}
	return m.Get(ctx, id)
}

// begin runs work as the installation of a node; there is one at a time.
func (m *Manager) begin(n store.Node, work work, secret string) error {
	lv := m.live(n.ID)
	ctx, cancel := context.WithTimeout(m.ctx, time.Hour)
	s := newSetup(cancel, secret)
	m.mu.Lock()
	if lv.setup.running() {
		m.mu.Unlock()
		cancel()
		return errBusy
	}
	if old := lv.setup; old != nil && secret == "" { // resumed: keep what is already done
		v := old.view()
		s.v.Facts = v.Facts
		if v.Login != nil {
			s.setLogin(v.Login)
		}
		for i := range v.Steps {
			if v.Steps[i].State == "done" || v.Steps[i].State == "warn" {
				*s.steps[i] = v.Steps[i]
			}
		}
	}
	lv.setup = s
	m.mu.Unlock()
	go func() {
		defer cancel()
		err := func() (err error) {
			defer func() {
				if v := recover(); v != nil {
					m.Log.Error("node installation panic", "node", n.Name, "panic", v)
					err = errors.New("internal error")
				}
			}()
			return work(ctx, lv, s)
		}()
		cur, gerr := m.Store.GetNode(context.WithoutCancel(ctx), n.ID)
		joined := gerr == nil && parseOptions(cur).Joined
		s.end(err, errors.Is(context.Cause(ctx), context.Canceled) && m.ctx.Err() == nil, joined)
		if joined {
			m.watch(n.ID) // from here on differences are corrected by themselves
		}
		v := s.view()
		if err != nil {
			if !joined {
				_, _ = m.modify(context.WithoutCancel(ctx), n.ID, func(n *store.Node) { n.State, n.Error = stateFailed, v.Error })
			}
			m.Log.Warn("node installation stopped", "node", n.Name, "ip", n.IP, "code", v.Code, "err", v.Error, "detail", v.Detail)
			return
		}
		m.Log.Info("node installed", "node", n.Name, "ip", n.IP, "duration", time.Since(v.StartedAt).Round(time.Second).String())
	}()
	return nil
}

// CancelSetup stops an installation. A package installation that runs on the
// server finishes on its own: interrupting it would leave a broken system.
func (m *Manager) CancelSetup(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	lv := m.lives[id]
	if lv == nil || !lv.setup.running() {
		return refuse(http.StatusConflict, "state", "نصبی در حال انجام نیست")
	}
	lv.setup.cancel()
	return nil
}

// AckSetup forgets the login of the new panel and the finished installation.
func (m *Manager) AckSetup(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lv := m.lives[id]; lv != nil && !lv.setup.running() {
		lv.setup = nil
	}
}

// ------------------------------------------------------------------ over SSH

var sshText = map[string]string{
	"unreachable": "اتصال SSH به سرور برقرار نشد. آدرس IP، پورت SSH و فایروال سرور را بررسی کنید",
	"auth":        "سرور نام کاربری یا رمز را نپذیرفت. اگر درست هستند، ورود با رمز در تنظیمات SSH آن سرور بسته است",
	"hostkey":     "کلید این سرور با چیزی که انتظار می‌رفت فرق دارد. ممکن است سرور دیگری پاسخ داده باشد",
	"sudo":        "این کاربر دسترسی root ندارد. با کاربر root یا کاربری که sudo دارد وارد شوید",
	"expired":     "سرور می‌خواهد رمز این کاربر عوض شود. یک بار با SSH وارد شوید، رمز را عوض کنید و دوباره تلاش کنید",
}

func (m *Manager) install(ctx context.Context, lv *live, s *setup, id string, l *Login, replace bool) error {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return err
	}
	o := parseOptions(n)

	s.begin("connect")
	r, key, err := dialSSH(ctx, n.IP, *l)
	l.Password = ""
	var se *sshError
	// Trust on first use; never a key that was not the expected one.
	if key != "" && (err == nil || n.HostKey == "" && !(errors.As(err, &se) && se.Code == "hostkey")) {
		n, _ = m.modify(ctx, id, func(n *store.Node) { n.HostKey = key })
	}
	if err != nil {
		if errors.As(err, &se) {
			return &Error{Code: se.Code, Msg: sshText[se.Code], Detail: se.Error()}
		}
		return err
	}
	defer r.Close()
	s.note("کلید سرور: %s", key)

	s.begin("check")
	f, err := m.inspect(ctx, r, n, o, s)
	if err != nil {
		return err
	}
	ours := f.marker == id
	if f.installed != "" && !ours && !replace {
		return &Error{Code: "installed", Msg: "روی این سرور از قبل LiveMirror نصب است",
			Detail: "نسخهٔ نصب‌شده: " + f.installed + f.memberText()}
	}
	if newer(f.installed, m.Version) {
		return &Error{Code: "newer", Msg: "نسخهٔ LiveMirror روی آن سرور جدیدتر از این سرور است؛ اول این سرور را به‌روز کنید",
			Detail: f.installed + " > " + m.Version}
	}

	s.begin("upload")
	s.note("آماده‌سازی بستهٔ %s", m.Version)
	dir, err := m.upload(ctx, r, f.arch, s)
	if dir != "" {
		defer func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			// Not while the installer still runs from it (cancelled).
			_, _ = r.run(cctx, "flock -n "+setupLock+" rm -rf -- "+quote(dir), nil, nil)
		}()
	}
	if err != nil {
		return err
	}

	s.begin("packages")
	if err := m.runInstaller(ctx, r, n, f, dir, s); err != nil {
		return err
	}
	if len(m.Settings) > 0 {
		if out, err := r.run(ctx, "/usr/local/bin/livemirror config merge -", strings.NewReader(m.nodeSettings(f)), nil); err != nil {
			s.warn("تنظیمات صف و دانلود کپی نشد: %s", lastLines(out, 2))
		}
	}
	if out, err := r.run(ctx, storageScript, strings.NewReader(m.storageRoots(ctx, o)), nil); err != nil {
		return &Error{Code: "install", Msg: "مسیرهای ذخیره‌سازی روی سرور ثبت نشد", Detail: withOutput(err, out).Error()}
	}

	s.begin("channel")
	if err := m.join(ctx, r, n, s); err != nil {
		return err
	}
	if err := m.reach(ctx, lv, n, s); err != nil {
		return err
	}
	m.readLogin(ctx, r, n, f, ours || f.installed == "", s)

	s.begin("close")
	_, _ = r.run(ctx, "rm -f -- "+setupMarker, nil, nil)
	_, _ = r.run(ctx, "flock -n "+setupLock+" rm -rf -- "+quote(dir), nil, nil)
	r.Close()
	s.note("از این پس ارتباط فقط با TLS دوطرفه روی پورت %d است", n.Port)
	return m.finish(ctx, lv, s, id)
}

// serverFacts is what the check of a server found.
type serverFacts struct {
	Facts
	arch      string // of the package
	installed string // version of LiveMirror there
	marker    string // node id of an installation that was not completed
	primary   string // that it is a node of
	panelPort int
}

func (f serverFacts) memberText() string {
	if f.primary == "" {
		return ""
	}
	return "، و Node سرور " + f.primary + " است"
}

const checkScript = `
. /etc/os-release 2>/dev/null
echo "os=${PRETTY_NAME:-unknown}"
echo "kernel=$(uname -r)"
echo "machine=$(uname -m)"
echo "hostname=$(cat /proc/sys/kernel/hostname)"
echo "cpus=$(nproc 2>/dev/null || grep -c ^processor /proc/cpuinfo)"
echo "mem=$(awk '/^MemTotal/ {print $2}' /proc/meminfo)"
d=$DATA; while [ ! -d "$d" ]; do d=${d%/*}; d=${d:-/}; done
echo "disk=$(df -Pk "$d" | awk 'NR==2 {print $2, $4}')"
echo "largest=$(df -Pk -x tmpfs -x devtmpfs -x overlay -x squashfs 2>/dev/null | awk 'NR>1 && $4 > m {m=$4; p=$6} END {print m, p}')"
echo "now=$(date +%s)"
echo "boot=$(cat /proc/sys/kernel/random/boot_id)"
[ -d /run/systemd/system ] && echo "systemd=yes"
for p in 80 443 $PORT 8686 8688 8689 18686; do
  if command -v ss >/dev/null; then
    if [ -n "$(ss -Hltn "sport = :$p")" ]; then
      who=$(ss -Hltnp "sport = :$p" | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | head -n 1); echo "port$p=${who:-?}"
    fi
  fi
done
if [ -x /usr/local/bin/livemirror ]; then
  echo "installed=$(/usr/local/bin/livemirror version 2>/dev/null || echo unknown)"
  echo "primary=$(timeout 10 /usr/local/bin/livemirror node primary 2>/dev/null)"
fi
echo "marker=$(cat ` + setupMarker + ` 2>/dev/null)"
`

// inspect checks that the server can become a node, before changing it.
func (m *Manager) inspect(ctx context.Context, r *remote, n store.Node, o options, s *setup) (serverFacts, error) {
	var f serverFacts
	data := "/mnt"
	if o.DataDir != "" {
		data = o.DataDir
	} else if list, err := m.Store.ListMirrors(ctx); err == nil && len(list) > 0 {
		data = list[0].Root
	}
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	sent := time.Now()
	out, err := r.run(cctx, fmt.Sprintf("DATA=%s PORT=%d\n%s", quote(data), n.Port, checkScript), nil, nil)
	if err != nil {
		return f, &Error{Code: "check", Msg: "بررسی سرور انجام نشد", Detail: withOutput(err, out).Error()}
	}
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "="); ok {
			kv[k] = strings.TrimSpace(v)
		}
	}
	num := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	f.OS, f.Kernel, f.Arch, f.Hostname = kv["os"], kv["kernel"], kv["machine"], kv["hostname"]
	f.CPUs, f.Memory = int(num(kv["cpus"])), num(kv["mem"])<<10
	if d := strings.Fields(kv["disk"]); len(d) == 2 {
		f.Disk, f.DiskFree = num(d[0])<<10, num(d[1])<<10
	}
	f.installed, f.marker, f.primary = kv["installed"], kv["marker"], kv["primary"]
	s.mu.Lock()
	facts := f.Facts
	s.v.Facts = &facts
	s.mu.Unlock()
	s.note("%s · %d هسته · %s رم · %s دیسک خالی", f.OS, f.CPUs, units.FormatBytes(f.Memory), units.FormatBytes(f.DiskFree))

	if b, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil && strings.TrimSpace(string(b)) == kv["boot"] && kv["boot"] != "" {
		return f, &Error{Code: "self", Msg: "این آدرس به همین سرور می‌رسد؛ یک سرور دیگر وارد کنید"}
	}
	switch f.Arch {
	case "x86_64":
		f.arch = "amd64"
	case "aarch64":
		f.arch = "arm64"
	default:
		return f, &Error{Code: "unsupported", Msg: "معماری پردازنده پشتیبانی نمی‌شود", Detail: f.Arch}
	}
	if kv["systemd"] == "" {
		return f, &Error{Code: "unsupported", Msg: "این سرور systemd ندارد و پشتیبانی نمی‌شود", Detail: f.OS}
	}
	for _, p := range []string{"80", "443"} {
		if who := kv["port"+p]; who != "" && who != "nginx" {
			return f, &Error{Code: "port", Msg: "پورت " + p + " روی آن سرور در اختیار برنامهٔ دیگری است؛ LiveMirror به nginx روی این پورت نیاز دارد", Detail: who}
		}
	}
	if who := kv["port"+strconv.Itoa(n.Port)]; who != "" && who != "livemirror" {
		return f, &Error{Code: "port", Msg: fmt.Sprintf("پورت کانال (%d) روی آن سرور در اختیار برنامهٔ دیگری است", n.Port), Detail: who}
	}
	for _, p := range []int{8686, 8688, 8689, 18686} {
		if who := kv["port"+strconv.Itoa(p)]; p != n.Port && (who == "" || who == "livemirror") {
			f.panelPort = p
			break
		}
	}
	if f.panelPort == 0 {
		return f, &Error{Code: "port", Msg: "پورت آزادی برای پنل آن سرور پیدا نشد", Detail: "8686, 8688, 8689, 18686"}
	}
	if skew := time.Unix(num(kv["now"]), 0).Sub(sent).Abs(); skew > 12*time.Hour {
		return f, &Error{Code: "clock", Msg: "ساعت آن سرور درست نیست؛ اول آن را تنظیم کنید", Detail: "timedatectl set-ntp true"}
	} else if skew > 2*time.Minute {
		s.warn("ساعت سرور حدود %d دقیقه اختلاف دارد", int(skew.Minutes()))
	}
	if d := strings.Fields(kv["largest"]); len(d) == 2 && num(d[0])<<10 > 2*f.DiskFree && num(d[0])<<10 > 10<<30 {
		s.warn("فایل‌ها در %s ذخیره می‌شوند که %s جای خالی دارد؛ دیسک بزرگ‌تری روی %s هست (%s خالی)",
			data, units.FormatBytes(f.DiskFree), d[1], units.FormatBytes(num(d[0])<<10))
	}
	return f, nil
}

// upload brings the package and the installer to a private directory.
func (m *Manager) upload(ctx context.Context, r *remote, arch string, s *setup) (string, error) {
	fail := func(err error) error {
		return &Error{Code: "package", Msg: "بستهٔ نصب آماده یا ارسال نشد", Detail: err.Error()}
	}
	script, err := os.ReadFile(m.Releases.Dir + "/install.sh")
	if err != nil {
		return "", fail(err)
	}
	out, err := r.run(ctx, "umask 077; mktemp -d /var/tmp/livemirror-node.XXXXXXXX", nil, nil)
	dir := strings.TrimSpace(out)
	if err != nil || !regexp.MustCompile(`^/var/tmp/livemirror-node\.[A-Za-z0-9]{8}$`).MatchString(dir) {
		return "", fail(withOutput(errors.Join(err, errors.New("no temporary directory")), out))
	}
	if err := r.upload(ctx, dir+"/install.sh", strings.NewReader(string(script))); err != nil {
		return dir, fail(err)
	}
	if err = m.fetch(ctx, r, dir, arch, s); err == nil {
		return dir, nil
	} else if ctx.Err() != nil {
		return dir, ctx.Err()
	}
	s.log("GitHub: " + err.Error())
	m.Log.Info("the node gets the package from this server", "github", err.Error())
	s.progress(0, 0)
	s.note("از GitHub گرفته نشد؛ از همین سرور فرستاده می‌شود")
	b, err := m.Releases.Package(ctx, arch)
	if err != nil {
		return dir, fail(err)
	}
	defer b.Close()
	file, err := os.Open(b.Path)
	if err != nil {
		return dir, fail(err)
	}
	defer file.Close()
	s.note("%s (%s) · از همین سرور", b.Name, units.FormatBytes(b.Size))
	var sent int64
	body := readerFunc(func(p []byte) (int, error) {
		n, err := file.Read(p)
		sent += int64(n)
		s.progress(sent, b.Size)
		return n, err
	})
	if err := r.upload(ctx, dir+"/"+b.Name, body); err != nil {
		return dir, fail(err)
	}
	if err := r.upload(ctx, dir+"/SHA256SUMS", strings.NewReader(b.SHA256+"  "+b.Name+"\n")); err != nil {
		return dir, fail(err)
	}
	return dir, nil
}

// fetchScript downloads the published package on the new server and checks it.
// It gives up soon when GitHub is blocked or crawls there: this server can
// send the package too. "@ DONE TOTAL" lines tell the progress.
const fetchScript = `cd "$DIR" && umask 077 || exit 1
command -v curl >/dev/null || { echo "curl is not installed"; exit 1; }
get() { curl -fsSL --proto =https --proto-redir =https --connect-timeout 8 --speed-limit 30000 --speed-time 15 "$@"; }
get --max-time 20 -o sums "${URL}SHA256SUMS" || exit 1
awk -v n="$NAME" '$2 == n || $2 == "*" n' sums >SHA256SUMS
[ -s SHA256SUMS ] || { echo "the release has no $NAME"; exit 1; }
get --max-time 600 -D head -o "$NAME" "$URL$NAME" &
pid=$!
while kill -0 $pid 2>/dev/null; do
  sleep 0.3
  echo "@ $(stat -c %s "$NAME" 2>/dev/null || echo 0) $(tr -d '\r' <head 2>/dev/null | awk 'tolower($1) == "content-length:" {n = $2} END {print n + 0}')"
done
wait $pid || exit 1
rm -f sums head
sha256sum -c SHA256SUMS >/dev/null || { echo "the checksum does not match"; exit 1; }`

// fetch lets the new server get the package from GitHub itself.
func (m *Manager) fetch(ctx context.Context, r *remote, dir, arch string, s *setup) error {
	if !releaseRe.MatchString(m.Version) {
		return fmt.Errorf("version %s is not a published release", m.Version)
	}
	name := fmt.Sprintf("livemirror_%s_linux_%s.tar.gz", m.Version, arch)
	s.note("دریافت از GitHub: %s", name)
	var size int64
	out, err := r.run(ctx, fmt.Sprintf("DIR=%s URL=%s NAME=%s\n%s", quote(dir), quote(m.Releases.url()), quote(name), fetchScript), nil, func(line string) {
		var done, total int64
		if n, _ := fmt.Sscanf(line, "@ %d %d", &done, &total); n == 2 && total >= done && total > 0 {
			size = total
			s.progress(done, total)
		}
	})
	if err != nil {
		return errors.New(cmp.Or(lastLines(progressRe.ReplaceAllString(out, ""), 1), err.Error()))
	}
	s.note("%s (%s) · از GitHub", name, units.FormatBytes(size))
	return nil
}

var progressRe = regexp.MustCompile(`(?m)^@ .*$`)

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// runInstaller runs install.sh. It is detached from the connection: a broken
// connection must not kill a package manager half way.
func (m *Manager) runInstaller(ctx context.Context, r *remote, n store.Node, f serverFacts, dir string, s *setup) error {
	args := fmt.Sprintf("--package %s --ip %s --port %d --yes", quote(dir+"/livemirror_"+m.Version+"_linux_"+f.arch+".tar.gz"), quote(n.IP), f.panelPort)
	if f.installed != "" {
		args += " --reinstall"
	}
	script := fmt.Sprintf(`set -e
mkdir -p /etc/livemirror
echo %s >%s
cd %s
: >log
export LIVEMIRROR_HIDE_LOGIN=1
setsid flock -w 900 %s sh -c 'bash install.sh "$@" >log 2>&1 </dev/null; echo $? >exit' - %s >/dev/null 2>&1 </dev/null &
pid=$!
tail -n +1 -s 0.3 -f --pid=$pid log
[ -s exit ] || { echo "ERROR: the installer did not run"; exit 1; }
exit "$(cat exit)"`, quote(n.ID), setupMarker, quote(dir), setupLock, args)
	var problems []string
	out, err := r.run(ctx, script, nil, func(line string) {
		line = strings.TrimRight(ansiRe.ReplaceAllString(line, ""), " ")
		if title, ok := strings.CutPrefix(line, "==> "); ok && (strings.HasPrefix(title, "Getting LiveMirror") || strings.HasPrefix(title, "Installing LiveMirror")) {
			s.begin("install")
		}
		t := strings.TrimSpace(line)
		if p, ok := strings.CutPrefix(t, "✗ "); ok {
			problems = append(problems, p)
		} else if p, ok := strings.CutPrefix(t, "ERROR: "); ok {
			problems = append(problems, p)
		}
		s.log(line)
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		detail := strings.Join(problems, "\n")
		if len(problems) == 0 || strings.Contains(detail, "see the messages above") {
			detail = lastLines(ansiRe.ReplaceAllString(out, ""), 8)
		}
		if detail == "" {
			detail = err.Error()
		}
		return &Error{Code: "install", Msg: "نصب روی سرور کامل نشد", Detail: detail}
	}
	s.begin("install")
	return nil
}

// storageScript lists the directories that livemirror-root may create on a
// node. Only root writes the file: the daemon there can not extend it.
const storageScript = `set -e
umask 027
f=/etc/livemirror/storage-roots
touch "$f"
cat "$f" - | sort -u >"$f.new"
chown root:livemirror "$f.new"
mv -f "$f.new" "$f"`

func (m *Manager) storageRoots(ctx context.Context, o options) string {
	if o.DataDir != "" {
		return o.DataDir + "\n"
	}
	var b strings.Builder
	list, _ := m.Store.ListMirrors(ctx)
	for _, mir := range list {
		if dataDirRe.MatchString(mir.Root) {
			b.WriteString(mir.Root + "\n")
		}
	}
	return b.String()
}

// nodeSettings are the daemon settings of this server that make sense on
// another one.
func (m *Manager) nodeSettings(f serverFacts) string {
	var v map[string]json.RawMessage
	if json.Unmarshal(m.Settings, &v) != nil {
		return "{}"
	}
	var disk struct {
		MinFree int64 `json:"min_free"`
	}
	_ = json.Unmarshal(v["disk"], &disk)
	if disk.MinFree > f.Disk/4 {
		delete(v, "disk") // made for a larger disk
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// join gives the new server its identity.
func (m *Manager) join(ctx context.Context, r *remote, n store.Node, s *setup) error {
	fail := func(err error, out string) error {
		return &Error{Code: "join", Msg: "کانال امن بین دو سرور ساخته نشد", Detail: withOutput(err, out).Error()}
	}
	// The daemon may just be starting again with its new settings.
	csr, err := r.run(ctx, `for i in 1 2 3 4 5 6 7 8 9 10; do
  if out=$(/usr/local/bin/livemirror node csr 2>&1); then echo "$out"; exit 0; fi
  sleep 1
done
echo "$out"; exit 1`, nil, nil)
	if err != nil {
		return fail(err, csr)
	}
	answer, err := m.answer(ctx, n, []byte(csr), r.from)
	if err != nil {
		return fail(err, "")
	}
	req, _ := json.Marshal(answer)
	if out, err := r.run(ctx, "/usr/local/bin/livemirror node join -", strings.NewReader(string(req)), nil); err != nil {
		return fail(err, out)
	}
	out, err := r.run(ctx, fmt.Sprintf(`p=%d
if systemctl is-active --quiet firewalld 2>/dev/null; then
  firewall-cmd -q --permanent --add-port=$p/tcp && firewall-cmd -q --reload && echo "firewalld: $p/tcp"
elif command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
  ufw allow $p/tcp >/dev/null && echo "ufw: $p/tcp"
fi`, n.Port), nil, s.log)
	if err != nil {
		s.warn("پورت %d در فایروال سرور باز نشد: %s", n.Port, lastLines(out, 2))
	}
	return m.joined(ctx, n)
}

// answer signs the certificate request of a new node.
func (m *Manager) answer(ctx context.Context, n store.Node, csr []byte, from string) (JoinRequest, error) {
	ca, err := m.authority(ctx, true)
	if err != nil {
		return JoinRequest{}, err
	}
	cert, err := ca.SignNode(csr, n.ID)
	return JoinRequest{ID: n.ID, Name: n.Name, Port: n.Port, PrimaryIP: from, Primary: m.Hostname,
		CA: string(ca.PEM()), Cert: string(cert)}, err
}

// joined records that the node has its identity.
func (m *Manager) joined(ctx context.Context, n store.Node) error {
	_, err := m.modify(ctx, n.ID, func(n *store.Node) {
		o := parseOptions(*n)
		o.Joined = true
		n.State, n.Error, n.Options = stateActive, "", o.String()
	})
	return err
}

// reach waits until the node answers on the channel.
func (m *Manager) reach(ctx context.Context, lv *live, n store.Node, s *setup) error {
	c, err := m.client(ctx, lv, n)
	if err != nil {
		return err
	}
	for deadline := time.Now().Add(25 * time.Second); ; {
		st, err := c.status(ctx)
		if err == nil {
			m.saw(lv, st)
			s.note("TLS 1.3 دوطرفه · هر دو سرور با گواهی اختصاصی")
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return &Error{Code: "channel", Msg: fmt.Sprintf("این سرور به پورت %d آن سرور نمی‌رسد. اگر فایروال ارائه‌دهندهٔ سرور فعال است، این پورت را باز کنید و ادامه دهید", n.Port),
				Detail: err.Error()}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// readLogin fetches the panel login that install.sh created. An account that
// existed before is left alone and its password is not known.
func (m *Manager) readLogin(ctx context.Context, r *remote, n store.Node, f serverFacts, fresh bool, s *setup) {
	c := &Credentials{URL: fmt.Sprintf("https://%s/", net.JoinHostPort(n.IP, strconv.Itoa(f.panelPort)))}
	if fresh {
		out, err := r.run(ctx, "cat /root/livemirror-panel-credentials.txt", nil, nil)
		if err == nil {
			for _, line := range strings.Split(out, "\n") {
				if v, ok := strings.CutPrefix(line, "user: "); ok {
					c.User = strings.TrimSpace(v)
				}
				if v, ok := strings.CutPrefix(line, "password: "); ok {
					c.Password = strings.TrimSpace(v)
				}
			}
		}
	}
	s.setLogin(c)
}

// ------------------------------------------------------------------ over the channel

func (m *Manager) complete(ctx context.Context, lv *live, s *setup, id string) error {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return err
	}
	s.begin("channel")
	if err := m.reach(ctx, lv, n, s); err != nil {
		return err
	}
	return m.finish(ctx, lv, s, id)
}

// finish copies certificates and configuration and looks at the result.
func (m *Manager) finish(ctx context.Context, lv *live, s *setup, id string) error {
	n, err := m.Store.GetNode(ctx, id)
	if err != nil {
		return err
	}
	s.begin("certs")
	warnings, err := m.sync(ctx, lv, n, func(kind, subject string) {
		if kind == "warning" {
			s.warn("%s", subject)
			return
		}
		s.begin(kind)
		s.item(subject)
	})
	m.record(lv, n, warnings, err)
	if err != nil {
		return &Error{Code: "sync", Msg: "پیکربندی روی Node اعمال نشد", Detail: err.Error()}
	}
	m.persist(ctx, lv, n)
	s.begin("verify")
	if err := m.verify(ctx, n, s); err != nil {
		return err
	}
	m.firstCopy(ctx, n)
	if m.Alerts != nil {
		m.Alerts.Event(context.WithoutCancel(ctx), alerts.RuleNodeAdded, n.ID, "Node «"+n.Name+"» اضافه شد",
			fmt.Sprintf("سرور %s نصب شد و پیکربندی میرورها را از این سرور می‌گیرد.", n.IP))
	}
	return nil
}

// verify asks the new server for every domain, the way a visitor would.
func (m *Manager) verify(ctx context.Context, n store.Node, s *setup) error {
	list, err := m.Store.ListMirrors(ctx)
	if err != nil {
		return err
	}
	total := 0
	for _, mir := range list {
		if !mir.Enabled {
			continue
		}
		for _, d := range mir.Domains {
			if total++; total > 100 {
				return nil
			}
			var want string
			if mir.TLSCert != "" {
				if c, err := m.certificate(ctx, mir); err == nil {
					want = c.SHA256()
				}
			}
			if err := probe(ctx, n.IP, d, want); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.warn("%s: %v", d, err)
				continue
			}
			s.item(d)
		}
	}
	if total == 0 {
		s.note("هنوز میرور فعالی وجود ندارد؛ هر میروری که بسازید خودکار روی این Node هم می‌آید")
	}
	return nil
}

// probe checks that the server at ip answers for domain through LiveMirror;
// chain is the fingerprint of the certificate it must show ("" = plain HTTP).
func probe(ctx context.Context, ip, domain, chain string) error {
	host := domain
	if strings.HasPrefix(host, "*.") {
		host = "livemirror-check" + host[1:]
	}
	scheme, port := "http", "80"
	if chain != "" {
		scheme, port = "https", "443"
	}
	var err error
	for try := range 8 { // nginx opens new ports a moment after the reload
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if err = probeAt(ctx, scheme, net.JoinHostPort(ip, port), host, chain); !errors.Is(err, syscall.ECONNREFUSED) {
			break
		}
	}
	return err
}

func probeAt(ctx context.Context, scheme, addr, host, chain string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, addr)
		},
		// The certificate is compared with the one that was sent: a chain
		// this server does not trust (its own CA) is fine.
		TLSClientConfig: &tls.Config{ServerName: host, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if got := chainSHA256(cs); got != chain {
				return errors.New("گواهی دیگری نشان می‌دهد")
			}
			return nil
		}},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, scheme+"://"+host+"/", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) && ue.Unwrap() != nil {
			err = ue.Unwrap()
		}
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if chain == "" && resp.StatusCode/100 != 3 && resp.Header.Get("X-LiveMirror-Cache") == "" {
		return errors.New("پاسخ از LiveMirror نیست")
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		return fmt.Errorf("سایت بالا آمد، اما Node به سرور مبدأ نمی‌رسد (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func chainSHA256(cs tls.ConnectionState) string {
	h := sha256.New()
	for _, c := range cs.PeerCertificates {
		h.Write(encodeCert(c.Raw))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
