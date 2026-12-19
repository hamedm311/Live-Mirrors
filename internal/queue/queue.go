// Package queue turns nginx miss notifications into download jobs and runs
// them with a bounded worker pool (global and per-mirror limits).
package queue

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/notify"
	"livemirror/internal/pathutil"
	"livemirror/internal/store"
)

var (
	ErrUnknownMirror  = errors.New("unknown mirror")
	ErrMirrorDisabled = errors.New("mirror is disabled")
)

type Config struct {
	Workers     int
	MaxAttempts int
	NegativeTTL time.Duration
}

// retryDelays is the backoff after attempt N (1-based); the last value repeats.
var retryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour}

// Collapse bursts of misses for the same file without touching the database.
const recentWindow = 5 * time.Second

type Manager struct {
	cfg Config
	st  *store.Store
	f   *fetcher.Fetcher
	log *slog.Logger

	wake chan struct{}

	mu        sync.Mutex
	active    map[int64]*active
	perMirror map[string]int

	mirrorsMu sync.RWMutex
	mirrors   map[string]model.Mirror
	byDomain  map[string]string

	recentMu sync.Mutex
	recent   map[string]time.Time
	pending  map[missKey]int // misses absorbed by the burst filter, flushed to the DB

	wg sync.WaitGroup

	counters Counters
}

type Counters struct {
	Notifications atomic.Int64
	Ignored       atomic.Int64
	Enqueued      atomic.Int64
	Completed     atomic.Int64
	Failed        atomic.Int64
	Retried       atomic.Int64
	BytesFetched  atomic.Int64
}

type missKey struct{ mirror, path string }

type active struct {
	job     model.Job
	started time.Time
	base    atomic.Int64 // bytes already present when this attempt started
	baseSet atomic.Bool
	done    atomic.Int64
	total   atomic.Int64
	cancel  context.CancelFunc
}

// ActiveJob is a live view of a running download.
type ActiveJob struct {
	JobID      int64     `json:"job_id"`
	MirrorID   string    `json:"mirror_id"`
	Path       string    `json:"path"`
	Attempt    int       `json:"attempt"`
	StartedAt  time.Time `json:"started_at"`
	BytesDone  int64     `json:"bytes_done"`
	BytesTotal int64     `json:"bytes_total"`
	SpeedBps   int64     `json:"speed_bps"`
}

func New(cfg Config, st *store.Store, f *fetcher.Fetcher, log *slog.Logger) *Manager {
	return &Manager{
		cfg:       cfg,
		st:        st,
		f:         f,
		log:       log,
		wake:      make(chan struct{}, 1),
		active:    map[int64]*active{},
		perMirror: map[string]int{},
		mirrors:   map[string]model.Mirror{},
		byDomain:  map[string]string{},
		recent:    map[string]time.Time{},
		pending:   map[missKey]int{},
	}
}

func (m *Manager) Counters() *Counters { return &m.counters }

// ReloadMirrors refreshes the in-memory mirror cache from the database.
func (m *Manager) ReloadMirrors(ctx context.Context) error {
	list, err := m.st.ListMirrors(ctx)
	if err != nil {
		return err
	}
	mirrors := make(map[string]model.Mirror, len(list))
	byDomain := map[string]string{}
	for _, mir := range list {
		mirrors[mir.ID] = mir
		for _, d := range mir.Domains {
			byDomain[d] = mir.ID
		}
	}
	m.mirrorsMu.Lock()
	m.mirrors, m.byDomain = mirrors, byDomain
	m.mirrorsMu.Unlock()
	m.kick()
	return nil
}

func (m *Manager) mirror(id string) (model.Mirror, bool) {
	m.mirrorsMu.RLock()
	defer m.mirrorsMu.RUnlock()
	mir, ok := m.mirrors[id]
	return mir, ok
}

func (m *Manager) mirrorByDomain(host string) (model.Mirror, bool) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	m.mirrorsMu.RLock()
	defer m.mirrorsMu.RUnlock()
	id, ok := m.byDomain[host]
	if !ok {
		return model.Mirror{}, false
	}
	mir, ok := m.mirrors[id]
	return mir, ok
}

