// Package queue turns nginx notifications into download jobs and runs them
// with a bounded worker pool (global and per-mirror limits). It also owns the
// background maintenance: HIT accounting, revalidation and disk eviction.
package queue

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/notify"
	"livemirror/internal/pathutil"
	"livemirror/internal/reqlog"
	"livemirror/internal/store"
)

var (
	ErrUnknownMirror  = errors.New("unknown mirror")
	ErrMirrorDisabled = errors.New("mirror is disabled")

	errCancelled  = errors.New("cancelled by admin")
	errMirrorGone = errors.New("mirror removed or disabled")
	errLocked     = errors.New("file locked by admin")
)

const (
	ReasonMiss    = "miss"
	ReasonManual  = "manual"
	ReasonRefresh = "refresh" // origin changed: replace the stored copy
	ReasonUpdate  = "update"  // the admin wants the stored copy replaced
)

type Config struct {
	Workers           int
	MaxAttempts       int
	NegativeTTL       time.Duration
	RevalidateWorkers int
	MaxBandwidth      int64  // all background downloads together, bytes/s
	UserAgent         string // sent to the origin by the origin-auth proxy
	Disk              DiskConfig
}

type DiskConfig struct {
	MinFree        int64
	MinFreePercent float64
	MaxReserve     int64 // caps the percentage part; 0 = no cap
	CheckInterval  time.Duration
	EvictMinAge    time.Duration
}

// retryDelays is the backoff after attempt N (1-based); the last value repeats.
var retryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour}

// Collapse bursts of misses for the same file without touching the database.
const recentWindow = 5 * time.Second

// TokenProvider supplies the current origin token for a mirror whose
// OriginAuth is set. It is satisfied by *originauth.Manager.
type TokenProvider interface {
	Token(mirrorID string) (string, error)
}

type Manager struct {
	cfg    Config
	st     *store.Store
	f      *fetcher.Fetcher
	log    *slog.Logger
	tokens TokenProvider

	authClass authClasses // automatic origin auth: which products need a token
	probeOnce sync.Once
	probe     *http.Client

	wake      chan struct{}
	revalWake chan struct{}
	diskWake  chan struct{}

	recomputeMu sync.Mutex   // see recomputeChecks
	lockMu      sync.RWMutex // see unlessLocked

	mu        sync.Mutex
	active    map[int64]*active
	perMirror map[string]int

	mirrorsMu sync.RWMutex
	mirrors   map[string]model.Mirror
	byDomain  map[string]string
	limiters  map[string]*mirrorLimiter
	global    *rate.Limiter

	recentMu sync.Mutex
	recent   map[string]time.Time
	pending  map[missKey]int // misses absorbed by the burst filter, flushed to the DB

	accessMu sync.Mutex
	touches  map[missKey]*store.FileTouch
	traffic  map[trafficKey]*store.TrafficDelta

	evictMu sync.Mutex

	wg       sync.WaitGroup // downloads
	loops    sync.WaitGroup // maintenance goroutines
	counters Counters
	byMirror sync.Map // mirror id -> *Counters (for metrics)

	// OnReload, if set, runs after every mirror reload with the full list. The
	// daemon uses it to keep the origin-auth token providers in step.
	OnReload func([]model.Mirror)
	// OnRequest, if set, receives every request served by a mirror. It must
	// not block. Set it before Run.
	OnRequest func(reqlog.Entry)
}

type Counters struct {
	Notifications atomic.Int64
	Ignored       atomic.Int64
	Hits          atomic.Int64
	HitBytes      atomic.Int64
	Misses        atomic.Int64
	MissBytes     atomic.Int64
	Enqueued      atomic.Int64
	Completed     atomic.Int64
	Failed        atomic.Int64
	Retried       atomic.Int64
	Cancelled     atomic.Int64
	BytesFetched  atomic.Int64
	Checks        atomic.Int64
	CheckChanged  atomic.Int64
	CheckErrors   atomic.Int64
	CheckGone     atomic.Int64 // deleted here because the origin no longer has them
	Evicted       atomic.Int64
	EvictedBytes  atomic.Int64
}

