// Package api is the LiveMirror admin JSON API. In phase 1 it is served on a
// local unix socket for the CLI; the web panel (phase 3) reuses it.
package api

import (
	"livemirror/internal/alerts"
	"livemirror/internal/backup"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/monitor"
	"livemirror/internal/nginxconf"
	"livemirror/internal/node"
	"livemirror/internal/originauth"
	"livemirror/internal/pathutil"
	"livemirror/internal/queue"
	"livemirror/internal/reqlog"
	"livemirror/internal/store"
)

type Deps struct {
	Store   *store.Store
	Queue   *queue.Manager
	Applier *nginxconf.Applier
	Nginx   nginxconf.Settings
	Version string
	Log     *slog.Logger
	// CertHelper issues/inspects Let's Encrypt certificates (see deploy/livemirror-cert).
	CertHelper []string
	Backups    *backup.Manager
	// SELinuxHelper labels a mirror root for nginx (see deploy/livemirror-selinux).
	SELinuxHelper []string
	CertEmail     string
	// Alerts and Monitor are optional (nil in tests).
	Alerts  *alerts.Engine
	Monitor *monitor.Monitor
	// OriginAuthDir confines token-helper commands (origin_auth.helper_dir).
	OriginAuthDir string
	// TokenStatus reports the live token state of a mirror (nil in tests).
	TokenStatus func(mirrorID string) originauth.Status
	// Requests is the request log (nil when disabled).
	Requests *reqlog.Log
	// Nodes and Agent are the two sides of a mirror network (nil in tests).
	Nodes *node.Manager
	Agent *node.Agent
}

type Server struct {
	Deps
	started time.Time
	mu      sync.Mutex // serializes mirror mutations + nginx applies
}

func New(d Deps) *Server { return &Server{Deps: d, started: time.Now()} }

// Handler serves the API with the standard middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return s.Middleware(mux)
}

