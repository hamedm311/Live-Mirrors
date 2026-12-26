package alerts

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"livemirror/internal/model"
)

type Severity string

const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

func (s Severity) rank() int {
	switch s {
	case Critical:
		return 3
	case Warning:
		return 2
	case Info:
		return 1
	}
	return 0
}

func (s Severity) valid() bool { return s.rank() > 0 }

// Rule names.
const (
	RuleDiskLow      = "disk_low"
	RuleJobFailures  = "job_failures"
	RuleOriginDown   = "origin_down"
	RuleQueueBacklog = "queue_backlog"
	RuleCertExpiry   = "cert_expiry"
	RuleNginxFailed  = "nginx_failed"
	RuleDaemonStart  = "daemon_start"
	RuleBackupFailed = "backup_failed"
	RuleNodeDown     = "node_down"
	RuleNodeProblem  = "node_problem"
	RuleNodeAdded    = "node_added"
)

// Channel types.
const (
	Telegram = "telegram"
	Email    = "email"
	Webhook  = "webhook"
)

// Mask replaces stored secrets in API responses. Sending it back unchanged
// keeps the stored value.
const Mask = "••••••••"

// Channel is one notification destination. Fields that do not belong to the
// channel's type are ignored.
type Channel struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Enabled     bool     `json:"enabled"`
	MinSeverity Severity `json:"min_severity"`

	// telegram
	BotToken string `json:"bot_token,omitempty"`
	ChatID   string `json:"chat_id,omitempty"`
	APIURL   string `json:"api_url,omitempty"` // default https://api.telegram.org
	Proxy    string `json:"proxy,omitempty"`   // http://, https:// or socks5:// (telegram and webhook)

	// email
	SMTPHost string   `json:"smtp_host,omitempty"`
	SMTPPort int      `json:"smtp_port,omitempty"`
	SMTPTLS  string   `json:"smtp_tls,omitempty"` // starttls | tls | none
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`

	// webhook
	URL     string            `json:"url,omitempty"`
	Secret  string            `json:"secret,omitempty"` // HMAC-SHA256 signature key
	Headers map[string]string `json:"headers,omitempty"`
}

type RuleBase struct {
	Enabled  bool     `json:"enabled"`
	Severity Severity `json:"severity"`
}

type DiskLowRule struct {
	RuleBase
	FreePercent  float64 `json:"free_percent"`  // filesystem free space below this percentage (0 = off)
	FreeGB       float64 `json:"free_gb"`       // or below this many GiB (0 = off)
	QuotaPercent float64 `json:"quota_percent"` // mirror quota usage at or above this
}

type JobFailuresRule struct {
	RuleBase
	Count  int            `json:"count"`
	Window model.Duration `json:"window"`
}

type OriginDownRule struct {
	RuleBase
	Failures int            `json:"failures"` // consecutive failed probes
	Interval model.Duration `json:"interval"`
	Path     string         `json:"path"` // probed path on the origin
}

type QueueBacklogRule struct {
	RuleBase
	Count int            `json:"count"` // ready jobs waiting
	Age   model.Duration `json:"age"`   // oldest ready job waiting this long
}

type CertExpiryRule struct {
	RuleBase
	Days int `json:"days"`
}

type Rules struct {
	DiskLow      DiskLowRule      `json:"disk_low"`
	JobFailures  JobFailuresRule  `json:"job_failures"`
	OriginDown   OriginDownRule   `json:"origin_down"`
	QueueBacklog QueueBacklogRule `json:"queue_backlog"`
	CertExpiry   CertExpiryRule   `json:"cert_expiry"`
	NginxFailed  RuleBase         `json:"nginx_failed"`
	DaemonStart  RuleBase         `json:"daemon_start"`
	BackupFailed RuleBase         `json:"backup_failed"`
	NodeDown     RuleBase         `json:"node_down"`
	NodeProblem  RuleBase         `json:"node_problem"`
	NodeAdded    RuleBase         `json:"node_added"`
}

// Base returns the common part of a rule by name.
func (r *Rules) Base(name string) (RuleBase, bool) {
	switch name {
	case RuleDiskLow:
		return r.DiskLow.RuleBase, true
	case RuleJobFailures:
		return r.JobFailures.RuleBase, true
	case RuleOriginDown:
		return r.OriginDown.RuleBase, true
	case RuleQueueBacklog:
		return r.QueueBacklog.RuleBase, true
	case RuleCertExpiry:
		return r.CertExpiry.RuleBase, true
	case RuleNginxFailed:
		return r.NginxFailed, true
	case RuleDaemonStart:
		return r.DaemonStart, true
	case RuleBackupFailed:
		return r.BackupFailed, true
	case RuleNodeDown:
		return r.NodeDown, true
	case RuleNodeProblem:
		return r.NodeProblem, true
	case RuleNodeAdded:
		return r.NodeAdded, true
	}
	return RuleBase{}, false
}

type Config struct {
	// Enabled turns notifications on. Alerts are tracked either way.
	Enabled        bool           `json:"enabled"`
	RepeatInterval model.Duration `json:"repeat_interval"` // re-notify a still-firing alert (0 = never)
	SendResolved   bool           `json:"send_resolved"`
	MutedUntil     *time.Time     `json:"muted_until,omitempty"`
	Channels       []Channel      `json:"channels"`
	Rules          Rules          `json:"rules"`
}

func dur(d time.Duration) model.Duration { return model.Duration(d) }

// Default is the configuration before the admin changes anything.
func Default() Config {
	return Config{
		Enabled:        true,
		RepeatInterval: dur(6 * time.Hour),
		SendResolved:   true,
		Channels:       []Channel{},
		Rules: Rules{
			DiskLow:      DiskLowRule{RuleBase{true, Critical}, 10, 0, 100},
			JobFailures:  JobFailuresRule{RuleBase{true, Warning}, 5, dur(15 * time.Minute)},
			OriginDown:   OriginDownRule{RuleBase{true, Critical}, 3, dur(time.Minute), "/"},
			QueueBacklog: QueueBacklogRule{RuleBase{true, Warning}, 500, dur(30 * time.Minute)},
			CertExpiry:   CertExpiryRule{RuleBase{true, Warning}, 14},
			NginxFailed:  RuleBase{true, Critical},
			DaemonStart:  RuleBase{true, Info},
			BackupFailed: RuleBase{true, Warning},
			NodeDown:     RuleBase{true, Critical},
			NodeProblem:  RuleBase{true, Warning},
			NodeAdded:    RuleBase{true, Info},
		},
	}
}

func (c Config) Muted(now time.Time) bool { return c.MutedUntil != nil && now.Before(*c.MutedUntil) }

var channelID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func (c *Config) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if r := c.RepeatInterval.D(); r != 0 && r < 5*time.Minute {
		bad("repeat_interval must be 0 (never) or at least 5m")
	}
	r := &c.Rules
	for _, name := range []string{RuleDiskLow, RuleJobFailures, RuleOriginDown, RuleQueueBacklog, RuleCertExpiry,
		RuleNginxFailed, RuleDaemonStart, RuleBackupFailed, RuleNodeDown, RuleNodeProblem, RuleNodeAdded} {
		if b, _ := r.Base(name); !b.Severity.valid() {
			bad("%s: severity must be info, warning or critical", name)
		}
	}
	if v := r.DiskLow.FreePercent; v < 0 || v >= 100 {
		bad("disk_low.free_percent must be between 0 and 100 (0 = off)")
	}
	if v := r.DiskLow.FreeGB; v < 0 || v > 1<<30 {
		bad("disk_low.free_gb must be 0 (off) or a positive size in GiB")
	}
	if v := r.DiskLow.QuotaPercent; v <= 0 || v > 1000 {
		bad("disk_low.quota_percent must be between 1 and 1000")
	}
	if r.JobFailures.Count < 1 || r.JobFailures.Window.D() < time.Minute {
		bad("job_failures needs count >= 1 and window >= 1m")
	}
	if r.OriginDown.Failures < 1 || r.OriginDown.Failures > 100 || r.OriginDown.Interval.D() < 10*time.Second {
		bad("origin_down needs failures between 1 and 100 and interval >= 10s")
	}
	if r.OriginDown.Path == "" {
		r.OriginDown.Path = "/"
	}
	if !strings.HasPrefix(r.OriginDown.Path, "/") || strings.ContainsAny(r.OriginDown.Path, " \t\r\n") {
		bad("origin_down.path must start with /")
	}
	if r.QueueBacklog.Count < 1 || r.QueueBacklog.Age.D() < time.Minute {
		bad("queue_backlog needs count >= 1 and age >= 1m")
	}
	if r.CertExpiry.Days < 1 || r.CertExpiry.Days > 90 {
		bad("cert_expiry.days must be between 1 and 90")
	}
	seen := map[string]bool{}
	for i := range c.Channels {
		ch := &c.Channels[i]
		if err := ch.validate(); err != nil {
			bad("channel %q: %v", ch.ID, err)
		}
		if seen[ch.ID] {
			bad("duplicate channel id %q", ch.ID)
		}
		seen[ch.ID] = true
	}
	return errors.Join(errs...)
}

func (ch *Channel) validate() error {
	ch.Name = strings.TrimSpace(ch.Name)
	if !channelID.MatchString(ch.ID) {
		return errors.New("id must be 1-32 lowercase letters, digits, - or _")
	}
	if ch.Name == "" {
		ch.Name = ch.ID
	}
	if len(ch.Name) > 64 {
		return errors.New("name is too long")
	}
	if ch.MinSeverity == "" {
		ch.MinSeverity = Warning
	}
	if !ch.MinSeverity.valid() {
		return errors.New("min_severity must be info, warning or critical")
	}
	if ch.Proxy != "" {
		u, err := url.Parse(ch.Proxy)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.Host == "" {
			return errors.New("proxy must be an http://, https:// or socks5:// URL")
		}
	}
	switch ch.Type {
	case Telegram:
		ch.BotToken, ch.ChatID = strings.TrimSpace(ch.BotToken), strings.TrimSpace(ch.ChatID)
		if ch.BotToken == "" || strings.ContainsAny(ch.BotToken, "/ ?#") {
			return errors.New("a valid bot token is required")
		}
		if ch.ChatID == "" || strings.ContainsAny(ch.ChatID, " /?#") {
			return errors.New("chat id is required (a number like -1001234567890 or @channelname)")
		}
		if ch.APIURL == "" {
			ch.APIURL = "https://api.telegram.org"
		}
		ch.APIURL = strings.TrimRight(ch.APIURL, "/")
		if err := httpURL(ch.APIURL); err != nil {
			return fmt.Errorf("api_url: %w", err)
		}
	case Email:
		ch.SMTPHost = strings.TrimSpace(ch.SMTPHost)
		if ch.SMTPHost == "" || strings.ContainsAny(ch.SMTPHost, " /:") {
			return errors.New("smtp_host is required (host name only)")
		}
		if ch.SMTPTLS == "" {
			ch.SMTPTLS = "starttls"
		}
		if ch.SMTPTLS != "starttls" && ch.SMTPTLS != "tls" && ch.SMTPTLS != "none" {
			return errors.New("smtp_tls must be starttls, tls or none")
		}
		if ch.SMTPPort == 0 {
			ch.SMTPPort = map[string]int{"starttls": 587, "tls": 465, "none": 25}[ch.SMTPTLS]
		}
		if ch.SMTPPort < 1 || ch.SMTPPort > 65535 {
			return errors.New("invalid smtp_port")
		}
		if _, err := mail.ParseAddress(ch.From); err != nil {
			return errors.New("from must be an e-mail address")
		}
		if len(ch.To) == 0 || len(ch.To) > 20 {
			return errors.New("to needs 1 to 20 addresses")
		}
		for i, t := range ch.To {
			ch.To[i] = strings.TrimSpace(t)
			if _, err := mail.ParseAddress(ch.To[i]); err != nil {
				return fmt.Errorf("invalid recipient %q", t)
			}
		}
		if ch.Password != "" && ch.Username == "" {
			return errors.New("username is required with a password")
		}
	case Webhook:
		if err := httpURL(ch.URL); err != nil {
			return fmt.Errorf("url: %w", err)
		}
		for k, v := range ch.Headers {
			if k == "" || strings.ContainsAny(k, " :\r\n") || strings.ContainsAny(v, "\r\n") {
				return fmt.Errorf("invalid header %q", k)
			}
		}
	default:
		return errors.New("type must be telegram, email or webhook")
	}
	return nil
}

func httpURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http:// or https:// URL")
	}
	return nil
}

// Masked returns a copy safe to show: secrets are replaced by Mask.
func (c Config) Masked() Config {
	out := c
	out.Channels = make([]Channel, len(c.Channels))
	for i, ch := range c.Channels {
		for _, p := range ch.secrets() {
			if *p != "" {
				*p = Mask
			}
		}
		out.Channels[i] = ch
	}
	return out
}

func (ch *Channel) secrets() []*string { return []*string{&ch.BotToken, &ch.Password, &ch.Secret} }

// MergeSecrets puts stored secrets back where the client sent Mask. A stored
// secret is only reused while the channel keeps its type and destination:
// pointing a channel somewhere else requires typing the secret again, so the
// masked value can never be redirected to a new server.
func (c *Config) MergeSecrets(old Config) error {
	var errs []error
	for i := range c.Channels {
		if err := c.Channels[i].MergeSecrets(old); err != nil {
			errs = append(errs, fmt.Errorf("channel %q: %w", c.Channels[i].ID, err))
		}
	}
	return errors.Join(errs...)
}

// ErrSecretRequired is returned when Mask was sent for a secret that can not
// be reused.
var ErrSecretRequired = errors.New("the destination changed: enter the token/password/secret again")

func (ch *Channel) MergeSecrets(old Config) error {
	var prev *Channel
	for i := range old.Channels {
		if old.Channels[i].ID == ch.ID {
			prev = &old.Channels[i]
		}
	}
	same := prev != nil && prev.Type == ch.Type && prev.destination() == ch.destination()
	var err error
	cur := ch.secrets()
	for i, p := range cur {
		if *p != Mask {
			continue
		}
		*p = ""
		if !same {
			err = ErrSecretRequired
			continue
		}
		*p = *prev.secrets()[i]
	}
	return err
}

// destination is where a channel's secrets are sent.
func (ch *Channel) destination() string {
	norm := func(s string) string { return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "/")) }
	switch ch.Type {
	case Telegram:
		api := norm(ch.APIURL)
		if api == "" {
			api = "https://api.telegram.org"
		}
		return api + " " + norm(ch.Proxy)
	case Email:
		return norm(ch.SMTPHost)
	case Webhook:
		return strings.TrimSpace(ch.URL) + " " + norm(ch.Proxy)
	}
	return ""
}
