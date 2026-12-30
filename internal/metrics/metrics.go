// Package metrics serves Prometheus metrics (text exposition format 0.0.4)
// and a /healthz endpoint for external uptime checks.
package metrics

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/backup"
	"livemirror/internal/model"
	"livemirror/internal/monitor"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

type Source struct {
	Version string
	Started time.Time
	Store   *store.Store
	Queue   *queue.Manager
	Monitor *monitor.Monitor
	Alerts  *alerts.Engine
	Backups *backup.Manager
}

type Config struct {
	Token string   // optional bearer token
	Allow []string // optional IPs/CIDRs
}

// Handler serves /metrics and /healthz.
func Handler(src Source, cfg Config, log *slog.Logger) (http.Handler, error) {
	var allow []*net.IPNet
	for _, a := range cfg.Allow {
		if !strings.Contains(a, "/") {
			if strings.Contains(a, ":") {
				a += "/128"
			} else {
				a += "/32"
			}
		}
		_, n, err := net.ParseCIDR(a)
		if err != nil {
			return nil, fmt.Errorf("metrics.allow: %w", err)
		}
		allow = append(allow, n)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if _, err := src.Store.ListMirrors(ctx); err != nil {
			http.Error(w, "database: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		b, err := Gather(ctx, src)
		if err != nil {
			log.Warn("metrics", "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Write(b)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(allow) > 0 {
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			ok := false
			for _, n := range allow {
				ok = ok || (ip != nil && n.Contains(ip))
			}
			if !ok {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		if cfg.Token != "" && r.URL.Path != "/healthz" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.Token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="livemirror"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		mux.ServeHTTP(w, r)
	}), nil
}

type writer struct{ b bytes.Buffer }

type sample struct {
	labels []string // key, value, key, value...
	value  float64
}

func lbl(kv ...string) []string { return kv }

func (w *writer) family(name, typ, help string, samples ...sample) {
	fmt.Fprintf(&w.b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	for _, s := range samples {
		w.b.WriteString(name)
		if len(s.labels) > 0 {
			w.b.WriteByte('{')
			for i := 0; i+1 < len(s.labels); i += 2 {
				if i > 0 {
					w.b.WriteByte(',')
				}
				w.b.WriteString(s.labels[i] + `="` + escape(s.labels[i+1]) + `"`)
			}
			w.b.WriteByte('}')
		}
		w.b.WriteByte(' ')
		w.b.WriteString(formatFloat(s.value))
		w.b.WriteByte('\n')
	}
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func formatFloat(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsNaN(v):
		return "NaN"
	case v == math.Trunc(v) && math.Abs(v) < 1e15:
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// Gather renders every metric.
func Gather(ctx context.Context, src Source) ([]byte, error) {
	mirrors, err := src.Store.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(mirrors, func(i, j int) bool { return mirrors[i].ID < mirrors[j].ID })
	stats, err := src.Store.Stats(ctx)
	if err != nil {
		return nil, err
	}
	disks, err := src.Queue.DiskUsage(ctx)
	if err != nil {
		return nil, err
	}
	diskBy := map[string]queue.MirrorDisk{}
	for _, d := range disks {
		diskBy[d.MirrorID] = d
	}
	counters := src.Queue.MirrorCounters()
	activeN, activeSpeed := map[string]int{}, map[string]int64{}
	for _, a := range src.Queue.Active() {
		activeN[a.MirrorID]++
		activeSpeed[a.MirrorID] += a.SpeedBps
	}

	w := &writer{}
	w.family("livemirror_build_info", "gauge", "Version of the running daemon.",
		sample{lbl("version", src.Version, "goversion", runtime.Version()), 1})
	w.family("livemirror_start_time_seconds", "gauge", "Unix time the daemon started.",
		sample{nil, float64(src.Started.Unix())})
	if src.Backups != nil {
		if list, err := src.Backups.List(); err == nil && len(list) > 0 {
			w.family("livemirror_last_backup_timestamp_seconds", "gauge", "Unix time of the newest database backup.",
				sample{nil, float64(list[0].Time.Unix())})
			w.family("livemirror_last_backup_size_bytes", "gauge", "Size of the newest database backup.",
				sample{nil, float64(list[0].Size)})
		}
	}

	per := func(f func(m model.Mirror) []sample) []sample {
		var out []sample
		for _, m := range mirrors {
			out = append(out, f(m)...)
		}
		return out
	}
	c := func(id string) *queue.Counters {
		if v := counters[id]; v != nil {
			return v
		}
		return &queue.Counters{}
	}
	w.family("livemirror_mirror_enabled", "gauge", "1 when the mirror is enabled.", per(func(m model.Mirror) []sample {
		return []sample{{lbl("mirror", m.ID), b2f(m.Enabled)}}
	})...)
	w.family("livemirror_requests_total", "counter", "Requests served by nginx, by cache result (since daemon start).",
		per(func(m model.Mirror) []sample {
			return []sample{{lbl("mirror", m.ID, "cache", "hit"), float64(c(m.ID).Hits.Load())},
				{lbl("mirror", m.ID, "cache", "miss"), float64(c(m.ID).Misses.Load())}}
		})...)
	w.family("livemirror_response_bytes_total", "counter", "Body bytes sent to clients, by cache result.",
		per(func(m model.Mirror) []sample {
			return []sample{{lbl("mirror", m.ID, "cache", "hit"), float64(c(m.ID).HitBytes.Load())},
				{lbl("mirror", m.ID, "cache", "miss"), float64(c(m.ID).MissBytes.Load())}}
		})...)
	w.family("livemirror_enqueued_total", "counter", "Files queued for download.", per(func(m model.Mirror) []sample {
		return []sample{{lbl("mirror", m.ID), float64(c(m.ID).Enqueued.Load())}}
	})...)
	w.family("livemirror_downloads_total", "counter", "Background download attempts by result.",
		per(func(m model.Mirror) []sample {
			mc := c(m.ID)
			return []sample{{lbl("mirror", m.ID, "result", "completed"), float64(mc.Completed.Load())},
				{lbl("mirror", m.ID, "result", "failed"), float64(mc.Failed.Load())},
				{lbl("mirror", m.ID, "result", "retried"), float64(mc.Retried.Load())},
				{lbl("mirror", m.ID, "result", "cancelled"), float64(mc.Cancelled.Load())}}
		})...)
	w.family("livemirror_download_bytes_total", "counter", "Bytes of completed downloads from the origin.",
		per(func(m model.Mirror) []sample {
			return []sample{{lbl("mirror", m.ID), float64(c(m.ID).BytesFetched.Load())}}
		})...)
	w.family("livemirror_revalidations_total", "counter", "Origin revalidation checks by result.",
		per(func(m model.Mirror) []sample {
			mc := c(m.ID)
			unchanged := mc.Checks.Load() - mc.CheckChanged.Load() - mc.CheckErrors.Load() - mc.CheckGone.Load()
			return []sample{{lbl("mirror", m.ID, "result", "unchanged"), float64(max(unchanged, 0))},
				{lbl("mirror", m.ID, "result", "changed"), float64(mc.CheckChanged.Load())},
				{lbl("mirror", m.ID, "result", "gone"), float64(mc.CheckGone.Load())},
				{lbl("mirror", m.ID, "result", "error"), float64(mc.CheckErrors.Load())}}
		})...)
	w.family("livemirror_evictions_total", "counter", "Files removed to respect quota or free-space limits.",
		per(func(m model.Mirror) []sample { return []sample{{lbl("mirror", m.ID), float64(c(m.ID).Evicted.Load())}} })...)
	w.family("livemirror_evicted_bytes_total", "counter", "Bytes removed by eviction.",
		per(func(m model.Mirror) []sample {
			return []sample{{lbl("mirror", m.ID), float64(c(m.ID).EvictedBytes.Load())}}
		})...)
	w.family("livemirror_jobs", "gauge", "Download jobs by status.", per(func(m model.Mirror) []sample {
		var out []sample
		for _, st := range []model.JobStatus{model.JobQueued, model.JobRunning, model.JobDone, model.JobFailed} {
			n := 0
			if s := stats[m.ID]; s != nil {
				n = s.Jobs[st]
			}
			out = append(out, sample{lbl("mirror", m.ID, "status", string(st)), float64(n)})
		}
		return out
	})...)
	w.family("livemirror_active_downloads", "gauge", "Downloads running now.", per(func(m model.Mirror) []sample {
		return []sample{{lbl("mirror", m.ID), float64(activeN[m.ID])}}
	})...)
	w.family("livemirror_download_speed_bytes", "gauge", "Current combined download speed (bytes/s).",
		per(func(m model.Mirror) []sample { return []sample{{lbl("mirror", m.ID), float64(activeSpeed[m.ID])}} })...)
	w.family("livemirror_files", "gauge", "Files stored on disk.", per(func(m model.Mirror) []sample {
		var n int64
		if s := stats[m.ID]; s != nil {
			n = s.Files
		}
		return []sample{{lbl("mirror", m.ID), float64(n)}}
	})...)
	w.family("livemirror_files_bytes", "gauge", "Bytes stored on disk.", per(func(m model.Mirror) []sample {
		var n int64
		if s := stats[m.ID]; s != nil {
			n = s.FilesBytes
		}
		return []sample{{lbl("mirror", m.ID), float64(n)}}
	})...)
	w.family("livemirror_disk_quota_bytes", "gauge", "Configured quota (0 = unlimited).", per(func(m model.Mirror) []sample {
		return []sample{{lbl("mirror", m.ID), float64(m.MaxDiskBytes)}}
	})...)
	w.family("livemirror_filesystem_free_bytes", "gauge", "Free space of the filesystem holding the mirror root.",
		per(func(m model.Mirror) []sample {
			if d, ok := diskBy[m.ID]; ok {
				return []sample{{lbl("mirror", m.ID), float64(d.FSFree)}}
			}
			return nil
		})...)
	w.family("livemirror_filesystem_size_bytes", "gauge", "Size of the filesystem holding the mirror root.",
		per(func(m model.Mirror) []sample {
			if d, ok := diskBy[m.ID]; ok {
				return []sample{{lbl("mirror", m.ID), float64(d.FSTotal)}}
			}
			return nil
		})...)

	if src.Monitor != nil {
		health, err := src.Monitor.Status(ctx)
		if err != nil {
			return nil, err
		}
		var up, lat, checked, certExp []sample
		for _, h := range health {
			if h.Probe != nil {
				up = append(up, sample{lbl("mirror", h.ID), b2f(h.Probe.Up)})
				lat = append(lat, sample{lbl("mirror", h.ID), float64(h.Probe.LatencyMS) / 1000})
				checked = append(checked, sample{lbl("mirror", h.ID), float64(h.Probe.CheckedAt.Unix())})
			}
			if h.Cert != nil && !h.Cert.NotAfter.IsZero() {
				certExp = append(certExp, sample{lbl("mirror", h.ID), float64(h.Cert.NotAfter.Unix())})
			}
		}
		w.family("livemirror_origin_up", "gauge", "1 when the last origin probe got an answer below 500.", up...)
		w.family("livemirror_origin_probe_duration_seconds", "gauge", "Duration of the last origin probe.", lat...)
		w.family("livemirror_origin_probe_timestamp_seconds", "gauge", "Unix time of the last origin probe.", checked...)
		w.family("livemirror_certificate_expiry_timestamp_seconds", "gauge", "Unix time the mirror's TLS certificate expires.", certExp...)
	}

	if src.Alerts != nil {
		firing := map[[2]string]int{}
		for _, a := range src.Alerts.Firing() {
			firing[[2]string{a.Rule, a.Severity}]++
		}
		var fs []sample
		for k, n := range firing {
			fs = append(fs, sample{lbl("rule", k[0], "severity", k[1]), float64(n)})
		}
		sort.Slice(fs, func(i, j int) bool { return strings.Join(fs[i].labels, ",") < strings.Join(fs[j].labels, ",") })
		w.family("livemirror_alerts_firing", "gauge", "Alerts firing now.", fs...)
		var ds []sample
		stats := src.Alerts.ChannelStats()
		ids := make([]string, 0, len(stats))
		for id := range stats {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			ds = append(ds, sample{lbl("channel", id, "result", "ok"), float64(stats[id].OK)},
				sample{lbl("channel", id, "result", "error"), float64(stats[id].Failed)})
		}
		w.family("livemirror_alert_notifications_total", "counter", "Alert notifications delivered or failed, by channel.", ds...)
	}

	g := src.Queue.Counters()
	w.family("livemirror_nginx_events_total", "counter", "Access events received from nginx.",
		sample{lbl("result", "processed"), float64(g.Notifications.Load() - g.Ignored.Load())},
		sample{lbl("result", "ignored"), float64(g.Ignored.Load())})
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	w.family("go_goroutines", "gauge", "Number of goroutines.", sample{nil, float64(runtime.NumGoroutine())})
	w.family("go_memstats_heap_alloc_bytes", "gauge", "Heap bytes in use.", sample{nil, float64(ms.HeapAlloc)})
	w.family("go_memstats_sys_bytes", "gauge", "Bytes obtained from the OS.", sample{nil, float64(ms.Sys)})
	return w.b.Bytes(), nil
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
