package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"livemirror/internal/certs"
)

// CertInfo is what the certificate helper reports.
type CertInfo = certs.Info

func (s *Server) runCertHelper(ctx context.Context, args ...string) (*CertInfo, string, error) {
	return certs.Helper(s.CertHelper).Run(ctx, args...)
}

func (s *Server) certificateInfo(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, out, err := s.runCertHelper(ctx, "info", m.PrimaryDomain())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false, "detail": out})
		return
	}
	info.InUse = m.TLSCert == info.Cert
	writeJSON(w, http.StatusOK, map[string]any{"exists": true, "certificate": info})
}

// issueCertificate obtains (or renews when close to expiry) a Let's Encrypt
// certificate for all domains of the mirror via the webroot challenge and
// enables HTTPS on it.
func (s *Server) issueCertificate(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	if !m.Enabled {
		writeErr(w, http.StatusBadRequest, errors.New("enable the mirror first: the HTTP challenge is served by its server block"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	args := append([]string{"issue"}, m.Domains...)
	if s.CertEmail != "" {
		args = append(args, "--email="+s.CertEmail)
	}
	s.Log.Info("issuing certificate", "mirror", m.ID, "domains", m.Domains)
	info, out, err := s.runCertHelper(ctx, args...)
	if err != nil {
		s.Log.Warn("certificate issuance failed", "mirror", m.ID, "err", err, "output", out)
		writeJSON(w, http.StatusBadGateway, errorBody{Error: fmt.Sprintf("certbot failed: %v", err), Detail: out})
		return
	}
	res, code, err := s.patchMirror(r.Context(), m.ID, MirrorInput{TLSCert: &info.Cert, TLSKey: &info.Key})
	if err != nil {
		writeErr(w, code, err)
		return
	}
	info.InUse = true
	s.Log.Info("certificate installed", "mirror", m.ID, "not_after", info.NotAfter)
	writeJSON(w, http.StatusOK, map[string]any{"certificate": info, "mirror": res.Mirror, "nginx": res.Nginx})
}
