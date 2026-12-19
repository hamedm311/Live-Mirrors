// Package logring keeps the most recent log records in memory so the panel
// can show daemon events without reading the journal.
package logring

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

type Entry struct {
	Seq   uint64         `json:"seq"`
	Time  time.Time      `json:"time"`
	Level string         `json:"level"`
	Msg   string         `json:"msg"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type Ring struct {
	mu   sync.Mutex
	buf  []Entry
	next int
	full bool
	seq  uint64
}

func New(size int) *Ring { return &Ring{buf: make([]Entry, size)} }

func (r *Ring) add(e Entry) {
	r.mu.Lock()
	r.seq++
	e.Seq = r.seq
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

// Query returns up to limit entries, newest first, at or above minLevel and
// containing q (in the message or attribute values) when q is set.
func (r *Ring) Query(minLevel slog.Level, q string, limit int) []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.next
	if r.full {
		n = len(r.buf)
	}
	q = strings.ToLower(q)
	out := []Entry{}
	for i := 0; i < n && len(out) < limit; i++ {
		idx := (r.next - 1 - i + len(r.buf)) % len(r.buf)
		e := r.buf[idx]
		var lv slog.Level
		_ = lv.UnmarshalText([]byte(e.Level))
		if lv < minLevel {
			continue
		}
		if q != "" && !matches(e, q) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func matches(e Entry, q string) bool {
	if strings.Contains(strings.ToLower(e.Msg), q) {
		return true
	}
	for k, v := range e.Attrs {
		if strings.Contains(strings.ToLower(k), q) {
			return true
		}
		if s, ok := v.(string); ok && strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// Handler tees records to inner and to the ring (records below ringLevel
// are not kept in the ring).
type Handler struct {
	inner     slog.Handler
	ring      *Ring
	ringLevel slog.Level
	attrs     []slog.Attr
}

func NewHandler(inner slog.Handler, ring *Ring, ringLevel slog.Level) *Handler {
	return &Handler{inner: inner, ring: ring, ringLevel: ringLevel}
}

func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l) || l >= h.ringLevel
}

func (h *Handler) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Level >= h.ringLevel {
		e := Entry{Time: rec.Time, Level: rec.Level.String(), Msg: rec.Message, Attrs: map[string]any{}}
		for _, a := range h.attrs {
			e.Attrs[a.Key] = a.Value.Resolve().Any()
		}
		rec.Attrs(func(a slog.Attr) bool {
			v := a.Value.Resolve()
			if err, ok := v.Any().(error); ok {
				e.Attrs[a.Key] = err.Error()
			} else {
				e.Attrs[a.Key] = v.Any()
			}
			return true
		})
		h.ring.add(e)
	}
	if h.inner.Enabled(ctx, rec.Level) {
		return h.inner.Handle(ctx, rec)
	}
	return nil
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &Handler{inner: h.inner.WithAttrs(attrs), ring: h.ring, ringLevel: h.ringLevel,
		attrs: append(append([]slog.Attr{}, h.attrs...), attrs...)}
}

func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{inner: h.inner.WithGroup(name), ring: h.ring, ringLevel: h.ringLevel, attrs: h.attrs}
}
