// Package monitor periodically checks disk space, failed downloads, the
// queue backlog, origin reachability and certificate expiry, and feeds the
// results to the alert engine.
package monitor

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/certs"
	"livemirror/internal/model"
	"livemirror/internal/queue"
	"livemirror/internal/store"
	"livemirror/internal/units"
)

type OriginStatus struct {
	Up         bool       `json:"up"`
	CheckedAt  time.Time  `json:"checked_at"`
	LatencyMS  int64      `json:"latency_ms"`
	HTTPStatus int        `json:"http_status,omitempty"`
	Error      string     `json:"error,omitempty"`
	Failures   int        `json:"consecutive_failures"`
	DownSince  *time.Time `json:"down_since,omitempty"`
	URL        string     `json:"url"`
}

type CertStatus struct {
	NotAfter  time.Time `json:"not_after"`
	DaysLeft  int       `json:"days_left"`
	CheckedAt time.Time `json:"checked_at"`
	Error     string    `json:"error,omitempty"`
}

type MirrorHealth struct {
	ID      string        `json:"id"`
	Origin  string        `json:"origin"`
	Enabled bool          `json:"enabled"`
	Probe   *OriginStatus `json:"probe,omitempty"`
	Cert    *CertStatus   `json:"certificate,omitempty"`
}

type Monitor struct {
	st    *store.Store
	q     *queue.Manager
	eng   *alerts.Engine
	log   *slog.Logger
	certs certs.Helper
	probe *http.Client

	tickMu    sync.Mutex // one round of checks at a time (loop vs. "check now")
	mu        sync.Mutex
	origins   map[string]*OriginStatus
	certSt    map[string]*CertStatus
	lastProbe time.Time
	lastCerts time.Time
	lastBasic time.Time
	started   time.Time
}

func New(st *store.Store, q *queue.Manager, eng *alerts.Engine, helper certs.Helper, log *slog.Logger) *Monitor {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	tr.MaxIdleConnsPerHost = 1
	return &Monitor{st: st, q: q, eng: eng, log: log, certs: helper,
		probe: &http.Client{Transport: tr, Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		origins: map[string]*OriginStatus{}, certSt: map[string]*CertStatus{}, started: time.Now()}
}

// Run checks every few seconds until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.tick(ctx, false)
	}
}

func (m *Monitor) tick(ctx context.Context, force bool) {
	m.tickMu.Lock()
	defer m.tickMu.Unlock()
	now := time.Now()
	cfg := m.eng.Config()
	mirrors, err := m.st.ListMirrors(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("monitor: list mirrors", "err", err)
		}
		return
	}
	if force || now.Sub(m.lastBasic) >= 30*time.Second {
		m.lastBasic = now
		m.checkDisk(ctx, cfg)
		m.checkFailures(ctx, cfg, now)
		m.checkBacklog(ctx, cfg, now)
	}
	if force || now.Sub(m.lastProbe) >= cfg.Rules.OriginDown.Interval.D() {
		m.lastProbe = now
		m.checkOrigins(ctx, cfg, mirrors)
	}
	// Certificates: shortly after start, then every 6 hours.
	if force || (m.lastCerts.IsZero() && now.Sub(m.started) > 20*time.Second) || (!m.lastCerts.IsZero() && now.Sub(m.lastCerts) >= 6*time.Hour) {
		m.lastCerts = now
		targets := mirrors
		// The panel domain certificate is watched like a mirror's.
		if p, err := m.st.PanelSite(ctx); err == nil && p.TLSCert != "" {
			targets = append(slices.Clone(mirrors), model.Mirror{ID: model.PanelSubject, Domains: []string{p.Domain},
				TLSCert: p.TLSCert, TLSKey: p.TLSKey, Enabled: true})
		}
		m.checkCerts(ctx, cfg, targets)
	}
}

// CheckNow runs every check immediately (panel "check now").
func (m *Monitor) CheckNow(ctx context.Context) { m.tick(ctx, true) }

// Status reports the latest probe and certificate results per mirror.
func (m *Monitor) Status(ctx context.Context) ([]MirrorHealth, error) {
	mirrors, err := m.st.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MirrorHealth, 0, len(mirrors))
	for _, mir := range mirrors {
		h := MirrorHealth{ID: mir.ID, Origin: mir.Origin, Enabled: mir.Enabled}
		if o := m.origins[mir.ID]; o != nil {
			c := *o
			h.Probe = &c
		}
		if c := m.certSt[mir.ID]; c != nil {
			cc := *c
			h.Cert = &cc
		}
		out = append(out, h)
	}
	return out, nil
}

func pct(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}

