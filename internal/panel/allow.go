package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	keyAllow     = "panel_allow"
	maxAllow     = 200
	maxAllowNote = 80
)

// AllowEntry is an address or network that may open the panel.
type AllowEntry struct {
	IP      string    `json:"ip"` // 192.0.2.7 or 192.0.2.0/24
	Note    string    `json:"note,omitempty"`
	AddedAt time.Time `json:"added_at"`
}

// allowList is what the panel currently enforces. It is replaced as a whole.
type allowList struct {
	entries []AllowEntry   // managed in the panel and with the CLI
	nets    []netip.Prefix // entries plus panel.allow of the config file; none = everyone
}

func (l *allowList) allows(ip string) bool {
	if len(l.nets) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(l.nets, func(n netip.Prefix) bool { return n.Contains(a) })
}

// parseNet reads an IP address or a CIDR network.
func parseNet(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "/") {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("invalid IP address %q", s)
		}
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil || p.Addr().Is4In6() {
		return netip.Prefix{}, fmt.Errorf("invalid IP range %q", s)
	}
	return p.Masked(), nil
}

func netText(p netip.Prefix) string {
	if p.IsSingleIP() {
		return p.Addr().String()
	}
	return p.String()
}

func newAllowList(config []netip.Prefix, entries []AllowEntry) (*allowList, error) {
	l := &allowList{entries: entries, nets: slices.Clone(config)}
	for _, e := range entries {
		n, err := parseNet(e.IP)
		if err != nil {
			return nil, err
		}
		l.nets = append(l.nets, n)
	}
	return l, nil
}

// loadAllow reads the stored list. An error must stop the panel: without the
// list it would be open to everyone.
func (s *Server) loadAllow(ctx context.Context) error {
	for _, a := range s.cfg.Allow {
		n, err := parseNet(a)
		if err != nil {
			return fmt.Errorf("panel.allow: %w", err)
		}
		s.allowConfig = append(s.allowConfig, n)
	}
	var entries []AllowEntry
	v, ok, err := s.st.GetSetting(ctx, keyAllow)
	if err == nil && ok {
		err = json.Unmarshal([]byte(v), &entries)
	}
	if err != nil {
		return fmt.Errorf("read the addresses allowed to open the panel: %w", err)
	}
	l, err := newAllowList(s.allowConfig, entries)
	if err != nil {
		return fmt.Errorf("addresses allowed to open the panel: %w", err)
	}
	s.allow.Store(l)
	return nil
}

func (s *Server) ipFilter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := clientIP(r); !s.allow.Load().allows(ip) {
			// The address helps an admin whose own one changed.
			http.Error(w, "forbidden: "+ip+" is not allowed to open this panel", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type allowView struct {
	Entries []AllowEntry `json:"entries"`
	Config  []string     `json:"config"` // from panel.allow, not changeable here
	YourIP  string       `json:"your_ip"`
	Active  bool         `json:"active"` // false = open to every address
	// Covered: your address is on the list.
	Covered bool `json:"covered"`
}

func (s *Server) allowView(r *http.Request) allowView {
	l := s.allow.Load()
	v := allowView{Entries: l.entries, Config: []string{}, YourIP: clientIP(r), Active: len(l.nets) > 0}
	v.Covered = v.Active && l.allows(v.YourIP)
	if v.Entries == nil {
		v.Entries = []AllowEntry{}
	}
	for _, n := range s.allowConfig {
		v.Config = append(v.Config, netText(n))
	}
	return v
}

func (s *Server) getAllow(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.allowView(r))
}

type allowChange struct {
	Add []struct {
		IP   string `json:"ip"`
		Note string `json:"note"`
	} `json:"add"`
	Remove []string `json:"remove"`
}

// changeAllow adds and removes addresses; it applies to the next request.
// Local requests (the CLI) are never filtered, so root can always get back in.
func (s *Server) changeAllow(local bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in allowChange
		if err := decode(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid request")
			return
		}
		s.allowMu.Lock()
		defer s.allowMu.Unlock()
		entries, err := in.applyTo(s.allow.Load().entries, time.Now())
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		next, err := newAllowList(s.allowConfig, entries)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if ip := clientIP(r); !local && !next.allows(ip) {
			writeErr(w, http.StatusConflict, "this would lock you out: your own address "+ip+" is not on the list")
			return
		}
		b, _ := json.Marshal(entries)
		if err := s.st.SetSetting(r.Context(), keyAllow, string(b)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.allow.Store(next)
		s.log.Info("addresses allowed to open the panel changed", "by", clientIP(r), "entries", len(entries), "restricted", len(next.nets) > 0)
		writeJSON(w, http.StatusOK, s.allowView(r))
	}
}

func (c allowChange) applyTo(old []AllowEntry, now time.Time) ([]AllowEntry, error) {
	if len(c.Add) == 0 && len(c.Remove) == 0 {
		return nil, errors.New("nothing to add or remove")
	}
	out := slices.Clone(old)
	for _, ip := range c.Remove {
		n, err := parseNet(ip)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(out, func(e AllowEntry) bool { return e.IP == netText(n) })
		if i < 0 {
			return nil, fmt.Errorf("%s is not on the list", netText(n))
		}
		out = slices.Delete(out, i, i+1)
	}
	for _, a := range c.Add {
		n, err := parseNet(a.IP)
		if err != nil {
			return nil, err
		}
		if n.Bits() == 0 {
			return nil, fmt.Errorf("%s covers every address; empty the list instead to open the panel to everyone", n)
		}
		note := strings.TrimSpace(a.Note)
		if utf8.RuneCountInString(note) > maxAllowNote || strings.ContainsFunc(note, unicode.IsControl) {
			return nil, fmt.Errorf("the note must be one line of at most %d characters", maxAllowNote)
		}
		e := AllowEntry{IP: netText(n), Note: note, AddedAt: now.UTC().Truncate(time.Second)}
		if i := slices.IndexFunc(out, func(o AllowEntry) bool { return o.IP == e.IP }); i >= 0 {
			if note != "" {
				out[i].Note = note
			}
			continue
		}
		out = append(out, e)
	}
	if len(out) > maxAllow {
		return nil, fmt.Errorf("the list holds at most %d addresses; use ranges like 192.0.2.0/24", maxAllow)
	}
	return out, nil
}