// Snapshot returns the counters since the daemon started.
func (c *Counters) Snapshot() map[string]int64 {
	return map[string]int64{
		"notifications": c.Notifications.Load(), "ignored": c.Ignored.Load(),
		"hits": c.Hits.Load(), "hit_bytes": c.HitBytes.Load(),
		"misses": c.Misses.Load(), "miss_bytes": c.MissBytes.Load(),
		"enqueued": c.Enqueued.Load(), "completed": c.Completed.Load(), "failed": c.Failed.Load(),
		"retried": c.Retried.Load(), "cancelled": c.Cancelled.Load(), "bytes_fetched": c.BytesFetched.Load(),
		"checks": c.Checks.Load(), "check_changed": c.CheckChanged.Load(), "check_errors": c.CheckErrors.Load(), "check_gone": c.CheckGone.Load(),
		"evicted": c.Evicted.Load(), "evicted_bytes": c.EvictedBytes.Load(),
	}
}

type missKey struct{ mirror, path string }

type mirrorLimiter struct {
	rate int64
	l    *rate.Limiter
}

type active struct {
	job     model.Job
	started time.Time
	base    atomic.Int64 // bytes already present when this attempt started
	baseSet atomic.Bool
	done    atomic.Int64
	total   atomic.Int64
	cancel  context.CancelCauseFunc
}

// ActiveJob is a live view of a running download.
type ActiveJob struct {
	JobID      int64     `json:"job_id"`
	MirrorID   string    `json:"mirror_id"`
	Path       string    `json:"path"`
	Reason     string    `json:"reason"`
	Attempt    int       `json:"attempt"`
	StartedAt  time.Time `json:"started_at"`
	BytesDone  int64     `json:"bytes_done"`
	BytesTotal int64     `json:"bytes_total"`
	SpeedBps   int64     `json:"speed_bps"`
}

func New(cfg Config, st *store.Store, f *fetcher.Fetcher, log *slog.Logger) *Manager {
	if cfg.RevalidateWorkers <= 0 {
		cfg.RevalidateWorkers = 2
	}
	if cfg.Disk.CheckInterval <= 0 {
		cfg.Disk.CheckInterval = time.Minute
	}
	return &Manager{
		cfg:       cfg,
		st:        st,
		f:         f,
		log:       log,
		wake:      make(chan struct{}, 1),
		revalWake: make(chan struct{}, 1),
		diskWake:  make(chan struct{}, 1),
		active:    map[int64]*active{},
		perMirror: map[string]int{},
		mirrors:   map[string]model.Mirror{},
		byDomain:  map[string]string{},
		limiters:  map[string]*mirrorLimiter{},
		global:    fetcher.NewLimiter(cfg.MaxBandwidth),
		recent:    map[string]time.Time{},
		pending:   map[missKey]int{},
		touches:   map[missKey]*store.FileTouch{},
		traffic:   map[trafficKey]*store.TrafficDelta{},
	}
}

// SetTokenProvider wires the origin-auth token source. It must be called
// before Run when any mirror uses OriginAuth.
func (m *Manager) SetTokenProvider(t TokenProvider) { m.tokens = t }

func (m *Manager) Counters() *Counters { return &m.counters }

// fetchURL builds the origin URL for a download, inserting the origin-auth
// token for mirrors that need one. It fails (transiently) when the token is
// not available, so the download is retried rather than sent unauthenticated.
func (m *Manager) fetchURL(mir model.Mirror, path string) (string, error) {
	if mir.OriginAuth == nil {
		return mir.FetchURL(path), nil
	}
	tok := ""
	if mir.OriginAuth.Auto() && m.publicPath(context.Background(), mir, path) {
		return mir.FetchURL(path), nil
	}
	if mir.OriginAuth.UnderPrefix(path) {
		if m.tokens == nil {
			return "", fetcher.NewError(false, errors.New("origin auth not initialised"))
		}
		t, err := m.tokens.Token(mir.ID)
		if err != nil {
			return "", fetcher.NewError(false, err)
		}
		tok = t
	}
	return mir.OriginAuth.OriginURL(mir.Origin, path, tok), nil
}