// diskLowText describes a filesystem below a free-space threshold of the
// disk_low rule (percentage and/or GiB, 0 = off), or returns "".
func diskLowText(root string, free, total int64, r alerts.DiskLowRule) string {
	if total <= 0 {
		return ""
	}
	var limits []string
	if r.FreePercent > 0 && pct(free, total) < r.FreePercent {
		limits = append(limits, strconv.FormatFloat(r.FreePercent, 'f', -1, 64)+"٪")
	}
	if r.FreeGB > 0 && float64(free) < r.FreeGB*(1<<30) {
		limits = append(limits, strconv.FormatFloat(r.FreeGB, 'f', -1, 64)+"GiB")
	}
	if len(limits) == 0 {
		return ""
	}
	return fmt.Sprintf("فضای آزاد دیسک %s فقط %s از %s است (%.1f٪، آستانه %s).",
		root, units.FormatBytes(free), units.FormatBytes(total), pct(free, total), strings.Join(limits, " / "))
}

func (m *Monitor) checkDisk(ctx context.Context, cfg alerts.Config) {
	disks, err := m.q.DiskUsage(ctx)
	if err != nil {
		m.log.Warn("monitor: disk usage", "err", err)
		return
	}
	r := cfg.Rules.DiskLow
	var conds []alerts.Condition
	for _, d := range disks {
		var parts []string
		if msg := diskLowText(d.Root, d.FSFree, d.FSTotal, r); msg != "" {
			parts = append(parts, msg)
		}
		if d.QuotaBytes > 0 && pct(d.UsedBytes, d.QuotaBytes) >= r.QuotaPercent {
			parts = append(parts, fmt.Sprintf("مصرف سهمیه %s از %s است (%.0f٪، آستانه %.0f٪)؛ حذف خودکار نتوانسته فضا آزاد کند.",
				units.FormatBytes(d.UsedBytes), units.FormatBytes(d.QuotaBytes), pct(d.UsedBytes, d.QuotaBytes), r.QuotaPercent))
		}
		if len(parts) > 0 {
			conds = append(conds, alerts.Condition{Subject: d.MirrorID, Title: "فضای دیسک کم است",
				Text: strings.Join(parts, "\n")})
		}
	}
	m.eng.Evaluate(ctx, alerts.RuleDiskLow, conds)
}

func (m *Monitor) checkFailures(ctx context.Context, cfg alerts.Config, now time.Time) {
	r := cfg.Rules.JobFailures
	fails, err := m.st.RecentFailures(ctx, now.Add(-r.Window.D()))
	if err != nil {
		m.log.Warn("monitor: recent failures", "err", err)
		return
	}
	var conds []alerts.Condition
	for _, f := range fails {
		if f.Count < r.Count {
			continue
		}
		conds = append(conds, alerts.Condition{Subject: f.MirrorID, Title: "دانلودهای ناموفق",
			Text: fmt.Sprintf("%d دانلود در %s گذشته به‌طور قطعی ناموفق شد.\nآخرین خطا (%s): %s",
				f.Count, units.FormatDuration(r.Window.D()), f.LastPath, f.LastError)})
	}
	m.eng.Evaluate(ctx, alerts.RuleJobFailures, conds)
}

func (m *Monitor) checkBacklog(ctx context.Context, cfg alerts.Config, now time.Time) {
	r := cfg.Rules.QueueBacklog
	list, err := m.st.QueueBacklog(ctx, now)
	if err != nil {
		m.log.Warn("monitor: queue backlog", "err", err)
		return
	}
	var conds []alerts.Condition
	for _, b := range list {
		age := time.Duration(0)
		if !b.Oldest.IsZero() {
			age = now.Sub(b.Oldest)
		}
		if b.Ready < r.Count && age < r.Age.D() {
			continue
		}
		conds = append(conds, alerts.Condition{Subject: b.MirrorID, Title: "صف دانلود انباشته شده",
			Text: fmt.Sprintf("%d فایل آماده‌ی دانلود در صف است و قدیمی‌ترین آن‌ها %s منتظر مانده است.\n"+
				"تعداد دانلودهای همزمان، سرعت مبدأ یا محدودیت پهنای باند را بررسی کنید.",
				b.Ready, units.FormatDuration(age.Round(time.Minute)))})
	}
	m.eng.Evaluate(ctx, alerts.RuleQueueBacklog, conds)
}

