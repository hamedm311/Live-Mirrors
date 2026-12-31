package queue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"livemirror/internal/fetcher"
	"livemirror/internal/model"
	"livemirror/internal/pathutil"
	"livemirror/internal/store"
	"livemirror/internal/units"
)

type fsInfo struct {
	dev   uint64
	free  int64 // available to unprivileged users
	total int64
}

// fsStat is replaceable in tests.
var fsStat = statFS

func statFS(path string) (fsInfo, error) {
	var sf syscall.Statfs_t
	if err := syscall.Statfs(path, &sf); err != nil {
		return fsInfo{}, err
	}
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return fsInfo{}, err
	}
	return fsInfo{dev: uint64(st.Dev), free: int64(sf.Bavail) * sf.Bsize, total: int64(sf.Blocks) * sf.Bsize}, nil
}

// reserveFor is the free space that must remain on a filesystem:
// max(min_free, min(percent of the filesystem, max_reserve)).
func (m *Manager) reserveFor(total int64) int64 {
	return reserveFor(total, m.cfg.Disk)
}

func reserveFor(total int64, d DiskConfig) int64 {
	pct := int64(float64(total) * d.MinFreePercent / 100)
	if d.MaxReserve > 0 {
		pct = min(pct, d.MaxReserve)
	}
	return max(d.MinFree, pct)
}

// mirrorsOnDev lists the mirrors whose root lives on filesystem dev.
func (m *Manager) mirrorsOnDev(dev uint64) []string {
	var ids []string
	for _, mir := range m.mirrorList() {
		if info, err := fsStat(mir.Root); err == nil && info.dev == dev {
			ids = append(ids, mir.ID)
		}
	}
	return ids
}

// reserve makes room for need more bytes of mir before a download writes
// them, evicting LRU files when the quota or the free-space floor requires it.
func (m *Manager) reserve(ctx context.Context, mir model.Mirror, need int64) error {
	if need <= 0 {
		return nil
	}
	if q := mir.MaxDiskBytes; q > 0 {
		if need > q {
			return fetcher.NewError(true, fmt.Errorf("file needs %s but the mirror quota is %s",
				units.FormatBytes(need), units.FormatBytes(q)))
		}
		used, err := m.st.MirrorUsage(ctx, mir.ID)
		if err == nil && used+need > q {
			m.evict(ctx, []string{mir.ID}, used+need-q, "quota")
			if used, err = m.st.MirrorUsage(ctx, mir.ID); err == nil && used+need > q {
				return fetcher.NewError(false, fmt.Errorf("mirror quota full: %s of %s used, %s needed",
					units.FormatBytes(used), units.FormatBytes(q), units.FormatBytes(need)))
			}
		}
	}
	info, err := fsStat(mir.Root)
	if err != nil {
		return nil // can not measure: do not block downloads
	}
	floor := m.reserveFor(info.total)
	if info.free-need >= floor {
		return nil
	}
	m.evict(ctx, m.mirrorsOnDev(info.dev), floor+need-info.free, "low disk space")
	if info, err = fsStat(mir.Root); err == nil && info.free-need < floor {
		return fetcher.NewError(false, fmt.Errorf("not enough disk space: %s needed, %s free, %s must stay free",
			units.FormatBytes(need), units.FormatBytes(info.free), units.FormatBytes(floor)))
	}
	return nil
}

func (m *Manager) diskLoop(ctx context.Context) {
	t := time.NewTicker(m.cfg.Disk.CheckInterval)
	defer t.Stop()
	for {
		m.enforceDisk(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.diskWake:
		}
	}
}