// Register adds the API routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/health", s.health)
	mux.HandleFunc("GET /api/v1/stats", s.stats)
	mux.HandleFunc("GET /api/v1/mirrors", s.listMirrors)
	mux.HandleFunc("POST /api/v1/mirrors", s.own(s.createMirror))
	mux.HandleFunc("GET /api/v1/mirrors/{id}", s.getMirror)
	mux.HandleFunc("PATCH /api/v1/mirrors/{id}", s.own(s.updateMirror))
	mux.HandleFunc("DELETE /api/v1/mirrors/{id}", s.own(s.deleteMirror))
	mux.HandleFunc("POST /api/v1/mirrors/{id}/prefetch", s.prefetch)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/nginx", s.previewNginx)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/nginx/config", s.getNginxConfig)
	mux.HandleFunc("PUT /api/v1/mirrors/{id}/nginx/config", s.own(s.setNginxConfig))
	mux.HandleFunc("DELETE /api/v1/mirrors/{id}/nginx/config", s.own(s.deleteNginxConfig))
	mux.HandleFunc("POST /api/v1/mirrors/{id}/nginx/check", s.checkNginxConfig)
	mux.HandleFunc("POST /api/v1/nginx/apply", s.applyNginx)
	mux.HandleFunc("GET /api/v1/check-rules", s.getCheckRules)
	mux.HandleFunc("PUT /api/v1/check-rules", s.own(s.setCheckRules))
	mux.HandleFunc("POST /api/v1/check-rules/preview", s.previewCheckRules)
	mux.HandleFunc("GET /api/v1/jobs", s.listJobs)
	mux.HandleFunc("GET /api/v1/jobs/active", s.activeJobs)
	mux.HandleFunc("POST /api/v1/jobs/{id}/retry", s.retryJob)
	mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("DELETE /api/v1/jobs/{id}", s.removeJob)
	mux.HandleFunc("GET /api/v1/files", s.listFiles)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/files", s.listDir)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/files/content", s.getFileContent)
	mux.HandleFunc("PUT /api/v1/mirrors/{id}/files/content", s.setFileContent)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/files/delete", s.deleteFiles)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/files/refresh", s.refreshFiles)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/files/lock", s.lockFiles(true))
	mux.HandleFunc("POST /api/v1/mirrors/{id}/files/unlock", s.lockFiles(false))
	mux.HandleFunc("POST /api/v1/mirrors/{id}/reconcile", s.reconcile)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/purge", s.purge)
	mux.HandleFunc("GET /api/v1/requests", s.listRequests)
	mux.HandleFunc("GET /api/v1/disk", s.disk)
	mux.HandleFunc("GET /api/v1/traffic", s.traffic)
	mux.HandleFunc("GET /api/v1/mirrors/{id}/certificate", s.certificateInfo)
	mux.HandleFunc("POST /api/v1/mirrors/{id}/certificate", s.own(s.issueCertificate))
	mux.HandleFunc("GET /api/v1/mirrors/{id}/origin-auth", s.getOriginAuth)
	mux.HandleFunc("PUT /api/v1/mirrors/{id}/origin-auth", s.own(s.setOriginAuth))
	mux.HandleFunc("DELETE /api/v1/mirrors/{id}/origin-auth", s.own(s.deleteOriginAuth))
	mux.HandleFunc("GET /api/v1/ip-mirror", s.getIPMirror)
	mux.HandleFunc("PUT /api/v1/ip-mirror", s.setIPMirror)
	mux.HandleFunc("GET /api/v1/panel/domain", s.getPanelDomain)
	mux.HandleFunc("PUT /api/v1/panel/domain", s.setPanelDomain)
	mux.HandleFunc("DELETE /api/v1/panel/domain", s.deletePanelDomain)
	s.registerNodes(mux)
	if s.Alerts != nil {
		mux.HandleFunc("GET /api/v1/alerts", s.listAlerts)
		mux.HandleFunc("GET /api/v1/alerts/config", s.alertConfig)
		mux.HandleFunc("PUT /api/v1/alerts/config", s.updateAlertConfig)
		mux.HandleFunc("POST /api/v1/alerts/test", s.testAlertChannel)
		mux.HandleFunc("POST /api/v1/alerts/mute", s.muteAlerts)
		mux.HandleFunc("GET /api/v1/alerts/deliveries", s.listDeliveries)
	}
	if s.Monitor != nil {
		mux.HandleFunc("GET /api/v1/monitor", s.monitorStatus)
		mux.HandleFunc("POST /api/v1/monitor/check", s.monitorCheck)
	}
	if s.Backups != nil {
		mux.HandleFunc("GET /api/v1/backups", s.listBackups)
		mux.HandleFunc("POST /api/v1/backups", s.createBackup)
	}
}

