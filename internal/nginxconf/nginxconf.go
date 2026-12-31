// Package nginxconf renders one nginx server block per mirror and applies the
// set transactionally: backup, write, `nginx -t`, reload, and automatic
// rollback when the test or the reload fails.
package nginxconf

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/pathutil"
)

type Settings struct {
	SitesDir     string
	BackupDir    string
	KeepBackups  int
	TestCmd      []string
	ReloadCmd    []string
	Resolver     string
	TrustedCA    string
	LogDir       string
	AcmeRoot     string
	ListenHTTP   []string
	ListenHTTPS  []string
	NotifySocket string
	PanelSocket  string // panel proxy socket; "" = no panel domain support
	ProxySocket  string // origin-auth proxy socket; "" = origin auth unavailable
	// AcmeUpstream, on a node, returns the address of the primary server,
	// which holds the certbot challenges. Nil or "" = this server does.
	AcmeUpstream func() string
}

func (s Settings) acmeUpstream() (string, error) {
	if s.AcmeUpstream == nil {
		return "", nil
	}
	addr := s.AcmeUpstream()
	if addr == "" {
		return "", nil
	}
	ip := net.ParseIP(addr)
	if ip == nil {
		return "", fmt.Errorf("invalid address of the primary server: %q", addr)
	}
	if ip.To4() == nil {
		return "[" + ip.String() + "]", nil
	}
	return ip.String(), nil
}

var (
	listenRe   = regexp.MustCompile(`^(?:\[[0-9a-fA-F:]+\]:|[0-9.]+:|\*:)?[0-9]{1,5}$`)
	resolverRe = regexp.MustCompile(`^[0-9a-fA-F:.\[\] ]+$`)
	safePathRe = regexp.MustCompile(`^/[A-Za-z0-9._/@+-]*$`)
)

func (s Settings) validate() error {
	for _, l := range append(slices.Clone(s.ListenHTTP), s.ListenHTTPS...) {
		if !listenRe.MatchString(l) {
			return fmt.Errorf("invalid listen value %q", l)
		}
	}
	paths := []string{s.TrustedCA, s.LogDir, s.AcmeRoot, s.NotifySocket}
	if s.ProxySocket != "" {
		paths = append(paths, s.ProxySocket)
	}
	for _, p := range paths {
		if !safePathRe.MatchString(p) {
			return fmt.Errorf("unsafe path in nginx settings: %q", p)
		}
	}
	return nil
}

// Resolvers returns the configured resolver, or the nameservers listed in
// /etc/resolv.conf (nginx does not read resolv.conf itself).
func (s Settings) Resolvers() (string, error) {
	if r := strings.TrimSpace(s.Resolver); r != "" {
		if !resolverRe.MatchString(r) {
			return "", fmt.Errorf("invalid resolver %q", r)
		}
		return r, nil
	}
	var out []string
	if f, err := os.Open("/etc/resolv.conf"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 || fields[0] != "nameserver" {
				continue
			}
			ip := net.ParseIP(strings.Split(fields[1], "%")[0])
			if ip == nil {
				continue
			}
			if ip.To4() != nil {
				out = append(out, ip.String())
			} else {
				out = append(out, "["+ip.String()+"]")
			}
		}
		f.Close()
	}
	if len(out) == 0 {
		return "1.1.1.1 8.8.8.8", nil
	}
	return strings.Join(out, " "), nil
}

type siteData struct {
	model.Mirror
	ServerNames    string
	OriginBase     string
	OriginHost     string // Host header (host[:port])
	OriginHostname string // SNI / certificate name
	Resolver       string
	TrustedCA      string
	AccessLog      string
	ErrorLog       string
	AcmeRoot       string
	AcmeUpstream   string
	NotifySocket   string
	ProxySocket    string
	TmpDir         string
	ListenHTTP     []string
	ListenHTTPS    []string
	TLS            bool
	AuthAuto       bool   // origin auth in automatic (prefix-less) mode
	AuthRewrite    string // nginx regex that strips the JWT token segment
}