// enforceDisk applies mirror quotas (down to 90% of the quota) and the
// free-space floor of every filesystem.
func (m *Manager) enforceDisk(ctx context.Context) {
	mirrors := m.mirrorList()
	for _, mir := range mirrors {
		if mir.MaxDiskBytes <= 0 {
			continue
		}
		used, err := m.st.MirrorUsage(ctx, mir.ID)
		if err == nil && used > mir.MaxDiskBytes {
			m.evict(ctx, []string{mir.ID}, used-mir.MaxDiskBytes*9/10, "quota")
		}
	}
	byDev := map[uint64][]string{}
	infos := map[uint64]fsInfo{}
	for _, mir := range mirrors {
		info, err := fsStat(mir.Root)
		if err != nil {
			continue
		}
		byDev[info.dev] = append(byDev[info.dev], mir.ID)
		infos[info.dev] = info
	}
	for dev, ids := range byDev {
		info := infos[dev]
		floor := m.reserveFor(info.total)
		if info.free < floor {
			m.evict(ctx, ids, floor+floor/10-info.free, "low disk space")
		}
	}
}

// evict deletes least recently used files of the given mirrors until need
// bytes are freed. Recently fetched files and files being downloaded are kept.
func (m *Manager) evict(ctx context.Context, ids []string, need int64, reason string) int64 {
	if need <= 0 || len(ids) == 0 {
		return 0
	}
	m.evictMu.Lock()
	defer m.evictMu.Unlock()
	var freed int64
	skip := map[missKey]bool{}
	olderThan := time.Now().Add(-m.cfg.Disk.EvictMinAge)
	for freed < need && ctx.Err() == nil {
		cands, err := m.st.EvictionCandidates(ctx, ids, olderThan, 200+len(skip))
		if err != nil {
			m.log.Error("eviction candidates", "err", err)
			break
		}
		progressed := false
		for _, f := range cands {
			k := missKey{f.MirrorID, f.Path}
			if freed >= need || skip[k] {
				continue
			}
			if m.isActive(f.MirrorID, f.Path) {
				skip[k] = true
				continue
			}
			var size int64
			if m.unlessLocked(ctx, f.MirrorID, f.Path, func() { size, err = m.removeFile(ctx, f.MirrorID, f.Path) }) {
				skip[k] = true
				continue
			}
			if err != nil {
				m.log.Warn("evict file", "mirror", f.MirrorID, "path", f.Path, "err", err)
				skip[k] = true
				continue
			}
			progressed = true
			freed += size
			m.counters.Evicted.Add(1)
			m.counters.EvictedBytes.Add(size)
			m.mc(f.MirrorID).Evicted.Add(1)
			m.mc(f.MirrorID).EvictedBytes.Add(size)
		}
		if !progressed {
			break
		}
	}
	if freed > 0 {
		m.log.Info("eviction", "reason", reason, "mirrors", ids, "needed", need, "freed", freed)
	} else {
		// Nothing old enough to evict (evict_min_age): repeated every check
		// while over the limit, so not at info level; the disk_low alert
		// reports the situation.
		m.log.Debug("eviction found nothing to remove", "reason", reason, "mirrors", ids, "needed", need)
	}
	return freed
}

// removeFile deletes a stored file and its record and prunes empty parent
// directories. It returns the size recorded for the file.
func (m *Manager) removeFile(ctx context.Context, mirrorID, p string) (int64, error) {
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return 0, ErrUnknownMirror
	}
	p, err := pathutil.ValidateRequestPath(p)
	if err != nil {
		return 0, err
	}
	dest, err := pathutil.FSPath(mir.Root, p)
	if err != nil {
		return 0, err
	}
	var size int64 = -1
	if rec, err := m.st.GetFile(ctx, mirrorID, p); err == nil {
		size = rec.Size
	}
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		if size < 0 {
			size = st.Size()
		}
		if err := os.Remove(dest); err != nil {
			return 0, err
		}
		pruneEmptyDirs(mir.Root, filepath.Dir(dest))
	} else if size < 0 {
		return 0, store.ErrNotFound
	}
	if err := m.st.DeleteFileRecord(ctx, mirrorID, p); err != nil {
		return 0, err
	}
	return max(size, 0), nil
}

