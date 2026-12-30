package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/store"
)

// Warning is something about a mirror a node can not have.
type Warning struct {
	Mirror string `json:"mirror"`
	Text   string `json:"text"`
}

// options are the choices made when a node was added.
type options struct {
	User     string `json:"user,omitempty"`
	SSHPort  int    `json:"ssh_port,omitempty"`
	DataDir  string `json:"data_dir,omitempty"`
	CopyRate int64  `json:"copy_rate,omitempty"` // bytes per second, 0 = unlimited
	// Copy: the first copy of the cached files has not been started yet.
	Copy bool `json:"copy,omitempty"`
	// Joined: the channel was set up, SSH is not needed any more.
	Joined bool `json:"joined,omitempty"`
	// CopyPending: a copy of the cached files is not finished yet.
	CopyPending bool `json:"copy_pending,omitempty"`
}

// desired is the configuration a node must have now, with the certificates
// its mirrors need.
func (m *Manager) desired(ctx context.Context, n store.Node, o options) (Desired, map[string]Certificate, []Warning, error) {
	d := Desired{Name: n.Name, Primary: m.Hostname, DataDir: o.DataDir, Mirrors: []MirrorState{}, Paths: m.Nginx.Paths()}
	if m.PanelURL != nil {
		d.PanelURL = m.PanelURL()
	}
	list, err := m.Store.ListMirrors(ctx)
	if err != nil {
		return d, nil, nil, err
	}
	if d.CheckRules, err = m.Store.CheckRules(ctx); err != nil {
		return d, nil, nil, err
	}
	bundles := map[string]Certificate{}
	var warnings []Warning
	for _, mir := range list {
		ms := MirrorState{Mirror: mir, NginxConf: mir.NginxConf}
		ms.CreatedAt, ms.UpdatedAt = time.Time{}, time.Time{} // no change by themselves
		if mir.NginxConf != "" {
			gen, err := nginxconf.Render(m.Nginx, mir)
			ms.NginxOutdated = err == nil && mir.NginxConfBase != nginxconf.Fingerprint(gen)
		}
		if mir.Enabled && mir.TLSCert != "" {
			c, err := m.certificate(ctx, mir)
			if err != nil {
				warnings = append(warnings, Warning{mir.ID, "گواهی SSL قابل کپی نیست: " + err.Error()})
			} else {
				bundles[mir.ID] = c
				ms.CertSHA256 = c.SHA256()
			}
		}
		d.Mirrors = append(d.Mirrors, ms)
	}
	d.Revision = d.revision()
	return d, bundles, warnings, nil
}

type certEntry struct {
	cert Certificate
	err  error
	at   time.Time
}

var liveCertRe = regexp.MustCompile(`^/etc/letsencrypt/live/([a-z0-9][a-z0-9.-]*)/fullchain\.pem$`)

// certificate reads the certificate and key of a mirror. certbot's are only
// readable by root and come from the helper; certbot renews them weeks ahead,
// so looking twice an hour is plenty.
func (m *Manager) certificate(ctx context.Context, mir model.Mirror) (Certificate, error) {
	key := mir.TLSCert + "\n" + mir.TLSKey
	m.certMu.Lock()
	defer m.certMu.Unlock()
	ttl := 30 * time.Minute
	if e, ok := m.certs[key]; ok {
		if e.err != nil {
			ttl = time.Minute
		}
		if time.Since(e.at) < ttl {
			return e.cert, e.err
		}
	}
	c, err := m.readCertificate(ctx, mir)
	m.certs[key] = certEntry{cert: c, err: err, at: time.Now()}
	return c, err
}