// mc returns the per-mirror counters, creating them on first use.
func (m *Manager) mc(id string) *Counters {
	if v, ok := m.byMirror.Load(id); ok {
		return v.(*Counters)
	}
	v, _ := m.byMirror.LoadOrStore(id, &Counters{})
	return v.(*Counters)
}

// MirrorCounters returns the counters of every mirror seen since start.
func (m *Manager) MirrorCounters() map[string]*Counters {
	out := map[string]*Counters{}
	m.byMirror.Range(func(k, v any) bool {
		out[k.(string)] = v.(*Counters)
		return true
	})
	return out
}

// ReloadMirrors refreshes the in-memory mirror cache from the database and
// stops downloads of mirrors that were removed or disabled.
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
	limiters := map[string]*mirrorLimiter{}
	for id, mir := range mirrors {
		if mir.MaxBandwidth <= 0 {
			continue
		}
		if old, ok := m.limiters[id]; ok && old.rate == mir.MaxBandwidth {
			limiters[id] = old // keep its token state
		} else {
			limiters[id] = &mirrorLimiter{rate: mir.MaxBandwidth, l: fetcher.NewLimiter(mir.MaxBandwidth)}
		}
	}
	m.mirrors, m.byDomain, m.limiters = mirrors, byDomain, limiters
	m.mirrorsMu.Unlock()

	m.mu.Lock()
	for _, a := range m.active {
		if mir, ok := mirrors[a.job.MirrorID]; !ok || !mir.Enabled {
			a.cancel(errMirrorGone)
		}
	}
	m.mu.Unlock()
	if m.OnReload != nil {
		m.OnReload(list)
	}
	m.kick()
	return nil
}

func (m *Manager) mirror(id string) (model.Mirror, bool) {
	m.mirrorsMu.RLock()
	defer m.mirrorsMu.RUnlock()
	mir, ok := m.mirrors[id]
	return mir, ok
}

