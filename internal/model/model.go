// Package model holds the domain types shared by the store, queue and API.
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"livemirror/internal/units"
)

var (
	idRe         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)
	domainRe     = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	fsPathRe     = regexp.MustCompile(`^/[A-Za-z0-9._/@+-]*$`)
	originPathRe = regexp.MustCompile(`^(?:/[A-Za-z0-9._~!*'()+,=@%-]*)*$`)
)

// Roots that may never be (or contain) a mirror root.
var forbiddenTrees = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot",
	"/proc", "/sys", "/dev", "/run", "/root", "/var/lib/livemirror", "/var/lib/mysql"}

// Directories that are fine as parents but not as a root themselves.
var forbiddenExact = []string{"/", "/var", "/var/lib", "/home", "/mnt", "/srv", "/opt", "/tmp", "/var/www"}

// DefaultRevalidate is the revalidation interval of new mirrors.
const DefaultRevalidate = Duration(24 * time.Hour)

type Mirror struct {
	ID             string   `json:"id"`
	Domains        []string `json:"domains"`
	Origin         string   `json:"origin"`
	Root           string   `json:"root"`
	Enabled        bool     `json:"enabled"`
	MaxConcurrency int      `json:"max_concurrency"`
	MaxFileSize    int64    `json:"max_file_size"`
	TLSCert        string   `json:"tls_cert"`
	TLSKey         string   `json:"tls_key"`
	// RevalidateAfter: how long a stored file is trusted before it is
	// re-checked against the origin (0 = never).
	RevalidateAfter Duration `json:"revalidate_after"`
	// MaxDiskBytes caps the stored bytes; least recently used files are
	// evicted beyond it (0 = unlimited).
	MaxDiskBytes int64 `json:"max_disk_bytes"`
	// MaxBandwidth limits background downloads in bytes/s (0 = unlimited).
	MaxBandwidth int64  `json:"max_bandwidth"`
	Rules        []Rule `json:"rules"`
	// CheckRules are the server's rules for all mirrors, filled in by the store.
	CheckRules []CheckRule `json:"-"`
	// OriginAuth, when set, makes this mirror authenticate to its origin with a
	// token in the request path (opt-in; nil for an ordinary mirror).
	OriginAuth *OriginAuth `json:"origin_auth,omitempty"`
	// OriginAuthSecret is the license key handed to the token helper. It is
	// never serialised to the API (see HasSecret on OriginAuth instead) and is
	// stored in its own column.
	OriginAuthSecret string `json:"-"`
	// CustomNginx tells that NginxConf, edited by hand, replaces the generated
	// nginx configuration. NginxConfBase is the fingerprint of the generated
	// one at the time of the edit.
	CustomNginx   bool      `json:"custom_nginx,omitempty"`
	NginxConf     string    `json:"-"`
	NginxConfBase string    `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Duration is a time.Duration that is "24h"/"10m"/"0" in JSON.
type Duration time.Duration

func (d Duration) D() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return units.FormatDuration(time.Duration(d)) }

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		var secs int64
		if err := json.Unmarshal(b, &secs); err != nil {
			return fmt.Errorf("invalid duration %s", b)
		}
		*d = Duration(time.Duration(secs) * time.Second)
		return nil
	}
	v, err := ParseDuration(s)
	*d = v
	return err
}

// ParseDuration accepts Go durations plus "0"/"never" and a "d" (day) unit.
func ParseDuration(s string) (Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "0", "", "never", "off":
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		var days float64
		if _, err := fmt.Sscanf(strings.TrimSuffix(s, "d"), "%g", &days); err == nil && days > 0 {
			return Duration(time.Duration(days * float64(24*time.Hour))), nil
		}
	}
	v, err := time.ParseDuration(s)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid duration %q (examples: 10m, 6h, 7d, 0)", s)
	}
	return Duration(v), nil
}

// Rule overrides the mirror policy for matching paths; the first match wins.
//
// Match forms:
//   - "*.txt"            no slash: glob against the file name
//   - "/services/all/*"  starts with '/': glob against the full path ('*' stops at '/')
//   - "/latest/"         starts and ends with '/': path prefix
type Rule struct {
	Match string `json:"match"`
	// NoStore: always proxy, never keep a local copy.
	NoStore bool `json:"no_store,omitempty"`
	// Revalidate overrides RevalidateAfter (nil = mirror default, 0 = never).
	Revalidate *Duration `json:"revalidate,omitempty"`
}

func (r Rule) Matches(p string) bool {
	switch {
	case strings.HasPrefix(r.Match, "/") && strings.HasSuffix(r.Match, "/"):
		return strings.HasPrefix(p, r.Match)
	case strings.Contains(r.Match, "/"):
		ok, _ := path.Match(r.Match, p)
		return ok
	default:
		ok, _ := path.Match(r.Match, path.Base(p))
		return ok
	}
}

func (r Rule) String() string {
	switch {
	case r.NoStore:
		return r.Match + ":nostore"
	case r.Revalidate != nil:
		return r.Match + ":" + r.Revalidate.String()
	}
	return r.Match
}

// ParseRule parses the CLI form PATTERN:nostore or PATTERN:DURATION.
func ParseRule(s string) (Rule, error) {
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return Rule{}, fmt.Errorf("rule %q must look like PATTERN:nostore or PATTERN:10m", s)
	}
	r := Rule{Match: s[:i]}
	if act := strings.ToLower(s[i+1:]); act == "nostore" || act == "no-store" {
		r.NoStore = true
	} else {
		d, err := ParseDuration(act)
		if err != nil {
			return Rule{}, err
		}
		r.Revalidate = &d
	}
	return r, nil
}

// Policy is the effective behaviour for one path.
type Policy struct {
	NoStore    bool
	Revalidate time.Duration // 0 = never
}

// Policy is what applies to a file, from the mirror's own settings and the
// server's check rules.
func (m *Mirror) Policy(p string) Policy { return m.Decide(m.CheckRules, p).Policy }

// ownPolicy is the policy of the mirror's own settings, and whether one of its
// rules decided it.
func (m *Mirror) ownPolicy(p string) (Policy, bool) {
	for _, r := range m.Rules {
		if r.Matches(p) {
			pol := Policy{NoStore: r.NoStore, Revalidate: m.RevalidateAfter.D()}
			if r.Revalidate != nil {
				pol.Revalidate = r.Revalidate.D()
			}
			return pol, true
		}
	}
	return Policy{Revalidate: m.RevalidateAfter.D()}, false
}

// PrimaryDomain is the first domain: nginx reports it as $server_name.
func (m *Mirror) PrimaryDomain() string {
	if len(m.Domains) == 0 {
		return ""
	}
	return m.Domains[0]
}

// FetchURL builds the origin URL for a validated request path.
func (m *Mirror) FetchURL(p string) string {
	return m.Origin + (&url.URL{Path: p}).EscapedPath()
}

// Normalize validates the mirror and rewrites fields into canonical form.
// Everything that ends up in the nginx config is validated here, so the
// generator never has to escape anything.
func (m *Mirror) Normalize() error {
	var errs []error

	m.ID = strings.ToLower(strings.TrimSpace(m.ID))
	if !idRe.MatchString(m.ID) {
		errs = append(errs, errors.New("id must be 2-32 chars of a-z, 0-9 and '-' (not at the ends)"))
	}

	seen := map[string]bool{}
	var domains []string
	for _, d := range m.Domains {
		d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
		if d == "" || seen[d] {
			continue
		}
		if len(d) > 253 || !domainRe.MatchString(d) {
			errs = append(errs, fmt.Errorf("invalid domain %q", d))
			continue
		}
		seen[d] = true
		domains = append(domains, d)
	}
	if len(domains) == 0 {
		errs = append(errs, errors.New("at least one domain is required"))
	} else if len(domains) > 20 {
		errs = append(errs, errors.New("at most 20 domains per mirror"))
	}
	m.Domains = domains

	if origin, err := normalizeOrigin(m.Origin); err != nil {
		errs = append(errs, err)
	} else {
		m.Origin = origin
	}

	if root, err := normalizeRoot(m.Root); err != nil {
		errs = append(errs, err)
	} else {
		m.Root = root
	}

	if m.MaxConcurrency == 0 {
		m.MaxConcurrency = 2
	}
	if m.MaxConcurrency < 1 || m.MaxConcurrency > 32 {
		errs = append(errs, errors.New("max_concurrency must be between 1 and 32"))
	}
	if m.MaxFileSize < 0 {
		errs = append(errs, errors.New("max_file_size must be >= 0 (0 = unlimited)"))
	}

	if m.RevalidateAfter < 0 || (m.RevalidateAfter > 0 && m.RevalidateAfter.D() < time.Minute) {
		errs = append(errs, errors.New("revalidate_after must be 0 (never) or at least 1m"))
	}
	if m.MaxDiskBytes < 0 {
		errs = append(errs, errors.New("max_disk_bytes must be >= 0 (0 = unlimited)"))
	}
	if m.MaxBandwidth < 0 || (m.MaxBandwidth > 0 && m.MaxBandwidth < 16<<10) {
		errs = append(errs, errors.New("max_bandwidth must be 0 (unlimited) or at least 16K bytes/s"))
	}
	if len(m.Rules) > 100 {
		errs = append(errs, errors.New("at most 100 rules per mirror"))
	}
	if m.Rules == nil {
		m.Rules = []Rule{}
	}
	for i := range m.Rules {
		r := &m.Rules[i]
		r.Match = strings.TrimSpace(r.Match)
		if !validPattern(r.Match) {
			errs = append(errs, fmt.Errorf("rule %d: invalid pattern %q", i+1, r.Match))
		}
		if r.NoStore && r.Revalidate != nil {
			errs = append(errs, fmt.Errorf("rule %d: no_store and revalidate are exclusive", i+1))
		}
		if r.Revalidate != nil && *r.Revalidate != 0 && r.Revalidate.D() < time.Minute {
			errs = append(errs, fmt.Errorf("rule %d: revalidate must be 0 or at least 1m", i+1))
		}
	}

	if m.OriginAuth != nil {
		if err := m.OriginAuth.Normalize(); err != nil {
			errs = append(errs, err)
		}
		m.OriginAuthSecret = strings.TrimSpace(m.OriginAuthSecret)
		if len(m.OriginAuthSecret) > 4096 || strings.ContainsAny(m.OriginAuthSecret, "\x00\n\r") {
			errs = append(errs, errors.New("the license key must be one line under 4096 bytes"))
		}
		m.OriginAuth.HasSecret = m.OriginAuthSecret != ""
	} else {
		m.OriginAuthSecret = ""
	}

	m.TLSCert, m.TLSKey = strings.TrimSpace(m.TLSCert), strings.TrimSpace(m.TLSKey)
	if (m.TLSCert == "") != (m.TLSKey == "") {
		errs = append(errs, errors.New("tls_cert and tls_key must be set together"))
	}
	for _, p := range []string{m.TLSCert, m.TLSKey} {
		if p != "" && (!fsPathRe.MatchString(p) || filepath.Clean(p) != p) {
			errs = append(errs, fmt.Errorf("invalid TLS file path %q", p))
		}
	}
	return errors.Join(errs...)
}

func normalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return "", fmt.Errorf("invalid origin URL %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("origin must start with http:// or https://")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("origin must not contain credentials, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || (net.ParseIP(host) == nil && !domainRe.MatchString(host)) {
		return "", fmt.Errorf("invalid origin host %q", u.Hostname())
	}
	hostport := host
	if p := u.Port(); p != "" {
		if !regexp.MustCompile(`^[0-9]{1,5}$`).MatchString(p) {
			return "", fmt.Errorf("invalid origin port %q", p)
		}
		hostport = net.JoinHostPort(host, p)
	} else if strings.Contains(host, ":") {
		hostport = "[" + host + "]"
	}
	p := strings.TrimRight(u.EscapedPath(), "/")
	if !originPathRe.MatchString(p) {
		return "", fmt.Errorf("origin path %q contains unsupported characters", p)
	}
	return u.Scheme + "://" + hostport + p, nil
}

func normalizeRoot(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !filepath.IsAbs(raw) {
		return "", errors.New("root must be an absolute path")
	}
	root := filepath.Clean(raw)
	if !fsPathRe.MatchString(root) {
		return "", fmt.Errorf("root %q contains unsupported characters", root)
	}
	for _, f := range forbiddenExact {
		if root == f {
			return "", fmt.Errorf("root %q is too broad, use a dedicated sub-directory", root)
		}
	}
	for _, f := range forbiddenTrees {
		if root == f || strings.HasPrefix(root, f+"/") {
			return "", fmt.Errorf("root %q is inside the protected tree %s", root, f)
		}
	}
	return root, nil
}

// PathsOverlap reports whether one directory equals or contains the other.
func PathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

type JobStatus string

const (
	JobQueued  JobStatus = "queued"
	JobRunning JobStatus = "running"
	JobDone    JobStatus = "done"
	JobFailed  JobStatus = "failed"
)

func (s JobStatus) Valid() bool {
	switch s {
	case JobQueued, JobRunning, JobDone, JobFailed:
		return true
	}
	return false
}

type Job struct {
	ID            int64      `json:"id"`
	MirrorID      string     `json:"mirror_id"`
	Path          string     `json:"path"`
	Status        JobStatus  `json:"status"`
	Reason        string     `json:"reason"`
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	HTTPStatus    int        `json:"http_status,omitempty"`
	BytesTotal    int64      `json:"bytes_total"`
	BytesDone     int64      `json:"bytes_done"`
	MissCount     int        `json:"miss_count"`
	// ClientIP is the address of the client whose request last asked for the
	// file (empty for manual and refresh jobs).
	ClientIP   string     `json:"client_ip,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}