func (m *Manager) readCertificate(ctx context.Context, mir model.Mirror) (Certificate, error) {
	name := ""
	if g := liveCertRe.FindStringSubmatch(mir.TLSCert); g != nil && mir.TLSKey == "/etc/letsencrypt/live/"+g[1]+"/privkey.pem" {
		name = g[1]
	}
	if name == "" {
		cert, err := os.ReadFile(mir.TLSCert)
		if err != nil {
			return Certificate{}, err
		}
		pem, err := os.ReadFile(mir.TLSKey)
		if err != nil {
			return Certificate{}, err
		}
		return parseBundle(append(append(cert, '\n'), pem...))
	}
	if len(m.Certs) == 0 {
		return Certificate{}, errors.New("certificate helper is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	argv := append(m.Certs[1:len(m.Certs):len(m.Certs)], "export", name)
	out, err := exec.CommandContext(ctx, m.Certs[0], argv...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if text := strings.TrimSpace(string(ee.Stderr)); text != "" {
				return Certificate{}, errors.New(text)
			}
		}
		return Certificate{}, err
	}
	return parseBundle(out)
}

// syncStep is told what sync has done: kind is "certs" or "config", subject
// the domain that is in place now, or "warning" with its text.
type syncStep func(kind, subject string)

// unreachableError: the node did not answer at all.
type unreachableError struct{ error }

func (e *unreachableError) Unwrap() error { return e.error }

// sync brings a node in line with this server and returns what could not be
// copied. Everything that is already right is left alone.
func (m *Manager) sync(ctx context.Context, lv *live, n store.Node, tell syncStep) ([]Warning, error) {
	lv.syncMu.Lock()
	defer lv.syncMu.Unlock()
	c, err := m.client(ctx, lv, n)
	if err != nil {
		return nil, err
	}
	st, err := c.status(ctx)
	if err != nil {
		return nil, &unreachableError{err}
	}
	m.saw(lv, st)
	if st.ID != n.ID {
		return nil, fmt.Errorf("another node (%s) answers on this address", st.ID)
	}
	d, bundles, warnings, err := m.desired(ctx, n, parseOptions(n))
	if err != nil {
		return nil, err
	}
	for _, w := range warnings {
		tell("warning", w.Mirror+": "+w.Text)
	}
	for _, ms := range d.Mirrors {
		cert, ok := bundles[ms.ID]
		if !ok {
			continue
		}
		if st.Certs[ms.ID].SHA256 != ms.CertSHA256 {
			if err := c.putCertificate(ctx, ms.ID, cert); err != nil {
				return warnings, fmt.Errorf("certificate of %s: %w", ms.ID, err)
			}
			m.Log.Info("certificate sent to node", "node", n.Name, "mirror", ms.ID)
		}
		tell("certs", ms.PrimaryDomain())
	}
	tell("config", "")
	if st.Revision != d.Revision {
		if err := c.putState(ctx, d); err != nil {
			return warnings, err
		}
		m.Log.Info("configuration sent to node", "node", n.Name, "mirrors", len(d.Mirrors), "revision", short(d.Revision))
		if st, err := c.status(ctx); err == nil {
			m.saw(lv, st)
		}
	}
	for _, ms := range d.Mirrors {
		if ms.Enabled {
			tell("config", ms.PrimaryDomain())
		}
	}
	if err := m.sendTokens(ctx, c, st, d); err != nil {
		return warnings, fmt.Errorf("origin token: %w", err)
	}
	m.mu.Lock()
	lv.revision = d.Revision
	m.mu.Unlock()
	return warnings, nil
}

// sendTokens passes on the origin tokens this server obtained. The license
// key they are made from never leaves it.
func (m *Manager) sendTokens(ctx context.Context, c *client, st *Status, d Desired) error {
	if m.Tokens == nil {
		return nil
	}
	out := map[string]Token{}
	for _, ms := range d.Mirrors {
		if !ms.Enabled || ms.OriginAuth == nil {
			continue
		}
		tok, err := m.Tokens.Token(ms.ID)
		if err != nil {
			continue // not obtained yet: the next round sends it
		}
		exp := m.Tokens.Status(ms.ID).ExpiresAt
		if !st.Tokens[ms.ID].Equal(exp) {
			out[ms.ID] = Token{Value: tok, ExpiresAt: exp}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return c.putTokens(ctx, out)
}
