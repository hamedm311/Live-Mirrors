package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// CertInfo is what the certificate helper reports.
type CertInfo struct {
	Cert     string    `json:"cert"`
	Key      string    `json:"key"`
	NotAfter time.Time `json:"not_after"`
	DaysLeft int       `json:"days_left"`
	InUse    bool      `json:"in_use"` // configured on the mirror
}

func (s *Server) runCertHelper(ctx context.Context, args ...string) (*CertInfo, string, error) {
	if len(s.CertHelper) == 0 {
		return nil, "", errors.New("certificate helper is not configured")
	}
	argv := append(append([]string{}, s.CertHelper...), args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return nil, text, err
	}
	info := &CertInfo{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "cert":
			info.Cert = v
		case "key":
			info.Key = v
		case "not_after":
			if t, err := time.Parse("Jan _2 15:04:05 2006 MST", v); err == nil {
				info.NotAfter = t
				info.DaysLeft = int(time.Until(t).Hours() / 24)
			}
		}
	}
	if info.Cert == "" || info.Key == "" {
		return nil, text, errors.New("helper did not report certificate paths")
	}
	return info, text, nil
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