func pruneEmptyDirs(root, dir string) {
	root = filepath.Clean(root)
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil { // not empty (or gone): stop
			return
		}
		dir = filepath.Dir(dir)
	}
}

// DeleteFile removes a stored file on admin request. A locked file has to be
// unlocked first: deleted, it would come back in another version.
func (m *Manager) DeleteFile(ctx context.Context, mirrorID, p string) (int64, error) {
	if m.isActive(mirrorID, p) {
		return 0, errors.New("file is being downloaded; cancel the job first")
	}
	var size int64
	var err error
	if m.unlessLocked(ctx, mirrorID, p, func() { size, err = m.removeFile(ctx, mirrorID, p) }) {
		return 0, ErrLocked
	}
	if err == nil {
		m.log.Info("file deleted by admin", "mirror", mirrorID, "path", p, "bytes", size)
	}
	return size, err
}

// MirrorDisk describes the storage of one mirror.
type MirrorDisk struct {
	MirrorID   string `json:"mirror_id"`
	Root       string `json:"root"`
	UsedBytes  int64  `json:"used_bytes"`
	QuotaBytes int64  `json:"quota_bytes"`
	FSFree     int64  `json:"fs_free"`
	FSTotal    int64  `json:"fs_total"`
	FSReserve  int64  `json:"fs_reserve"`
	// FSDev identifies the filesystem, so a client can show mirrors that
	// share one disk together instead of repeating its numbers per mirror.
	FSDev uint64 `json:"fs_dev"`
}

func (m *Manager) DiskUsage(ctx context.Context) ([]MirrorDisk, error) {
	var out []MirrorDisk
	for _, mir := range m.mirrorList() {
		used, err := m.st.MirrorUsage(ctx, mir.ID)
		if err != nil {
			return nil, err
		}
		d := MirrorDisk{MirrorID: mir.ID, Root: mir.Root, UsedBytes: used, QuotaBytes: mir.MaxDiskBytes}
		if info, err := fsStat(mir.Root); err == nil {
			d.FSFree, d.FSTotal, d.FSReserve, d.FSDev = info.free, info.total, m.reserveFor(info.total), info.dev
		}
		out = append(out, d)
	}
	return out, nil
}

// PurgeResult reports what PurgeMirror removed.
type PurgeResult struct {
	Deleted int   `json:"deleted"`
	Bytes   int64 `json:"bytes"`
	Skipped int   `json:"skipped"` // being downloaded right now, or not removable
	Locked  int   `json:"locked"`  // kept because they are locked
}

// PurgeMirror deletes every cached file of a mirror, so each one is fetched
// from the origin again on its next request. Files on disk that the database
// does not know yet are picked up first; files being downloaded are skipped
// and locked files stay.
func (m *Manager) PurgeMirror(ctx context.Context, mirrorID string) (PurgeResult, error) {
	var res PurgeResult
	if _, err := m.Reconcile(ctx, mirrorID); err != nil {
		return res, err
	}
	for {
		// Deleted rows leave the list, so only the ones that stay are stepped over.
		files, _, err := m.st.ListFiles(ctx, store.FileFilter{MirrorID: mirrorID, Sort: "path", Limit: 500, Offset: res.Skipped + res.Locked})
		if err != nil {
			return res, err
		}
		if len(files) == 0 {
			break
		}
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if m.isActive(mirrorID, f.Path) {
				res.Skipped++
				continue
			}
			var size int64
			if m.unlessLocked(ctx, mirrorID, f.Path, func() { size, err = m.removeFile(ctx, mirrorID, f.Path) }) {
				res.Locked++
				continue
			}
			if err != nil {
				res.Skipped++
				m.log.Warn("purge: file not removed", "mirror", mirrorID, "path", f.Path, "err", err)
				continue
			}
			res.Deleted++
			res.Bytes += size
		}
	}
	m.log.Info("mirror cache purged by admin", "mirror", mirrorID, "files", res.Deleted, "bytes", res.Bytes, "skipped", res.Skipped, "locked", res.Locked)
	return res, nil
}
