// Package config loads the LiveMirror daemon configuration.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"livemirror/internal/units"
)

// DefaultPath is where the daemon and the CLI look for the config file.
const DefaultPath = "/etc/livemirror/config.json"

// Duration is a time.Duration that reads/writes JSON as "30s", "5m", ...
type Duration struct{ time.Duration }

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string like \"30s\": %s", b)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Size is a byte count that reads "500M"/"2G" or a plain number from JSON.
type Size int64

func (s Size) MarshalJSON() ([]byte, error) { return json.Marshal(units.FormatBytes(int64(s))) }

func (s *Size) UnmarshalJSON(b []byte) error {
	var n int64
	if err := json.Unmarshal(b, &n); err == nil {
		*s = Size(n)
		return nil
	}
	var str string
	if err := json.Unmarshal(b, &str); err != nil {
		return fmt.Errorf("invalid size %s", b)
	}
	v, err := units.ParseSize(str)
	*s = Size(v)
	return err
}

type Config struct {
	DBPath            string           `json:"db_path"`
	NotifySocket      string           `json:"notify_socket"`
	NotifySocketGroup string           `json:"notify_socket_group"`
	AdminSocket       string           `json:"admin_socket"`
	AdminSocketGroup  string           `json:"admin_socket_group"`
	LogLevel          string           `json:"log_level"`
	Queue             QueueConfig      `json:"queue"`
	Download          DownloadConfig   `json:"download"`
	Disk              DiskConfig       `json:"disk"`
	Nginx             NginxConfig      `json:"nginx"`
	Panel             PanelConfig      `json:"panel"`
	Certs             CertsConfig      `json:"certs"`
	OriginAuth        OriginAuthConfig `json:"origin_auth"`
	// SELinuxHelper labels mirror roots for nginx when SELinux is enabled
	// (deploy/livemirror-selinux, run as root through sudo).
	SELinuxHelper []string         `json:"selinux_helper"`
	Metrics       MetricsConfig    `json:"metrics"`
	Backup        BackupConfig     `json:"backup"`
	RequestLog    RequestLogConfig `json:"request_log"`
}

// RequestLogConfig keeps the log of all requests (panel: request log) in its
// own database next to the main one, <db dir>/requests.db.
type RequestLogConfig struct {
	// Retention is how long requests are kept (0 disables the log).
	Retention Duration `json:"retention"`
	// MaxRows caps the number of requests kept (roughly 250 bytes each).
	MaxRows int64 `json:"max_rows"`
}

// RequestLogPath is the database file of the request log.
func (c Config) RequestLogPath() string {
	return filepath.Join(filepath.Dir(c.DBPath), "requests.db")
}

// BackupConfig writes consistent copies of the database (VACUUM INTO) to Dir
// every Interval (0 = only "livemirror backup") and keeps the newest Keep.
type BackupConfig struct {
	Dir      string   `json:"dir"`
	Interval Duration `json:"interval"`
	Keep     int      `json:"keep"`
}

// MetricsConfig serves Prometheus metrics on /metrics and a /healthz check.
// Alert rules and channels are edited in the panel (stored in the database).
type MetricsConfig struct {
	// Listen address ("" disables). Default 127.0.0.1:9686: set ":9686" plus
	// allow/token to let a remote Prometheus scrape it.
	Listen string   `json:"listen"`
	Token  string   `json:"token"` // optional bearer token for /metrics
	Allow  []string `json:"allow"` // optional IPs/CIDRs
}

type PanelConfig struct {
	// Listen address of the web panel, e.g. ":8686" ("" disables the panel).
	Listen string `json:"listen"`
	// TLS: "self-signed" (generated automatically), "files" (tls_cert/tls_key) or "off".
	TLS     string `json:"tls"`
	TLSCert string `json:"tls_cert"`
	TLSKey  string `json:"tls_key"`
	// Allow restricts panel access to these CIDRs/IPs (empty = everyone).
	Allow []string `json:"allow"`
	// SessionTTL is the absolute session lifetime, IdleTimeout the inactivity limit.
	SessionTTL  Duration `json:"session_ttl"`
	IdleTimeout Duration `json:"idle_timeout"`
	// ProxySocket is where nginx reaches the panel for the panel domain
	// (livemirror panel domain). Only notify_socket_group may connect.
	// "" disables the panel domain.
	ProxySocket string `json:"proxy_socket"`
}

