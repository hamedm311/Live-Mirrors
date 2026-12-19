// Package alerts tracks alert state (firing / resolved), and delivers
// notifications to Telegram, e-mail and webhooks according to a
// configuration the admin edits in the panel.
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"livemirror/internal/store"
)

const settingKey = "alerts_config"

// Condition is one subject (usually a mirror id) for which a rule fires.
type Condition struct {
	Subject string
	Title   string
	Text    string
}

type delivery struct {
	ch  Channel
	msg Message
}

// ChannelStats counts deliveries since start, for metrics.
type ChannelStats struct{ OK, Failed int64 }

type Engine struct {
	st   *store.Store
	log  *slog.Logger
	host string
	// PanelURL returns the link put in notifications ("" for none). It is
	// called for every message, so the panel domain is picked up live.
	PanelURL func() string

	mu        sync.Mutex
	cfg       Config
	active    map[string]*store.Alert // rule|subject -> firing alert
	lastEvent map[string]time.Time
	stats     map[string]*ChannelStats

	queue chan delivery
	// send is replaced in tests.
	send     func(context.Context, Channel, Message) error
	retryGap []time.Duration
}

func New(ctx context.Context, st *store.Store, log *slog.Logger, host string) (*Engine, error) {
	e := &Engine{st: st, log: log, host: host, cfg: Default(), active: map[string]*store.Alert{},
		lastEvent: map[string]time.Time{}, stats: map[string]*ChannelStats{}, queue: make(chan delivery, 500),
		send: Send, retryGap: []time.Duration{10 * time.Second, time.Minute}}
	raw, ok, err := st.GetSetting(ctx, settingKey)
	if err != nil {
		return nil, err
	}
	if ok {
		cfg := Default() // missing keys keep their defaults
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return nil, err
		}
		if err := cfg.Validate(); err != nil {
			log.Error("stored alert configuration is invalid, using it anyway", "err", err)
		}
		e.cfg = cfg
	}
	firing, err := st.FiringAlerts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range firing {
		a := firing[i]
		e.active[a.Rule+"|"+a.Subject] = &a
	}
	return e, nil
}

func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// Update validates and stores a new configuration. Channel secrets sent as
// Mask keep their stored values.
func (e *Engine) Update(ctx context.Context, c Config) (Config, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c.Channels == nil {
		c.Channels = []Channel{}
	}
	if err := c.MergeSecrets(e.cfg); err != nil {
		return Config{}, err
	}
	c.MutedUntil = e.cfg.MutedUntil
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	if err := e.save(ctx, c); err != nil {
		return Config{}, err
	}
	e.log.Info("alert configuration updated", "channels", len(c.Channels), "enabled", c.Enabled)
	return c, nil
}

func (e *Engine) save(ctx context.Context, c Config) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := e.st.SetSetting(ctx, settingKey, string(b)); err != nil {
		return err
	}
	e.cfg = c
	return nil
}

// Mute silences notifications until t (nil = unmute).
func (e *Engine) Mute(ctx context.Context, until *time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.cfg
	c.MutedUntil = until
	if until != nil {
		e.log.Info("alert notifications muted", "until", until)
	} else {
		e.log.Info("alert notifications unmuted")
	}
	return e.save(ctx, c)
}

// Firing lists the alerts that are currently firing.
func (e *Engine) Firing() []store.Alert {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]store.Alert, 0, len(e.active))
	for _, a := range e.active {
		out = append(out, *a)
	}
	return out
}

func (e *Engine) FiringCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.active)
}

func (e *Engine) ChannelStats() map[string]ChannelStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]ChannelStats{}
	for k, v := range e.stats {
		out[k] = *v
	}
	return out
}

