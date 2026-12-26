package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/node"
)

// Nodes: further servers with a copy of this one. Nodes is the side of the
// primary server, Agent the one of a node.

func (s *Server) registerNodes(mux *http.ServeMux) {
	if s.Agent != nil {
		mux.HandleFunc("GET /api/v1/node", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, s.Agent.Membership())
		})
		mux.HandleFunc("POST /api/v1/node/leave", func(w http.ResponseWriter, r *http.Request) {
			if err := s.Agent.Leave(context.WithoutCancel(r.Context())); err != nil {
				writeErr(w, http.StatusConflict, err)
				return
			}
			writeJSON(w, http.StatusOK, s.Agent.Membership())
		})
	}
	if s.Nodes == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/nodes", s.listNodes)
	mux.HandleFunc("POST /api/v1/nodes", s.own(s.addNode))
	mux.HandleFunc("GET /api/v1/nodes/{id}", s.nodeAction(s.Nodes.Get))
	mux.HandleFunc("PATCH /api/v1/nodes/{id}", s.renameNode)
	mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.removeNode)
	mux.HandleFunc("POST /api/v1/nodes/{id}/setup", s.own(s.retryNode))
	mux.HandleFunc("POST /api/v1/nodes/{id}/setup/cancel", s.nodeAction(func(ctx context.Context, id string) (node.View, error) {
		if err := s.Nodes.CancelSetup(id); err != nil {
			return node.View{}, err
		}
		return s.Nodes.Get(ctx, id)
	}))
	mux.HandleFunc("POST /api/v1/nodes/{id}/setup/ack", s.nodeAction(func(ctx context.Context, id string) (node.View, error) {
		s.Nodes.AckSetup(id)
		return s.Nodes.Get(ctx, id)
	}))
	mux.HandleFunc("POST /api/v1/nodes/{id}/sync", s.nodeAction(s.Nodes.Sync))
	mux.HandleFunc("POST /api/v1/nodes/{id}/update", s.nodeAction(func(ctx context.Context, id string) (node.View, error) {
		if err := s.Nodes.Update(ctx, id); err != nil {
			return node.View{}, err
		}
		return s.Nodes.Get(ctx, id)
	}))
	mux.HandleFunc("POST /api/v1/nodes/{id}/copy", s.copyToNode)
	mux.HandleFunc("POST /api/v1/nodes/{id}/copy/stop", s.nodeAction(func(ctx context.Context, id string) (node.View, error) {
		s.Nodes.StopCopy(id)
		return s.Nodes.Get(ctx, id)
	}))
}

// RegisterLocal adds the routes that make this server a node. They are only
// served on the admin socket: becoming a node takes root on this server.
func (s *Server) RegisterLocal(mux *http.ServeMux) {
	if s.Agent == nil {
		return
	}
	mux.HandleFunc("POST /api/v1/node/csr", func(w http.ResponseWriter, r *http.Request) {
		csr, err := s.Agent.Request()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"csr": string(csr)})
	})
	mux.HandleFunc("POST /api/v1/node/join", func(w http.ResponseWriter, r *http.Request) {
		var in node.JoinRequest
		if err := decode(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if s.Nodes != nil && s.Nodes.Count(r.Context()) > 0 {
			writeErr(w, http.StatusConflict, errors.New("this server has nodes of its own: remove them first"))
			return
		}
		if err := s.Agent.Join(context.WithoutCancel(r.Context()), in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, s.Agent.Membership())
	})
}

// own refuses a change on a node: the primary server would undo it.
func (s *Server) own(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Agent != nil && s.Agent.Managed() {
			m := s.Agent.Membership()
			writeNodeErr(w, &node.Error{Status: http.StatusConflict, Code: "managed",
				Msg:    "این سرور یک Node است؛ این تنظیم را روی سرور اصلی تغییر دهید",
				Detail: m.Primary + " " + m.PanelURL})
			return
		}
		next(w, r)
	}
}

func writeNodeErr(w http.ResponseWriter, err error) {
	var ne *node.Error
	if errors.As(err, &ne) {
		writeJSON(w, ne.Status, ne)
		return
	}
	writeErr(w, statusFor(err), err)
}

func writeNode(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Cache-Control", "no-store") // may hold the login of a new panel
	writeJSON(w, code, v)
}