type CertsConfig struct {
	// Helper issues Let's Encrypt certificates (certbot --webroot) as root.
	Helper []string `json:"helper"`
	// Email for the ACME account (only used when no account exists yet).
	Email string `json:"email"`
}

// OriginAuthConfig configures the opt-in, per-mirror origin token feature.
type OriginAuthConfig struct {
	// ProxySocket is where nginx reaches the daemon for misses of origin-auth
	// mirrors. Only notify_socket_group (the nginx group) may connect.
	// "" disables origin authentication.
	ProxySocket string `json:"proxy_socket"`
	// HelperDir confines the token helper command: a mirror's helper must be an
	// executable inside this directory, which only an OS admin can write to.
	HelperDir string `json:"helper_dir"`
	// StateDir holds one working directory per mirror for the helper (the
	// license key file and any registration state). Default: <db dir>/auth.
	StateDir string `json:"state_dir"`
	// Timeout bounds one helper run.
	Timeout Duration `json:"timeout"`
}

type DiskConfig struct {
	// Keep at least max(min_free, min(min_free_percent of the filesystem,
	// max_reserve)) free on every filesystem holding a mirror root; LRU
	// files are evicted otherwise. max_reserve keeps the percentage sane on
	// very large disks (5% of 16 TiB would be 820 GiB); 0 = no cap.
	MinFree        Size     `json:"min_free"`
	MinFreePercent float64  `json:"min_free_percent"`
	MaxReserve     Size     `json:"max_reserve"`
	CheckInterval  Duration `json:"check_interval"`
	// Files fetched more recently than this are never evicted.
	EvictMinAge Duration `json:"evict_min_age"`
}

type QueueConfig struct {
	// Workers is the global number of concurrent downloads.
	Workers int `json:"workers"`
	// MaxAttempts before a transiently failing job is marked failed.
	MaxAttempts int `json:"max_attempts"`
	// NegativeTTL: how long a failed path is not re-queued by new misses.
	NegativeTTL Duration `json:"negative_ttl"`
	// RevalidateWorkers is the number of concurrent origin checks.
	RevalidateWorkers int `json:"revalidate_workers"`
}

type DownloadConfig struct {
	UserAgent      string   `json:"user_agent"`
	ConnectTimeout Duration `json:"connect_timeout"`
	HeaderTimeout  Duration `json:"header_timeout"`
	// StallTimeout aborts a download that received no bytes for this long.
	StallTimeout Duration `json:"stall_timeout"`
	// MaxBandwidth caps all background downloads together (bytes/s, 0 = unlimited).
	MaxBandwidth Size `json:"max_bandwidth"`
}

type NginxConfig struct {
	SitesDir    string   `json:"sites_dir"`
	BackupDir   string   `json:"backup_dir"`
	KeepBackups int      `json:"keep_backups"`
	TestCmd     []string `json:"test_cmd"`
	ReloadCmd   []string `json:"reload_cmd"`
	// Resolver for origin hostnames; empty = nameservers from /etc/resolv.conf.
	Resolver    string   `json:"resolver"`
	TrustedCA   string   `json:"trusted_ca"`
	LogDir      string   `json:"log_dir"`
	AcmeRoot    string   `json:"acme_root"`
	ListenHTTP  []string `json:"listen_http"`
	ListenHTTPS []string `json:"listen_https"`
}

