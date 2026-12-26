package queue

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/notify"
	"livemirror/internal/reqlog"
	"livemirror/internal/store"
)

type env struct {
	st   *store.Store
	q    *Manager
	root string
	hits *atomic.Int32
	srv  *httptest.Server
	stop context.CancelFunc
	done chan struct{}
}

func setup(t *testing.T, handler http.HandlerFunc) *env { return setupWith(t, handler, nil, nil) }

func setupWith(t *testing.T, handler http.HandlerFunc, cfgFn func(*Config), mirFn func(*model.Mirror)) *env {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	root := filepath.Join(dir, "mirror")
	os.MkdirAll(root, 0o755)
	m := model.Mirror{ID: "da", Domains: []string{"directadmin.hostbaran.com"}, Origin: srv.URL, Root: root, Enabled: true}
	if mirFn != nil {
		mirFn(&m)
	}
	if err := m.Normalize(); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateMirror(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	f := fetcher.New(fetcher.Config{UserAgent: "t", ConnectTimeout: time.Second, HeaderTimeout: 5 * time.Second, StallTimeout: 5 * time.Second})
	cfg := Config{Workers: 4, MaxAttempts: 3, NegativeTTL: time.Minute, RevalidateWorkers: 2,
		Disk: DiskConfig{CheckInterval: time.Hour, EvictMinAge: 10 * time.Minute}}
	if cfgFn != nil {
		cfgFn(&cfg)
	}
	q := New(cfg, st, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := q.ReloadMirrors(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	e := &env{st: st, q: q, root: root, hits: &hits, srv: srv, stop: cancel, done: done}
	t.Cleanup(func() { cancel(); <-done })
	return e
}

func waitStatus(t *testing.T, st *store.Store, path string, want model.JobStatus) model.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _, _ := st.ListJobs(context.Background(), store.JobFilter{Search: path})
		for _, j := range jobs {
			if j.Path == path && j.Status == want {
				return j
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	jobs, _, _ := st.ListJobs(context.Background(), store.JobFilter{})
	t.Fatalf("job %s never reached %s; jobs: %+v", path, want, jobs)
	return model.Job{}
}

const filePath = "/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz"

func TestMissDownloadsOnceToSamePath(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 200000)
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != filePath {
			http.NotFound(w, r)
			return
		}
		time.Sleep(100 * time.Millisecond) // keep the job running while misses pile up
		w.Write(body)
	})
	ev := notify.Event{Server: "directadmin.hostbaran.com", URI: filePath, Upstream: "200"}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ { // 50 users hit the same missing file at once
		wg.Add(1)
		go func() { defer wg.Done(); e.q.HandleNotify(context.Background(), ev) }()
	}
	wg.Wait()
	j := waitStatus(t, e.st, filePath, model.JobDone)
	got, err := os.ReadFile(filepath.Join(e.root, "services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz"))
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("file not stored at the mirrored path: %v", err)
	}
	if n := e.hits.Load(); n != 1 {
		t.Errorf("origin fetched %d times, want exactly 1", n)
	}
	if j.BytesDone != int64(len(body)) {
		t.Errorf("bytes_done %d", j.BytesDone)
	}
	e.q.pruneRecent(context.Background())
	j = waitStatus(t, e.st, filePath, model.JobDone)
	if j.MissCount != 50 {
		t.Errorf("miss_count %d, want 50", j.MissCount)
	}
	// Once on disk, further misses (e.g. raced in nginx) are ignored.
	out, err := e.q.Enqueue(context.Background(), "da", filePath, EnqueueOptions{Reason: "miss"})
	if err != nil || out != store.OutcomeExists {
		t.Errorf("after download: %v %v", out, err)
	}
	// Deleting the file makes the next miss fetch it again.
	os.Remove(filepath.Join(e.root, filePath))
	out, _ = e.q.Enqueue(context.Background(), "da", filePath, EnqueueOptions{Reason: "miss", Force: true})
	if out != store.OutcomeRequeued {
		t.Errorf("after delete: %v", out)
	}
	waitStatus(t, e.st, filePath, model.JobDone)
}

func TestNotFoundIsNegativelyCached(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	e.q.Enqueue(context.Background(), "da", "/missing.tgz", EnqueueOptions{Reason: "miss"})
	j := waitStatus(t, e.st, "/missing.tgz", model.JobFailed)
	if j.HTTPStatus != 404 || j.Attempts != 1 {
		t.Errorf("%+v", j)
	}
	out, _ := e.q.Enqueue(context.Background(), "da", "/missing.tgz", EnqueueOptions{Reason: "miss", Force: true})
	if out != store.OutcomeRequeued {
		t.Errorf("force should requeue, got %v", out)
	}
	waitStatus(t, e.st, "/missing.tgz", model.JobFailed)
	e.q.recentMu.Lock()
	e.q.recent = map[string]time.Time{}
	e.q.recentMu.Unlock()
	out, _ = e.q.Enqueue(context.Background(), "da", "/missing.tgz", EnqueueOptions{Reason: "miss"})
	if out != store.OutcomeSuppressed {
		t.Errorf("within negative TTL want suppressed, got %v", out)
	}
}

