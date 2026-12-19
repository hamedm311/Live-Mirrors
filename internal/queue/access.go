package queue

import (
	"context"
	"strings"
	"time"

	"livemirror/internal/store"
)

type trafficKey struct{ mirror, day string }

func today() string { return time.Now().Format("2006-01-02") }

func (m *Manager) trafficLocked(mirrorID string) *store.TrafficDelta {
	k := trafficKey{mirrorID, today()}
	t := m.traffic[k]
	if t == nil {
		t = &store.TrafficDelta{MirrorID: mirrorID, Day: k.day}
		m.traffic[k] = t
	}
	return t
}

// recordHit counts a file served from disk. Only memory is touched here;
// flushAccess writes the aggregates every few seconds.
func (m *Manager) recordHit(mirrorID, uri string, bytes int64) {
	m.counters.Hits.Add(1)
	m.counters.HitBytes.Add(bytes)
	mc := m.mc(mirrorID)
	mc.Hits.Add(1)
	mc.HitBytes.Add(bytes)
	now := time.Now()
	m.accessMu.Lock()
	defer m.accessMu.Unlock()
	t := m.trafficLocked(mirrorID)
	t.Hits++
	t.HitBytes += bytes
	if !strings.HasPrefix(uri, "/") || strings.HasSuffix(uri, "/") || len(uri) > 4096 {
		return
	}
	k := missKey{mirrorID, uri}
	ft := m.touches[k]
	if ft == nil {
		if len(m.touches) >= 200000 { // pathological key churn: keep memory bounded
			return
		}
		ft = &store.FileTouch{MirrorID: mirrorID, Path: uri}
		m.touches[k] = ft
	}
	ft.Hits++
	ft.LastAccess = now
}

func (m *Manager) recordMiss(mirrorID string, bytes int64) {
	m.counters.Misses.Add(1)
	m.counters.MissBytes.Add(bytes)
	mc := m.mc(mirrorID)
	mc.Misses.Add(1)
	mc.MissBytes.Add(bytes)
	m.accessMu.Lock()
	t := m.trafficLocked(mirrorID)
	t.Misses++
	t.MissBytes += bytes
	m.accessMu.Unlock()
}

func (m *Manager) flushAccess(ctx context.Context) {
	m.accessMu.Lock()
	touches, traffic := m.touches, m.traffic
	m.touches, m.traffic = map[missKey]*store.FileTouch{}, map[trafficKey]*store.TrafficDelta{}
	m.accessMu.Unlock()
	if len(touches) == 0 && len(traffic) == 0 {
		return
	}
	ft := make([]store.FileTouch, 0, len(touches))
	for _, t := range touches {
		ft = append(ft, *t)
	}
	td := make([]store.TrafficDelta, 0, len(traffic))
	for _, t := range traffic {
		td = append(td, *t)
	}
	if err := m.st.ApplyAccess(ctx, ft, td); err != nil && ctx.Err() == nil {
		m.log.Warn("write access statistics", "err", err, "files", len(ft))
	}
}
