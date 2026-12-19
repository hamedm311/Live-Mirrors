package model

import (
	"errors"
	"fmt"
	"strings"
)

// PanelSite is the public domain of the admin panel: nginx serves it over
// HTTPS and forwards to the daemon's panel proxy socket. An empty Domain
// means the panel is only reachable on its own listener (IP:port).
type PanelSite struct {
	Domain  string `json:"domain"`
	TLSCert string `json:"tls_cert,omitempty"`
	TLSKey  string `json:"tls_key,omitempty"`
}

// PanelSubject is the monitor/alert subject of the panel certificate. It
// is not a valid mirror ID, so it never collides with one.
const PanelSubject = "_panel"

// Normalize lower-cases and checks the site.
func (p *PanelSite) Normalize() error {
	p.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.Domain)), ".")
	if p.Domain == "" {
		*p = PanelSite{}
		return nil
	}
	if len(p.Domain) > 253 || !domainRe.MatchString(p.Domain) {
		return fmt.Errorf("invalid panel domain %q", p.Domain)
	}
	if (p.TLSCert == "") != (p.TLSKey == "") {
		return errors.New("panel certificate and key must be set together")
	}
	for _, f := range []string{p.TLSCert, p.TLSKey} {
		if f != "" && !fsPathRe.MatchString(f) {
			return fmt.Errorf("unsafe certificate path %q", f)
		}
	}
	return nil
}

// URL is the HTTPS address of the panel, or "" without a certificate.
func (p PanelSite) URL() string {
	if p.Domain == "" || p.TLSCert == "" {
		return ""
	}
	return "https://" + p.Domain + "/"
}
