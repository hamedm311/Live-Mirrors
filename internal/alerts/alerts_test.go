package alerts

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/store"
)

func TestConfigValidateMaskMerge(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	c.Channels = []Channel{{ID: "tg", Type: Telegram, Enabled: true, ChatID: "-100123"}}
	if err := c.Validate(); err == nil {
		t.Fatal("telegram channel without token accepted")
	}
	c.Channels[0].BotToken = "123:SECRET"
	c.Channels = append(c.Channels, Channel{ID: "mail", Type: Email, SMTPHost: "smtp.example.com", From: "lm@example.com",
		To: []string{"ops@example.com"}, Username: "u", Password: "pw"})
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Channels[0].APIURL != "https://api.telegram.org" || c.Channels[1].SMTPPort != 587 || c.Channels[1].MinSeverity != Warning {
		t.Fatalf("defaults not applied: %+v", c.Channels)
	}
	m := c.Masked()
	if m.Channels[0].BotToken != Mask || m.Channels[1].Password != Mask || c.Channels[0].BotToken != "123:SECRET" {
		t.Fatal("masking wrong or modified the original")
	}
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), `"pw"`) {
		t.Fatal("secret leaked in masked JSON")
	}
	// Sending the masked config back keeps the stored secrets.
	if err := m.MergeSecrets(c); err != nil {
		t.Fatal(err)
	}
	if m.Channels[0].BotToken != "123:SECRET" || m.Channels[1].Password != "pw" {
		t.Fatal("secrets not merged back")
	}
	// A channel whose type changed must not inherit a secret.
	n := c.Masked()
	n.Channels[0].Type = Webhook
	n.Channels[0].Secret = Mask
	if err := n.MergeSecrets(c); !errors.Is(err, ErrSecretRequired) || n.Channels[0].Secret != "" {
		t.Fatalf("secret crossed channel types: %v", err)
	}
	// Nor may a stored secret follow the channel to a new destination.
	for _, mod := range []func(*Channel){
		func(ch *Channel) { ch.APIURL = "https://evil.example" },
		func(ch *Channel) { ch.Proxy = "http://127.0.0.1:8080" },
	} {
		x := c.Masked()
		mod(&x.Channels[0])
		if err := x.MergeSecrets(c); !errors.Is(err, ErrSecretRequired) || x.Channels[0].BotToken != "" {
			t.Fatalf("secret followed a changed destination: %v", err)
		}
	}
	y := c.Masked()
	y.Channels[1].SMTPHost = "smtp.evil.example"
	if err := y.MergeSecrets(c); !errors.Is(err, ErrSecretRequired) {
		t.Fatalf("smtp password followed a new host: %v", err)
	}
	// Equivalent spellings of the same destination still keep the secret.
	z := c.Masked()
	z.Channels[0].APIURL = "https://API.telegram.org/"
	if err := z.MergeSecrets(c); err != nil || z.Channels[0].BotToken != "123:SECRET" {
		t.Fatalf("normalised destination: %v", err)
	}
	bad := Default()
	bad.Rules.DiskLow.FreePercent = 100
	bad.Rules.DiskLow.FreeGB = -1
	bad.RepeatInterval = model.Duration(time.Minute)
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "free_percent") || !strings.Contains(err.Error(), "free_gb") || !strings.Contains(err.Error(), "repeat_interval") {
		t.Fatalf("bad config: %v", err)
	}
}

type sink struct {
	mu   sync.Mutex
	msgs []string // channel|kind|rule|subject
	fail map[string]bool
}

func (s *sink) send(_ context.Context, ch Channel, m Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail[ch.ID] {
		return io.ErrUnexpectedEOF
	}
	s.msgs = append(s.msgs, ch.ID+"|"+m.Kind+"|"+m.Rule+"|"+m.Subject)
	return nil
}