// Evaluate is authoritative for rule: conds are the subjects firing now;
// every other firing alert of the rule is resolved.
func (e *Engine) Evaluate(ctx context.Context, rule string, conds []Condition) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	base, ok := e.cfg.Rules.Base(rule)
	if !ok {
		return
	}
	firing := map[string]Condition{}
	if base.Enabled {
		for _, c := range conds {
			firing[c.Subject] = c
		}
	}
	for subj, c := range firing {
		key := rule + "|" + subj
		if a := e.active[key]; a != nil {
			if a.Message != c.Text || a.Title != c.Title || a.Severity != string(base.Severity) {
				a.Message, a.Title, a.Severity, a.UpdatedAt = c.Text, c.Title, string(base.Severity), now
				if err := e.st.UpdateAlert(ctx, a.ID, a.Severity, a.Title, a.Message, now); err != nil {
					e.log.Warn("update alert", "err", err)
				}
			}
			switch {
			case a.Notifications == 0:
				// Never announced (muted, disabled or no channel at the
				// time): announce as soon as someone can be told.
				e.notify(ctx, a, "firing", now)
			case a.LastNotifiedAt != nil && e.cfg.RepeatInterval.D() > 0 && now.Sub(*a.LastNotifiedAt) >= e.cfg.RepeatInterval.D():
				e.notify(ctx, a, "repeat", now)
			}
			continue
		}
		a := &store.Alert{Rule: rule, Subject: subj, Severity: string(base.Severity), Status: store.AlertFiring,
			Title: c.Title, Message: c.Text, StartedAt: now, UpdatedAt: now}
		id, err := e.st.CreateAlert(ctx, *a)
		if err != nil {
			e.log.Error("record alert", "rule", rule, "subject", subj, "err", err)
			continue
		}
		a.ID = id
		e.active[key] = a
		e.log.Warn("alert firing", "rule", rule, "subject", subj, "severity", a.Severity, "message", c.Text)
		e.notify(ctx, a, "firing", now)
	}
	for key, a := range e.active {
		if a.Rule != rule {
			continue
		}
		if _, still := firing[a.Subject]; still {
			continue
		}
		if err := e.st.ResolveAlert(ctx, a.ID, now); err != nil {
			e.log.Warn("resolve alert", "err", err)
			continue
		}
		delete(e.active, key)
		a.Status = store.AlertResolved
		a.ResolvedAt = &now
		e.log.Info("alert resolved", "rule", rule, "subject", a.Subject, "duration", now.Sub(a.StartedAt).Round(time.Second).String())
		if base.Enabled && e.cfg.SendResolved && a.Notifications > 0 {
			e.notify(ctx, a, "resolved", now)
		}
	}
}

// Event records and sends a one-shot alert. The same rule and subject is
// sent at most once every 5 minutes.
func (e *Engine) Event(ctx context.Context, rule, subject, title, text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	base, ok := e.cfg.Rules.Base(rule)
	if !ok || !base.Enabled {
		return
	}
	now := time.Now()
	key := rule + "|" + subject
	if t, ok := e.lastEvent[key]; ok && now.Sub(t) < 5*time.Minute {
		return
	}
	e.lastEvent[key] = now
	a := &store.Alert{Rule: rule, Subject: subject, Severity: string(base.Severity), Status: store.AlertEvent,
		Title: title, Message: text, StartedAt: now, UpdatedAt: now}
	id, err := e.st.CreateAlert(ctx, *a)
	if err != nil {
		e.log.Error("record alert event", "rule", rule, "err", err)
		return
	}
	a.ID = id
	e.notify(ctx, a, "event", now)
}

