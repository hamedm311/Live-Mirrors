// Package api is the LiveMirror admin JSON API. In phase 1 it is served on a
// local unix socket for the CLI; the web panel (phase 3) reuses it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/pathutil"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

type Deps struct {
	Store   *store.Store
	Queue   *queue.Manager
	Applier *nginxconf.Applier
	Nginx   nginxconf.Settings
	Version string
	Log     *slog.Logger
}

type Server struct {
	Deps
	started time.Time
	mu      sync.Mutex // serializes mirror mutations + nginx applies
}

func New(d Deps) *Server { return &Server{Deps: d, started: time.Now()} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.health)
	mux.HandleFunc("GET /api/v1/stats", s.stats)
	mux.HandleFunc("GET /api/v1/mirrors", s.listMirrors)
	mux.HandleFunc("POST /api/v1/mirrors", s.createMirror)
	mux.HandleFunc("GET /api/v1/mirrors/{id}", s.getMirror)
	mux.HandleFunc("PATCH /api/v1/mirrors/{id}", s.updateMirror)
	mux.HandleFunc("DELETE /api/v1/mirrors/{id}", s.deleteMirror)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/prefetch", s.prefetch)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/nginx", s.previewNginx)
	mux.HandleFunc("POST /api/v1/nginx/apply", s.applyNginx)
	mux.HandleFunc("GET /api/v1/jobs", s.listJobs)
	mux.HandleFunc("GET /api/v1/jobs/active", s.activeJobs)
	mux.HandleFunc("POST /api/v1/jobs/{id}/retry", s.retryJob)
	return s.middleware(mux)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("api panic", "panic", v, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, errors.New("internal error"))
			}
		}()
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

// ------------------------------------------------------------------ helpers

type errorBody struct {
	Error  string `json:"error"`
	Detail string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	body := errorBody{Error: err.Error()}
	var ae *nginxconf.ApplyError
	if errors.As(err, &ae) {
		body = errorBody{Error: fmt.Sprintf("nginx %s failed, previous configuration restored", ae.Stage), Detail: ae.Output}
	}
	writeJSON(w, code, body)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

// ------------------------------------------------------------------ status

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"version":        s.Version,
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
		"active_jobs":    len(s.Queue.Active()),
	})
}

type mirrorView struct {
	model.Mirror
	Stats *store.MirrorStats `json:"stats,omitempty"`
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.Stats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	c := s.Queue.Counters()
	writeJSON(w, http.StatusOK, map[string]any{
		"mirrors": st,
		"since_start": map[string]int64{
			"notifications": c.Notifications.Load(),
			"ignored":       c.Ignored.Load(),
			"enqueued":      c.Enqueued.Load(),
			"completed":     c.Completed.Load(),
			"failed":        c.Failed.Load(),
			"retried":       c.Retried.Load(),
			"bytes_fetched": c.BytesFetched.Load(),
		},
		"active":         s.Queue.Active(),
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
	})
}

// ------------------------------------------------------------------ mirrors