func Default() Config {
	return Config{
		DBPath:            "/var/lib/livemirror/livemirror.db",
		NotifySocket:      "/run/livemirror/notify.sock",
		NotifySocketGroup: "nginx",
		AdminSocket:       "/run/livemirror/admin.sock",
		AdminSocketGroup:  "livemirror",
		LogLevel:          "info",
		Queue: QueueConfig{
			Workers:           4,
			MaxAttempts:       6,
			NegativeTTL:       Duration{10 * time.Minute},
			RevalidateWorkers: 4,
		},
		Disk: DiskConfig{
			MinFree:        2 << 30,
			MinFreePercent: 5,
			MaxReserve:     100 << 30,
			CheckInterval:  Duration{time.Minute},
			EvictMinAge:    Duration{10 * time.Minute},
		},
		Download: DownloadConfig{
			UserAgent:      "LiveMirror/1.0",
			ConnectTimeout: Duration{15 * time.Second},
			HeaderTimeout:  Duration{60 * time.Second},
			StallTimeout:   Duration{90 * time.Second},
		},
		Nginx: NginxConfig{
			SitesDir:    "/etc/nginx/livemirror/sites",
			BackupDir:   "/var/lib/livemirror/nginx-backups",
			KeepBackups: 20,
			TestCmd:     []string{"sudo", "-n", "/usr/sbin/nginx", "-t"},
			ReloadCmd:   []string{"sudo", "-n", "/usr/bin/systemctl", "reload", "nginx"},
			TrustedCA:   DefaultTrustedCA(),
			LogDir:      "/var/log/nginx",
			AcmeRoot:    "/var/www/livemirror-acme",
			ListenHTTP:  []string{"80", "[::]:80"},
			ListenHTTPS: []string{"443", "[::]:443"},
		},
		Panel: PanelConfig{
			Listen:      ":8686",
			TLS:         "self-signed",
			SessionTTL:  Duration{7 * 24 * time.Hour},
			IdleTimeout: Duration{12 * time.Hour},
			ProxySocket: "/run/livemirror/panel.sock",
		},
		Certs: CertsConfig{
			Helper: []string{"sudo", "-n", "/usr/local/libexec/livemirror/livemirror-cert"},
		},
		OriginAuth: OriginAuthConfig{
			ProxySocket: "/run/livemirror/proxy.sock",
			HelperDir:   "/opt/livemirror/token-helpers",
			Timeout:     Duration{90 * time.Second},
		},
		Metrics:       MetricsConfig{Listen: "127.0.0.1:9686"},
		SELinuxHelper: []string{"sudo", "-n", "/usr/local/libexec/livemirror/livemirror-selinux"},
		Backup:        BackupConfig{Dir: "/var/lib/livemirror/db-backups", Interval: Duration{24 * time.Hour}, Keep: 7},
		RequestLog:    RequestLogConfig{Retention: Duration{14 * 24 * time.Hour}, MaxRows: 2_000_000},
	}
}

