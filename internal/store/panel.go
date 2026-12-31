package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"livemirror/internal/model"
)

func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key=?`, key)
	return err
}

// Session is a panel login. ID is the SHA-256 of the cookie token, so a
// leaked database does not leak usable sessions.
type Session struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
}

func (s *Store) CreateSession(ctx context.Context, ss Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (id, created_at, last_seen_at, expires_at, ip, user_agent)
		VALUES (?,?,?,?,?,?)`, ss.ID, ss.CreatedAt.Unix(), ss.LastSeenAt.Unix(), ss.ExpiresAt.Unix(), ss.IP, ss.UserAgent)
	return err
}

func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var ss Session
	var c, l, e int64
	err := s.db.QueryRowContext(ctx, `SELECT id, created_at, last_seen_at, expires_at, ip, user_agent
		FROM sessions WHERE id=?`, id).Scan(&ss.ID, &c, &l, &e, &ss.IP, &ss.UserAgent)
	if errors.Is(err, sql.ErrNoRows) {
		return ss, ErrNotFound
	}
	ss.CreatedAt, ss.LastSeenAt, ss.ExpiresAt = fromUnix(c), fromUnix(l), fromUnix(e)
	return ss, err
}

func (s *Store) TouchSession(ctx context.Context, id string, seen time.Time, ip string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at=?, ip=? WHERE id=?`, seen.Unix(), ip, id)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSessions removes every session except keep (may be "").
func (s *Store) DeleteSessions(ctx context.Context, keep string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id <> ?`, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) PurgeSessions(ctx context.Context, now time.Time, idle time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ? OR last_seen_at < ?`,
		now.Unix(), now.Add(-idle).Unix())
	return err
}

func (s *Store) ListSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, last_seen_at, expires_at, ip, user_agent
		FROM sessions ORDER BY last_seen_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var ss Session
		var c, l, e int64
		if err := rows.Scan(&ss.ID, &c, &l, &e, &ss.IP, &ss.UserAgent); err != nil {
			return nil, err
		}
		ss.CreatedAt, ss.LastSeenAt, ss.ExpiresAt = fromUnix(c), fromUnix(l), fromUnix(e)
		out = append(out, ss)
	}
	return out, rows.Err()
}

type AuditEntry struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	IP     string    `json:"ip"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Detail string    `json:"detail"`
	OK     bool      `json:"ok"`
}

func (s *Store) AddAudit(ctx context.Context, e AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_log (at, ip, action, target, detail, ok) VALUES (?,?,?,?,?,?)`,
		e.At.Unix(), e.IP, e.Action, e.Target, e.Detail, e.OK)
	if err == nil {
		// Keep the log bounded (about one year of heavy use).
		_, err = s.db.ExecContext(ctx, `DELETE FROM audit_log WHERE id <= (SELECT MAX(id) FROM audit_log) - 100000`)
	}
	return err
}

func (s *Store) ListAudit(ctx context.Context, limit, offset int) ([]AuditEntry, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, ip, action, target, detail, ok FROM audit_log
		ORDER BY id DESC LIMIT ? OFFSET ?`, limit, max(offset, 0))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.IP, &e.Action, &e.Target, &e.Detail, &e.OK); err != nil {
			return nil, 0, err
		}
		e.At = fromUnix(at)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// JobCounts returns the number of jobs per status over all mirrors.
func (s *Store) JobCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{"queued": 0, "running": 0, "done": 0, "failed": 0}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

const keyPanelSite = "panel.site"

// PanelSite returns the panel's public domain (zero value when unset).
func (s *Store) PanelSite(ctx context.Context) (model.PanelSite, error) {
	var p model.PanelSite
	v, ok, err := s.GetSetting(ctx, keyPanelSite)
	if err != nil || !ok {
		return p, err
	}
	if err := json.Unmarshal([]byte(v), &p); err != nil {
		return model.PanelSite{}, fmt.Errorf("panel site setting: %w", err)
	}
	return p, nil
}

// SetPanelSite stores the panel's public domain; an empty domain removes it.
func (s *Store) SetPanelSite(ctx context.Context, p model.PanelSite) error {
	if err := p.Normalize(); err != nil {
		return err
	}
	if p.Domain == "" {
		return s.DeleteSetting(ctx, keyPanelSite)
	}
	b, _ := json.Marshal(p)
	return s.SetSetting(ctx, keyPanelSite, string(b))
}

const keyIPMirror = "ip_mirror"

// IPMirror returns the ID of the mirror that answers requests made to an IP
// address of this server, or "".
func (s *Store) IPMirror(ctx context.Context) (string, error) {
	id, _, err := s.GetSetting(ctx, keyIPMirror)
	return id, err
}

func (s *Store) SetIPMirror(ctx context.Context, id string) error {
	return s.SetSetting(ctx, keyIPMirror, id)
}

const keyCheckRules = "check_rules"

// CheckRules returns the server's rules for how often files are re-checked.
func (s *Store) CheckRules(ctx context.Context) ([]model.CheckRule, error) {
	v, ok, err := s.GetSetting(ctx, keyCheckRules)
	if err != nil || !ok {
		return nil, err
	}
	var rules []model.CheckRule
	if err := json.Unmarshal([]byte(v), &rules); err != nil {
		return nil, fmt.Errorf("check rules setting: %w", err)
	}
	return rules, nil
}

// SetCheckRules stores normalized rules; none removes the setting.
func (s *Store) SetCheckRules(ctx context.Context, rules []model.CheckRule) error {
	if len(rules) == 0 {
		return s.DeleteSetting(ctx, keyCheckRules)
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, keyCheckRules, string(b))
}