func (s *Server) listMirrors(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListMirrors(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	st, _ := s.Store.Stats(r.Context())
	out := make([]mirrorView, 0, len(list))
	for _, m := range list {
		out = append(out, mirrorView{Mirror: m, Stats: st[m.ID]})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getMirror(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	st, _ := s.Store.Stats(r.Context())
	writeJSON(w, http.StatusOK, mirrorView{Mirror: m, Stats: st[m.ID]})
}

// MirrorInput is the body of create (all required fields) and update
// (only the fields present are changed).
type MirrorInput struct {
	ID             *string  `json:"id,omitempty"`
	Domains        []string `json:"domains,omitempty"`
	Origin         *string  `json:"origin,omitempty"`
	Root           *string  `json:"root,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	MaxConcurrency *int     `json:"max_concurrency,omitempty"`
	MaxFileSize    *int64   `json:"max_file_size,omitempty"`
	TLSCert        *string  `json:"tls_cert,omitempty"`
	TLSKey         *string  `json:"tls_key,omitempty"`
}

func (in MirrorInput) applyTo(m *model.Mirror) {
	if in.Domains != nil {
		m.Domains = in.Domains
	}
	if in.Origin != nil {
		m.Origin = *in.Origin
	}
	if in.Root != nil {
		m.Root = *in.Root
	}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if in.MaxConcurrency != nil {
		m.MaxConcurrency = *in.MaxConcurrency
	}
	if in.MaxFileSize != nil {
		m.MaxFileSize = *in.MaxFileSize
	}
	if in.TLSCert != nil {
		m.TLSCert = *in.TLSCert
	}
	if in.TLSKey != nil {
		m.TLSKey = *in.TLSKey
	}
}

type mutationResult struct {
	Mirror *model.Mirror          `json:"mirror,omitempty"`
	Nginx  *nginxconf.ApplyResult `json:"nginx"`
}

func (s *Server) createMirror(w http.ResponseWriter, r *http.Request) {
	var in MirrorInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m := model.Mirror{Enabled: true}
	if in.ID != nil {
		m.ID = *in.ID
	}
	in.applyTo(&m)
	if err := m.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := checkConflicts(m, all, ""); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err := checkRoot(m.Root); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.applyMirrors(ctx, append(all, m))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if err := s.Store.CreateMirror(ctx, &m); err != nil {
		s.resync(ctx)
		writeErr(w, statusFor(err), err)
		return
	}
	_ = s.Queue.ReloadMirrors(ctx)
	s.Log.Info("mirror created", "mirror", m.ID, "domains", m.Domains, "origin", m.Origin, "root", m.Root)
	writeJSON(w, http.StatusCreated, mutationResult{Mirror: &m, Nginx: res})
}

func (s *Server) updateMirror(w http.ResponseWriter, r *http.Request) {
	var in MirrorInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	m, err := s.Store.GetMirror(ctx, r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	if in.ID != nil && *in.ID != m.ID {
		writeErr(w, http.StatusBadRequest, errors.New("the id of a mirror can not be changed"))
		return
	}
	oldRoot := m.Root
	in.applyTo(&m)
	if err := m.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := checkConflicts(m, all, m.ID); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if m.Root != oldRoot {
		if err := checkRoot(m.Root); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	for i := range all {
		if all[i].ID == m.ID {
			all[i] = m
		}
	}
	res, err := s.applyMirrors(ctx, all)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if err := s.Store.UpdateMirror(ctx, &m); err != nil {
		s.resync(ctx)
		writeErr(w, statusFor(err), err)
		return
	}
	_ = s.Queue.ReloadMirrors(ctx)
	s.Log.Info("mirror updated", "mirror", m.ID)
	writeJSON(w, http.StatusOK, mutationResult{Mirror: &m, Nginx: res})
}

func (s *Server) deleteMirror(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	id := r.PathValue("id")
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var rest []model.Mirror
	for _, m := range all {
		if m.ID != id {
			rest = append(rest, m)
		}
	}
	if len(rest) == len(all) {
		writeErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	res, err := s.applyMirrors(ctx, rest)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if err := s.Store.DeleteMirror(ctx, id); err != nil {
		s.resync(ctx)
		writeErr(w, statusFor(err), err)
		return
	}
	_ = s.Queue.ReloadMirrors(ctx)
	s.Log.Info("mirror deleted (files on disk were kept)", "mirror", id)
	writeJSON(w, http.StatusOK, mutationResult{Nginx: res})
}

func (s *Server) applyMirrors(ctx context.Context, mirrors []model.Mirror) (*nginxconf.ApplyResult, error) {
	files, err := nginxconf.RenderAll(s.Nginx, mirrors)
	if err != nil {
		return nil, err
	}
	return s.Applier.Apply(ctx, files, false)
}

// resync makes nginx match the database again after a failed DB write.
func (s *Server) resync(ctx context.Context) {
	all, err := s.Store.ListMirrors(ctx)
	if err == nil {
		_, err = s.applyMirrors(ctx, all)
	}
	if err != nil {
		s.Log.Error("resync nginx with database", "err", err)
	}
}

func checkConflicts(m model.Mirror, all []model.Mirror, selfID string) error {
	for _, o := range all {
		if o.ID == selfID {
			continue
		}
		if o.ID == m.ID {
			return fmt.Errorf("a mirror with id %q already exists", m.ID)
		}
		for _, d := range m.Domains {
			for _, od := range o.Domains {
				if d == od {
					return fmt.Errorf("domain %s is already used by mirror %s", d, o.ID)
				}
			}
		}
		if model.PathsOverlap(m.Root, o.Root) {
			return fmt.Errorf("root %s overlaps the root of mirror %s (%s)", m.Root, o.ID, o.Root)
		}
	}
	return nil
}

// checkRoot verifies the daemon can create files in root.
func checkRoot(root string) error {
	st, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("root %s is not accessible: %v (create it and give it to the livemirror user: install -d -o livemirror -g livemirror -m 0755 %s)", root, err, root)
	}
	if !st.IsDir() {
		return fmt.Errorf("root %s is not a directory", root)
	}
	tmp := filepath.Join(root, pathutil.TmpDirName)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return fmt.Errorf("root %s is not writable by the daemon: %v (chown -R livemirror:livemirror %s)", root, err, root)
	}
	f, err := os.CreateTemp(tmp, "probe-*")
	if err != nil {
		return fmt.Errorf("root %s is not writable by the daemon: %v (chown -R livemirror:livemirror %s)", root, err, root)
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}

func (s *Server) previewNginx(w http.ResponseWriter, r *http.Request) {
	m, err := s.Store.GetMirror(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	b, err := nginxconf.Render(s.Nginx, m)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(b)
}

func (s *Server) applyNginx(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.Store.ListMirrors(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	files, err := nginxconf.RenderAll(s.Nginx, all)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	res, err := s.Applier.Apply(r.Context(), files, in.Force)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ------------------------------------------------------------------ jobs

func (s *Server) prefetch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
		Force bool     `json:"force"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.Paths) == 0 || len(in.Paths) > 10000 {
		writeErr(w, http.StatusBadRequest, errors.New("paths must contain 1 to 10000 entries"))
		return
	}
	id := r.PathValue("id")
	type result struct {
		Path    string `json:"path"`
		Outcome string `json:"outcome,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	out := make([]result, 0, len(in.Paths))
	for _, p := range in.Paths {
		o, err := s.Queue.Enqueue(r.Context(), id, p, "manual", in.Force)
		if errors.Is(err, queue.ErrUnknownMirror) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		res := result{Path: p, Outcome: string(o)}
		if err != nil {
			res.Error = err.Error()
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.JobFilter{MirrorID: q.Get("mirror"), Status: model.JobStatus(q.Get("status")), Search: q.Get("q")}
	if f.Status != "" && !f.Status.Valid() {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown status %q", f.Status))
		return
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	f.Offset, _ = strconv.Atoi(q.Get("offset"))
	jobs, total, err := s.Store.ListJobs(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if jobs == nil {
		jobs = []model.Job{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "jobs": jobs})
}

func (s *Server) activeJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Queue.Active())
}

func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("invalid job id"))
		return
	}
	if err := s.Store.RetryJob(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrConflict) {
			err = fmt.Errorf("%w: only failed or done jobs can be retried", store.ErrConflict)
		}
		writeErr(w, statusFor(err), err)
		return
	}
	_ = s.Queue.ReloadMirrors(r.Context()) // also wakes the dispatcher
	writeJSON(w, http.StatusOK, map[string]any{"retried": id})
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, store.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
