package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"livemirror/internal/alerts"
	"livemirror/internal/backup"
	"livemirror/internal/client"
	"livemirror/internal/config"
	"livemirror/internal/model"
	"livemirror/internal/monitor"
	"livemirror/internal/queue"
	"livemirror/internal/store"
	"livemirror/internal/units"
)

// ---------------------------------------------------------------- backup

func cmdBackup(g globals, c *client.Client, args []string) error {
	if len(args) > 0 && (args[0] == "list" || args[0] == "ls") {
		var out struct {
			Dir      string        `json:"dir"`
			Interval string        `json:"interval"`
			Keep     int           `json:"keep"`
			Backups  []backup.Info `json:"backups"`
		}
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/backups", nil, &out, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, out)
			return nil
		}
		fmt.Printf("dir: %s   every: %s   keep: %d\n", out.Dir, out.Interval, out.Keep)
		w := table()
		fmt.Fprintln(w, "TIME\tSIZE\tFILE")
		for _, b := range out.Backups {
			fmt.Fprintf(w, "%s\t%s\t%s\n", b.Time.Local().Format("2006-01-02 15:04:05"), humanBytes(b.Size), b.Path)
		}
		return w.Flush()
	}
	if len(args) > 0 {
		return errors.New("usage: livemirror backup [list]")
	}
	var info backup.Info
	if err := c.Do(ctx(), http.MethodPost, "/api/v1/backups", nil, &info, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, info)
		return nil
	}
	fmt.Printf("backup written: %s (%s)\n", info.Path, humanBytes(info.Size))
	return nil
}

// cmdRestore replaces the database with a backup. It stops the daemon (and
// its socket, which would start it again), keeps the current database next
// to the backups, and starts everything again; the daemon re-syncs nginx
// from the restored database on start.
func cmdRestore(g globals, args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: livemirror restore [-yes] BACKUP.db")
	}
	if os.Geteuid() != 0 {
		return errors.New("restore must run as root")
	}
	src := fs.Arg(0)
	cfg, err := config.Load(g.configPath)
	if err != nil {
		return err
	}
	svc, err := user.Lookup("livemirror")
	if err != nil {
		return fmt.Errorf("user livemirror: %w", err)
	}
	uid, _ := strconv.Atoi(svc.Uid)
	gid, _ := strconv.Atoi(svc.Gid)

	// Validate a private copy first: integrity check and migrations to the
	// schema of this version.
	dbDir := filepath.Dir(cfg.DBPath)
	tmp := filepath.Join(dbDir, ".restore-"+strconv.FormatInt(time.Now().Unix(), 10)+".db")
	if err := copyFile(src, tmp, 0o640); err != nil {
		return err
	}
	defer os.Remove(tmp)
	c2, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	st, err := store.Open(c2, tmp)
	if err != nil {
		return fmt.Errorf("%s is not a usable LiveMirror database: %w", src, err)
	}
	res, err := st.Check(c2)
	var mirrors []model.Mirror
	if err == nil {
		mirrors, err = st.ListMirrors(c2)
	}
	st.Close()
	if err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity check of %s failed:\n%s", src, res)
	}
	for _, sfx := range []string{"-wal", "-shm"} {
		os.Remove(tmp + sfx)
	}
	fmt.Printf("%s: integrity ok, %d mirror(s)\n", src, len(mirrors))
	for _, m := range mirrors {
		fmt.Printf("  %s  %s  ->  %s\n", m.ID, strings.Join(m.Domains, ","), m.Root)
	}
	if !*yes {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("not a terminal: add -yes to confirm")
		}
		fmt.Printf("Replace %s with this backup? livemirror will be stopped for a moment. [y/N] ", cfg.DBPath)
		var a string
		fmt.Scanln(&a)
		if a != "y" && a != "Y" && a != "yes" {
			return errors.New("cancelled")
		}
	}

	if out, err := exec.Command("systemctl", "stop", "livemirror.socket", "livemirror.service").CombinedOutput(); err != nil {
		return fmt.Errorf("stop livemirror: %v: %s", err, out)
	}
	start := func() error {
		out, err := exec.Command("systemctl", "start", "livemirror.socket", "livemirror.service").CombinedOutput()
		if err != nil {
			return fmt.Errorf("start livemirror: %v: %s", err, out)
		}
		return nil
	}
	keep := filepath.Join(cfg.Backup.Dir, "livemirror.db.before-restore-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(cfg.Backup.Dir, 0o750); err != nil {
		start()
		return err
	}
	if _, err := os.Stat(cfg.DBPath); err == nil {
		if err := os.Rename(cfg.DBPath, keep); err != nil {
			start()
			return err
		}
		for _, sfx := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(cfg.DBPath + sfx); err == nil {
				os.Rename(cfg.DBPath+sfx, keep+sfx)
			}
		}
		fmt.Println("previous database kept as", keep)
	}
	if err := os.Rename(tmp, cfg.DBPath); err != nil {
		start()
		return err
	}
	if err := os.Chown(cfg.DBPath, uid, gid); err != nil {
		return err
	}
	if err := start(); err != nil {
		return err
	}
	fmt.Println("database restored; livemirror started (nginx is re-synced from the database). Check: livemirror doctor")
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// ---------------------------------------------------------------- doctor

