package queue

import (
	"context"
	"errors"
)

// ErrLocked: the admin locked the file, so it stays as it is.
var ErrLocked = errors.New("the file is locked")

// SetLocks locks or unlocks stored files and returns the paths that are not
// stored. A locked file is only replaced when the admin downloads it again:
// it is not revalidated, refreshed, evicted or purged, and it stays when the
// origin deletes it. An automatic refresh that is running stops.
func (m *Manager) SetLocks(ctx context.Context, mirrorID string, paths []string, lock bool) (map[string]bool, error) {
	if _, ok := m.mirror(mirrorID); !ok {
		return nil, ErrUnknownMirror
	}
	m.lockMu.Lock() // waits for deletions that already found the file unlocked
	missing, err := m.st.SetFileLocks(ctx, mirrorID, paths, lock)
	m.lockMu.Unlock()
	if err != nil {
		return nil, err
	}
	m.log.Info("file locks changed by admin", "mirror", mirrorID, "locked", lock, "files", len(paths)-len(missing))
	if !lock {
		signal(m.revalWake) // checks that came due meanwhile
		return missing, nil
	}
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = !missing[p]
	}
	m.stopRefreshes(mirrorID, set)
	return missing, nil
}

// stopRefreshes cancels the automatic refreshes of just locked files that run.
func (m *Manager) stopRefreshes(mirrorID string, paths map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.active {
		if a.job.MirrorID == mirrorID && a.job.Reason == ReasonRefresh && paths[a.job.Path] {
			a.cancel(errLocked)
		}
	}
}

// isLocked treats a failed lookup as locked: nothing automatic may touch a
// file while that is unknown.
func (m *Manager) isLocked(ctx context.Context, mirrorID, p string) bool {
	locked, err := m.st.FileLocked(ctx, mirrorID, p)
	return locked || err != nil
}

// unlessLocked runs fn, which changes or deletes a stored file, unless the
// file is locked. No lock can be set while fn runs.
func (m *Manager) unlessLocked(ctx context.Context, mirrorID, p string, fn func()) (locked bool) {
	m.lockMu.RLock()
	defer m.lockMu.RUnlock()
	if m.isLocked(ctx, mirrorID, p) {
		return true
	}
	fn()
	return false
}