func (m *Monitor) checkOrigins(ctx context.Context, cfg alerts.Config, mirrors []model.Mirror) {
	r := cfg.Rules.OriginDown
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	live := map[string]bool{}
	for i := range mirrors {
		mir := mirrors[i]
		if !mir.Enabled {
			continue
		}
		live[mir.ID] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			m.probeOne(ctx, &mir, r.Path)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	var conds []alerts.Condition
	for id, o := range m.origins {
		if !live[id] {
			delete(m.origins, id)
			continue
		}
		if o.Failures >= r.Failures {
			reason := o.Error
			if reason == "" {
				reason = fmt.Sprintf("HTTP %d", o.HTTPStatus)
			}
			conds = append(conds, alerts.Condition{Subject: id, Title: "مبدأ در دسترس نیست",
				Text: fmt.Sprintf("%s در %d بررسی متوالی پاسخ درستی نداد: %s\n"+
					"فایل‌های ذخیره‌شده همچنان سرو می‌شوند، اما فایل‌های جدید دریافت نمی‌شوند.", o.URL, o.Failures, reason)})
		}
	}
	m.mu.Unlock()
	sort.Slice(conds, func(i, j int) bool { return conds[i].Subject < conds[j].Subject })
	m.eng.Evaluate(ctx, alerts.RuleOriginDown, conds)
}

func (m *Monitor) probeOne(ctx context.Context, mir *model.Mirror, path string) {
	url := mir.FetchURL(path)
	start := time.Now()
	st := OriginStatus{URL: url, CheckedAt: start}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err == nil {
		req.Header.Set("User-Agent", "LiveMirror-Monitor")
		var resp *http.Response
		resp, err = m.probe.Do(req)
		if err == nil {
			resp.Body.Close()
			st.HTTPStatus = resp.StatusCode
		}
	}
	if ctx.Err() != nil {
		return
	}
	st.LatencyMS = time.Since(start).Milliseconds()
	// Any answer below 500 proves the origin is reachable (403/404 on "/" is common).
	st.Up = err == nil && (st.HTTPStatus < 500 || st.HTTPStatus == http.StatusNotImplemented)
	if err != nil {
		st.Error = shortErr(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.origins[mir.ID]
	if !st.Up {
		st.Failures = 1
		st.DownSince = &start
		if prev != nil && !prev.Up {
			st.Failures = prev.Failures + 1
			st.DownSince = prev.DownSince
		}
	}
	if prev != nil && prev.Up != st.Up {
		if st.Up {
			m.log.Info("origin reachable again", "mirror", mir.ID, "url", url)
		} else {
			m.log.Warn("origin probe failed", "mirror", mir.ID, "url", url, "status", st.HTTPStatus, "err", st.Error)
		}
	}
	m.origins[mir.ID] = &st
}

func shortErr(err error) string {
	s := err.Error()
	// "Head \"https://x/\": dial tcp: ..." -> keep the useful tail.
	if i := strings.Index(s, "\": "); i > 0 {
		s = s[i+3:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func (m *Monitor) checkCerts(ctx context.Context, cfg alerts.Config, mirrors []model.Mirror) {
	r := cfg.Rules.CertExpiry
	var conds []alerts.Condition
	seen := map[string]bool{}
	for i := range mirrors {
		mir := &mirrors[i]
		if !mir.Enabled || mir.TLSCert == "" {
			continue
		}
		seen[mir.ID] = true
		cs := &CertStatus{CheckedAt: time.Now()}
		notAfter, err := certs.FileExpiry(mir.TLSCert)
		if err != nil { // Let's Encrypt keys/archives are root-only: ask the helper
			hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			info, _, herr := m.certs.Run(hctx, "info", mir.PrimaryDomain())
			cancel()
			switch {
			case herr == nil && info.Cert == mir.TLSCert:
				notAfter, err = info.NotAfter, nil
			case herr == nil:
				err = fmt.Errorf("%v (the helper knows a different certificate: %s)", err, info.Cert)
			}
		}
		if err != nil {
			cs.Error = err.Error()
			m.log.Warn("monitor: read certificate", "mirror", mir.ID, "cert", mir.TLSCert, "err", err)
		} else {
			cs.NotAfter, cs.DaysLeft = notAfter, certs.DaysLeft(notAfter)
			if cs.DaysLeft < r.Days {
				text := fmt.Sprintf("گواهی %s تا %d روز دیگر (%s) منقضی می‌شود.\nتمدید خودکار را بررسی کنید: sudo certbot renew --dry-run",
					mir.PrimaryDomain(), cs.DaysLeft, notAfter.Local().Format("2006-01-02"))
				if cs.DaysLeft < 0 {
					text = fmt.Sprintf("گواهی %s در %s منقضی شده است و کاربران HTTPS خطا می‌گیرند.",
						mir.PrimaryDomain(), notAfter.Local().Format("2006-01-02"))
				}
				conds = append(conds, alerts.Condition{Subject: mir.ID, Title: "گواهی SSL رو به انقضاست", Text: text})
			}
		}
		m.mu.Lock()
		m.certSt[mir.ID] = cs
		m.mu.Unlock()
	}
	m.mu.Lock()
	for id := range m.certSt {
		if !seen[id] {
			delete(m.certSt, id)
		}
	}
	m.mu.Unlock()
	if ctx.Err() == nil {
		m.eng.Evaluate(ctx, alerts.RuleCertExpiry, conds)
	}
}
