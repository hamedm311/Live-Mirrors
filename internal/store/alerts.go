package store

import (
	"context"
	"database/sql"
	"time"
)

// Alert statuses.
const (
	AlertFiring   = "firing"
	AlertResolved = "resolved"
	AlertEvent    = "event" // one-shot notification (nginx failure, daemon start)
)

type Alert struct {
	ID             int64      `json:"id"`
	Rule           string     `json:"rule"`
	Subject        string     `json:"subject"`
	Severity       string     `json:"severity"`
	Status         string     `json:"status"`
	Title          string     `json:"title"`
	Message        string     `json:"message"`
	StartedAt      time.Time  `json:"started_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	LastNotifiedAt *time.Time `json:"last_notified_at,omitempty"`
	Notifications  int        `json:"notifications"`
}

const alertCols = `id, rule, subject, severity, status, title, message, started_at, updated_at,
	resolved_at, last_notified_at, notifications`

func scanAlert(sc interface{ Scan(...any) error }) (Alert, error) {
	var a Alert
	var st, up, res, ln int64
	err := sc.Scan(&a.ID, &a.Rule, &a.Subject, &a.Severity, &a.Status, &a.Title, &a.Message, &st, &up, &res, &ln,
		&a.Notifications)
	a.StartedAt, a.UpdatedAt = fromUnix(st), fromUnix(up)
	if res > 0 {
		t := fromUnix(res)
		a.ResolvedAt = &t
	}
	if ln > 0 {
		t := fromUnix(ln)
		a.LastNotifiedAt = &t
	}
	return a, err
}

func (s *Store) queryAlerts(ctx context.Context, q string, args ...any) ([]Alert, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) FiringAlerts(ctx context.Context) ([]Alert, error) {
	return s.queryAlerts(ctx, `SELECT `+alertCols+` FROM alerts WHERE status=? ORDER BY started_at`, AlertFiring)
}

// ListAlerts returns alerts newest first; status "" means all.
func (s *Store) ListAlerts(ctx context.Context, status string, limit, offset int) ([]Alert, int, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	where, args := "", []any{}
	if status != "" {
		where, args = ` WHERE status=?`, append(args, status)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alerts`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := s.queryAlerts(ctx, `SELECT `+alertCols+` FROM alerts`+where+` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, limit, max(offset, 0))...)
	return list, total, err
}

func (s *Store) CreateAlert(ctx context.Context, a Alert) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO alerts (rule, subject, severity, status, title, message, started_at,
		updated_at, resolved_at) VALUES (?,?,?,?,?,?,?,?,?)`, a.Rule, a.Subject, a.Severity, a.Status, a.Title, a.Message,
		a.StartedAt.Unix(), a.UpdatedAt.Unix(), unixPtr(a.ResolvedAt))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func unixPtr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

// UpdateAlert refreshes the text of a firing alert.
func (s *Store) UpdateAlert(ctx context.Context, id int64, severity, title, message string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET severity=?, title=?, message=?, updated_at=? WHERE id=?`,
		severity, title, message, at.Unix(), id)
	return err
}

func (s *Store) MarkAlertNotified(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET last_notified_at=?, notifications=notifications+1 WHERE id=?`,
		at.Unix(), id)
	return err
}