var siteTmpl = template.Must(template.New("site").Parse(generatedHeader + `
# mirror: {{.ID}}
# origin: {{.OriginBase}}
# root:   {{.Root}}

server {
{{- range .ListenHTTP}}
    listen {{.}};
{{- end}}
{{- if .TLS}}
{{- range .ListenHTTPS}}
    listen {{.}} ssl;
{{- end}}
    ssl_certificate     "{{.TLSCert}}";
    ssl_certificate_key "{{.TLSKey}}";
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:livemirror_tls:10m;
    ssl_session_timeout 1h;
{{- end}}
    server_name {{.ServerNames}};

    root "{{.Root}}";
    server_tokens off;
    autoindex off;
    sendfile on;
    tcp_nopush on;

    access_log "{{.AccessLog}}" livemirror_main;
    error_log  "{{.ErrorLog}}" warn;

    resolver {{.Resolver}} valid=300s ipv6=off;
    resolver_timeout 5s;

    set $lm_origin "{{.OriginBase}}";

    # A file mirror only answers GET and HEAD.
    if ($request_method !~ ^(GET|HEAD)$) {
        return 405;
    }
    # Refuse traversal tricks before anything reaches the disk or the origin.
    if ($request_uri ~* "(/\.\.|%2e%2e|%2e\.|\.%2e|%00)") {
        return 400;
    }

    # Partial downloads of the LiveMirror worker are never served.
    location ^~ /{{.TmpDir}}/ {
        return 404;
    }

    # certbot --webroot challenges.
{{template "acme" .}}

{{- if .OriginAuth}}
    # Origin authentication (opt-in): the origin expects a short-lived token as
    # a path segment. The client's token is ignored and stripped, so the file is
    # cached without it; misses go to the daemon, which inserts our own current
    # token and fetches from the origin.
{{- range .OriginAuth.TokenPrefixes}}
    location ^~ {{.}}/ {
        # The path as sent is tried too: clients that pass their token as
        # HTTP Basic credentials send a token-free path.
        set $lm_orig $uri;
        rewrite "^{{.}}/[^/]+(/.*)?$" "{{.}}$1" break;
        try_files $lm_orig $uri @livemirror_auth;
        add_header X-LiveMirror-Cache HIT always;

        access_log "{{$.AccessLog}}" livemirror_main;
        access_log syslog:server=unix:{{$.NotifySocket}},facility=local7,severity=info,tag=livemirror,nohostname livemirror_notify;
    }
{{- end}}

    location @livemirror_auth {
        proxy_pass http://unix:{{.ProxySocket}};
        proxy_set_header Host $host;
        proxy_set_header X-LiveMirror-Mirror "{{.ID}}";
        proxy_set_header X-LiveMirror-Request $request_uri;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Accept-Encoding "";
        proxy_buffering on;
        proxy_max_temp_file_size 0;
        proxy_connect_timeout 15s;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        add_header X-LiveMirror-Cache MISS always;
    }
{{- end}}

    # HIT: the file is already on local disk.
    # HITs are reported too (aggregated in memory by the daemon) for LRU
    # eviction and statistics.
    location / {
{{- if .AuthAuto}}
        # Automatic origin auth: the segment at a fixed position is the client's
        # token (any value); strip it for the cache lookup. Public products of
        # the origin carry no token, so the path as sent is tried first. Misses
        # go to the daemon, which decides per product whether to insert our own
        # token at the same position.
        set $lm_orig $uri;
        rewrite "{{.AuthRewrite}}" "$1$2" break;
        try_files $lm_orig $uri @livemirror_auth;
{{- else}}
        try_files $uri @livemirror_origin;
{{- end}}
        add_header X-LiveMirror-Cache HIT always;

        access_log "{{.AccessLog}}" livemirror_main;
        access_log syslog:server=unix:{{.NotifySocket}},facility=local7,severity=info,tag=livemirror,nohostname livemirror_notify;
    }

    # MISS: stream from the origin right away and notify LiveMirror, which
    # downloads the file in the background into the same path under root.
    location @livemirror_origin {
        proxy_pass $lm_origin$request_uri;
        proxy_set_header Host "{{.OriginHost}}";
        proxy_ssl_name "{{.OriginHostname}}";
        proxy_redirect "{{.OriginBase}}/" /;
{{- template "proxy" .}}
    }

    # The origin redirected (often to a CDN with a signed, short-lived URL
    # the client may not be able to reach): follow it here, so the client
    # gets the file from this server and LiveMirror is notified (the last
    # upstream status is 200).
    location @livemirror_redirect {
        set $lm_redirect $upstream_http_location;
        if ($lm_redirect !~* "^https?://") {
            set $lm_redirect $lm_origin$lm_redirect;
        }
        proxy_pass $lm_redirect;
{{- template "proxy" .}}
    }
}
{{define "acme"}}    location ^~ /.well-known/acme-challenge/ {
        root "{{.AcmeRoot}}";
        default_type text/plain;
{{- if .AcmeUpstream}}
        # This server is a node: the primary server renews the certificates.
        try_files $uri @livemirror_acme;
    }
    location @livemirror_acme {
        proxy_pass http://{{.AcmeUpstream}};
        proxy_set_header Host $host;
        proxy_connect_timeout 5s;
{{- else}}
        try_files $uri =404;
{{- end}}
    }{{end}}{{define "proxy"}}
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Accept-Encoding "";
        proxy_set_header Cookie "";
        proxy_set_header Authorization "";
        proxy_set_header Referer "";

        proxy_ssl_server_name on;
        proxy_ssl_verify on;
        proxy_ssl_verify_depth 4;
        proxy_ssl_trusted_certificate "{{.TrustedCA}}";
        proxy_ssl_protocols TLSv1.2 TLSv1.3;
        proxy_ssl_session_reuse on;

        proxy_connect_timeout 15s;
        proxy_send_timeout 60s;
        proxy_read_timeout 120s;
        proxy_buffering on;
        proxy_max_temp_file_size 0;

        proxy_intercept_errors on;
        recursive_error_pages on;
        error_page 301 302 303 307 308 = @livemirror_redirect;

        proxy_hide_header Set-Cookie;
        proxy_hide_header Strict-Transport-Security;
        proxy_hide_header Alt-Svc;
        proxy_hide_header Report-To;
        proxy_hide_header NEL;
        proxy_hide_header Server-Timing;
        proxy_hide_header CF-RAY;
        proxy_hide_header CF-Cache-Status;
        add_header X-LiveMirror-Cache MISS always;

        access_log "{{.AccessLog}}" livemirror_main;
        access_log syslog:server=unix:{{.NotifySocket}},facility=local7,severity=info,tag=livemirror,nohostname livemirror_notify;
{{- end}}
`))

