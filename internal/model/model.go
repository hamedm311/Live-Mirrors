// Package model holds the domain types shared by the store, queue and API.
package model

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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

type Mirror struct {
	ID             string    `json:"id"`
	Domains        []string  `json:"domains"`
	Origin         string    `json:"origin"`
	Root           string    `json:"root"`
	Enabled        bool      `json:"enabled"`
	MaxConcurrency int       `json:"max_concurrency"`
	MaxFileSize    int64     `json:"max_file_size"`
	TLSCert        string    `json:"tls_cert"`
	TLSKey         string    `json:"tls_key"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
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
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}