func (s *Store) ResolveAlert(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET status=?, resolved_at=?, updated_at=? WHERE id=? AND status=?`,
		AlertResolved, at.Unix(), at.Unix(), id, AlertFiring)
	return err
}

// PruneAlerts drops resolved alerts and events older than before.
func (s *Store) PruneAlerts(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM alerts WHERE status != ? AND updated_at < ?`, AlertFiring, before.Unix())
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM alert_deliveries WHERE id <= (SELECT MAX(id) FROM alert_deliveries) - 5000`)
	}
	return err
}

type Delivery struct {
	ID          int64     `json:"id"`
	At          time.Time `json:"at"`
	AlertID     int64     `json:"alert_id,omitempty"`
	ChannelID   string    `json:"channel_id"`
	ChannelName string    `json:"channel_name"`
	Kind        string    `json:"kind"` // firing | repeat | resolved | event | test
	Title       string    `json:"title"`
	OK          bool      `json:"ok"`
	Error       string    `json:"error,omitempty"`
	Attempts    int       `json:"attempts"`
}

func (s *Store) AddDelivery(ctx context.Context, d Delivery) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_deliveries (at, alert_id, channel_id, channel_name, kind, title,
		ok, error, attempts) VALUES (?,?,?,?,?,?,?,?,?)`, d.At.Unix(), d.AlertID, d.ChannelID, d.ChannelName, d.Kind,
		d.Title, d.OK, d.Error, d.Attempts)
	return err
}

func (s *Store) ListDeliveries(ctx context.Context, channelID string, limit int) ([]Delivery, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q, args := `SELECT id, at, alert_id, channel_id, channel_name, kind, title, ok, error, attempts FROM alert_deliveries`, []any{}
	if channelID != "" {
		q, args = q+` WHERE channel_id=?`, append(args, channelID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		var at int64
		if err := rows.Scan(&d.ID, &at, &d.AlertID, &d.ChannelID, &d.ChannelName, &d.Kind, &d.Title, &d.OK, &d.Error,
			&d.Attempts); err != nil {
			return nil, err
		}
		d.At = fromUnix(at)
		out = append(out, d)
	}
	return out, rows.Err()
}

// FailureCount is the number of jobs that failed for good in a window.
type FailureCount struct {
	MirrorID  string
	Count     int
	LastError string
	LastPath  string
}

// RecentFailures counts final download failures per mirror since t,
// ignoring jobs cancelled by the admin.
func (s *Store) RecentFailures(ctx context.Context, since time.Time) ([]FailureCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mirror_id, COUNT(*),
		(SELECT last_error FROM jobs j2 WHERE j2.mirror_id = j.mirror_id AND j2.status = 'failed'
			AND j2.last_error NOT LIKE 'cancelled%' ORDER BY j2.updated_at DESC LIMIT 1),
		(SELECT path FROM jobs j2 WHERE j2.mirror_id = j.mirror_id AND j2.status = 'failed'
			AND j2.last_error NOT LIKE 'cancelled%' ORDER BY j2.updated_at DESC LIMIT 1)
		FROM jobs j WHERE status = 'failed' AND updated_at >= ? AND last_error NOT LIKE 'cancelled%'
		GROUP BY mirror_id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FailureCount
	for rows.Next() {
		var f FailureCount
		var le, lp sql.NullString
		if err := rows.Scan(&f.MirrorID, &f.Count, &le, &lp); err != nil {
			return nil, err
		}
		f.LastError, f.LastPath = le.String, lp.String
		out = append(out, f)
	}
	return out, rows.Err()
}

// Backlog describes queued jobs that are ready to run but not started.
type Backlog struct {
	MirrorID string
	Ready    int
	Waiting  int       // queued for a later retry
	Oldest   time.Time // longest-waiting ready job (zero when none)
}

func (s *Store) QueueBacklog(ctx context.Context, now time.Time) ([]Backlog, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mirror_id,
		SUM(CASE WHEN next_attempt_at <= ? THEN 1 ELSE 0 END),
		SUM(CASE WHEN next_attempt_at > ? THEN 1 ELSE 0 END),
		MIN(CASE WHEN next_attempt_at <= ? THEN MAX(created_at, next_attempt_at) END)
		FROM jobs WHERE status = 'queued' GROUP BY mirror_id`, now.Unix(), now.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backlog
	for rows.Next() {
		var b Backlog
		var oldest sql.NullInt64
		if err := rows.Scan(&b.MirrorID, &b.Ready, &b.Waiting, &oldest); err != nil {
			return nil, err
		}
		if oldest.Valid {
			b.Oldest = fromUnix(oldest.Int64)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