func (m *Manager) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// HandleNotify processes one miss reported by nginx.
func (m *Manager) HandleNotify(ctx context.Context, ev notify.Event) {
	m.counters.Notifications.Add(1)
	mir, ok := m.mirrorByDomain(ev.Server)
	if !ok {
		mir, ok = m.mirrorByDomain(ev.Host)
	}
	if !ok {
		m.counters.Ignored.Add(1)
		m.log.Warn("notification for unknown server", "server", ev.Server, "host", ev.Host)
		return
	}
	if strings.HasSuffix(ev.URI, "/") {
		m.counters.Ignored.Add(1) // directory listing: proxied only, never stored
		return
	}
	out, err := m.Enqueue(ctx, mir.ID, ev.URI, "miss", false)
	if err != nil {
		m.counters.Ignored.Add(1)
		m.log.Warn("miss not queued", "mirror", mir.ID, "uri", ev.URI, "err", err)
		return
	}
	m.log.Debug("miss", "mirror", mir.ID, "uri", ev.URI, "outcome", out)
}

// Enqueue queues a file of a mirror for download. force bypasses the
// negative cache and the burst filter (used for manual prefetch).
func (m *Manager) Enqueue(ctx context.Context, mirrorID, rawPath, reason string, force bool) (store.EnqueueOutcome, error) {
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return "", ErrUnknownMirror
	}
	if !mir.Enabled {
		return "", ErrMirrorDisabled
	}
	p, err := pathutil.ValidateRequestPath(rawPath)
	if err != nil {
		return "", err
	}
	dest, err := pathutil.FSPath(mir.Root, p)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		return store.OutcomeExists, nil
	}
	if !force && m.seenRecently(missKey{mirrorID, p}) {
		return store.OutcomeAlreadyQueued, nil
	}
	out, _, err := m.st.Enqueue(ctx, mirrorID, p, reason, time.Now(), m.cfg.NegativeTTL, force)
	if err != nil {
		return "", err
	}
	if out == store.OutcomeCreated || out == store.OutcomeRequeued {
		m.counters.Enqueued.Add(1)
		m.log.Info("queued", "mirror", mirrorID, "path", p, "reason", reason, "outcome", out)
		m.kick()
	}
	return out, nil
}

func (m *Manager) seenRecently(k missKey) bool {
	key := k.mirror + "\x00" + k.path
	now := time.Now()
	m.recentMu.Lock()
	defer m.recentMu.Unlock()
	if t, ok := m.recent[key]; ok && now.Sub(t) < recentWindow {
		m.pending[k]++
		return true
	}
	m.recent[key] = now
	return false
}

// pruneRecent expires the burst filter and writes the misses it absorbed.
func (m *Manager) pruneRecent(ctx context.Context) {
	now := time.Now()
	m.recentMu.Lock()
	for k, t := range m.recent {
		if now.Sub(t) >= recentWindow {
			delete(m.recent, k)
		}
	}
	pending := m.pending
	m.pending = map[missKey]int{}
	m.recentMu.Unlock()
	for k, n := range pending {
		if err := m.st.AddMisses(ctx, k.mirror, k.path, n); err != nil && ctx.Err() == nil {
			m.log.Warn("record misses", "err", err)
		}
	}
}

// Run dispatches jobs until ctx is cancelled, then waits for running
// downloads to stop (they are re-queued and resume on the next start).
func (m *Manager) Run(ctx context.Context) {
	if n, err := m.st.ResetRunning(ctx); err != nil {
		m.log.Error("reset running jobs", "err", err)
	} else if n > 0 {
		m.log.Info("re-queued jobs interrupted by the last shutdown", "count", n)
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		m.dispatch(ctx)
		select {
		case <-ctx.Done():
			m.log.Info("queue stopping, waiting for running downloads")
			m.wg.Wait()
			return
		case <-m.wake:
		case <-tick.C:
			m.flushProgress(ctx)
			m.pruneRecent(ctx)
		}
	}
}

func (m *Manager) dispatch(ctx context.Context) {
	for ctx.Err() == nil {
		m.mu.Lock()
		free := m.cfg.Workers - len(m.active)
		var exclude []string
		m.mirrorsMu.RLock()
		for id, n := range m.perMirror {
			if mir, ok := m.mirrors[id]; !ok || n >= mir.MaxConcurrency {
				exclude = append(exclude, id)
			}
		}
		m.mirrorsMu.RUnlock()
		m.mu.Unlock()
		if free <= 0 {
			return
		}
		job, err := m.st.ClaimNext(ctx, time.Now(), exclude)
		if err != nil {
			if ctx.Err() == nil {
				m.log.Error("claim next job", "err", err)
			}
			return
		}
		if job == nil {
			return
		}
		m.start(ctx, *job)
	}
}