func (s *sink) take(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if len(s.msgs) >= n {
			out := s.msgs
			s.msgs = nil
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("want %d messages, got %v", n, s.msgs)
	return nil
}

func (s *sink) none(t *testing.T) {
	t.Helper()
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.msgs) > 0 {
		t.Fatalf("unexpected messages: %v", s.msgs)
	}
}

func newEngine(t *testing.T, st *store.Store, sk *sink) (*Engine, context.CancelFunc) {
	t.Helper()
	e, err := New(context.Background(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-host")
	if err != nil {
		t.Fatal(err)
	}
	e.send = sk.send
	e.retryGap = []time.Duration{time.Millisecond, time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	return e, func() { cancel(); <-done }
}

func TestEngineLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sk := &sink{fail: map[string]bool{}}
	e, stop := newEngine(t, st, sk)

	cfg := e.Config()
	cfg.Channels = []Channel{
		{ID: "all", Type: Webhook, URL: "http://x.test/", Enabled: true, MinSeverity: Info},
		{ID: "crit", Type: Webhook, URL: "http://x.test/", Enabled: true, MinSeverity: Critical},
		{ID: "off", Type: Webhook, URL: "http://x.test/", Enabled: false, MinSeverity: Info},
	}
	if _, err := e.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	cond := []Condition{{Subject: "m1", Title: "disk", Text: "low"}}
	e.Evaluate(ctx, RuleDiskLow, cond) // critical
	got := sk.take(t, 2)
	if strings.Join(got, ",") != "all|firing|disk_low|m1,crit|firing|disk_low|m1" &&
		strings.Join(got, ",") != "crit|firing|disk_low|m1,all|firing|disk_low|m1" {
		t.Fatalf("firing: %v", got)
	}
	e.Evaluate(ctx, RuleDiskLow, cond)
	sk.none(t)
	if e.FiringCount() != 1 {
		t.Fatal("alert not tracked")
	}

	// Warning rule: only the channel that accepts warnings.
	e.Evaluate(ctx, RuleJobFailures, []Condition{{Subject: "m1", Title: "fail", Text: "5 failed"}})
	if got := sk.take(t, 1); got[0] != "all|firing|job_failures|m1" {
		t.Fatalf("warning routing: %v", got)
	}

	// Repeat after the interval.
	e.mu.Lock()
	old := time.Now().Add(-7 * time.Hour)
	e.active["disk_low|m1"].LastNotifiedAt = &old
	e.mu.Unlock()
	e.Evaluate(ctx, RuleDiskLow, cond)
	if got := sk.take(t, 2); !strings.Contains(strings.Join(got, ","), "all|repeat|disk_low|m1") {
		t.Fatalf("repeat: %v", got)
	}

	// The engine survives a restart without notifying again.
	stop()
	e, stop = newEngine(t, st, sk)
	defer func() { stop() }()
	if e.FiringCount() != 2 {
		t.Fatalf("firing after restart: %d", e.FiringCount())
	}
	e.Evaluate(ctx, RuleDiskLow, cond)
	sk.none(t)

	// Resolution.
	e.Evaluate(ctx, RuleDiskLow, nil)
	if got := sk.take(t, 2); !strings.Contains(strings.Join(got, ","), "crit|resolved|disk_low|m1") {
		t.Fatalf("resolved: %v", got)
	}
	list, _, _ := st.ListAlerts(ctx, store.AlertResolved, 10, 0)
	if len(list) != 1 || list[0].ResolvedAt == nil || list[0].Notifications < 2 {
		t.Fatalf("resolved record: %+v", list)
	}

	// Disabling a rule resolves its alerts silently.
	cfg = e.Config()
	cfg.Rules.JobFailures.Enabled = false
	if _, err := e.Update(ctx, cfg.Masked()); err != nil {
		t.Fatal(err)
	}
	e.Evaluate(ctx, RuleJobFailures, []Condition{{Subject: "m1", Text: "x"}})
	sk.none(t)
	if e.FiringCount() != 0 {
		t.Fatal("disabled rule still firing")
	}

	// Muted: tracked but not sent.
	until := time.Now().Add(time.Hour)
	if err := e.Mute(ctx, &until); err != nil {
		t.Fatal(err)
	}
	e.Evaluate(ctx, RuleOriginDown, []Condition{{Subject: "m2", Text: "down"}})
	sk.none(t)
	if e.FiringCount() != 1 {
		t.Fatal("muted alert not tracked")
	}
	if err := e.Mute(ctx, nil); err != nil {
		t.Fatal(err)
	}
	// After unmuting, the still-firing alert is announced on the next round.
	e.Evaluate(ctx, RuleOriginDown, []Condition{{Subject: "m2", Text: "down"}})
	if got := sk.take(t, 2); !strings.Contains(got[0]+got[1], "firing|origin_down|m2") {
		t.Fatalf("after unmute: %v", got)
	}

	// Events are rate limited.
	e.Event(ctx, RuleNginxFailed, "", "nginx", "test failed")
	sk.take(t, 2)
	e.Event(ctx, RuleNginxFailed, "", "nginx", "test failed")
	sk.none(t)

	// Failed deliveries are retried and recorded.
	sk.mu.Lock()
	sk.fail["all"] = true
	sk.mu.Unlock()
	e.Event(ctx, RuleNginxFailed, "other", "nginx", "x")
	sk.take(t, 1)
	time.Sleep(50 * time.Millisecond)
	ds, _ := st.ListDeliveries(ctx, "all", 1)
	if len(ds) != 1 || ds[0].OK || ds[0].Attempts != 3 {
		t.Fatalf("failed delivery record: %+v", ds)
	}
	if s := e.ChannelStats()["all"]; s.Failed != 1 || s.OK == 0 {
		t.Fatalf("channel stats: %+v", s)
	}
}

func testMessage() Message {
	now := time.Now()
	return Message{Kind: "firing", AlertID: 7, Rule: RuleDiskLow, Subject: "da", Severity: Critical,
		Title: "فضای دیسک کم است", Text: "free <5%> & falling", StartedAt: now, Host: "h", Time: now,
		PanelURL: "https://1.2.3.4:8686/"}
}

func TestTelegram(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot123:ABC/sendMessage" {
			w.WriteHeader(404)
			io.WriteString(w, `{"ok":false,"description":"Not Found"}`)
			return
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body["chat_id"] == "-1" {
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	ch := Channel{ID: "tg", Type: Telegram, BotToken: "123:ABC", ChatID: "-100", APIURL: srv.URL}
	if err := Send(context.Background(), ch, testMessage()); err != nil {
		t.Fatal(err)
	}
	text, _ := body["text"].(string)
	if body["parse_mode"] != "HTML" || !strings.Contains(text, "free &lt;5%&gt; &amp; falling") || !strings.Contains(text, "<b>") {
		t.Fatalf("telegram body: %v", body)
	}
	ch.ChatID = "-1"
	if err := Send(context.Background(), ch, testMessage()); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("telegram error: %v", err)
	}
	// Transport errors include the URL; the token must not leak.
	ch.APIURL = "http://127.0.0.1:1"
	err := Send(context.Background(), ch, testMessage())
	if err == nil || strings.Contains(err.Error(), "123:ABC") {
		t.Fatalf("token leaked or no error: %v", err)
	}
}

func TestWebhookSignature(t *testing.T) {
	var got Message
	var sig, ts, custom string
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		json.Unmarshal(raw, &got)
		sig, ts, custom = r.Header.Get("X-LiveMirror-Signature"), r.Header.Get("X-LiveMirror-Timestamp"), r.Header.Get("X-Team")
	}))
	defer srv.Close()
	ch := Channel{ID: "wh", Type: Webhook, URL: srv.URL, Secret: "s3cret", Headers: map[string]string{"X-Team": "ops"}}
	if err := Send(context.Background(), ch, testMessage()); err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(ts + "."))
	mac.Write(raw)
	if sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || custom != "ops" {
		t.Fatalf("signature %q / header %q", sig, custom)
	}
	if got.Rule != RuleDiskLow || got.Severity != Critical || got.Kind != "firing" || got.AlertID != 7 {
		t.Fatalf("payload: %+v", got)
	}
	ch.URL = srv.URL + "/x"
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	if err := Send(context.Background(), ch, testMessage()); err == nil {
		t.Fatal("HTTP 500 not reported")
	}
}