func (s *Server) nodeAction(do func(context.Context, string) (node.View, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := do(r.Context(), r.PathValue("id"))
		if err != nil {
			writeNodeErr(w, err)
			return
		}
		writeNode(w, http.StatusOK, v)
	}
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	list, err := s.Nodes.List(r.Context())
	if err != nil {
		writeNodeErr(w, err)
		return
	}
	for i := range list {
		if list[i].Setup != nil { // the page of the node shows these
			list[i].Setup.Login = nil
			for j := range list[i].Setup.Steps {
				list[i].Setup.Steps[j].Log = nil
			}
		}
	}
	writeNode(w, http.StatusOK, map[string]any{"nodes": list, "version": s.Version})
}

func (s *Server) addNode(w http.ResponseWriter, r *http.Request) {
	var in node.AddRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	v, err := s.Nodes.Add(r.Context(), in)
	if err != nil {
		writeNodeErr(w, err)
		return
	}
	writeNode(w, http.StatusCreated, v)
}

func (s *Server) retryNode(w http.ResponseWriter, r *http.Request) {
	var in node.AddRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	v, err := s.Nodes.Retry(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeNodeErr(w, err)
		return
	}
	writeNode(w, http.StatusOK, v)
}

func (s *Server) renameNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	v, err := s.Nodes.Rename(r.Context(), r.PathValue("id"), in.Name)
	if err != nil {
		writeNodeErr(w, err)
		return
	}
	writeNode(w, http.StatusOK, v)
}

func (s *Server) copyToNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rate *int64 `json:"rate"` // bytes per second, 0 = unlimited
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	id := r.PathValue("id")
	if err := s.Nodes.StartCopy(r.Context(), id, in.Rate); err != nil {
		writeNodeErr(w, err)
		return
	}
	s.nodeAction(s.Nodes.Get)(w, r)
}

func (s *Server) removeNode(w http.ResponseWriter, r *http.Request) {
	detached, err := s.Nodes.Remove(context.WithoutCancel(r.Context()), r.PathValue("id"), r.URL.Query().Get("force") == "1")
	if err != nil {
		writeNodeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": r.PathValue("id"), "detached": detached})
}

// ------------------------------------------------------------------ node.Host

// ApplyMirrors makes list the complete set of mirrors of this server.
func (s *Server) ApplyMirrors(ctx context.Context, list []model.Mirror) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, err := s.Store.PanelSite(ctx); err != nil {
		return err
	} else if p.Domain != "" {
		if id := nginxconf.DomainOwner(list, p.Domain); id != "" {
			return fmt.Errorf("domain %s of mirror %s is the panel domain of this server", p.Domain, id)
		}
	}
	before, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return err
	}
	if _, err := s.applyMirrors(ctx, list); err != nil {
		return err
	}
	if err := s.Store.ReplaceMirrors(ctx, list); err != nil {
		s.resync(ctx)
		return err
	}
	if err := s.Queue.ReloadMirrors(ctx); err != nil {
		return err
	}
	for _, m := range list {
		old, known := findMirror(before, m.ID)
		if !known || old.Root != m.Root {
			s.labelRoot(m.ID, m.Root)
		}
		if known && !sameSchedule(old, m) {
			go s.Queue.RecomputeChecks(context.WithoutCancel(ctx), m.ID)
		}
	}
	return nil
}

func findMirror(list []model.Mirror, id string) (model.Mirror, bool) {
	for _, m := range list {
		if m.ID == id {
			return m, true
		}
	}
	return model.Mirror{}, false
}

func sameSchedule(a, b model.Mirror) bool {
	return a.RevalidateAfter == b.RevalidateAfter && a.MaxDiskBytes == b.MaxDiskBytes && fmt.Sprint(a.Rules) == fmt.Sprint(b.Rules)
}

// Rerender writes the nginx configuration again and reloads nginx, also when
// the text is the same: certificate files may have changed.
func (s *Server) Rerender(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return err
	}
	files, err := s.renderAll(ctx, all)
	if err != nil {
		return err
	}
	_, err = s.Applier.Apply(ctx, files, true)
	return err
}

var _ node.Host = (*Server)(nil)

// NodeInfo is what every page of the panel needs to know about nodes.
func (s *Server) NodeInfo() *node.Membership {
	if s.Agent == nil || !s.Agent.Managed() {
		return nil
	}
	m := s.Agent.Membership()
	return &m
}