// notify queues a message to every matching channel. Callers hold e.mu.
func (e *Engine) notify(ctx context.Context, a *store.Alert, kind string, now time.Time) {
	cfg := e.cfg
	if !cfg.Enabled || cfg.Muted(now) {
		return
	}
	msg := Message{Kind: kind, AlertID: a.ID, Rule: a.Rule, Subject: a.Subject, Severity: Severity(a.Severity),
		Title: a.Title, Text: a.Message, StartedAt: a.StartedAt, ResolvedAt: a.ResolvedAt, Host: e.host,
		PanelURL: e.panelURL(), Time: now}
	n := 0
	for _, ch := range cfg.Channels {
		if !ch.Enabled || Severity(a.Severity).rank() < ch.MinSeverity.rank() {
			continue
		}
		select {
		case e.queue <- delivery{ch, msg}:
			n++
		default:
			e.log.Error("alert delivery queue is full, notification dropped", "channel", ch.ID, "rule", a.Rule)
		}
	}
	if n == 0 {
		return
	}
	a.Notifications++
	a.LastNotifiedAt = &now
	if err := e.st.MarkAlertNotified(ctx, a.ID, now); err != nil {
		e.log.Warn("record alert notification", "err", err)
	}
}

// Test sends a test message through ch (secrets sent as Mask are taken
// from the stored channel with the same id) and waits for the result.
func (e *Engine) Test(ctx context.Context, ch Channel) error {
	e.mu.Lock()
	err := ch.MergeSecrets(e.cfg)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if err := ch.validate(); err != nil {
		return err
	}
	now := time.Now()
	msg := Message{Kind: "test", Rule: "test", Severity: Info, Title: "پیام آزمایشی LiveMirror",
		Text: "این کانال درست تنظیم شده است و هشدارها از این مسیر ارسال می‌شوند.", Host: e.host,
		PanelURL: e.panelURL(), Time: now, StartedAt: now}
	err = e.send(ctx, ch, msg)
	e.record(ctx, ch, msg, 1, err)
	return err
}

func (e *Engine) record(ctx context.Context, ch Channel, msg Message, attempts int, err error) {
	d := store.Delivery{At: time.Now(), AlertID: msg.AlertID, ChannelID: ch.ID, ChannelName: ch.Name, Kind: msg.Kind,
		Title: msg.Title, OK: err == nil, Attempts: attempts}
	if err != nil {
		d.Error = err.Error()
	}
	if dbErr := e.st.AddDelivery(context.WithoutCancel(ctx), d); dbErr != nil {
		e.log.Warn("record alert delivery", "err", dbErr)
	}
	e.mu.Lock()
	s := e.stats[ch.ID]
	if s == nil {
		s = &ChannelStats{}
		e.stats[ch.ID] = s
	}
	if err == nil {
		s.OK++
	} else {
		s.Failed++
	}
	e.mu.Unlock()
}

// Run delivers queued notifications until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case d := <-e.queue:
					e.deliver(ctx, d)
				}
			}
		}()
	}
	prune := time.NewTicker(12 * time.Hour)
	defer prune.Stop()
	for {
		if err := e.st.PruneAlerts(ctx, time.Now().AddDate(0, 0, -90)); err != nil && ctx.Err() == nil {
			e.log.Warn("prune alert history", "err", err)
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-prune.C:
		}
	}
}

func (e *Engine) deliver(ctx context.Context, d delivery) {
	var err error
	attempt := 0
	for attempt < len(e.retryGap)+1 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(e.retryGap[attempt-1]):
			}
		}
		attempt++
		if err = e.send(ctx, d.ch, d.msg); err == nil || errors.Is(err, context.Canceled) {
			break
		}
	}
	if ctx.Err() != nil && err != nil {
		return
	}
	if err != nil {
		e.log.Warn("alert notification failed", "channel", d.ch.ID, "type", d.ch.Type, "rule", d.msg.Rule,
			"attempts", attempt, "err", err)
	} else {
		e.log.Info("alert notification sent", "channel", d.ch.ID, "type", d.ch.Type, "rule", d.msg.Rule,
			"kind", d.msg.Kind)
	}
	e.record(ctx, d.ch, d.msg, attempt, err)
}

func (e *Engine) panelURL() string {
	if e.PanelURL == nil {
		return ""
	}
	return e.PanelURL()
}