// Middleware recovers panics and bounds request bodies.
func (s *Server) Middleware(next http.Handler) http.Handler {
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
	writeJSON(w, http.StatusOK, map[string]any{
		"mirrors":        st,
		"since_start":    s.Queue.Counters().Snapshot(),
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

	RevalidateAfter *model.Duration `json:"revalidate_after,omitempty"`
	MaxDiskBytes    *int64          `json:"max_disk_bytes,omitempty"`
	MaxBandwidth    *int64          `json:"max_bandwidth,omitempty"`
	Rules           *[]model.Rule   `json:"rules,omitempty"`
}

// affectsSchedule reports whether the update changes revalidation or storage policy.
func (in MirrorInput) affectsSchedule() bool {
	return in.RevalidateAfter != nil || in.Rules != nil || in.MaxDiskBytes != nil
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
	if in.RevalidateAfter != nil {
		m.RevalidateAfter = *in.RevalidateAfter
	}
	if in.MaxDiskBytes != nil {
		m.MaxDiskBytes = *in.MaxDiskBytes
	}
	if in.MaxBandwidth != nil {
		m.MaxBandwidth = *in.MaxBandwidth
	}
	if in.Rules != nil {
		m.Rules = *in.Rules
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
	m := model.Mirror{Enabled: true, RevalidateAfter: model.DefaultRevalidate}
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
	if err := s.checkConflicts(ctx, m, all, ""); err != nil {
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
	s.labelRoot(m.ID, m.Root)
	s.Log.Info("mirror created", "mirror", m.ID, "domains", m.Domains, "origin", m.Origin, "root", m.Root)
	writeJSON(w, http.StatusCreated, mutationResult{Mirror: &m, Nginx: res})
}

func (s *Server) updateMirror(w http.ResponseWriter, r *http.Request) {
	var in MirrorInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, code, err := s.patchMirror(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// patchMirror applies in to a mirror: validate, test+reload nginx, persist.
func (s *Server) patchMirror(ctx context.Context, id string, in MirrorInput) (*mutationResult, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Store.GetMirror(ctx, id)
	if err != nil {
		return nil, statusFor(err), err
	}
	if in.ID != nil && *in.ID != m.ID {
		return nil, http.StatusBadRequest, errors.New("the id of a mirror can not be changed")
	}
	oldRoot, old := m.Root, m
	in.applyTo(&m)
	if err := m.Normalize(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	all, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if err := s.checkConflicts(ctx, m, all, m.ID); err != nil {
		return nil, http.StatusConflict, err
	}
	if err := s.customStillFits(old, m); err != nil {
		return nil, http.StatusConflict, err
	}
	if m.Root != oldRoot {
		if err := checkRoot(m.Root); err != nil {
			return nil, http.StatusBadRequest, err
		}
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
	if m.Root != oldRoot {
		s.labelRoot(m.ID, m.Root)
	}
	if in.affectsSchedule() {
		go s.Queue.RecomputeChecks(context.WithoutCancel(ctx), m.ID)
	}
	s.Log.Info("mirror updated", "mirror", m.ID)
	return &mutationResult{Mirror: &m, Nginx: res}, http.StatusOK, nil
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
	if ip, err := s.Store.IPMirror(ctx); err == nil && ip == id { // not for a later mirror of the same name
		_ = s.Store.SetIPMirror(ctx, "")
	}
	_ = s.Queue.ReloadMirrors(ctx)
	s.Log.Info("mirror deleted (files on disk were kept)", "mirror", id)
	writeJSON(w, http.StatusOK, mutationResult{Nginx: res})
}

// renderAll renders the mirrors plus the panel domain and the IP mirror stored
// in the database.
func (s *Server) renderAll(ctx context.Context, mirrors []model.Mirror) (map[string][]byte, error) {
	p, err := s.Store.PanelSite(ctx)
	if err != nil {
		return nil, err
	}
	ip, err := s.Store.IPMirror(ctx)
	if err != nil {
		return nil, err
	}
	return nginxconf.RenderAll(s.Nginx, mirrors, p, ip)
}

func (s *Server) applyMirrors(ctx context.Context, mirrors []model.Mirror) (*nginxconf.ApplyResult, error) {
	files, err := s.renderAll(ctx, mirrors)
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

func (s *Server) checkConflicts(ctx context.Context, m model.Mirror, all []model.Mirror, selfID string) error {
	if p, err := s.Store.PanelSite(ctx); err == nil && p.Domain != "" && m.Enabled &&
		nginxconf.DomainOwner([]model.Mirror{m}, p.Domain) != "" {
		return fmt.Errorf("domain %s is the admin panel's domain (livemirror panel domain)", p.Domain)
	}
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
	b, err := nginxconf.Effective(s.Nginx, m)
	if err == nil {
		b, err = s.withIPNames(r.Context(), m.ID, b)
	}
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
	files, err := s.renderAll(r.Context(), all)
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
		o, err := s.Queue.Enqueue(r.Context(), id, p, queue.EnqueueOptions{Reason: queue.ReasonManual, Force: in.Force})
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

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("invalid job id"))
		return
	}
	if err := s.Queue.Cancel(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrConflict) {
			err = fmt.Errorf("%w: only queued or running jobs can be cancelled", store.ErrConflict)
		}
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": id})
}

func (s *Server) removeJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("invalid job id"))
		return
	}
	if err := s.Store.RemoveJob(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrConflict) {
			err = fmt.Errorf("%w: only failed jobs can be removed", store.ErrConflict)
		}
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": id})
}

// ------------------------------------------------------------------ files

func fileFilter(r *http.Request) store.FileFilter {
	q := r.URL.Query()
	f := store.FileFilter{MirrorID: q.Get("mirror"), Search: q.Get("q"), Sort: q.Get("sort"), Order: q.Get("order"),
		Locked: q.Get("locked") == "1"}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	f.Offset, _ = strconv.Atoi(q.Get("offset"))
	if dir := strings.Trim(q.Get("dir"), "/"); dir != "" {
		f.Dir = "/" + dir + "/"
	} else {
		f.Dir = "/"
	}
	return f
}

// listDir lists one directory of a mirror: folders with totals, then files.
func (s *Server) listDir(w http.ResponseWriter, r *http.Request) {
	f := fileFilter(r)
	f.MirrorID = r.PathValue("id")
	if _, err := s.Store.GetMirror(r.Context(), f.MirrorID); err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	out, err := s.Store.ListDir(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	f := fileFilter(r)
	files, total, err := s.Store.ListFiles(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "files": files})
}

type pathsBody struct {
	Paths []string `json:"paths"`
	// CheckOnly (refresh): only revalidate now instead of downloading again.
	CheckOnly bool `json:"check_only,omitempty"`
}

type pathResult struct {
	Path    string `json:"path"`
	Outcome string `json:"outcome,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) readPaths(w http.ResponseWriter, r *http.Request) (pathsBody, bool) {
	var in pathsBody
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return in, false
	}
	if len(in.Paths) == 0 || len(in.Paths) > 10000 {
		writeErr(w, http.StatusBadRequest, errors.New("paths must contain 1 to 10000 entries"))
		return in, false
	}
	if _, err := s.Store.GetMirror(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, statusFor(err), err)
		return in, false
	}
	return in, true
}

// outcomeKept: a locked file was left alone.
const outcomeKept = "kept_locked"

// lockFiles locks files, so nothing automatic changes them, or unlocks them.
func (s *Server) lockFiles(lock bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, ok := s.readPaths(w, r)
		if !ok {
			return
		}
		missing, err := s.Queue.SetLocks(r.Context(), r.PathValue("id"), in.Paths, lock)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]pathResult, len(in.Paths))
		for i, p := range in.Paths {
			out[i] = pathResult{Path: p, Outcome: "unlocked"}
			if missing[p] {
				out[i] = pathResult{Path: p, Error: store.ErrNotFound.Error()}
			} else if lock {
				out[i].Outcome = "locked"
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) deleteFiles(w http.ResponseWriter, r *http.Request) {
	in, ok := s.readPaths(w, r)
	if !ok {
		return
	}
	out := make([]pathResult, 0, len(in.Paths))
	for _, p := range in.Paths {
		size, err := s.Queue.DeleteFile(r.Context(), r.PathValue("id"), p)
		res := pathResult{Path: p, Outcome: "deleted", Bytes: size}
		if errors.Is(err, queue.ErrLocked) {
			res = pathResult{Path: p, Outcome: outcomeKept}
		} else if err != nil {
			res = pathResult{Path: p, Error: err.Error()}
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) refreshFiles(w http.ResponseWriter, r *http.Request) {
	in, ok := s.readPaths(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	out := make([]pathResult, 0, len(in.Paths))
	for _, p := range in.Paths {
		res := pathResult{Path: p}
		if in.CheckOnly {
			if err := s.Queue.ScheduleCheck(r.Context(), id, p); errors.Is(err, queue.ErrLocked) {
				res.Outcome = outcomeKept
			} else if err != nil {
				res.Error = err.Error()
			} else {
				res.Outcome = "check_scheduled"
			}
		} else {
			o, err := s.Queue.Enqueue(r.Context(), id, p, queue.EnqueueOptions{Reason: queue.ReasonUpdate, Refresh: true})
			res.Outcome = string(o)
			if err != nil {
				res.Error = err.Error()
			}
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) reconcile(w http.ResponseWriter, r *http.Request) {
	res, err := s.Queue.Reconcile(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, queue.ErrUnknownMirror) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// purge deletes every cached file of a mirror. It keeps going when the client
// disconnects, so a large mirror is not left half-purged by a browser timeout.
func (s *Server) purge(w http.ResponseWriter, r *http.Request) {
	res, err := s.Queue.PurgeMirror(context.WithoutCancel(r.Context()), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, queue.ErrUnknownMirror) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) disk(w http.ResponseWriter, r *http.Request) {
	d, err := s.Queue.DiskUsage(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if d == nil {
		d = []queue.MirrorDisk{}
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 3660 {
		days = 30
	}
	since := time.Now().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	t, err := s.Store.Traffic(r.Context(), r.URL.Query().Get("mirror"), since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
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