// fakeSMTP speaks just enough SMTP to accept one message.
func fakeSMTP(t *testing.T) (addr string, data chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	data = make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { io.WriteString(c, s+"\r\n") }
		say("220 fake ESMTP")
		var msg strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					data <- msg.String()
					say("250 queued")
					continue
				}
				msg.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				say("354 go ahead")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), data
}

func TestEmail(t *testing.T) {
	addr, data := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	ch := Channel{ID: "m", Type: Email, SMTPHost: host, SMTPTLS: "none", From: "LiveMirror <lm@example.com>",
		To: []string{"ops@example.com"}}
	if err := ch.validate(); err != nil {
		t.Fatal(err)
	}
	ch.SMTPPort = atoi(port)
	if err := Send(context.Background(), ch, testMessage()); err != nil {
		t.Fatal(err)
	}
	msg := <-data
	head, body, _ := strings.Cut(msg, "\r\n\r\n")
	var subject string
	for _, l := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(l, "Subject: ") {
			subject, _ = new(mime.WordDecoder).DecodeHeader(strings.TrimPrefix(l, "Subject: "))
		}
	}
	if !strings.Contains(subject, "فضای دیسک کم است") || !strings.Contains(subject, "(da)") {
		t.Fatalf("subject %q", subject)
	}
	plain, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil || !strings.Contains(string(plain), "free <5%> & falling") || !strings.Contains(string(plain), "https://1.2.3.4:8686/") {
		t.Fatalf("body %q (%v)", plain, err)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestBidi(t *testing.T) {
	const L, P = "\u2066", "\u2069"
	for in, want := range map[string]string{
		"نسخه‌ی 2026.12.19-1115 روی host.example.eu.": "نسخه‌ی " + L + "2026.12.19-1115" + P + " روی " + L + "host.example.eu" + P + ".",
		"منقضی (2027-03-19) می‌شود":                   "منقضی " + L + "(2027-03-19)" + P + " می‌شود",
		"بررسی کنید: sudo certbot renew --dry-run":    "بررسی کنید: " + L + "sudo certbot renew --dry-run" + P,
		"5 دانلود":  L + "5" + P + " دانلود",
		"فقط فارسی": "فقط فارسی",
	} {
		if got := bidi(in); got != want {
			t.Errorf("bidi(%q) = %q, want %q", in, got, want)
		}
	}
}

// The subject of a node alert is an internal id, not a mirror.
func TestNodeAlertNamesNoMirror(t *testing.T) {
	m := Message{Kind: "firing", Rule: RuleNodeDown, Subject: "n2ff9a188d73d", Title: "Node «fra» در دسترس نیست", Severity: Critical, Time: time.Now()}
	from := &mail.Address{Address: "a@example.com"}
	for name, out := range map[string]string{"mail": m.Plain(), "telegram": m.telegramHTML()} {
		if strings.Contains(out, "میرور:") || strings.Contains(out, m.Subject) || !strings.Contains(out, "fra") {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	if strings.Contains(string(buildEmail(from, []string{"b@example.com"}, m)), m.Subject) {
		t.Error("the subject line shows the id")
	}
	m.Rule, m.Subject = RuleOriginDown, "alma"
	if !strings.Contains(m.Plain(), "میرور: ") {
		t.Errorf("mirror alert:\n%s", m.Plain())
	}
}
