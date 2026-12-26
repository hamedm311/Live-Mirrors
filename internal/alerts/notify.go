package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Message is one notification about an alert.
type Message struct {
	Kind       string     `json:"status"` // firing | repeat | resolved | event | test
	AlertID    int64      `json:"alert_id,omitempty"`
	Rule       string     `json:"rule"`
	Subject    string     `json:"subject,omitempty"`
	Severity   Severity   `json:"severity"`
	Title      string     `json:"title"`
	Text       string     `json:"message"`
	StartedAt  time.Time  `json:"started_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	Host       string     `json:"host"`
	PanelURL   string     `json:"panel_url,omitempty"`
	Time       time.Time  `json:"time"`
}

// mirror is the mirror the alert is about; "" when it is about a node, whose
// name is in the title.
func (m Message) mirror() string {
	switch m.Rule {
	case RuleNodeDown, RuleNodeProblem, RuleNodeAdded:
		return ""
	}
	return m.Subject
}

var severityFA = map[Severity]string{Critical: "بحرانی", Warning: "هشدار", Info: "اطلاع"}
var severityIcon = map[Severity]string{Critical: "🔴", Warning: "🟠", Info: "🔵"}

// ltrRun matches a run of Latin text (host names, versions, dates, commands)
// that starts and ends with a letter, digit or bracket.
var ltrRun = regexp.MustCompile(`[A-Za-z0-9(/@~$<\-][\x20-\x7e]*[A-Za-z0-9)/\]>%]|[A-Za-z0-9]`)

// bidi wraps Latin runs of Persian text in Unicode isolates (LRI…PDI), so
// right-to-left clients show "2026.12.19-1115" and "(2027-03-19)" as written
// instead of reordering their parts.
func bidi(s string) string { return ltrRun.ReplaceAllString(s, "\u2066$0\u2069") }

func (m Message) heading() string {
	switch m.Kind {
	case "resolved":
		return "✅ برطرف شد: " + m.Title
	case "test":
		return "🧪 " + m.Title
	case "repeat":
		return severityIcon[m.Severity] + " همچنان برقرار است (" + severityFA[m.Severity] + "): " + m.Title
	}
	return severityIcon[m.Severity] + " " + severityFA[m.Severity] + ": " + m.Title
}

func (m Message) footer() []string {
	var lines []string
	if m.Kind == "resolved" && m.ResolvedAt != nil && !m.StartedAt.IsZero() {
		lines = append(lines, "مدت: "+humanDuration(m.ResolvedAt.Sub(m.StartedAt)))
	} else if m.Kind == "repeat" && !m.StartedAt.IsZero() {
		lines = append(lines, "از "+humanDuration(m.Time.Sub(m.StartedAt))+" پیش")
	}
	lines = append(lines, "سرور: "+m.Host+" · "+m.Time.Local().Format("2006-01-02 15:04 MST"))
	return lines
}

// Plain is the message as plain text (e-mail).
func (m Message) Plain() string {
	var b strings.Builder
	b.WriteString(bidi(m.heading()) + "\n\n" + bidi(m.Text) + "\n\n")
	if m.mirror() != "" {
		b.WriteString("میرور: " + bidi(m.mirror()) + "\n")
	}
	b.WriteString("قانون: " + bidi(m.Rule) + "\n")
	for _, l := range m.footer() {
		b.WriteString(bidi(l) + "\n")
	}
	if m.PanelURL != "" {
		b.WriteString("پنل: " + bidi(m.PanelURL) + "\n")
	}
	return b.String()
}

func (m Message) telegramHTML() string {
	var b strings.Builder
	b.WriteString("<b>" + html.EscapeString(bidi(m.heading())) + "</b>\n" + html.EscapeString(bidi(truncateRunes(m.Text, 3000))) + "\n\n")
	if m.mirror() != "" {
		b.WriteString("میرور: <code>" + html.EscapeString(m.mirror()) + "</code>\n")
	}
	for _, l := range m.footer() {
		b.WriteString(html.EscapeString(bidi(l)) + "\n")
	}
	if m.PanelURL != "" {
		b.WriteString(`<a href="` + html.EscapeString(m.PanelURL) + `">باز کردن پنل</a>`)
	}
	return b.String()
}

func humanDuration(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Minute:
		return "کمتر از یک دقیقه"
	case d < time.Hour:
		return fmt.Sprintf("%d دقیقه", int(d.Minutes()))
	case d < 48*time.Hour:
		h, m := int(d.Hours()), int(d.Minutes())%60
		if m == 0 {
			return fmt.Sprintf("%d ساعت", h)
		}
		return fmt.Sprintf("%d ساعت و %d دقیقه", h, m)
	}
	return fmt.Sprintf("%d روز", int(d.Hours()/24))
}

// Send delivers m to ch.
func Send(ctx context.Context, ch Channel, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ch.Type {
	case Telegram:
		return redact(sendTelegram(ctx, ch, m), ch.BotToken)
	case Email:
		return redact(sendEmail(ctx, ch, m), ch.Password)
	case Webhook:
		return sendWebhook(ctx, ch, m)
	}
	return fmt.Errorf("unknown channel type %q", ch.Type)
}

// redact keeps secrets (a bot token is part of the API URL) out of errors
// that end up in logs and in the panel.
func redact(err error, secret string) error {
	if err == nil || secret == "" || !strings.Contains(err.Error(), secret) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), secret, "<secret>"))
}

func httpClient(ch Channel) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	if ch.Proxy != "" {
		if u, err := url.Parse(ch.Proxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: 25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func sendTelegram(ctx context.Context, ch Channel, m Message) error {
	body, _ := json.Marshal(map[string]any{
		"chat_id": ch.ChatID, "text": m.telegramHTML(), "parse_mode": "HTML",
		"disable_web_page_preview": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.APIURL+"/bot"+ch.BotToken+"/sendMessage",
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient(ch).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(raw, &out) != nil {
		return fmt.Errorf("telegram: HTTP %d: %s", resp.StatusCode, truncateRunes(string(raw), 200))
	}
	if !out.OK {
		return fmt.Errorf("telegram: %s", out.Description)
	}
	return nil
}

func sendWebhook(ctx context.Context, ch Channel, m Message) error {
	body, _ := json.Marshal(struct {
		Source string `json:"source"`
		Message
	}{"livemirror", m})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "LiveMirror-Alerts")
	for k, v := range ch.Headers {
		req.Header.Set(k, v)
	}
	if ch.Secret != "" {
		ts := strconv.FormatInt(m.Time.Unix(), 10)
		mac := hmac.New(sha256.New, []byte(ch.Secret))
		mac.Write([]byte(ts + "."))
		mac.Write(body)
		req.Header.Set("X-LiveMirror-Timestamp", ts)
		req.Header.Set("X-LiveMirror-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := httpClient(ch).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("webhook: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func sendEmail(ctx context.Context, ch Channel, m Message) error {
	from, err := mail.ParseAddress(ch.From)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(ch.SMTPHost, strconv.Itoa(ch.SMTPPort))
	tcfg := &tls.Config{ServerName: ch.SMTPHost, MinVersion: tls.VersionTLS12}
	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	if ch.SMTPTLS == "tls" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tcfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, ch.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if ch.SMTPTLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("smtp server does not offer STARTTLS")
		}
		if err := c.StartTLS(tcfg); err != nil {
			return err
		}
	}
	if ch.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", ch.Username, ch.Password, ch.SMTPHost)); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	var to []string
	for _, t := range ch.To {
		a, err := mail.ParseAddress(t)
		if err != nil {
			return err
		}
		if err := c.Rcpt(a.Address); err != nil {
			return fmt.Errorf("recipient %s: %w", a.Address, err)
		}
		to = append(to, a.String())
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(buildEmail(from, to, m)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func buildEmail(from *mail.Address, to []string, m Message) []byte {
	subject := "[LiveMirror] " + m.heading()
	if m.mirror() != "" {
		subject += " (" + m.mirror() + ")"
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := "livemirror.local"
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		domain = from.Address[i+1:]
	}
	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", from.String())
	hdr("To", strings.Join(to, ", "))
	hdr("Subject", mime.BEncoding.Encode("utf-8", subject))
	hdr("Date", m.Time.Format(time.RFC1123Z))
	hdr("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", "text/plain; charset=utf-8")
	hdr("Content-Transfer-Encoding", "base64")
	hdr("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(m.Plain()))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
