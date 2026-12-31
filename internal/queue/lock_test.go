package queue

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/store"
)

func lock(t *testing.T, e *env, on bool, paths ...string) {
	t.Helper()
	if missing, err := e.q.SetLocks(bg, "da", paths, on); err != nil || len(missing) > 0 {
		t.Fatal(missing, err)
	}
}

func content(t *testing.T, e *env, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func due(t *testing.T, e *env) int {
	t.Helper()
	list, err := e.st.DueChecks(bg, time.Now().Add(1000*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

// A locked file keeps its version until the admin downloads it again, and
// stays locked then; unlocked, it follows the origin as before.
func TestLockedFileKeepsVersion(t *testing.T) {
	v := &versioned{}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	download(t, e, "/a")
	f, _ := e.st.GetFile(bg, "da", "/a")
	lock(t, e, true, "/a")
	v.version.Store(2)

	e.q.checkFile(bg, f) // the due list was read before the lock
	if n := due(t, e); n != 0 {
		t.Errorf("%d checks due for a locked file", n)
	}
	if err := e.q.ScheduleCheck(bg, "da", "/a"); !errors.Is(err, ErrLocked) {
		t.Errorf("ScheduleCheck: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := content(t, e, "a"); got != "/a@v0" || e.q.counters.Checks.Load() != 0 {
		t.Fatalf("content %q, %d checks", got, e.q.counters.Checks.Load())
	}

	if _, err := e.q.Enqueue(bg, "da", "/a", EnqueueOptions{Reason: ReasonUpdate, Refresh: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return content(t, e, "a") == "/a@v2" })
	waitStatus(t, e.st, "/a", model.JobDone)
	if f, _ = e.st.GetFile(bg, "da", "/a"); f.LockedAt == nil || f.NextCheckAt != nil {
		t.Fatalf("after a manual download: %+v", f)
	}

	v.version.Store(3)
	lock(t, e, false, "/a")
	if n := due(t, e); n != 1 {
		t.Errorf("%d checks due after unlocking", n)
	}
	f, _ = e.st.GetFile(bg, "da", "/a")
	e.q.checkFile(bg, f)
	waitFor(t, func() bool { return content(t, e, "a") == "/a@v3" })
}

func TestLockedFileIsNotDeleted(t *testing.T) {
	v := &versioned{size: 1000}
	e := setupWith(t, v.handler, func(c *Config) { c.Disk.EvictMinAge = -time.Hour },
		func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	os.WriteFile(filepath.Join(e.root, "missing"), []byte("x"), 0o644) // 404 on the origin
	os.WriteFile(filepath.Join(e.root, "b"), []byte("x"), 0o644)
	e.q.Reconcile(bg, "da")
	f, _ := e.st.GetFile(bg, "da", "/missing")
	lock(t, e, true, "/missing")

	e.q.checkFile(bg, f)
	if _, err := e.q.DeleteFile(bg, "da", "/missing"); !errors.Is(err, ErrLocked) {
		t.Errorf("DeleteFile: %v", err)
	}
	if n := e.q.evict(bg, []string{"da"}, 1<<30, "test"); n != 1 {
		t.Errorf("evicted %d bytes, want only the unlocked file", n)
	}
	os.WriteFile(filepath.Join(e.root, "c"), []byte("x"), 0o644)
	res, err := e.q.PurgeMirror(bg, "da")
	if err != nil || res.Deleted != 1 || res.Locked != 1 || res.Skipped != 0 {
		t.Errorf("purge: %+v %v", res, err)
	}
	err = e.q.Import(bg, "da", "/missing", store.FileMeta{Size: 1}, strings.NewReader("y"), func() string { return "" })
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Import: %v", err)
	}
	if got := content(t, e, "missing"); got != "x" {
		t.Errorf("content %q", got)
	}
	if missing, err := e.q.SetLocks(bg, "da", []string{"/missing", "/nope"}, false); err != nil || len(missing) != 1 || !missing["/nope"] {
		t.Errorf("unknown path: %v %v", missing, err)
	}
	if _, err := e.q.DeleteFile(bg, "da", "/missing"); err != nil {
		t.Errorf("delete after unlocking: %v", err)
	}
}

// Locking stops an automatic refresh that already runs, but not a download
// the admin asked for.
func TestLockStopsRunningRefresh(t *testing.T) {
	for _, reason := range []string{ReasonRefresh, ReasonUpdate} {
		t.Run(reason, func(t *testing.T) {
			v := &versioned{size: 40 << 10}
			e := setupWith(t, v.handler, nil, nil)
			download(t, e, "/a")
			old := content(t, e, "a")
			v.version.Store(2)
			v.slow = 20 * time.Millisecond
			if _, err := e.q.Enqueue(bg, "da", "/a", EnqueueOptions{Reason: reason, Refresh: true}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { a := e.q.Active(); return len(a) == 1 && a[0].BytesDone > 0 })
			lock(t, e, true, "/a")
			waitFor(t, func() bool { return len(e.q.Active()) == 0 })
			_, jobs, err := e.st.ListJobs(bg, store.JobFilter{})
			if err != nil {
				t.Fatal(err)
			}
			replaced := content(t, e, "a") != old
			if want := reason == ReasonUpdate; replaced != want || (jobs == 1) != want {
				t.Errorf("replaced=%v jobs=%d", replaced, jobs)
			}
			if rest, _ := os.ReadDir(filepath.Join(e.root, ".lm-tmp")); len(rest) != 0 {
				t.Errorf("partial data left: %v", rest)
			}
		})
	}
}

// A refresh that waits in the queue is dropped by the lock; retrying a job by
// hand counts as a request of the admin.
func TestLockDropsWaitingRefresh(t *testing.T) {
	e := setupWith(t, (&versioned{}).handler, nil, nil)
	download(t, e, "/a")
	later := time.Now().Add(time.Hour)
	if _, _, err := e.st.Enqueue(bg, "da", "/a", ReasonRefresh, later, 0, true, ""); err != nil {
		t.Fatal(err)
	}
	lock(t, e, true, "/a")
	if _, n, _ := e.st.ListJobs(bg, store.JobFilter{}); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
	_, id, err := e.st.Enqueue(bg, "da", "/a", ReasonRefresh, later, 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkFailed(bg, id, "x", 500); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RetryJob(bg, id); err != nil {
		t.Fatal(err)
	}
	if j, err := e.st.JobByID(bg, id); err != nil || j.Reason != ReasonUpdate {
		t.Fatalf("%+v %v", j, err)
	}
}
