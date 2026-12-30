package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"livemirror/internal/model"
)

// Check rules: how often certain files are compared with the origin, for all
// mirrors at once. They are read and written as one ordered list.

// CheckRules is the list with its fingerprint. A change sent with the revision
// it was made from is refused when somebody else was faster.
type CheckRules struct {
	Rules    []model.CheckRule `json:"rules"`
	Revision string            `json:"revision"`
}

func checkRulesView(rules []model.CheckRule) CheckRules {
	if rules == nil {
		rules = []model.CheckRule{}
	}
	b, _ := json.Marshal(rules)
	sum := sha256.Sum256(b)
	return CheckRules{Rules: rules, Revision: hex.EncodeToString(sum[:8])}
}

func (s *Server) getCheckRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.Store.CheckRules(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, checkRulesView(rules))
}

func (s *Server) setCheckRules(w http.ResponseWriter, r *http.Request) {
	var in CheckRules
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Rules == nil {
		writeErr(w, http.StatusBadRequest, errors.New("rules is required (an empty list removes all)"))
		return
	}
	rules, err := model.NormalizeCheckRules(in.Rules)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	have, err := s.Store.CheckRules(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if in.Revision != "" && in.Revision != checkRulesView(have).Revision {
		writeErr(w, http.StatusConflict, errors.New("the check rules were changed meanwhile"))
		return
	}
	if err := s.applyCheckRules(r.Context(), rules); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, checkRulesView(rules))
}

// ApplyCheckRules makes rules the complete set (node.Host).
func (s *Server) ApplyCheckRules(ctx context.Context, rules []model.CheckRule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyCheckRules(ctx, rules)
}

func (s *Server) applyCheckRules(ctx context.Context, rules []model.CheckRule) error {
	before, err := s.Store.ListMirrors(ctx)
	if err != nil {
		return err
	}
	have, err := s.Store.CheckRules(ctx)
	if err != nil {
		return err
	}
	if checkRulesView(have).Revision == checkRulesView(rules).Revision {
		return nil
	}
	if err := s.Store.SetCheckRules(ctx, rules); err != nil {
		return err
	}
	if err := s.Queue.ReloadMirrors(ctx); err != nil {
		return err
	}
	go s.Queue.CheckRulesChanged(context.WithoutCancel(ctx), before)
	s.Log.Info("check rules changed", "rules", len(rules))
	return nil
}

// RulePreview is what one rule does with the files stored now.
type RulePreview struct {
	ID string `json:"id"`
	// Files is how many files the rule decides, Checks how many comparisons
	// with an origin that makes in a day.
	Files   int             `json:"files"`
	Checks  float64         `json:"checks_per_day"`
	Mirrors []MirrorPreview `json:"mirrors"`
	Samples []SampleFile    `json:"samples"`
}

type MirrorPreview struct {
	ID    string `json:"id"`
	Files int    `json:"files"`
	// Own files match but follow a rule of the mirror itself, Earlier files a
	// rule further up the list.
	Own     int `json:"own,omitempty"`
	Earlier int `json:"earlier,omitempty"`
}

type SampleFile struct {
	Mirror string `json:"mirror"`
	Path   string `json:"path"`
}

const maxSamples = 8

func (s *Server) previewCheckRules(w http.ResponseWriter, r *http.Request) {
	var in CheckRules
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rules, err := model.NormalizeCheckRules(in.Rules)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	mirrors, err := s.Store.ListMirrors(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]RulePreview, len(rules))
	samples := make([][][]SampleFile, len(rules)) // rule -> mirror -> files
	for i, rule := range rules {
		out[i] = RulePreview{ID: rule.ID, Mirrors: []MirrorPreview{}, Samples: []SampleFile{}}
	}
	for _, m := range mirrors {
		if !m.Enabled || !slices.ContainsFunc(rules, func(rule model.CheckRule) bool { return rule.Enabled && rule.Covers(m.ID) }) {
			continue
		}
		count := make([]MirrorPreview, len(rules))
		found := make([][]SampleFile, len(rules))
		err := s.Store.EachPath(r.Context(), m.ID, func(p string) {
			d := m.Decide(rules, p)
			if d.Rule < 0 {
				return
			}
			for i := d.Rule + 1; i < len(rules); i++ {
				if rules[i].Enabled && rules[i].Covers(m.ID) && rules[i].Matches(p) {
					count[i].Earlier++
				}
			}
			if d.Own {
				count[d.Rule].Own++
				return
			}
			count[d.Rule].Files++
			if len(found[d.Rule]) < maxSamples {
				found[d.Rule] = append(found[d.Rule], SampleFile{m.ID, p})
			}
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for i := range rules {
			if count[i] == (MirrorPreview{}) {
				continue
			}
			count[i].ID = m.ID
			out[i].Files += count[i].Files
			out[i].Mirrors = append(out[i].Mirrors, count[i])
			samples[i] = append(samples[i], found[i])
		}
	}
	for i, rule := range rules {
		if rule.Every > 0 {
			out[i].Checks = float64(out[i].Files) * float64(24*time.Hour) / float64(rule.Every)
		}
		// One of every mirror before a second one of any.
		for n := range maxSamples {
			for _, list := range samples[i] {
				if n < len(list) && len(out[i].Samples) < maxSamples {
					out[i].Samples = append(out[i].Samples, list[n])
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}