func (m *Manager) start(parent context.Context, job model.Job) {
	ctx, cancel := context.WithCancel(parent)
	a := &active{job: job, started: time.Now(), cancel: cancel}
	a.done.Store(job.BytesDone)
	a.total.Store(-1)
	m.mu.Lock()
	m.active[job.ID] = a
	m.perMirror[job.MirrorID]++
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		m.process(ctx, a)
		m.mu.Lock()
		delete(m.active, job.ID)
		if m.perMirror[job.MirrorID]--; m.perMirror[job.MirrorID] <= 0 {
			delete(m.perMirror, job.MirrorID)
		}
		m.mu.Unlock()
		m.kick()
	}()
}

func (m *Manager) process(ctx context.Context, a *active) {
	job := a.job
	log := m.log.With("job", job.ID, "mirror", job.MirrorID, "path", job.Path, "attempt", job.Attempts)
	db := context.WithoutCancel(ctx) // state must be recorded even while shutting down

	mir, ok := m.mirror(job.MirrorID)
	if !ok {
		_ = m.st.MarkFailed(db, job.ID, "mirror no longer exists", 0)
		return
	}
	dest, err := pathutil.FSPath(mir.Root, job.Path)
	if err != nil {
		_ = m.st.MarkFailed(db, job.ID, err.Error(), 0)
		return
	}
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		_ = m.st.MarkDone(db, job, store.FileMeta{Size: st.Size(), LastModified: st.ModTime()})
		log.Info("already on disk, nothing to download")
		return
	}

	url := mir.FetchURL(job.Path)
	log.Info("download started", "url", url)
	res, err := m.f.Fetch(ctx, fetcher.Request{
		URL:     url,
		Dest:    dest,
		TmpDir:  filepath.Join(mir.Root, pathutil.TmpDirName),
		MaxSize: mir.MaxFileSize,
		Progress: func(done, total int64) {
			if a.baseSet.CompareAndSwap(false, true) {
				a.base.Store(done)
			}
			a.done.Store(done)
			a.total.Store(total)
		},
	})
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			_ = m.st.RequeueInterrupted(db, job.ID, a.done.Load(), a.total.Load())
			log.Info("download interrupted, partial data kept for resume")
			return
		}
		var fe *fetcher.Error
		status, perm := 0, false
		if errors.As(err, &fe) {
			status, perm = fe.HTTPStatus, fe.Permanent
		}
		if perm || job.Attempts >= m.cfg.MaxAttempts {
			_ = m.st.MarkFailed(db, job.ID, err.Error(), status)
			m.counters.Failed.Add(1)
			log.Warn("download failed", "err", err, "permanent", perm)
			return
		}
		delay := retryDelays[min(job.Attempts, len(retryDelays))-1]
		_ = m.st.MarkRetry(db, job.ID, err.Error(), status, time.Now().Add(delay))
		m.counters.Retried.Add(1)
		log.Warn("download failed, will retry", "err", err, "retry_in", delay.String())
		return
	}
	if err := m.st.MarkDone(db, job, store.FileMeta{Size: res.Size, ETag: res.ETag,
		LastModified: res.LastModified, ContentType: res.ContentType, SHA256: res.SHA256}); err != nil {
		log.Error("record completed download", "err", err)
	}
	m.counters.Completed.Add(1)
	m.counters.BytesFetched.Add(res.Size)
	log.Info("download completed", "bytes", res.Size, "sha256", res.SHA256, "resumed", res.Resumed,
		"seconds", time.Since(a.started).Round(time.Millisecond).Seconds())
}

func (m *Manager) flushProgress(ctx context.Context) {
	for _, a := range m.Active() {
		_ = m.st.UpdateProgress(ctx, a.JobID, a.BytesDone, a.BytesTotal)
	}
}

// Active returns the running downloads, oldest first.
func (m *Manager) Active() []ActiveJob {
	m.mu.Lock()
	out := make([]ActiveJob, 0, len(m.active))
	for _, a := range m.active {
		elapsed := time.Since(a.started).Seconds()
		done := a.done.Load()
		speed := int64(0)
		if elapsed > 0 {
			speed = int64(float64(done-a.base.Load()) / elapsed)
		}
		out = append(out, ActiveJob{JobID: a.job.ID, MirrorID: a.job.MirrorID, Path: a.job.Path,
			Attempt: a.job.Attempts, StartedAt: a.started, BytesDone: done, BytesTotal: a.total.Load(),
			SpeedBps: max(speed, 0)})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}
