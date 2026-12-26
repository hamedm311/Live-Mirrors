package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"livemirror/internal/model"
	"livemirror/internal/originauth"
)

// originAuthView is the panel's view of a mirror's origin authentication. It
// never contains the license key.
type originAuthView struct {
	Configured     bool               `json:"configured"`
	TokenPrefixes  []string           `json:"token_prefixes"`
	TokenSegment   int                `json:"token_segment"`
	PublicPrefixes []string           `json:"public_prefixes"`
	Command        []string           `json:"command"`
	HasSecret      bool               `json:"has_secret"`
	FromPrimary    bool               `json:"from_primary"` // this server is a node: the primary sends the tokens
	HelperDir      string             `json:"helper_dir"`
	Status         *originauth.Status `json:"status,omitempty"`
}

func (s *Server) getOriginAuth(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	v := originAuthView{HelperDir: s.OriginAuthDir}
	if m.OriginAuth != nil {
		v.Configured = true
		v.TokenPrefixes = m.OriginAuth.TokenPrefixes
		v.TokenSegment = m.OriginAuth.TokenSegment
		v.PublicPrefixes = m.OriginAuth.PublicPrefixes
		v.Command = m.OriginAuth.Command
		v.HasSecret = m.OriginAuthSecret != ""
		v.FromPrimary = s.Agent != nil && s.Agent.Managed()
		if s.TokenStatus != nil {
			st := s.TokenStatus(m.ID)
			v.Status = &st
		}
	}
	writeJSON(w, http.StatusOK, v)
}

// originAuthInput is the body of PUT. Secret is optional: when it is nil the
// stored key is kept; when it is an empty string the key is cleared.
type originAuthInput struct {
	TokenPrefixes  []string `json:"token_prefixes"`
	TokenSegment   int      `json:"token_segment"`
	PublicPrefixes []string `json:"public_prefixes"`
	Command        []string `json:"command"`
	Secret         *string  `json:"secret"`
}

func (s *Server) setOriginAuth(w http.ResponseWriter, r *http.Request) {
	var in originAuthInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, code, err := s.mutateMirror(r.Context(), r.PathValue("id"), func(m *model.Mirror) error {
		if s.OriginAuthDir == "" {
			return errors.New("origin authentication is disabled in the daemon configuration (origin_auth.proxy_socket)")
		}
		if err := s.validateHelper(in.Command); err != nil {
			return err
		}
		auth := &model.OriginAuth{TokenPrefixes: in.TokenPrefixes, TokenSegment: in.TokenSegment, PublicPrefixes: in.PublicPrefixes, Command: in.Command}
		m.OriginAuth = auth
		if in.Secret != nil {
			m.OriginAuthSecret = *in.Secret
		}
		if strings.TrimSpace(m.OriginAuthSecret) == "" {
			return errors.New("a license key is required; set it before enabling origin authentication")
		}
		return nil
	})
	if err != nil {
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) deleteOriginAuth(w http.ResponseWriter, r *http.Request) {
	res, code, err := s.mutateMirror(r.Context(), r.PathValue("id"), func(m *model.Mirror) error {
		m.OriginAuth = nil
		m.OriginAuthSecret = ""
		return nil
	})
	if err != nil {
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// validateHelper confines the helper command to OriginAuthDir and checks it is
// an executable file, so a panel admin can only run helpers an OS admin placed
// there (the directory is root-owned).
func (s *Server) validateHelper(cmd []string) error {
	if len(cmd) == 0 {
		return errors.New("a token helper command is required")
	}
	exe := cmd[0]
	if !filepath.IsAbs(exe) || filepath.Clean(exe) != exe {
		return errors.New("the helper must be an absolute, clean path")
	}
	dir := filepath.Clean(s.OriginAuthDir)
	rel, err := filepath.Rel(dir, exe)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == "." {
		return errors.New("the helper must be a program inside " + dir)
	}
	fi, err := os.Stat(exe)
	if err != nil || fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
		return errors.New("the helper " + exe + " does not exist or is not executable")
	}
	return nil
}

// mutateMirror loads a mirror, lets change modify it, then validates, applies
// the nginx config, persists and reloads — the common path for a mirror edit.
func (s *Server) mutateMirror(ctx context.Context, id string, change func(*model.Mirror) error) (*mutationResult, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Store.GetMirror(ctx, id)
	if err != nil {
		return nil, statusFor(err), err
	}
	if err := change(&m); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if err := m.Normalize(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	for i := range all {
		if all[i].ID == m.ID {
			all[i] = m
		}
	}
	res, err := s.applyMirrors(ctx, all)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	if err := s.Store.UpdateMirror(ctx, &m); err != nil {
		s.resync(ctx)
		return nil, statusFor(err), err
	}
	_ = s.Queue.ReloadMirrors(ctx)
	s.Log.Info("mirror updated", "mirror", m.ID)
	return &mutationResult{Mirror: &m, Nginx: res}, http.StatusOK, nil
}
