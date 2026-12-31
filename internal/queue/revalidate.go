package queue

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/pathutil"
	"livemirror/internal/store"
)

const revalidateBatch = 500

func (m *Manager) revalidateLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		m.revalidateDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.revalWake:
		}
	}
}

func (m *Manager) revalidateDue(ctx context.Context) {
	for ctx.Err() == nil {
		due, err := m.st.DueChecks(ctx, time.Now(), revalidateBatch)
		if err != nil {
			if ctx.Err() == nil {
				m.log.Error("load due revalidations", "err", err)
			}
			return
		}
		if len(due) == 0 {
			return
		}
		sem := make(chan struct{}, m.cfg.RevalidateWorkers)
		var wg sync.WaitGroup
		for _, f := range due {
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				m.checkFile(ctx, f)
			}()
		}
		wg.Wait()
		if len(due) < revalidateBatch {
			return
		}
	}
}

// checkFile asks the origin whether a stored file changed and queues a
// refresh download when it did. The stored copy keeps being served until
// the new one is atomically moved into place.
func (m *Manager) checkFile(ctx context.Context, f store.FileRecord) {
	mir, ok := m.mirror(f.MirrorID)
	if !ok || !mir.Enabled {
		return
	}
	if m.isLocked(ctx, f.MirrorID, f.Path) { // since the list of due files was read
		return
	}
	now := time.Now()
	pol := mir.Policy(f.Path)
	if pol.Revalidate <= 0 || pol.NoStore {
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, time.Time{}, "")
		return
	}
	dest, err := pathutil.FSPath(mir.Root, f.Path)
	if err != nil {
		return
	}
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		_ = m.st.DeleteFileRecord(ctx, f.MirrorID, f.Path) // deleted by hand: forget it
		return
	}
	if m.isActive(f.MirrorID, f.Path) {
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, now.Add(5*time.Minute), "")
		return
	}
	k := fetcher.Known{ETag: f.ETag, Size: f.Size}
	if f.LastModified != nil {
		k.LastModified = *f.LastModified
	}
	if f.EditedAt != nil {
		k = fetcher.Known{Size: -1} // the origin never had this content
	}
	url, err := m.fetchURL(mir, f.Path) // inserts the origin-auth token when needed
	if err != nil {
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, now.Add(min(pol.Revalidate, 30*time.Minute)), err.Error())
		return
	}
	res, err := m.f.Check(ctx, url, k)
	if err == nil && res.Gone && url != mir.FetchURL(f.Path) && mir.OriginAuth.Auto() {
		res, err = m.confirmGone(ctx, mir, f.Path, k, res)
	}
	if ctx.Err() != nil {
		return
	}
	if err == nil && !res.Gone && f.EditedAt != nil {
		res.Changed = true // edited and unlocked again: back to the origin's version
	}
	if cur, ok := m.mirror(f.MirrorID); ok { // the rules may have changed meanwhile
		pol = cur.Policy(f.Path)
	}
	next := nextCheck(pol, now)
	m.counters.Checks.Add(1)
	mc := m.mc(f.MirrorID)
	mc.Checks.Add(1)
	log := m.log.With("mirror", f.MirrorID, "path", f.Path)
	switch {
	case err != nil:
		m.counters.CheckErrors.Add(1)
		mc.CheckErrors.Add(1)
		if soon := now.Add(30 * time.Minute); next.After(soon) {
			next = soon
		}
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, next, err.Error())
		log.Warn("revalidation failed", "err", err)
	case res.Gone:
		// The mirror follows its origin: what was deleted there goes here too.
		soon := now.Add(5 * time.Minute)
		if m.isActive(f.MirrorID, f.Path) {
			_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, soon, "")
			return
		}
		var size int64
		if m.unlessLocked(ctx, f.MirrorID, f.Path, func() { size, err = m.removeFile(ctx, f.MirrorID, f.Path) }) {
			return
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			m.counters.CheckErrors.Add(1)
			mc.CheckErrors.Add(1)
			_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, soon,
				fmt.Sprintf("HTTP %d on origin; deleting the local copy failed: %v", res.HTTPStatus, err))
			log.Error("file gone on origin, local copy not deleted", "status", res.HTTPStatus, "err", err)
			return
		}
		m.counters.CheckGone.Add(1)
		mc.CheckGone.Add(1)
		log.Info("file gone on origin, local copy deleted", "status", res.HTTPStatus, "bytes", size)
	case res.Changed:
		m.counters.CheckChanged.Add(1)
		mc.CheckChanged.Add(1)
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, next, "")
		var out store.EnqueueOutcome
		if m.unlessLocked(ctx, f.MirrorID, f.Path, func() {
			out, err = m.Enqueue(ctx, f.MirrorID, f.Path, EnqueueOptions{Reason: ReasonRefresh, Refresh: true})
		}) {
			return
		}
		log.Info("file changed on origin, refresh queued", "outcome", out, "err", err,
			"old_size", f.Size, "new_size", res.Size, "old_etag", f.ETag, "new_etag", res.ETag)
	default:
		_ = m.st.RecordCheck(ctx, f.MirrorID, f.Path, now, next, "")
	}
}