func (m *Manager) mirrorList() []model.Mirror {
	m.mirrorsMu.RLock()
	defer m.mirrorsMu.RUnlock()
	out := make([]model.Mirror, 0, len(m.mirrors))
	for _, mir := range m.mirrors {
		out = append(out, mir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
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

func (m *Manager) limitersFor(id string) []*rate.Limiter {
	m.mirrorsMu.RLock()
	defer m.mirrorsMu.RUnlock()
	var out []*rate.Limiter
	if m.global != nil {
		out = append(out, m.global)
	}
	if l := m.limiters[id]; l != nil {
		out = append(out, l.l)
	}
	return out
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (m *Manager) kick() { signal(m.wake) }

// HandleNotify processes one request reported by nginx (HIT or MISS).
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
	if m.OnRequest != nil {
		status, _ := strconv.Atoi(ev.Status)
		m.OnRequest(reqlog.Entry{At: time.Now(), MirrorID: mir.ID, IP: ev.IP, Method: ev.Method, Path: ev.URI,
			Status: status, Hit: ev.IsHit(), Bytes: ev.BytesSent(), DurationMS: ev.Duration().Milliseconds()})
	}
	if !ev.Delivered() {
		return
	}
	if ev.IsHit() {
		m.recordHit(mir.ID, ev.URI, ev.BytesSent())
		return
	}
	m.recordMiss(mir.ID, ev.BytesSent())
	if strings.HasSuffix(ev.URI, "/") {
		m.counters.Ignored.Add(1) // directory listing: proxied only, never stored
		return
	}
	out, err := m.Enqueue(ctx, mir.ID, ev.URI, EnqueueOptions{Reason: ReasonMiss, ClientIP: ev.IP})
	if err != nil {
		m.counters.Ignored.Add(1)
		m.log.Warn("miss not queued", "mirror", mir.ID, "uri", ev.URI, "err", err)
		return
	}
	m.log.Debug("miss", "mirror", mir.ID, "uri", ev.URI, "outcome", out)
}

type EnqueueOptions struct {
	Reason string
	// Force bypasses the negative cache and the burst filter (manual prefetch).
	Force bool
	// Refresh downloads the file again even though it is on disk.
	Refresh bool
	// ClientIP is the address of the client whose request caused the job.
	ClientIP string
}

// Enqueue queues a file of a mirror for download.
func (m *Manager) Enqueue(ctx context.Context, mirrorID, rawPath string, o EnqueueOptions) (store.EnqueueOutcome, error) {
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
	if mir.Policy(p).NoStore {
		return store.OutcomeExcluded, nil
	}
	if !o.Refresh {
		if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
			return store.OutcomeExists, nil
		}
	}
	if !o.Force && !o.Refresh && m.seenRecently(missKey{mirrorID, p}) {
		return store.OutcomeAlreadyQueued, nil
	}
	if o.Reason == "" {
		o.Reason = ReasonManual
	}
	out, _, err := m.st.Enqueue(ctx, mirrorID, p, o.Reason, time.Now(), m.cfg.NegativeTTL, o.Force || o.Refresh, cleanIP(o.ClientIP))
	if err != nil {
		return "", err
	}
	if out == store.OutcomeCreated || out == store.OutcomeRequeued {
		m.counters.Enqueued.Add(1)
		m.mc(mirrorID).Enqueued.Add(1)
		m.log.Info("queued", "mirror", mirrorID, "path", p, "reason", o.Reason, "outcome", out)
		m.kick()
	}
	return out, nil
}

// cleanIP keeps only a well-formed IP address (the value comes from nginx).
func cleanIP(s string) string {
	if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
		return a.Unmap().String()
	}
	return ""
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

// Cancel stops a running download or drops a queued job.
func (m *Manager) Cancel(ctx context.Context, id int64) error {
	if m.cancelActive(id) {
		return nil
	}
	err := m.st.CancelQueued(ctx, id)
	if errors.Is(err, store.ErrConflict) && m.cancelActive(id) { // claimed meanwhile
		return nil
	}
	if err == nil {
		m.counters.Cancelled.Add(1)
		m.log.Info("queued job cancelled", "job", id)
	}
	return err
}

func (m *Manager) cancelActive(id int64) bool {
	m.mu.Lock()
	a := m.active[id]
	m.mu.Unlock()
	if a != nil {
		a.cancel(errCancelled)
	}
	return a != nil
}

func (m *Manager) isActive(mirrorID, path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.active {
		if a.job.MirrorID == mirrorID && a.job.Path == path {
			return true
		}
	}
	return false
}

// Run dispatches jobs and runs the maintenance loops until ctx is
// cancelled, then waits for running downloads to stop (they are re-queued
// and resume on the next start).
func (m *Manager) Run(ctx context.Context) {
	if n, err := m.st.ResetRunning(ctx); err != nil {
		m.log.Error("reset running jobs", "err", err)
	} else if n > 0 {
		m.log.Info("re-queued jobs interrupted by the last shutdown", "count", n)
	}
	m.loops.Add(2)
	go func() { defer m.loops.Done(); m.revalidateLoop(ctx) }()
	go func() { defer m.loops.Done(); m.diskLoop(ctx) }()

	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	ticks := 0
	for {
		m.dispatch(ctx)
		select {
		case <-ctx.Done():
			m.log.Info("queue stopping, waiting for running downloads")
			m.wg.Wait()
			m.loops.Wait()
			m.flushAccess(context.WithoutCancel(ctx))
			return
		case <-m.wake:
		case <-tick.C:
			ticks++
			m.flushProgress(ctx)
			m.pruneRecent(ctx)
			if ticks%5 == 0 {
				m.flushAccess(ctx)
			}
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
	ctx, cancel := context.WithCancelCause(parent)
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
		defer cancel(nil)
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

func nextCheck(pol model.Policy, from time.Time) time.Time {
	if pol.Revalidate <= 0 {
		return time.Time{}
	}
	return from.Add(pol.Revalidate)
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
	pol := mir.Policy(job.Path)
	if pol.NoStore {
		_ = m.st.MarkFailed(db, job.ID, "path is excluded by a no_store rule", 0)
		return
	}
	refresh := job.Reason == ReasonRefresh || job.Reason == ReasonUpdate
	if job.Reason == ReasonRefresh && m.isLocked(db, job.MirrorID, job.Path) {
		_ = m.st.DropJob(db, job.ID)
		log.Info("refresh dropped: the file is locked")
		return
	}
	var existing int64
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		if !refresh {
			_ = m.st.MarkDone(db, job, store.FileMeta{Size: st.Size(), LastModified: st.ModTime(),
				NextCheck: nextCheck(pol, time.Now())})
			log.Info("already on disk, nothing to download")
			return
		}
		existing = st.Size()
	}

	tmpDir := filepath.Join(mir.Root, pathutil.TmpDirName)
	url, err := m.fetchURL(mir, job.Path)
	if err != nil {
		delay := retryDelays[min(job.Attempts, len(retryDelays))-1]
		_ = m.st.MarkRetry(db, job.ID, err.Error(), 0, time.Now().Add(delay))
		m.counters.Retried.Add(1)
		m.mc(job.MirrorID).Retried.Add(1)
		log.Warn("origin token unavailable, will retry", "err", err, "retry_in", delay.String())
		return
	}
	// url may embed a short-lived token: keep it out of the log.
	log.Info("download started", "reason", job.Reason)
	res, err := m.f.Fetch(ctx, fetcher.Request{
		URL:      url,
		Dest:     dest,
		TmpDir:   tmpDir,
		MaxSize:  mir.MaxFileSize,
		Limiters: m.limitersFor(mir.ID),
		Reserve:  func(need int64) error { return m.reserve(ctx, mir, need-existing) },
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
			if errors.Is(context.Cause(ctx), errCancelled) {
				part, meta := fetcher.PartPaths(tmpDir, dest)
				os.Remove(part)
				os.Remove(meta)
				_ = m.st.MarkFailed(db, job.ID, errCancelled.Error(), 0)
				m.counters.Cancelled.Add(1)
				m.mc(job.MirrorID).Cancelled.Add(1)
				log.Info("download cancelled by admin")
				return
			}
			if errors.Is(context.Cause(ctx), errLocked) {
				part, meta := fetcher.PartPaths(tmpDir, dest)
				os.Remove(part)
				os.Remove(meta)
				_ = m.st.DropJob(db, job.ID)
				log.Info("refresh stopped: the file was locked")
				return
			}
			_ = m.st.RequeueInterrupted(db, job.ID, a.done.Load(), a.total.Load())
			log.Info("download interrupted, partial data kept for resume", "cause", context.Cause(ctx))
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
			m.mc(job.MirrorID).Failed.Add(1)
			log.Warn("download failed", "err", err, "permanent", perm)
			return
		}
		delay := retryDelays[min(job.Attempts, len(retryDelays))-1]
		_ = m.st.MarkRetry(db, job.ID, err.Error(), status, time.Now().Add(delay))
		m.counters.Retried.Add(1)
		m.mc(job.MirrorID).Retried.Add(1)
		log.Warn("download failed, will retry", "err", err, "retry_in", delay.String())
		return
	}
	if cur, ok := m.mirror(job.MirrorID); ok { // the rules may have changed meanwhile
		pol = cur.Policy(job.Path)
	}
	if err := m.st.MarkDone(db, job, store.FileMeta{Size: res.Size, ETag: res.ETag,
		LastModified: res.LastModified, ContentType: res.ContentType, SHA256: res.SHA256,
		NextCheck: nextCheck(pol, time.Now())}); err != nil {
		log.Error("record completed download", "err", err)
	}
	m.counters.Completed.Add(1)
	m.counters.BytesFetched.Add(res.Size)
	m.mc(job.MirrorID).Completed.Add(1)
	m.mc(job.MirrorID).BytesFetched.Add(res.Size)
	log.Info("download completed", "bytes", res.Size, "sha256", res.SHA256, "resumed", res.Resumed,
		"replaced", refresh && existing > 0, "seconds", time.Since(a.started).Round(time.Millisecond).Seconds())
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
			Reason: a.job.Reason, Attempt: a.job.Attempts, StartedAt: a.started, BytesDone: done,
			BytesTotal: a.total.Load(), SpeedBps: max(speed, 0)})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}
