package queue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/notify"
	"livemirror/internal/store"
)

var bg = context.Background()

// versioned serves every path with content "<path>@v<N>" padded to size bytes.
type versioned struct {
	version atomic.Int32
	size    int
	slow    time.Duration
}

func (v *versioned) handler(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/missing") {
		http.NotFound(w, r)
		return
	}
	ver := v.version.Load()
	body := []byte(fmt.Sprintf("%s@v%d", r.URL.Path, ver))
	if len(body) < v.size {
		body = append(body, bytes.Repeat([]byte("."), v.size-len(body))...)
	}
	if v.slow > 0 {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, ver))
		for i := 0; i < len(body); i += 1024 {
			if _, err := w.Write(body[i:min(i+1024, len(body))]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(v.slow):
			case <-r.Context().Done():
				return
			}
		}
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, ver))
	http.ServeContent(w, r, "f", time.Date(2025, 1, int(ver)+1, 0, 0, 0, 0, time.UTC), bytes.NewReader(body))
}

func download(t *testing.T, e *env, p string) {
	t.Helper()
	if _, err := e.q.Enqueue(bg, "da", p, EnqueueOptions{Reason: ReasonManual, Force: true}); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e.st, p, model.JobDone)
}

func TestHitsFeedLRUAndTraffic(t *testing.T) {
	v := &versioned{}
	e := setup(t, v.handler)
	e.q.HandleNotify(bg, notify.Event{Server: "directadmin.hostbaran.com", URI: "/a.tgz", Upstream: "200", Cache: "MISS", Bytes: "100"})
	waitStatus(t, e.st, "/a.tgz", model.JobDone)
	for i := 0; i < 3; i++ {
		e.q.HandleNotify(bg, notify.Event{Server: "directadmin.hostbaran.com", URI: "/a.tgz", Status: "200", Cache: "HIT", Bytes: "1000"})
	}
	e.q.flushAccess(bg)
	f, err := e.st.GetFile(bg, "da", "/a.tgz")
	if err != nil || f.Hits != 3 || f.LastAccessAt == nil {
		t.Fatalf("%+v %v", f, err)
	}
	tr, _ := e.st.Traffic(bg, "da", "2000-01-01")
	if len(tr) != 1 || tr[0].Hits != 3 || tr[0].Misses != 1 || tr[0].HitBytes != 3000 || tr[0].MissBytes != 100 {
		t.Fatalf("traffic %+v", tr)
	}
}

func TestRevalidationReplacesChangedFile(t *testing.T) {
	v := &versioned{}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	download(t, e, "/pkg.tgz")
	f, _ := e.st.GetFile(bg, "da", "/pkg.tgz")
	if f.NextCheckAt == nil || time.Until(*f.NextCheckAt) < 50*time.Minute {
		t.Fatalf("next check not scheduled: %+v", f.NextCheckAt)
	}

	// Unchanged origin: a check costs a 304 and nothing is downloaded.
	if err := e.q.ScheduleCheck(bg, "da", "/pkg.tgz"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return e.q.counters.Checks.Load() == 1 })
	if e.q.counters.CheckChanged.Load() != 0 {
		t.Fatal("unchanged file reported as changed")
	}

	// Origin publishes a new version under the same name.
	v.version.Store(1)
	e.q.ScheduleCheck(bg, "da", "/pkg.tgz")
	dest := filepath.Join(e.root, "pkg.tgz")
	waitFor(t, func() bool {
		b, _ := os.ReadFile(dest)
		return string(b) == "/pkg.tgz@v1"
	})
	j := waitStatus(t, e.st, "/pkg.tgz", model.JobDone)
	if j.Reason != ReasonRefresh {
		t.Errorf("reason %q", j.Reason)
	}
	f, _ = e.st.GetFile(bg, "da", "/pkg.tgz")
	if f.ETag != `"v1"` {
		t.Errorf("etag not updated: %q", f.ETag)
	}
}