// confirmGone double-checks a 404 that came for a URL with a token in it. In
// automatic mode the token is also inserted when it could not be found out
// whether the product needs one, and a public product answers 404 to that.
// The answer without a token tells the two apart.
func (m *Manager) confirmGone(ctx context.Context, mir model.Mirror, p string, k fetcher.Known, gone *fetcher.CheckResult) (*fetcher.CheckResult, error) {
	res, err := m.f.Check(ctx, mir.FetchURL(p), k)
	if err == nil {
		return res, nil // gone there as well, or a public file after all
	}
	var fe *fetcher.Error
	if errors.As(err, &fe) {
		if token, known := needsToken(fe.HTTPStatus); known && token {
			return gone, nil
		}
	}
	return nil, fmt.Errorf("404 with a token, not confirmed without one: %w", err)
}

// ScheduleCheck makes files due for revalidation right away.
func (m *Manager) ScheduleCheck(ctx context.Context, mirrorID, p string) error {
	if m.isLocked(ctx, mirrorID, p) {
		return ErrLocked
	}
	if err := m.st.ScheduleCheck(ctx, mirrorID, p); err != nil {
		return err
	}
	signal(m.revalWake)
	return nil
}

// RecomputeChecks re-derives the revalidation schedule of a mirror after its
// settings or rules changed.
func (m *Manager) RecomputeChecks(ctx context.Context, mirrorID string) {
	m.recomputeChecks(ctx, mirrorID, nil)
}

// CheckRulesChanged re-derives the schedule of the files that the server's
// check rules treat differently than before, and leaves all others alone.
func (m *Manager) CheckRulesChanged(ctx context.Context, before []model.Mirror) {
	for _, old := range before {
		m.recomputeChecks(ctx, old.ID, &old)
	}
}

func (m *Manager) recomputeChecks(ctx context.Context, mirrorID string, before *model.Mirror) {
	// One at a time, each with the settings of that moment: the last one to
	// write is never one that started with older settings.
	m.recomputeMu.Lock()
	defer m.recomputeMu.Unlock()
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return
	}
	n, err := m.st.RecomputeNextChecks(ctx, mirrorID, func(p string) (time.Duration, bool) {
		d := mir.Policy(p).Revalidate
		return d, before == nil || before.Policy(p).Revalidate != d
	})
	if err != nil {
		m.log.Error("recompute revalidation schedule", "mirror", mirrorID, "err", err)
		return
	}
	if before == nil || n > 0 {
		m.log.Info("revalidation schedule recomputed", "mirror", mirrorID, "files", n)
	}
	signal(m.revalWake)
	signal(m.diskWake)
}

// Reconcile scans a mirror root and makes the files table match the disk
// (useful after copying an existing mirror in, or deleting files by hand).
func (m *Manager) Reconcile(ctx context.Context, mirrorID string) (store.ReconcileResult, error) {
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return store.ReconcileResult{}, ErrUnknownMirror
	}
	root := filepath.Clean(mir.Root)
	disk := map[string]store.DiskFile{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p == filepath.Join(root, pathutil.TmpDirName) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		reqPath, err := pathutil.ValidateRequestPath("/" + filepath.ToSlash(rel))
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		disk[reqPath] = store.DiskFile{Size: info.Size(), ModTime: info.ModTime()}
		return nil
	})
	if err != nil {
		return store.ReconcileResult{}, err
	}
	res, err := m.st.ReconcileFiles(ctx, mirrorID, disk, func(p string) time.Duration { return mir.Policy(p).Revalidate })
	if err == nil {
		m.log.Info("reconciled", "mirror", mirrorID, "scanned", res.Scanned, "added", res.Added,
			"updated", res.Updated, "removed", res.Removed)
		signal(m.diskWake)
	}
	return res, err
}
