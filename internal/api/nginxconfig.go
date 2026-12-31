package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
)

// nginxConfigView is the nginx configuration of a mirror for the editor.
type nginxConfigView struct {
	File      string `json:"file"`
	Config    string `json:"config"`    // what nginx uses
	Generated string `json:"generated"` // what LiveMirror would generate now
	Custom    bool   `json:"custom"`
	// Outdated: the generated configuration changed since the edit (a mirror
	// setting, or a new LiveMirror version), and the edited one lacks that.
	Outdated bool     `json:"outdated"`
	Warnings []string `json:"warnings,omitempty"`
}

type nginxConfigInput struct {
	Config string `json:"nginx_config"`
}

type nginxCheckResult struct {
	OK       bool     `json:"ok"`
	Warnings []string `json:"warnings,omitempty"`
	// NginxWarnings are the lines `nginx -t` printed about this mirror's file.
	NginxWarnings []string `json:"nginx_warnings,omitempty"`
}

func (s *Server) nginxConfigView(m model.Mirror) (*nginxConfigView, error) {
	gen, err := nginxconf.Render(s.Nginx, m)
	if err != nil {
		return nil, err
	}
	v := &nginxConfigView{File: s.Nginx.SitesDir + "/" + nginxconf.FileName(m.ID), Config: string(gen), Generated: string(gen)}
	if m.NginxConf != "" {
		v.Config, v.Custom = m.NginxConf, true
		v.Outdated = m.NginxConfBase != nginxconf.Fingerprint(gen)
		v.Warnings, _ = nginxconf.ValidateCustom(s.Nginx, m, m.NginxConf)
	}
	return v, nil
}

func (s *Server) getNginxConfig(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	v, err := s.nginxConfigView(m)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// checkNginxConfig tests an edited configuration without applying it.
func (s *Server) checkNginxConfig(w http.ResponseWriter, r *http.Request) {
	var in nginxConfigInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	res, code, err := s.testNginxConfig(r.Context(), m, nginxconf.NormalizeCustom(in.Config))
	if err != nil {
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// testNginxConfig validates text and lets nginx test it together with all the
// other sites. A disabled mirror is tested as if it were enabled.
func (s *Server) testNginxConfig(ctx context.Context, m model.Mirror, text string) (*nginxCheckResult, int, error) {
	warnings, err := nginxconf.ValidateCustom(s.Nginx, m, text)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	files, err := s.renderAll(ctx, all)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	name := nginxconf.FileName(m.ID)
	if files[name], err = s.withIPNames(ctx, m.ID, []byte(text)); err != nil {
		return nil, http.StatusBadRequest, err
	}
	// The test must finish and be undone even if the browser goes away.
	out, err := s.Applier.Check(context.WithoutCancel(ctx), files)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	res := &nginxCheckResult{OK: true, Warnings: warnings}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "[warn]") && strings.Contains(l, "/"+name+":") {
			res.NginxWarnings = append(res.NginxWarnings, strings.TrimSpace(l))
		}
	}
	return res, http.StatusOK, nil
}

// setNginxConfig tests an edited configuration, applies it and stores it.
func (s *Server) setNginxConfig(w http.ResponseWriter, r *http.Request) {
	var in nginxConfigInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// The test runs first and on its own: a typo in the editor is shown to its
	// author and is not worth an alert.
	s.mu.Lock()
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		s.mu.Unlock()
		writeErr(w, statusFor(err), err)
		return
	}
	gen, err := nginxconf.Render(s.Nginx, m)
	if err != nil {
		s.mu.Unlock()
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	text, base := nginxconf.NormalizeCustom(in.Config), nginxconf.Fingerprint(gen)
	if text == nginxconf.NormalizeCustom(string(gen)) {
		text, base = "", "" // nothing was edited
	}
	check, code := &nginxCheckResult{OK: true}, 0
	if text != "" {
		check, code, err = s.testNginxConfig(r.Context(), m, text)
	}
	s.mu.Unlock()
	if err != nil {
		writeErr(w, code, err)
		return
	}
	s.storeNginxConfig(w, r, text, base, check)
}

// deleteNginxConfig goes back to the generated configuration.
func (s *Server) deleteNginxConfig(w http.ResponseWriter, r *http.Request) {
	s.storeNginxConfig(w, r, "", "", &nginxCheckResult{OK: true})
}

func (s *Server) storeNginxConfig(w http.ResponseWriter, r *http.Request, text, base string, check *nginxCheckResult) {
	res, code, err := s.mutateMirror(context.WithoutCancel(r.Context()), r.PathValue("id"), func(m *model.Mirror) error {
		if text != "" {
			// The mirror may have changed since the test.
			if _, err := nginxconf.ValidateCustom(s.Nginx, *m, text); err != nil {
				return err
			}
		}
		m.NginxConf, m.NginxConfBase, m.CustomNginx = text, base, text != ""
		return nil
	})
	if err != nil {
		writeErr(w, code, err)
		return
	}
	view, err := s.nginxConfigView(*res.Mirror)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Log.Info("mirror nginx config saved", "mirror", res.Mirror.ID, "custom", view.Custom)
	writeJSON(w, http.StatusOK, map[string]any{"config": view, "check": check, "nginx": res.Nginx})
}

// customStillFits refuses a settings change that would leave a hand-edited
// configuration serving a domain or a directory the mirror no longer has.
func (s *Server) customStillFits(old, m model.Mirror) error {
	if m.NginxConf == "" {
		return nil
	}
	if _, err := nginxconf.ValidateCustom(s.Nginx, m, m.NginxConf); err != nil {
		if _, before := nginxconf.ValidateCustom(s.Nginx, old, m.NginxConf); before == nil {
			return fmt.Errorf("%w: %w", errCustomConflict, err)
		}
	}
	return nil
}

var errCustomConflict = errors.New("the custom nginx configuration of this mirror does not fit the new settings; edit it or go back to the generated one first")