func TestRuleNoStoreAndRevalidateOverride(t *testing.T) {
	v := &versioned{}
	ten := model.Duration(10 * time.Minute)
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) {
		m.RevalidateAfter = model.Duration(24 * time.Hour)
		m.Rules = []model.Rule{{Match: "/latest/", NoStore: true}, {Match: "*.txt", Revalidate: &ten}}
	})
	out, err := e.q.Enqueue(bg, "da", "/latest/x.tgz", EnqueueOptions{Reason: ReasonMiss})
	if err != nil || out != store.OutcomeExcluded {
		t.Fatalf("%v %v", out, err)
	}
	download(t, e, "/versions.txt")
	f, _ := e.st.GetFile(bg, "da", "/versions.txt")
	if d := time.Until(*f.NextCheckAt); d > 11*time.Minute || d < 9*time.Minute {
		t.Errorf("rule revalidate not applied: %v", d)
	}
}

func TestQuotaEvictsLeastRecentlyUsed(t *testing.T) {
	v := &versioned{size: 100 << 10}
	e := setupWith(t, v.handler, func(c *Config) { c.Disk.EvictMinAge = -time.Hour },
		func(m *model.Mirror) { m.MaxDiskBytes = 250 << 10 })
	download(t, e, "/a")
	download(t, e, "/b")
	// /b was requested recently, /a not: /a is the LRU victim.
	e.st.ApplyAccess(bg, []store.FileTouch{{MirrorID: "da", Path: "/b", Hits: 1, LastAccess: time.Now().Add(time.Hour)}}, nil)
	download(t, e, "/c")
	if _, err := os.Stat(filepath.Join(e.root, "a")); !os.IsNotExist(err) {
		t.Error("/a should have been evicted")
	}
	for _, p := range []string{"b", "c"} {
		if _, err := os.Stat(filepath.Join(e.root, p)); err != nil {
			t.Errorf("/%s missing: %v", p, err)
		}
	}
	if used, _ := e.st.MirrorUsage(bg, "da"); used > 250<<10 {
		t.Errorf("usage %d over quota", used)
	}
	// A file bigger than the whole quota fails permanently.
	v.size = 300 << 10
	e.q.Enqueue(bg, "da", "/huge", EnqueueOptions{Reason: ReasonManual})
	j := waitStatus(t, e.st, "/huge", model.JobFailed)
	if !strings.Contains(j.LastError, "quota") {
		t.Errorf("error %q", j.LastError)
	}
}

func TestLowDiskSpaceEvictsAndBlocks(t *testing.T) {
	v := &versioned{size: 10 << 10}
	free := atomic.Int64{}
	free.Store(100 << 30)
	old := fsStat
	fsStat = func(string) (fsInfo, error) { return fsInfo{dev: 1, free: free.Load(), total: 200 << 30}, nil }
	t.Cleanup(func() { fsStat = old })
	e := setupWith(t, v.handler, func(c *Config) {
		c.Disk.EvictMinAge = -time.Hour
		c.Disk.MinFreePercent = 10 // keep 20G free
	}, nil)
	download(t, e, "/a")
	download(t, e, "/b")

	free.Store(19 << 30) // below the 20G floor
	e.q.enforceDisk(bg)
	if n := e.q.counters.Evicted.Load(); n != 2 {
		t.Fatalf("evicted %d files, want 2 (fake free space never recovers)", n)
	}
	e.q.Enqueue(bg, "da", "/c", EnqueueOptions{Reason: ReasonManual})
	j := waitStatus(t, e.st, "/c", model.JobQueued)
	waitFor(t, func() bool {
		j, _ = e.st.JobByID(bg, j.ID)
		return strings.Contains(j.LastError, "not enough disk space")
	})
}

func TestCancelRunningDownload(t *testing.T) {
	v := &versioned{size: 1 << 20, slow: 50 * time.Millisecond}
	e := setup(t, v.handler)
	e.q.Enqueue(bg, "da", "/big.iso", EnqueueOptions{Reason: ReasonManual})
	j := waitStatus(t, e.st, "/big.iso", model.JobRunning)
	waitFor(t, func() bool { return len(e.q.Active()) == 1 && e.q.Active()[0].BytesDone > 0 })
	if err := e.q.Cancel(bg, j.ID); err != nil {
		t.Fatal(err)
	}
	j = waitStatus(t, e.st, "/big.iso", model.JobFailed)
	if j.LastError != "cancelled by admin" {
		t.Errorf("error %q", j.LastError)
	}
	if parts, _ := filepath.Glob(filepath.Join(e.root, ".lm-tmp", "*")); len(parts) != 0 {
		t.Errorf("partial data left: %v", parts)
	}
	if err := e.q.Cancel(bg, j.ID); err == nil {
		t.Error("cancelling a failed job should be refused")
	}
}

