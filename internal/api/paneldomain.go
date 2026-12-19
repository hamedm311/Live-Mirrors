package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"livemirror/internal/certs"
	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
)

// The panel domain: nginx serves it over HTTPS (Let's Encrypt) and forwards
// to the daemon's panel proxy socket.

func (s *Server) getPanelDomain(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.PanelSite(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"domain": p.Domain, "url": p.URL(), "proxy_socket": s.Nginx.PanelSocket}
	if p.TLSCert != "" {
		c := map[string]any{"cert": p.TLSCert}
		if t, err := s.certExpiry(r.Context(), p); err == nil {
			c["not_after"], c["days_left"] = t, certs.DaysLeft(t)
		} else {
			c["error"] = err.Error()
		}
		out["certificate"] = c
	}
	writeJSON(w, http.StatusOK, out)
}

// certExpiry reads the panel certificate (via the root helper when the
// file is not readable by the daemon, as with Let's Encrypt).
func (s *Server) certExpiry(ctx context.Context, p model.PanelSite) (time.Time, error) {
	t, err := certs.FileExpiry(p.TLSCert)
	if err == nil {
		return t, nil
	}
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	info, _, herr := s.runCertHelper(hctx, "info", p.Domain)
	if herr != nil {
		return time.Time{}, err
	}
	return info.NotAfter, nil
}

func (s *Server) setPanelDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain string `json:"domain"`
		Force  bool   `json:"force"` // skip the DNS check (NAT, CDN in front)
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p := model.PanelSite{Domain: in.Domain}
	if err := p.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if p.Domain == "" {
		writeErr(w, http.StatusBadRequest, errors.New("domain is required (DELETE removes the panel domain)"))
		return
	}
	if s.Nginx.PanelSocket == "" {
		writeErr(w, http.StatusBadRequest, errors.New("panel.proxy_socket is not set in the configuration"))
		return
	}
	if len(s.Nginx.ListenHTTPS) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("nginx.listen_https is empty: the panel domain needs HTTPS"))
		return
	}
	if !in.Force {
		if err := resolvesHere(r.Context(), p.Domain); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if id := nginxconf.DomainOwner(all, p.Domain); id != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("domain %s is served by mirror %s", p.Domain, id))
		return
	}
	prev, err := s.Store.PanelSite(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	restore := func() {
		if err := s.Store.SetPanelSite(context.WithoutCancel(ctx), prev); err == nil {
			_, _ = s.applyMirrors(context.WithoutCancel(ctx), all)
		}
	}

	// 1. A plain-HTTP server block that answers the ACME challenge.
	if prev.Domain != p.Domain {
		if err := s.Store.SetPanelSite(ctx, p); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if _, err := s.applyMirrors(ctx, all); err != nil {
			restore()
			writeErr(w, http.StatusBadGateway, err)
			return
		}
	}

	// 2. The certificate (renewed only when close to expiry).
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()
	args := []string{"issue", p.Domain}
	if s.CertEmail != "" {
		args = append(args, "--email="+s.CertEmail)
	}
	s.Log.Info("issuing panel certificate", "domain", p.Domain)
	info, out, err := s.runCertHelper(cctx, args...)
	if err != nil {
		s.Log.Warn("panel certificate issuance failed", "domain", p.Domain, "err", err, "output", out)
		restore()
		writeJSON(w, http.StatusBadGateway, errorBody{Error: fmt.Sprintf("certbot failed: %v", err), Detail: out})
		return
	}

	// 3. HTTPS server block proxying to the panel.
	p.TLSCert, p.TLSKey = info.Cert, info.Key
	if err := s.Store.SetPanelSite(ctx, p); err != nil {
		restore()
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	res, err := s.applyMirrors(ctx, all)
	if err != nil {
		restore()
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	s.Log.Info("panel domain enabled", "url", p.URL(), "not_after", info.NotAfter)
	writeJSON(w, http.StatusOK, map[string]any{"domain": p.Domain, "url": p.URL(), "certificate": info, "nginx": res})
}

func (s *Server) deletePanelDomain(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	prev, err := s.Store.PanelSite(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.Store.SetPanelSite(ctx, model.PanelSite{}); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	res, err := s.applyMirrors(ctx, all)
	if err != nil {
		_ = s.Store.SetPanelSite(context.WithoutCancel(ctx), prev)
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	s.Log.Info("panel domain removed (the certificate stays in /etc/letsencrypt)", "domain", prev.Domain)
	writeJSON(w, http.StatusOK, map[string]any{"removed": prev.Domain, "nginx": res})
}

// resolvesHere checks that domain points at an address of this host, so a
// typo fails here and not after a certbot rate-limited attempt.
func resolvesHere(ctx context.Context, domain string) error {
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(lctx, domain)
	if err != nil {
		return fmt.Errorf("%s does not resolve: %v (create the DNS record first)", domain, err)
	}
	local := map[string]bool{}
	if ifs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range ifs {
			if n, ok := a.(*net.IPNet); ok {
				local[n.IP.String()] = true
			}
		}
	}
	for _, a := range addrs {
		if local[net.ParseIP(a).String()] {
			return nil
		}
	}
	return fmt.Errorf("%s resolves to %s, not to this server (use force when a NAT or proxy is in front)",
		domain, strings.Join(addrs, ", "))
}
