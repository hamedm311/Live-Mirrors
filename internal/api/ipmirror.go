package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
)

// The IP mirror answers requests made to an IP address of this server. Without
// one nginx picks a server block by itself: the first one, often the panel.

type ipMirrorView struct {
	Mirror string `json:"mirror"` // "" = none
	// Active is false while the mirror is disabled: it answers nothing then.
	Active bool `json:"active"`
	// HTTPS: https://IP/ reaches the mirror too (with a certificate warning).
	HTTPS bool `json:"https"`
}

func (s *Server) ipMirrorView(id string, all []model.Mirror) ipMirrorView {
	m, ok := findMirror(all, id)
	if !ok {
		return ipMirrorView{}
	}
	return ipMirrorView{Mirror: id, Active: m.Enabled, HTTPS: m.TLSCert != "" && len(s.Nginx.ListenHTTPS) > 0}
}

func (s *Server) getIPMirror(w http.ResponseWriter, r *http.Request) {
	id, err := s.Store.IPMirror(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	all, err := s.Store.ListMirrors(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.ipMirrorView(id, all))
}

func (s *Server) setIPMirror(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mirror *string `json:"mirror"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Mirror == nil {
		writeErr(w, http.StatusBadRequest, errors.New(`mirror is required ("" = none)`))
		return
	}
	id := *in.Mirror
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.WithoutCancel(r.Context()) // nginx and the database change together
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if id != "" {
		m, ok := findMirror(all, id)
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Errorf("mirror %q does not exist", id))
			return
		}
		if !m.Enabled {
			writeErr(w, http.StatusConflict, fmt.Errorf("mirror %s is disabled", id))
			return
		}
	}
	prev, err := s.Store.IPMirror(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.Store.SetIPMirror(ctx, id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := s.applyMirrors(ctx, all); err != nil {
		if e := s.Store.SetIPMirror(ctx, prev); e != nil {
			s.Log.Error("restore the IP mirror setting", "err", e)
		}
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	s.Log.Info("mirror for requests to the server's IP set", "mirror", id, "before", prev)
	writeJSON(w, http.StatusOK, s.ipMirrorView(id, all))
}

// withIPNames adds the IP names to a mirror's configuration when it is the
// one that answers on the IP of this server.
func (s *Server) withIPNames(ctx context.Context, id string, conf []byte) ([]byte, error) {
	if ip, err := s.Store.IPMirror(ctx); err != nil || ip != id {
		return conf, err
	}
	return nginxconf.AnswerIP(conf)
}