type checkResult struct {
	Status string `json:"status"` // ok | warn | fail | info
	Area   string `json:"area"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

type doctor struct {
	nginxWarnings string // output of nginx -t ("conflicting server name" ...)
	g             globals
	c             *client.Client
	cfg           config.Config
	results       []checkResult
	root          bool
	uptime        time.Duration // of the daemon
}

func (d *doctor) add(status, area, detail, hint string) {
	d.results = append(d.results, checkResult{status, area, detail, hint})
}
func (d *doctor) ok(area, f string, a ...any)   { d.add("ok", area, fmt.Sprintf(f, a...), "") }
func (d *doctor) info(area, f string, a ...any) { d.add("info", area, fmt.Sprintf(f, a...), "") }
func (d *doctor) warn(area, hint, f string, a ...any) {
	d.add("warn", area, fmt.Sprintf(f, a...), hint)
}
func (d *doctor) fail(area, hint, f string, a ...any) {
	d.add("fail", area, fmt.Sprintf(f, a...), hint)
}

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func cmdDoctor(g globals, c *client.Client, args []string) error {
	d := &doctor{g: g, c: c, root: os.Geteuid() == 0}
	if !d.root {
		d.warn("privileges", "sudo livemirror doctor", "not running as root: several checks are skipped")
	}
	cfg, err := config.Load(g.configPath)
	if err != nil {
		d.fail("config", "fix "+g.configPath, "%v", err)
		cfg = config.Default()
	} else {
		d.ok("config", "%s is valid", g.configPath)
	}
	d.cfg = cfg

	d.checkSystemd()
	d.checkKernel()
	d.checkSudo()
	d.checkNginx()
	up := d.checkDaemon()
	if up {
		d.checkMirrors()
		d.checkPipeline()
		d.checkAlertsBackups()
		d.checkPanel()
		d.checkPanelDomain()
	}
	d.checkSELinux()
	d.checkTime()
	d.checkFirewall()
	d.checkMetrics()
	return d.print()
}

func (d *doctor) print() error {
	if d.g.json {
		printJSON(os.Stdout, d.results)
	} else {
		color := term.IsTerminal(int(os.Stdout.Fd()))
		sym := map[string]string{"ok": "✓", "warn": "!", "fail": "✗", "info": "·"}
		col := map[string]string{"ok": "\033[32m", "warn": "\033[33m", "fail": "\033[31m", "info": "\033[90m"}
		for _, r := range d.results {
			s := sym[r.Status]
			if color {
				s = col[r.Status] + s + "\033[0m"
			}
			fmt.Printf("%s %-15s %s\n", s, r.Area, r.Detail)
			if r.Hint != "" {
				fmt.Printf("  %-15s → %s\n", "", r.Hint)
			}
		}
	}
	var fails, warns int
	for _, r := range d.results {
		switch r.Status {
		case "fail":
			fails++
		case "warn":
			warns++
		}
	}
	if !d.g.json {
		fmt.Printf("\n%d failed, %d warnings, %d checks\n", fails, warns, len(d.results))
	}
	if fails > 0 {
		return fmt.Errorf("%d check(s) failed", fails)
	}
	return nil
}

func (d *doctor) checkSystemd() {
	for _, u := range []string{"livemirror.socket", "livemirror.service"} {
		act, _ := run("systemctl", "is-active", u)
		en, _ := run("systemctl", "is-enabled", u)
		switch {
		case act != "active":
			d.fail("systemd", "systemctl enable --now "+u, "%s is %s", u, act)
		case en != "enabled":
			d.warn("systemd", "systemctl enable "+u, "%s is active but %s at boot", u, en)
		default:
			d.ok("systemd", "%s active and enabled", u)
		}
	}
	fi, err := os.Stat(d.cfg.NotifySocket)
	switch {
	case err != nil:
		d.fail("notify socket", "systemctl restart livemirror.socket", "%v", err)
	case fi.Mode()&os.ModeSocket == 0:
		d.fail("notify socket", "", "%s is not a socket", d.cfg.NotifySocket)
	default:
		grp := ""
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			if g, err := user.LookupGroupId(strconv.Itoa(int(st.Gid))); err == nil {
				grp = g.Name
			}
		}
		if fi.Mode().Perm()&0o020 == 0 || grp != d.cfg.NotifySocketGroup {
			d.fail("notify socket", "check SocketGroup= in livemirror.socket",
				"%s is %v group %s: nginx (group %s) can not write to it", d.cfg.NotifySocket, fi.Mode().Perm(), grp, d.cfg.NotifySocketGroup)
		} else {
			d.ok("notify socket", "%s writable by group %s", d.cfg.NotifySocket, grp)
		}
	}
}

func (d *doctor) checkKernel() {
	b, err := os.ReadFile("/proc/sys/net/unix/max_dgram_qlen")
	if err != nil {
		return
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if n < 8192 {
		d.warn("kernel", "install deploy/sysctl.livemirror.conf as /etc/sysctl.d/90-livemirror.conf, then restart livemirror.socket",
			"net.unix.max_dgram_qlen=%d: request notifications are lost in traffic bursts", n)
	} else {
		d.ok("kernel", "net.unix.max_dgram_qlen=%d", n)
	}
}

func (d *doctor) checkSudo() {
	for _, h := range []string{"/usr/local/libexec/livemirror/livemirror-cert", "/usr/local/libexec/livemirror/livemirror-selinux"} {
		if fi, err := os.Stat(h); err != nil || fi.Mode()&0o111 == 0 {
			d.fail("helpers", "re-run deploy/install.sh", "%s is missing", h)
		}
	}
	if !d.root {
		return
	}
	const f = "/etc/sudoers.d/livemirror"
	b, err := os.ReadFile(f)
	if err != nil {
		d.fail("sudo", "re-run deploy/install.sh", "%v", err)
		return
	}
	if out, err := run("visudo", "-cf", f); err != nil {
		d.fail("sudo", "re-run deploy/install.sh", "%s: %s", f, out)
		return
	}
	if !bytes.Contains(b, []byte("livemirror-selinux")) || !bytes.Contains(b, []byte("livemirror-cert")) {
		d.warn("sudo", "re-run deploy/install.sh", "%s is from an older version", f)
		return
	}
	testCmd := d.cfg.Nginx.TestCmd
	if len(testCmd) > 2 && testCmd[0] == "sudo" && testCmd[1] == "-n" {
		testCmd = testCmd[2:]
	}
	if _, err := run("sudo", append([]string{"-n", "-l", "-U", "livemirror"}, testCmd...)...); err != nil {
		d.fail("sudo", "check "+f, "the livemirror user may not run nginx -t through sudo")
		return
	}
	d.ok("sudo", "livemirror may test/reload nginx and run its helpers")
}

func (d *doctor) checkNginx() {
	if act, _ := run("systemctl", "is-active", "nginx"); act != "active" {
		d.fail("nginx", "systemctl enable --now nginx", "nginx is %s", act)
	}
	if !d.root {
		return
	}
	out, err := run("nginx", "-t")
	if err != nil {
		d.fail("nginx", "fix the reported file", "nginx -t failed: %s", lastLine(out))
		return
	}
	d.nginxWarnings = out
	full, err := run("nginx", "-T")
	if err != nil {
		return
	}
	inc := "include " + filepath.Join(d.cfg.Nginx.SitesDir, "*.conf")
	if !strings.Contains(full, "livemirror_notify") || !strings.Contains(full, inc) {
		d.fail("nginx", "re-run deploy/install.sh (installs /etc/nginx/conf.d/livemirror.conf)",
			"the LiveMirror include is not loaded by nginx")
		return
	}
	d.ok("nginx", "configuration valid, LiveMirror include loaded")
	if _, err := os.Stat(d.cfg.Nginx.TrustedCA); err != nil {
		d.fail("nginx", "set nginx.trusted_ca in the config to "+config.DefaultTrustedCA(),
			"CA bundle %s (nginx.trusted_ca) not found: HTTPS origins can not be verified", d.cfg.Nginx.TrustedCA)
	}
	if b, err := os.ReadFile("/etc/nginx/nginx.conf"); err == nil {
		if m := strings.Fields(grepLine(string(b), "worker_connections")); len(m) >= 2 {
			if n, _ := strconv.Atoi(strings.TrimSuffix(m[1], ";")); n > 0 && n < 4096 {
				d.warn("nginx", "set worker_connections 8192; (events{}) and worker_rlimit_nofile 65536; in nginx.conf",
					"worker_connections %d limits concurrent downloads per worker", n)
			}
		}
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func grepLine(s, word string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, word) {
			return l
		}
	}
	return ""
}

func (d *doctor) checkDaemon() bool {
	var h struct {
		Version string  `json:"version"`
		Uptime  float64 `json:"uptime_seconds"`
	}
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/health", nil, &h, nil); err != nil {
		d.fail("daemon", "journalctl -u livemirror -n 50", "%v", err)
		return false
	}
	d.uptime = time.Duration(h.Uptime) * time.Second
	d.ok("daemon", "version %s, up %s", h.Version, d.uptime)
	return true
}

type mirrorFull struct {
	model.Mirror
}

func (d *doctor) checkMirrors() {
	var list []mirrorFull
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/mirrors", nil, &list, nil); err != nil {
		d.fail("mirrors", "", "%v", err)
		return
	}
	if len(list) == 0 {
		d.warn("mirrors", "livemirror mirror add ... (or the panel)", "no mirror defined")
		return
	}
	var disks []queue.MirrorDisk
	_ = d.c.Do(ctx(), http.MethodGet, "/api/v1/disk", nil, &disks, nil)
	var health []monitor.MirrorHealth
	_ = d.c.Do(ctx(), http.MethodGet, "/api/v1/monitor", nil, &health, nil)
	local := localIPs()
	ngxUID, ngxGIDs := lookupNginx(d.cfg.NotifySocketGroup)
	selinux := selinuxEnabled()

	for _, m := range list {
		area := "mirror " + m.ID
		if !m.Enabled {
			d.info(area, "disabled")
			continue
		}
		// root: owner and nginx access
		fi, err := os.Stat(m.Root)
		if err != nil {
			d.fail(area, "", "root %s: %v", m.Root, err)
		} else {
			owner := ""
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				if u, err := user.LookupId(strconv.Itoa(int(st.Uid))); err == nil {
					owner = u.Username
				}
			}
			if owner != "livemirror" {
				d.fail(area, "chown -R livemirror: "+m.Root, "root %s is owned by %s, not livemirror", m.Root, owner)
			} else if p := blockedFor(m.Root, ngxUID, ngxGIDs); p != "" {
				d.fail(area, "chmod o+x (or g+x for group nginx) on "+p, "nginx can not reach %s: no access to %s", m.Root, p)
			} else {
				d.ok(area, "root %s (owner livemirror, readable by nginx)", m.Root)
			}
			if selinux {
				if lbl := fileLabel(m.Root); !strings.Contains(lbl, ":httpd_sys_content_t:") {
					d.fail(area, "/usr/local/libexec/livemirror/livemirror-selinux label "+m.Root,
						"SELinux label of %s is %q, nginx needs httpd_sys_content_t", m.Root, lbl)
				}
			}
		}
		for _, dk := range disks {
			if dk.MirrorID == m.ID && dk.FSTotal > 0 && dk.FSFree < dk.FSReserve*2 {
				d.warn(area, "free space or set a quota", "only %s free on the filesystem of %s", units.FormatBytes(dk.FSFree), m.Root)
			}
		}
		d.checkRouting(area, m.Mirror)
		if m.OriginAuth != nil {
			d.checkOriginAuth(area, m.ID)
		}
		// DNS
		for _, dom := range m.Domains {
			addrs, err := net.LookupHost(dom)
			switch {
			case err != nil:
				d.warn(area, "create the DNS record", "%s does not resolve: %v", dom, err)
			case !anyLocal(addrs, local):
				d.warn(area, "expected before the DNS cut-over; otherwise fix the record",
					"%s resolves to %s, not to this server", dom, strings.Join(addrs, ", "))
			default:
				d.ok(area, "%s resolves to this server", dom)
			}
		}
		for _, h := range health {
			if h.ID != m.ID {
				continue
			}
			if p := h.Probe; p != nil && !p.Up {
				d.fail(area, "check the origin and outbound network/proxy", "origin %s is down: %s", m.Origin, p.Error)
			} else if p != nil {
				d.ok(area, "origin reachable (%d ms)", p.LatencyMS)
			} else {
				d.info(area, "origin not probed yet (the daemon started recently); run doctor again in a minute")
			}
			if ct := h.Cert; ct != nil && ct.Error == "" {
				switch {
				case ct.DaysLeft < 7:
					d.fail(area, "livemirror mirror cert "+m.ID+" issue", "certificate expires in %d days", ct.DaysLeft)
				case ct.DaysLeft < 21:
					d.warn(area, "check certbot renewal: certbot renew --dry-run", "certificate expires in %d days", ct.DaysLeft)
				default:
					d.ok(area, "certificate valid for %d days", ct.DaysLeft)
				}
			}
		}
		if m.TLSCert != "" {
			if _, err := exec.LookPath("certbot"); err == nil {
				if timer, act := certbotTimer(); act != "active" && strings.HasPrefix(m.TLSCert, "/etc/letsencrypt/") {
					d.warn(area, "systemctl enable --now "+timer, "automatic certificate renewal (%s) is %s", timer, act)
				}
			}
		}
	}
}

// checkPipeline sends a real request through nginx for a stored file and
// waits for its notification: proves nginx -> notify socket -> daemon works
// (permissions, SELinux, socket activation).
func (d *doctor) checkPipeline() {
	var mirrors []model.Mirror
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/mirrors", nil, &mirrors, nil); err != nil {
		return
	}
	for _, m := range mirrors {
		if !m.Enabled || len(m.Domains) == 0 {
			continue
		}
		var files struct {
			Files []store.FileRecord `json:"files"`
		}
		if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/files?mirror="+url.QueryEscape(m.ID)+"&sort=recent&limit=1", nil, &files, nil); err != nil || len(files.Files) == 0 {
			continue
		}
		f := files.Files[0]
		before, err := d.notifications()
		if err != nil {
			return
		}
		port := "80"
		if len(d.cfg.Nginx.ListenHTTP) > 0 {
			port = strings.TrimPrefix(d.cfg.Nginx.ListenHTTP[0], "*:")
			if _, p, err := net.SplitHostPort(port); err == nil {
				port = p
			}
		}
		// Token mirrors cache under a token-free path; a real request carries a
		// token segment that nginx strips. Insert a placeholder so the probe
		// maps back to the stored file instead of being read as the token.
		probePath := f.Path
		if m.OriginAuth != nil {
			probePath = m.OriginAuth.InsertToken(f.Path, "_doctor")
		}
		req, _ := http.NewRequest(http.MethodHead, "http://127.0.0.1:"+port+(&url.URL{Path: probePath}).EscapedPath(), nil)
		req.Host = m.Domains[0]
		hc := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := hc.Do(req)
		if err != nil {
			d.fail("pipeline", "is nginx listening on port "+port+"?", "request through nginx failed: %v", err)
			return
		}
		resp.Body.Close()
		if c := resp.Header.Get("X-LiveMirror-Cache"); resp.StatusCode != 200 || c != "HIT" {
			d.fail("pipeline", "livemirror files reconcile "+m.ID, "%s%s: status %d, cache %q (expected 200 HIT from disk)", m.Domains[0], f.Path, resp.StatusCode, c)
			return
		}
		for i := 0; i < 30; i++ {
			time.Sleep(100 * time.Millisecond)
			if n, err := d.notifications(); err == nil && n > before {
				d.ok("pipeline", "nginx served %s from disk and notified the daemon", f.Path)
				return
			}
		}
		hint := "check /var/log/nginx/livemirror-" + m.ID + ".error.log for 'send() to syslog failed'"
		if selinuxEnabled() {
			hint += "; SELinux: ausearch -m avc -ts recent -c nginx"
		}
		d.fail("pipeline", hint, "nginx served the file but the daemon received no notification")
		return
	}
	d.info("pipeline", "no stored file yet: end-to-end notification test skipped")
}

func (d *doctor) notifications() (int64, error) {
	var st struct {
		Since struct {
			Notifications int64 `json:"notifications"`
		} `json:"since_start"`
	}
	err := d.c.Do(ctx(), http.MethodGet, "/api/v1/stats", nil, &st, nil)
	return st.Since.Notifications, err
}

func (d *doctor) checkAlertsBackups() {
	var cfg alerts.Config
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/alerts/config", nil, &cfg, nil); err == nil {
		n := 0
		for _, ch := range cfg.Channels {
			if ch.Enabled {
				n++
			}
		}
		switch {
		case !cfg.Enabled:
			d.warn("alerts", "panel → هشدارها → قوانین", "notifications are switched off")
		case n == 0:
			d.warn("alerts", "panel → هشدارها → کانال‌های اعلان", "no notification channel: alerts are only shown in the panel")
		default:
			d.ok("alerts", "%d notification channel(s) enabled", n)
		}
	}
	var b struct {
		Interval string        `json:"interval"`
		Backups  []backup.Info `json:"backups"`
	}
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/backups", nil, &b, nil); err == nil {
		iv, _ := model.ParseDuration(b.Interval)
		switch {
		case len(b.Backups) == 0:
			d.warn("backups", "livemirror backup", "no database backup in %s yet", d.cfg.Backup.Dir)
		case iv > 0 && time.Since(b.Backups[0].Time) > 2*iv.D()+time.Hour:
			d.warn("backups", "journalctl -u livemirror | grep backup", "newest backup is from %s", b.Backups[0].Time.Local().Format("2006-01-02 15:04"))
		default:
			d.ok("backups", "newest %s (%s), %d kept", b.Backups[0].Time.Local().Format("2006-01-02 15:04"), humanBytes(b.Backups[0].Size), len(b.Backups))
		}
	}
}

func (d *doctor) checkPanel() {
	var st struct {
		Configured  bool     `json:"configured"`
		TOTPEnabled bool     `json:"totp_enabled"`
		URLs        []string `json:"urls"`
		Restricted  bool     `json:"restricted"`
	}
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/panel/status", nil, &st, nil); err != nil {
		return
	}
	switch {
	case !st.Configured:
		d.fail("panel", "livemirror panel passwd", "no admin account")
	case !st.TOTPEnabled:
		d.warn("panel", "panel → تنظیمات → ورود دومرحله‌ای", "two-factor login is off")
	default:
		d.ok("panel", "admin account with two-factor login")
	}
	if !st.Restricted && d.cfg.Panel.Listen != "" {
		d.info("panel", "reachable from any address (%s); restrict it with: livemirror panel allow IP", strings.Join(st.URLs, " "))
	}
	if _, err := os.Stat("/root/livemirror-panel-credentials.txt"); err == nil {
		d.warn("panel", "change the password in the panel, then rm /root/livemirror-panel-credentials.txt",
			"the initial password file still exists")
	}
}

func (d *doctor) checkPanelDomain() {
	var st struct {
		Domain string `json:"domain"`
		URL    string `json:"url"`
		Cert   *struct {
			DaysLeft *int   `json:"days_left"`
			Error    string `json:"error"`
		} `json:"certificate"`
	}
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/panel/domain", nil, &st, nil); err != nil {
		return
	}
	area := "panel domain"
	if st.Domain == "" {
		d.info(area, "not set: the panel is only reachable on IP:port (livemirror panel domain DOMAIN)")
		return
	}
	if st.Cert == nil {
		d.fail(area, "livemirror panel domain "+st.Domain, "%s has no certificate yet: the panel is not served on it", st.Domain)
		return
	}
	switch {
	case st.Cert.Error != "" || st.Cert.DaysLeft == nil:
		d.warn(area, "livemirror panel domain", "can not read the certificate of %s: %s", st.Domain, st.Cert.Error)
	case *st.Cert.DaysLeft < 7:
		d.fail(area, "livemirror panel domain "+st.Domain, "certificate of %s expires in %d days", st.Domain, *st.Cert.DaysLeft)
	case *st.Cert.DaysLeft < 21:
		d.warn(area, "check certbot renewal: certbot renew --dry-run", "certificate of %s expires in %d days", st.Domain, *st.Cert.DaysLeft)
	default:
		d.ok(area, "%s: certificate valid for %d days", st.Domain, *st.Cert.DaysLeft)
	}
	sock := d.cfg.Panel.ProxySocket
	if fi, err := os.Stat(sock); err != nil {
		d.fail(area, "journalctl -u livemirror | grep 'panel proxy'", "proxy socket %s missing: %v", sock, err)
		return
	} else if fi.Mode().Perm()&0o007 != 0 {
		d.fail(area, "restart livemirror", "proxy socket %s is accessible to everyone (mode %04o)", sock, fi.Mode().Perm())
	}
	// End to end: through nginx on this host, with the public certificate.
	port := "443"
	if len(d.cfg.Nginx.ListenHTTPS) > 0 {
		port = strings.TrimPrefix(d.cfg.Nginx.ListenHTTPS[0], "*:")
		if _, p, err := net.SplitHostPort(port); err == nil {
			port = p
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	hc := &http.Client{Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(c context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(c, network, net.JoinHostPort("127.0.0.1", port))
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Get("https://" + st.Domain + "/")
	if err != nil {
		d.fail(area, "nginx -t; tail /var/log/nginx/livemirror-panel.error.log", "https://%s/ through nginx: %v", st.Domain, err)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("LiveMirror")) {
		hint := "tail /var/log/nginx/livemirror-panel.error.log"
		if selinuxEnabled() {
			hint += "; SELinux: ausearch -m avc -ts recent -c nginx"
		}
		d.fail(area, hint, "https://%s/ answered %d instead of the panel", st.Domain, resp.StatusCode)
		return
	}
	d.ok(area, "%s serves the panel (trusted certificate, through nginx)", st.URL)
}

func (d *doctor) checkSELinux() {
	if !selinuxEnabled() {
		d.info("selinux", "disabled (nothing to configure)")
		return
	}
	mode := "permissive"
	if b, _ := os.ReadFile("/sys/fs/selinux/enforce"); strings.TrimSpace(string(b)) == "1" {
		mode = "enforcing"
	}
	if !d.root {
		d.info("selinux", "%s (run as root for details)", mode)
		return
	}
	problems := 0
	if out, _ := run("semodule", "-l"); !containsWord(out, "livemirror") {
		d.fail("selinux", "deploy/selinux/setup.sh", "policy module livemirror is not loaded (%s)", mode)
		problems++
	}
	if out, _ := run("getsebool", "httpd_can_network_connect"); !strings.HasSuffix(out, "on") {
		d.fail("selinux", "setsebool -P httpd_can_network_connect 1", "nginx may not connect to origins (%s)", out)
		problems++
	}
	if lbl := fileLabel(filepath.Dir(d.cfg.NotifySocket)); !strings.Contains(lbl, ":httpd_var_run_t:") {
		d.fail("selinux", "deploy/selinux/setup.sh", "%s is labelled %q, expected httpd_var_run_t", filepath.Dir(d.cfg.NotifySocket), lbl)
		problems++
	}
	if out, err := run("ausearch", "-m", "avc", "-ts", "today", "-c", "nginx"); err == nil && strings.Contains(out, "denied") {
		n := strings.Count(out, "denied")
		d.warn("selinux", "ausearch -m avc -ts today -c nginx | audit2why", "%d AVC denial(s) for nginx today", n)
		problems++
	}
	if problems == 0 {
		d.ok("selinux", "%s; module, boolean and labels in place, no nginx denials today", mode)
	}
}

func containsWord(s, w string) bool {
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == w {
			return true
		}
	}
	return false
}

func (d *doctor) checkTime() {
	out, err := run("timedatectl", "show", "-p", "NTPSynchronized", "--value")
	if err != nil {
		return
	}
	if out != "yes" {
		d.warn("time", "timedatectl set-ntp true (chronyd or systemd-timesyncd)", "clock is not NTP-synchronised: two-factor codes and certificates depend on it")
	} else {
		d.ok("time", "clock synchronised")
	}
}

// certbotTimer returns the renewal timer of the installed certbot
// (RHEL/EPEL, Debian/Ubuntu package, snap) and its state.
func certbotTimer() (name, state string) {
	for _, t := range []string{"certbot-renew.timer", "certbot.timer", "snap.certbot.renew.timer"} {
		act, _ := run("systemctl", "is-active", t)
		if act == "active" {
			return t, act
		}
		if out, _ := run("systemctl", "list-unit-files", t, "--no-legend"); strings.HasPrefix(out, t) {
			name, state = t, act
		}
	}
	if name == "" {
		return "certbot-renew.timer", "missing"
	}
	return name, state
}

func (d *doctor) checkFirewall() {
	if act, _ := run("systemctl", "is-active", "firewalld"); act != "active" {
		d.checkUFW()
		return
	}
	if !d.root {
		return
	}
	out, err := run("firewall-cmd", "--list-all")
	if err != nil {
		return
	}
	open := func(svc, port string) bool {
		return strings.Contains(out, " "+svc+" ") || strings.Contains(out, " "+svc+"\n") ||
			strings.HasSuffix(out, " "+svc) || strings.Contains(out, port+"/tcp")
	}
	for _, p := range [][2]string{{"http", "80"}, {"https", "443"}} {
		if !open(p[0], p[1]) {
			d.warn("firewall", "firewall-cmd --permanent --add-service="+p[0]+" && firewall-cmd --reload", "port %s is not open in firewalld", p[1])
		}
	}
	if _, port, err := net.SplitHostPort(d.cfg.Panel.Listen); err == nil && port != "" && !strings.Contains(out, port+"/tcp") {
		d.info("firewall", "panel port %s is not open in firewalld (fine if you reach it through a VPN/tunnel)", port)
	}
}

// checkUFW covers Debian/Ubuntu servers without firewalld.
func (d *doctor) checkUFW() {
	out, err := run("ufw", "status")
	if err != nil || !d.root {
		d.info("firewall", "neither firewalld nor ufw is active")
		return
	}
	if !strings.Contains(out, "Status: active") {
		d.info("firewall", "ufw is not active")
		return
	}
	allowed := func(port string) bool {
		for _, l := range strings.Split(out, "\n") {
			f := strings.Fields(l)
			if len(f) >= 2 && strings.Contains(l, "ALLOW") &&
				(f[0] == port || f[0] == port+"/tcp" || f[0] == "Nginx" || (port == "80" && f[0] == "WWW") || (port == "443" && f[0] == "WWW")) {
				return true
			}
		}
		return false
	}
	for _, p := range []string{"80", "443"} {
		if !allowed(p) {
			d.warn("firewall", "ufw allow "+p+"/tcp", "port %s is not open in ufw", p)
		}
	}
	if _, port, err := net.SplitHostPort(d.cfg.Panel.Listen); err == nil && port != "" && !strings.HasPrefix(d.cfg.Panel.Listen, "127.") && !allowed(port) {
		d.info("firewall", "panel port %s is not open in ufw (fine if you reach it through a VPN/tunnel)", port)
	}
}

func (d *doctor) checkMetrics() {
	if d.cfg.Metrics.Listen == "" {
		return
	}
	host, port, err := net.SplitHostPort(d.cfg.Metrics.Listen)
	if err != nil {
		return
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		d.warn("metrics", "", "%s: %v", d.cfg.Metrics.Listen, err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		d.ok("metrics", "http://%s/metrics", net.JoinHostPort(host, port))
	} else {
		d.warn("metrics", "", "/healthz answered %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------- helpers

func selinuxEnabled() bool {
	_, err := os.Stat("/sys/fs/selinux/enforce")
	return err == nil
}

func fileLabel(p string) string {
	buf := make([]byte, 256)
	n, err := syscall.Getxattr(p, "security.selinux", buf)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(buf[:n]), "\x00")
}

func localIPs() map[string]bool {
	out := map[string]bool{}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			out[ipn.IP.String()] = true
		}
	}
	return out
}

func anyLocal(addrs []string, local map[string]bool) bool {
	for _, a := range addrs {
		if local[a] {
			return true
		}
	}
	return false
}

// nginxUser is the worker user from the "user" directive of nginx.conf
// (nginx on RHEL, www-data on Debian/Ubuntu).
func nginxUser() string {
	if b, err := os.ReadFile("/etc/nginx/nginx.conf"); err == nil {
		if m := nginxUserRe.FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	for _, n := range []string{"nginx", "www-data"} {
		if _, err := user.Lookup(n); err == nil {
			return n
		}
	}
	return "nobody"
}

var nginxUserRe = regexp.MustCompile(`(?m)^\s*user\s+([A-Za-z0-9_.-]+)[^;]*;`)

func lookupNginx(group string) (uid int, gids map[int]bool) {
	uid, gids = -1, map[int]bool{}
	if u, err := user.Lookup(nginxUser()); err == nil {
		uid, _ = strconv.Atoi(u.Uid)
		if g, err := strconv.Atoi(u.Gid); err == nil {
			gids[g] = true
		}
		if ids, err := u.GroupIds(); err == nil {
			for _, s := range ids {
				if g, err := strconv.Atoi(s); err == nil {
					gids[g] = true
				}
			}
		}
	}
	if g, err := user.LookupGroup(group); err == nil {
		if id, err := strconv.Atoi(g.Gid); err == nil {
			gids[id] = true
		}
	}
	return uid, gids
}

// blockedFor returns the first directory on the way to root that the nginx
// user can not enter (or root itself when it can not list it), from the
// classic mode bits (ACLs are not considered).
func blockedFor(root string, uid int, gids map[int]bool) string {
	allowed := func(fi os.FileInfo, bit os.FileMode) bool {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return true
		}
		m := fi.Mode().Perm()
		switch {
		case int(st.Uid) == uid:
			return m&(bit<<6) != 0
		case gids[int(st.Gid)]:
			return m&(bit<<3) != 0
		}
		return m&bit != 0
	}
	p := filepath.Clean(root)
	var chain []string
	for q := p; ; q = filepath.Dir(q) {
		chain = append([]string{q}, chain...)
		if q == "/" {
			break
		}
	}
	for _, q := range chain {
		fi, err := os.Stat(q)
		if err != nil {
			return q
		}
		if !allowed(fi, 0o1) {
			return q
		}
	}
	if fi, err := os.Stat(p); err == nil && !allowed(fi, 0o4) {
		return p
	}
	return ""
}

// checkOriginAuth reports whether the origin token for a token mirror is
// currently available (the helper runs and returns a valid JWT).
func (d *doctor) checkOriginAuth(area, id string) {
	var v struct {
		Configured  bool `json:"configured"`
		HasSecret   bool `json:"has_secret"`
		FromPrimary bool `json:"from_primary"`
		Status      *struct {
			HasToken  bool   `json:"has_token"`
			LastError string `json:"last_error"`
		} `json:"status"`
	}
	if err := d.c.Do(ctx(), http.MethodGet, "/api/v1/mirrors/"+id+"/origin-auth", nil, &v, nil); err != nil {
		d.warn(area, "", "could not read origin-auth status: %v", err)
		return
	}
	hasToken := v.Status != nil && v.Status.HasToken
	switch {
	case v.FromPrimary && hasToken:
		d.ok(area, "origin token available (sent by the primary server)")
	case v.FromPrimary && d.uptime < time.Minute: // tokens are only kept in memory
		d.warn(area, "wait half a minute", "the primary server has not sent the origin token since the start of the daemon")
	case v.FromPrimary:
		d.fail(area, "check this node and the mirror's token in the panel of the primary server", "the primary server has not sent an origin token")
	case !v.HasSecret:
		d.fail(area, "set the license key in the panel", "origin auth is on but no license key is stored")
	case !hasToken:
		hint := "check the token helper and license key"
		msg := "origin token is not available"
		if v.Status != nil && v.Status.LastError != "" {
			msg += ": " + v.Status.LastError
		}
		d.fail(area, hint, "%s", msg)
	default:
		d.ok(area, "origin token available (auto-refreshed before expiry)")
	}
}

// checkRouting verifies that nginx hands requests for each domain of the
// mirror to the LiveMirror server block, and not to another site of the
// same server (an older config for the domain, a default_server, or any
// HTTPS site while the mirror has no certificate). A random probe file in
// the ACME webroot is served only by LiveMirror's server blocks.
func (d *doctor) checkRouting(area string, m model.Mirror) {
	if !d.root || !m.Enabled {
		return
	}
	dir := filepath.Join(d.cfg.Nginx.AcmeRoot, ".well-known", "acme-challenge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	name := fmt.Sprintf("livemirror-doctor-%d", time.Now().UnixNano())
	token := name + "-ok"
	f := filepath.Join(dir, name)
	if err := os.WriteFile(f, []byte(token), 0o644); err != nil {
		return
	}
	defer os.Remove(f)

	port := func(listen []string, def string) string {
		if len(listen) == 0 {
			return ""
		}
		p := strings.TrimPrefix(listen[0], "*:")
		if _, pp, err := net.SplitHostPort(p); err == nil {
			p = pp
		}
		if p == "" {
			p = def
		}
		return p
	}
	probe := func(scheme, p, domain string) (bool, string) {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		hc := &http.Client{Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DialContext: func(c context.Context, network, _ string) (net.Conn, error) {
					return dialer.DialContext(c, network, net.JoinHostPort("127.0.0.1", p))
				},
				// Routing is checked here, not the certificate.
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: domain},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := hc.Get(scheme + "://" + domain + "/.well-known/acme-challenge/" + name)
		if err != nil {
			return false, err.Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == token {
			return true, ""
		}
		return false, fmt.Sprintf("answered %d%s", resp.StatusCode, serverHint(resp))
	}
	for _, dom := range m.Domains {
		conflict := strings.Contains(d.nginxWarnings, `conflicting server name "`+dom+`"`)
		if p := port(d.cfg.Nginx.ListenHTTP, "80"); p != "" {
			if ok, why := probe("http", p, dom); ok {
				d.ok(area, "http://%s reaches LiveMirror", dom)
			} else {
				hint := "another nginx site serves " + dom + ": remove it from that site's server_name (grep -rn '" + dom + "' /etc/nginx/), then nginx -t && systemctl reload nginx"
				if conflict {
					why += "; nginx -t: conflicting server name"
				}
				d.fail(area, hint, "http://%s is answered by another nginx site, not LiveMirror (%s)", dom, why)
			}
		}
		p := port(d.cfg.Nginx.ListenHTTPS, "443")
		if p == "" {
			continue
		}
		if m.TLSCert == "" {
			d.warn(area, "issue it in the panel (mirror → SSL) or: livemirror mirror cert "+m.ID+" issue",
				"https://%s has no LiveMirror certificate yet: HTTPS requests go to another site of this server and are not mirrored", dom)
			continue
		}
		if ok, why := probe("https", p, dom); ok {
			d.ok(area, "https://%s reaches LiveMirror", dom)
		} else {
			d.fail(area, "another nginx site serves "+dom+" on HTTPS: grep -rn '"+dom+"' /etc/nginx/",
				"https://%s is answered by another nginx site, not LiveMirror (%s)", dom, why)
		}
	}
}

// serverHint names what answered, when the response says so.
func serverHint(resp *http.Response) string {
	if c := resp.Header.Get("X-LiveMirror-Cache"); c != "" {
		return ", LiveMirror header present"
	}
	if s := resp.Header.Get("Server"); s != "" {
		return ", Server: " + s
	}
	return ""
}
