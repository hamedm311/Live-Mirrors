// Package backup writes consistent copies of the LiveMirror database
// (SQLite VACUUM INTO) on a schedule and on demand, and keeps the newest few.
package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"livemirror/internal/store"
)

// Info describes one backup file.
type Info struct {
	Name string    `json:"name"`
	Path string    `json:"path"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

// Only files named like this are ours to prune; copies made by hand in the
// same directory (e.g. livemirror.db.pre-upgrade) are left alone.
var nameRE = regexp.MustCompile(`^livemirror-(\d{8}-\d{6})\.db$`)

const nameLayout = "20060102-150405"

type Manager struct {
	st       *store.Store
	log      *slog.Logger
	Dir      string
	Interval time.Duration // 0 = only on demand
	Keep     int

	mu sync.Mutex // one backup at a time
	// OnError is called when a scheduled backup fails (alerting).
	OnError func(err error)
	// OnSuccess is called after every successful backup.
	OnSuccess func(Info)
}

func New(st *store.Store, dir string, interval time.Duration, keep int, log *slog.Logger) *Manager {
	if keep < 1 {
		keep = 1
	}
	return &Manager{st: st, log: log, Dir: dir, Interval: interval, Keep: keep}
}

// Now writes a backup immediately and prunes old ones.
func (m *Manager) Now(ctx context.Context) (Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(m.Dir, 0o750); err != nil {
		return Info{}, err
	}
	now := time.Now()
	name := "livemirror-" + now.UTC().Format(nameLayout) + ".db"
	final := filepath.Join(m.Dir, name)
	if _, err := os.Stat(final); err == nil {
		return Info{}, fmt.Errorf("backup %s already exists", name)
	}
	tmp := filepath.Join(m.Dir, "."+name+".tmp")
	os.Remove(tmp)
	if err := m.st.Backup(ctx, tmp); err != nil {
		os.Remove(tmp)
		return Info{}, fmt.Errorf("write backup: %w", err)
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	st, err := os.Stat(final)
	if err != nil {
		return Info{}, err
	}
	info := Info{Name: name, Path: final, Size: st.Size(), Time: now}
	m.prune()
	m.log.Info("database backup written", "path", final, "bytes", info.Size)
	if m.OnSuccess != nil {
		m.OnSuccess(info)
	}
	return info, nil
}

// List returns the backups in Dir, newest first.
func (m *Manager) List() ([]Info, error) { return List(m.Dir) }

func List(dir string) ([]Info, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Info
	for _, e := range entries {
		sm := nameRE.FindStringSubmatch(e.Name())
		if sm == nil || !e.Type().IsRegular() {
			continue
		}
		t, err := time.Parse(nameLayout, sm[1])
		if err != nil {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{Name: e.Name(), Path: filepath.Join(dir, e.Name()), Size: fi.Size(), Time: t})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

func (m *Manager) prune() {
	list, err := List(m.Dir)
	if err != nil {
		m.log.Warn("list backups", "err", err)
		return
	}
	for _, b := range list[min(len(list), m.Keep):] {
		if err := os.Remove(b.Path); err != nil {
			m.log.Warn("remove old backup", "path", b.Path, "err", err)
		}
	}
}

// Run makes a backup whenever the newest one is older than Interval.
func (m *Manager) Run(ctx context.Context) {
	if m.Interval <= 0 {
		return
	}
	check := func() {
		list, err := m.List()
		if err == nil && len(list) > 0 && time.Since(list[0].Time) < m.Interval {
			return
		}
		if _, err := m.Now(ctx); err != nil && ctx.Err() == nil {
			m.log.Error("scheduled database backup failed", "dir", m.Dir, "err", err)
			if m.OnError != nil {
				m.OnError(err)
			}
		}
	}
	// Not right at start-up: let the daemon settle first.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	check()
	t := time.NewTicker(15 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}