func TestTransientErrorIsRetriedLater(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) })
	e.q.Enqueue(context.Background(), "da", "/x.tgz", EnqueueOptions{Reason: "miss"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _, _ := e.st.ListJobs(context.Background(), store.JobFilter{})
		if len(jobs) == 1 && jobs[0].Status == model.JobQueued && jobs[0].Attempts == 1 && jobs[0].NextAttemptAt != nil &&
			jobs[0].NextAttemptAt.After(time.Now().Add(20*time.Second)) && jobs[0].HTTPStatus == 502 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	jobs, _, _ := e.st.ListJobs(context.Background(), store.JobFilter{})
	t.Fatalf("not scheduled for retry: %+v", jobs)
}

func TestRejectsBadInput(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	for _, p := range []string{"/a/../../etc/passwd", "/dir/", "/.lm-tmp/x"} {
		if _, err := e.q.Enqueue(context.Background(), "da", p, EnqueueOptions{Reason: "miss"}); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	e.q.HandleNotify(context.Background(), notify.Event{Server: "evil.example.com", URI: "/x"})
	if _, err := e.q.Enqueue(context.Background(), "nope", "/x", EnqueueOptions{Reason: "miss"}); err != ErrUnknownMirror {
		t.Errorf("unknown mirror: %v", err)
	}
	jobs, _, _ := e.st.ListJobs(context.Background(), store.JobFilter{})
	if len(jobs) != 0 {
		t.Errorf("unexpected jobs %+v", jobs)
	}
}

func TestShutdownRequeuesForResume(t *testing.T) {
	release := make(chan struct{})
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.Header().Set("ETag", `"v1"`)
		w.Write(make([]byte, 1000))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	e.q.Enqueue(context.Background(), "da", "/big.iso", EnqueueOptions{Reason: "miss"})
	waitStatus(t, e.st, "/big.iso", model.JobRunning)
	time.Sleep(200 * time.Millisecond)
	e.stop()
	<-e.done
	j := waitStatus(t, e.st, "/big.iso", model.JobQueued)
	if j.Attempts != 0 {
		t.Errorf("interrupted attempt should not count, attempts=%d", j.Attempts)
	}
	parts, _ := filepath.Glob(filepath.Join(e.root, ".lm-tmp", "*.part"))
	if len(parts) != 1 {
		t.Errorf("partial file should be kept for resume: %v", parts)
	}
}

// nginx reports every request since v3: errors belong in the request log, but
// must not be queued or counted as traffic.
func TestNotifyLogsEverythingQueuesOnlyDelivered(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("DATA")) })
	var got []reqlog.Entry
	e.q.OnRequest = func(x reqlog.Entry) { got = append(got, x) }
	send := func(uri, cache, status, upstream string) {
		e.q.HandleNotify(t.Context(), notify.Event{Version: 3, Server: "directadmin.hostbaran.com", URI: uri, Cache: cache,
			Status: status, Upstream: upstream, Bytes: "5", IP: "203.0.113.7", Method: "GET", Time: "0.120"})
	}
	send("/missing", "MISS", "404", "404")
	send("/down", "MISS", "502", "-")
	send("/range", "HIT", "416", "-")
	if n := e.q.Counters().Misses.Load() + e.q.Counters().Hits.Load(); n != 0 {
		t.Fatalf("errors counted as traffic: %d", n)
	}
	if _, total, _ := e.st.ListJobs(t.Context(), store.JobFilter{}); total != 0 {
		t.Fatalf("errors queued: %d", total)
	}
	send("/ok.rpm", "MISS", "200", "302 : 200")
	waitStatus(t, e.st, "/ok.rpm", model.JobDone)
	if len(got) != 4 || got[2].Hit != true || got[2].Status != 416 || got[3].Hit || got[3].IP != "203.0.113.7" ||
		got[3].MirrorID != "da" || got[3].DurationMS != 120 || got[3].Bytes != 5 {
		t.Fatalf("%+v", got)
	}
}

func TestRemoveFailedJob(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone.rpm" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("DATA"))
	})
	ctx := t.Context()
	for _, p := range []string{"/gone.rpm", "/ok.rpm"} {
		if _, err := e.q.Enqueue(ctx, "da", p, EnqueueOptions{Reason: ReasonMiss}); err != nil {
			t.Fatal(err)
		}
	}
	failed := waitStatus(t, e.st, "/gone.rpm", model.JobFailed)
	done := waitStatus(t, e.st, "/ok.rpm", model.JobDone)
	if err := e.st.RemoveJob(ctx, done.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("done job: %v", err)
	}
	if err := e.st.RemoveJob(ctx, failed.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RemoveJob(ctx, failed.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second removal: %v", err)
	}
	// Without the failed row the path is no longer suppressed.
	out, _, err := e.st.Enqueue(ctx, "da", "/gone.rpm", "miss", time.Now(), time.Hour, false, "")
	if err != nil || out != store.OutcomeCreated {
		t.Fatalf("requested again: %v %v", out, err)
	}
}