// FileName is the config file of a mirror inside SitesDir.
func FileName(id string) string { return id + ".conf" }

// Render produces the server block of one mirror.
func Render(s Settings, m model.Mirror) ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := m.Normalize(); err != nil {
		return nil, fmt.Errorf("mirror %s: %w", m.ID, err)
	}
	if m.OriginAuth != nil && s.ProxySocket == "" {
		return nil, fmt.Errorf("mirror %s uses origin authentication but no proxy socket is configured", m.ID)
	}
	u, err := url.Parse(m.Origin)
	if err != nil {
		return nil, err
	}
	resolver, err := s.Resolvers()
	if err != nil {
		return nil, err
	}
	acme, err := s.acmeUpstream()
	if err != nil {
		return nil, err
	}
	d := siteData{
		AcmeUpstream:   acme,
		Mirror:         m,
		ServerNames:    strings.Join(m.Domains, " "),
		OriginBase:     m.Origin,
		OriginHost:     u.Host,
		OriginHostname: u.Hostname(),
		Resolver:       resolver,
		TrustedCA:      s.TrustedCA,
		AccessLog:      filepath.Join(s.LogDir, "livemirror-"+m.ID+".access.log"),
		ErrorLog:       filepath.Join(s.LogDir, "livemirror-"+m.ID+".error.log"),
		AcmeRoot:       s.AcmeRoot,
		NotifySocket:   s.NotifySocket,
		ProxySocket:    s.ProxySocket,
		TmpDir:         pathutil.TmpDirName,
		ListenHTTP:     s.ListenHTTP,
		ListenHTTPS:    s.ListenHTTPS,
		TLS:            m.TLSCert != "" && len(s.ListenHTTPS) > 0,
	}
	if m.OriginAuth != nil && m.OriginAuth.Auto() {
		d.AuthAuto = true
		// Keep (TokenSegment-1) leading segments, then strip the token segment,
		// whatever the client put there (any value is accepted and ignored).
		lead := strings.Repeat("/[^/]+", m.OriginAuth.TokenSegment-1)
		d.AuthRewrite = "^(" + lead + ")/[^/]+(/.*)$"
	}
	var buf bytes.Buffer
	if err := siteTmpl.Execute(&buf, d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderAll renders every enabled mirror, plus the panel domain when one is
// set. Disabled mirrors get no server block (their domains stop being
// served by LiveMirror). ipMirror ("" = none) also answers requests made to an
// IP address of the server.
func RenderAll(s Settings, mirrors []model.Mirror, panel model.PanelSite, ipMirror string) (map[string][]byte, error) {
	out := map[string][]byte{}
	onIP := false
	for _, m := range mirrors {
		if !m.Enabled {
			continue
		}
		b, err := Effective(s, m)
		if err != nil {
			return nil, err
		}
		if m.ID == ipMirror {
			if b, err = AnswerIP(b); err != nil {
				return nil, fmt.Errorf("mirror %s: %w", m.ID, err)
			}
			onIP = true
		}
		out[FileName(m.ID)] = b
	}
	if panel.Domain != "" {
		if id := DomainOwner(mirrors, panel.Domain); id != "" {
			return nil, fmt.Errorf("domain %s is used both by the panel and by mirror %s", panel.Domain, id)
		}
		b, err := RenderPanel(s, panel, onIP)
		if err != nil {
			return nil, err
		}
		out[PanelFile] = b
	}
	return out, nil
}

// DomainOwner returns the ID of the enabled mirror serving domain, or "".
func DomainOwner(mirrors []model.Mirror, domain string) string {
	for _, m := range mirrors {
		if !m.Enabled {
			continue
		}
		for _, d := range m.Domains {
			if strings.EqualFold(d, domain) {
				return m.ID
			}
		}
	}
	return ""
}

type ApplyResult struct {
	Changed    bool     `json:"changed"`
	Files      []string `json:"files"`
	Backup     string   `json:"backup,omitempty"`
	TestOutput string   `json:"test_output,omitempty"`
}

// ApplyError carries the nginx output of a failed test/reload.
type ApplyError struct {
	Stage  string
	Output string
	Err    error
}

func (e *ApplyError) Error() string {
	return fmt.Sprintf("nginx %s failed (previous configuration restored): %v\n%s", e.Stage, e.Err, e.Output)
}

type Applier struct {
	s  Settings
	mu sync.Mutex
	// OnFailure, when set, is called after a failed nginx test or reload
	// (the previous configuration has already been restored).
	OnFailure func(stage, output string)
}

func NewApplier(s Settings) *Applier { return &Applier{s: s} }

// Apply makes SitesDir contain exactly files and reloads nginx. Without
// force, nothing happens when the files are already identical.
func (a *Applier) Apply(ctx context.Context, files map[string][]byte, force bool) (*ApplyResult, error) {
	res, err := a.apply(ctx, files, force)
	var ae *ApplyError
	if errors.As(err, &ae) && a.OnFailure != nil {
		a.OnFailure(ae.Stage, ae.Output)
	}
	return res, err
}

func (a *Applier) apply(ctx context.Context, files map[string][]byte, force bool) (*ApplyResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := os.MkdirAll(a.s.SitesDir, 0o755); err != nil {
		return nil, err
	}
	current, err := readConfs(a.s.SitesDir)
	if err != nil {
		return nil, err
	}
	res := &ApplyResult{Files: slices.Sorted(maps.Keys(files))}
	if !force && maps.EqualFunc(current, files, bytes.Equal) {
		return res, nil
	}
	res.Changed = true

	if len(current) > 0 {
		res.Backup = filepath.Join(a.s.BackupDir, time.Now().UTC().Format("20060102T150405.000Z"))
		if err := writeDir(res.Backup, current); err != nil {
			return nil, fmt.Errorf("backup current config: %w", err)
		}
		a.pruneBackups()
	}

	restore := func() {
		_ = syncDir(a.s.SitesDir, current)
	}
	if err := syncDir(a.s.SitesDir, files); err != nil {
		restore()
		return nil, fmt.Errorf("write config: %w", err)
	}
	out, err := run(ctx, a.s.TestCmd)
	res.TestOutput = out
	if err != nil {
		restore()
		return res, &ApplyError{Stage: "test", Output: out, Err: err}
	}
	if out2, err := run(ctx, a.s.ReloadCmd); err != nil {
		restore()
		_, _ = run(ctx, a.s.ReloadCmd) // best effort: make nginx pick the restored files
		return res, &ApplyError{Stage: "reload", Output: out2, Err: err}
	}
	return res, nil
}

// Current returns the files currently in SitesDir.
func (a *Applier) Current() (map[string][]byte, error) { return readConfs(a.s.SitesDir) }

func run(ctx context.Context, argv []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func readConfs(dir string) (map[string][]byte, error) {
	out := map[string][]byte{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out[e.Name()] = b
	}
	return out, nil
}

// syncDir makes dir's *.conf files equal to files, writing each atomically.
func syncDir(dir string, files map[string][]byte) error {
	for name, content := range files {
		if strings.Contains(name, "/") || !strings.HasSuffix(name, ".conf") {
			return fmt.Errorf("bad config file name %q", name)
		}
		tmp := filepath.Join(dir, "."+name+".tmp")
		if err := os.WriteFile(tmp, content, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	existing, err := readConfs(dir)
	if err != nil {
		return err
	}
	for name := range existing {
		if _, keep := files[name]; !keep {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeDir(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o640); err != nil {
			return err
		}
	}
	return nil
}

func (a *Applier) pruneBackups() {
	keep := a.s.KeepBackups
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(a.s.BackupDir)
	if err != nil {
		return
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	for len(dirs) > keep {
		os.RemoveAll(filepath.Join(a.s.BackupDir, dirs[0]))
		dirs = dirs[1:]
	}
}
