package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/model"
	"livemirror/internal/store"
)

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status == "all" {
		status = ""
	}
	switch status {
	case "", store.AlertFiring, store.AlertResolved, store.AlertEvent:
	default:
		writeErr(w, http.StatusBadRequest, errors.New("status must be firing, resolved, event or all"))
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	list, total, err := s.Store.ListAlerts(r.Context(), status, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	cfg := s.Alerts.Config()
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "alerts": list, "firing": s.Alerts.FiringCount(),
		"muted_until": cfg.MutedUntil, "notifications_enabled": cfg.Enabled, "channels": len(cfg.Channels)})
}

func (s *Server) alertConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Alerts.Config().Masked())
}

func (s *Server) updateAlertConfig(w http.ResponseWriter, r *http.Request) {
	var in alerts.Config
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := s.Alerts.Update(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg.Masked())
}

func (s *Server) testAlertChannel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChannelID string          `json:"channel_id"`
		Channel   *alerts.Channel `json:"channel"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ch := in.Channel
	if ch == nil {
		for _, c := range s.Alerts.Config().Channels {
			if c.ID == in.ChannelID {
				c := c
				ch = &c
			}
		}
		if ch == nil {
			writeErr(w, http.StatusNotFound, errors.New("channel not found"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.Alerts.Test(ctx, *ch); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) muteAlerts(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Duration string `json:"duration"` // "1h", "6h", "0" to unmute
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	d, err := model.ParseDuration(in.Duration)
	if err != nil || d.D() > 30*24*time.Hour {
		writeErr(w, http.StatusBadRequest, errors.New("duration must be like 30m, 6h, 2d (max 30d) or 0 to unmute"))
		return
	}
	var until *time.Time
	if d > 0 {
		t := time.Now().Add(d.D()).UTC()
		until = &t
	}
	if err := s.Alerts.Mute(r.Context(), until); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"muted_until": until})
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.Store.ListDeliveries(r.Context(), r.URL.Query().Get("channel"), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) monitorStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Monitor.Status(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) monitorCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	s.Monitor.CheckNow(ctx)
	s.monitorStatus(w, r)
}
