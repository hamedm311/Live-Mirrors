package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"livemirror/internal/reqlog"
)

// listRequests returns the request log, newest first. Paging: before=<id>;
// live updates: after=<cursor of the previous answer>. summary=1 adds totals
// of everything the filter matches.
func (s *Server) listRequests(w http.ResponseWriter, r *http.Request) {
	if s.Requests == nil {
		writeErr(w, http.StatusNotFound, errors.New("the request log is disabled (request_log.retention)"))
		return
	}
	q := r.URL.Query()
	f := reqlog.Filter{IP: q.Get("ip"), MirrorID: q.Get("mirror"), Source: q.Get("source"), Search: q.Get("q")}
	switch f.Source {
	case "", "hit", "miss":
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown source %q", f.Source))
		return
	}
	var err error
	if f.StatusMin, f.StatusMax, err = reqlog.ParseStatus(q.Get("status")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	for name, dst := range map[string]**int64{"before": &f.Before, "after": &f.After} {
		if v := q.Get(name); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("%s must be a number", name))
				return
			}
			*dst = &n
		}
	}
	page, err := s.Requests.List(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := struct {
		reqlog.Page
		Summary *reqlog.Summary `json:"summary,omitempty"`
	}{Page: page}
	if q.Get("summary") == "1" {
		sum, err := s.Requests.Summary(r.Context(), f)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out.Summary = &sum
	}
	writeJSON(w, http.StatusOK, out)
}