// Load reads path on top of the defaults. A missing file is reported with
// os.ErrNotExist so callers can decide to continue with defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	var errs []error
	abs := func(name, p string) {
		if !filepath.IsAbs(p) {
			errs = append(errs, fmt.Errorf("%s must be an absolute path (got %q)", name, p))
		}
	}
	abs("db_path", c.DBPath)
	abs("notify_socket", c.NotifySocket)
	abs("admin_socket", c.AdminSocket)
	abs("nginx.sites_dir", c.Nginx.SitesDir)
	abs("nginx.backup_dir", c.Nginx.BackupDir)
	abs("nginx.log_dir", c.Nginx.LogDir)
	abs("nginx.acme_root", c.Nginx.AcmeRoot)
	abs("nginx.trusted_ca", c.Nginx.TrustedCA)
	abs("backup.dir", c.Backup.Dir)
	if c.Panel.ProxySocket != "" {
		abs("panel.proxy_socket", c.Panel.ProxySocket)
		if c.NotifySocketGroup == "" {
			errs = append(errs, errors.New("panel.proxy_socket needs notify_socket_group (the nginx group)"))
		}
	}
	if c.OriginAuth.ProxySocket != "" {
		abs("origin_auth.proxy_socket", c.OriginAuth.ProxySocket)
		if c.NotifySocketGroup == "" {
			errs = append(errs, errors.New("origin_auth.proxy_socket needs notify_socket_group (the nginx group)"))
		}
		if c.OriginAuth.HelperDir == "" {
			errs = append(errs, errors.New("origin_auth.helper_dir is required when origin_auth.proxy_socket is set"))
		} else {
			abs("origin_auth.helper_dir", c.OriginAuth.HelperDir)
		}
		if c.OriginAuth.StateDir != "" {
			abs("origin_auth.state_dir", c.OriginAuth.StateDir)
		}
	}
	if c.Backup.Keep < 1 || c.Backup.Keep > 1000 {
		errs = append(errs, errors.New("backup.keep must be between 1 and 1000"))
	}
	if d := c.Backup.Interval.Duration; d != 0 && d < time.Hour {
		errs = append(errs, errors.New("backup.interval must be 0 (only on demand) or at least 1h"))
	}
	if d := c.RequestLog.Retention.Duration; d != 0 && d < time.Hour {
		errs = append(errs, errors.New("request_log.retention must be 0 (no request log) or at least 1h"))
	}
	if c.RequestLog.MaxRows < 1000 {
		errs = append(errs, errors.New("request_log.max_rows must be at least 1000"))
	}
	if c.Queue.Workers < 1 || c.Queue.Workers > 128 {
		errs = append(errs, errors.New("queue.workers must be between 1 and 128"))
	}
	if c.Queue.MaxAttempts < 1 {
		errs = append(errs, errors.New("queue.max_attempts must be >= 1"))
	}
	if c.Queue.RevalidateWorkers < 1 || c.Queue.RevalidateWorkers > 64 {
		errs = append(errs, errors.New("queue.revalidate_workers must be between 1 and 64"))
	}
	if c.Disk.MaxReserve < 0 {
		errs = append(errs, errors.New("disk.max_reserve must be >= 0 (0 = no cap)"))
	}
	if c.Disk.MinFree < 0 || c.Disk.MinFreePercent < 0 || c.Disk.MinFreePercent > 90 {
		errs = append(errs, errors.New("disk.min_free must be >= 0 and disk.min_free_percent between 0 and 90"))
	}
	if c.Disk.CheckInterval.Duration < 10*time.Second {
		errs = append(errs, errors.New("disk.check_interval must be >= 10s"))
	}
	if c.Download.MaxBandwidth < 0 || (c.Download.MaxBandwidth > 0 && c.Download.MaxBandwidth < 16<<10) {
		errs = append(errs, errors.New("download.max_bandwidth must be 0 or at least 16K"))
	}
	if c.Download.StallTimeout.Duration < 5*time.Second {
		errs = append(errs, errors.New("download.stall_timeout must be >= 5s"))
	}
	if len(c.Nginx.TestCmd) == 0 || len(c.Nginx.ReloadCmd) == 0 {
		errs = append(errs, errors.New("nginx.test_cmd and nginx.reload_cmd are required"))
	}
	switch c.Panel.TLS {
	case "self-signed", "off":
	case "files":
		if c.Panel.TLSCert == "" || c.Panel.TLSKey == "" {
			errs = append(errs, errors.New("panel.tls \"files\" needs panel.tls_cert and panel.tls_key"))
		}
	default:
		errs = append(errs, errors.New("panel.tls must be self-signed, files or off"))
	}
	if c.Panel.SessionTTL.Duration < time.Minute || c.Panel.IdleTimeout.Duration < time.Minute {
		errs = append(errs, errors.New("panel.session_ttl and panel.idle_timeout must be >= 1m"))
	}
	if len(c.Nginx.ListenHTTP) == 0 {
		errs = append(errs, errors.New("nginx.listen_http needs at least one entry"))
	}
	return errors.Join(errs...)
}

// CA bundles of the supported distributions, most common first.
var caBundles = []string{
	"/etc/pki/tls/certs/ca-bundle.crt",   // RHEL, AlmaLinux, Rocky
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Ubuntu
	"/etc/ssl/ca-bundle.pem",             // SUSE
}

// DefaultTrustedCA returns the system CA bundle nginx uses to verify origins.
func DefaultTrustedCA() string {
	for _, f := range caBundles {
		if _, err := os.Stat(f); err == nil {
			return f
		}
	}
	return caBundles[0]
}
