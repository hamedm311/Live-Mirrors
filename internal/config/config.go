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

type Config struct {
	DBPath            string         `json:"db_path"`
	NotifySocket      string         `json:"notify_socket"`
	NotifySocketGroup string         `json:"notify_socket_group"`
	AdminSocket       string         `json:"admin_socket"`
	AdminSocketGroup  string         `json:"admin_socket_group"`
	LogLevel          string         `json:"log_level"`
	Queue             QueueConfig    `json:"queue"`
	Download          DownloadConfig `json:"download"`
	Nginx             NginxConfig    `json:"nginx"`
}

type QueueConfig struct {
	// Workers is the global number of concurrent downloads.
	Workers int `json:"workers"`
	// MaxAttempts before a transiently failing job is marked failed.
	MaxAttempts int `json:"max_attempts"`
	// NegativeTTL: how long a failed path is not re-queued by new misses.
	NegativeTTL Duration `json:"negative_ttl"`
}

type DownloadConfig struct {
	UserAgent      string   `json:"user_agent"`
	ConnectTimeout Duration `json:"connect_timeout"`
	HeaderTimeout  Duration `json:"header_timeout"`
	// StallTimeout aborts a download that received no bytes for this long.
	StallTimeout Duration `json:"stall_timeout"`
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
			Workers:     4,
			MaxAttempts: 6,
			NegativeTTL: Duration{10 * time.Minute},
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
			TrustedCA:   "/etc/pki/tls/certs/ca-bundle.crt",
			LogDir:      "/var/log/nginx",
			AcmeRoot:    "/var/www/livemirror-acme",
			ListenHTTP:  []string{"80", "[::]:80"},
			ListenHTTPS: []string{"443", "[::]:443"},
		},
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
	if c.Queue.Workers < 1 || c.Queue.Workers > 128 {
		errs = append(errs, errors.New("queue.workers must be between 1 and 128"))
	}
	if c.Queue.MaxAttempts < 1 {
		errs = append(errs, errors.New("queue.max_attempts must be >= 1"))
	}
	if c.Download.StallTimeout.Duration < 5*time.Second {
		errs = append(errs, errors.New("download.stall_timeout must be >= 5s"))
	}
	if len(c.Nginx.TestCmd) == 0 || len(c.Nginx.ReloadCmd) == 0 {
		errs = append(errs, errors.New("nginx.test_cmd and nginx.reload_cmd are required"))
	}
	if len(c.Nginx.ListenHTTP) == 0 {
		errs = append(errs, errors.New("nginx.listen_http needs at least one entry"))
	}
	return errors.Join(errs...)
}