func TestBandwidthLimit(t *testing.T) {
	v := &versioned{size: 256 << 10}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.MaxBandwidth = 128 << 10 })
	start := time.Now()
	download(t, e, "/x")
	// 256K at 128K/s with a 32K burst needs ~1.75s.
	if d := time.Since(start); d < 1500*time.Millisecond {
		t.Errorf("download took %v, limiter not applied", d)
	}
}

func TestReconcileAndDelete(t *testing.T) {
	v := &versioned{}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	os.MkdirAll(filepath.Join(e.root, "old/pkg"), 0o755)
	os.WriteFile(filepath.Join(e.root, "old/pkg/a.tgz"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(e.root, ".lm-tmp-not"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(e.root, ".lm-tmp"), 0o755)
	os.WriteFile(filepath.Join(e.root, ".lm-tmp/junk.part"), []byte("x"), 0o644)
	res, err := e.q.Reconcile(bg, "da")
	if err != nil || res.Added != 2 || res.Scanned != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	size, err := e.q.DeleteFile(bg, "da", "/old/pkg/a.tgz")
	if err != nil || size != 5 {
		t.Fatal(size, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "old")); !os.IsNotExist(err) {
		t.Error("empty directories should be pruned")
	}
	os.Remove(filepath.Join(e.root, ".lm-tmp-not"))
	res, _ = e.q.Reconcile(bg, "da")
	if res.Removed != 1 || res.Scanned != 0 {
		t.Errorf("%+v", res)
	}
}

func TestCheckFileGoneDeletesCopy(t *testing.T) {
	status := http.StatusNotFound
	e := setupWith(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }, nil,
		func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	file := filepath.Join(e.root, "old/pkg/a.rpm")
	for _, tc := range []struct {
		status int
		gone   bool
	}{{404, true}, {410, true}, {401, false}, {403, false}, {429, false}, {500, false}, {503, false}} {
		status = tc.status
		os.MkdirAll(filepath.Dir(file), 0o755)
		os.WriteFile(file, []byte("x"), 0o644)
		e.q.Reconcile(bg, "da")
		f, err := e.st.GetFile(bg, "da", "/old/pkg/a.rpm")
		if err != nil {
			t.Fatal(err)
		}
		before := e.q.counters.CheckGone.Load()
		e.q.checkFile(bg, f)
		_, statErr := os.Stat(file)
		_, recErr := e.st.GetFile(bg, "da", "/old/pkg/a.rpm")
		if os.IsNotExist(statErr) != tc.gone || errors.Is(recErr, store.ErrNotFound) != tc.gone {
			t.Errorf("HTTP %d: file %v, record %v, want gone=%v", tc.status, statErr, recErr, tc.gone)
		}
		if n := e.q.counters.CheckGone.Load() - before; (n == 1) != tc.gone {
			t.Errorf("HTTP %d: counted %d", tc.status, n)
		}
		if _, err := os.Stat(filepath.Join(e.root, "old")); tc.gone && !os.IsNotExist(err) {
			t.Errorf("HTTP %d: empty folders should be pruned", tc.status)
		}
	}
}

// A copy that can not be deleted stays listed, with the reason, and is tried again.
func TestCheckFileGoneDeleteFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	v := &versioned{}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.RevalidateAfter = model.Duration(24 * time.Hour) })
	dir := filepath.Join(e.root, "d")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "missing"), []byte("x"), 0o644)
	e.q.Reconcile(bg, "da")
	os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	f, _ := e.st.GetFile(bg, "da", "/d/missing")
	e.q.checkFile(bg, f)
	f, err := e.st.GetFile(bg, "da", "/d/missing")
	if err != nil || !strings.Contains(f.CheckError, "failed") || f.NextCheckAt == nil || time.Until(*f.NextCheckAt) > 10*time.Minute {
		t.Fatalf("%+v %v", f, err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

var _ = fetcher.NewLimiter
