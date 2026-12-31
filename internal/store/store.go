// Package store persists mirrors, the download queue and downloaded-file
// metadata in SQLite. A single connection serializes all access, which keeps
// queue transitions race-free without extra locking.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"livemirror/internal/model"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path +
		"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)" +
		// Deleted rows are overwritten with zeros: old copies of alert channel
		// secrets must not linger in free pages.
		"&_pragma=secure_delete(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	// Databases created before secure_delete may still hold deleted data in
	// free pages: rebuild them once.
	if _, done, err := s.GetSetting(ctx, "maintenance.secure_vacuum"); err == nil && !done {
		if _, err := db.ExecContext(ctx, "VACUUM"); err == nil {
			_, _ = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
			_ = s.SetSetting(ctx, "maintenance.secure_vacuum", "1")
		}
	}
	_ = os.Chmod(path, 0o640)
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

var migrations = [][]string{
	{ // 1: initial schema
		`CREATE TABLE mirrors (
			id              TEXT PRIMARY KEY,
			domains         TEXT NOT NULL,
			origin          TEXT NOT NULL,
			root            TEXT NOT NULL,
			enabled         INTEGER NOT NULL DEFAULT 1,
			max_concurrency INTEGER NOT NULL DEFAULT 2,
			max_file_size   INTEGER NOT NULL DEFAULT 0,
			tls_cert        TEXT NOT NULL DEFAULT '',
			tls_key         TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		)`,
		`CREATE TABLE jobs (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			mirror_id       TEXT NOT NULL REFERENCES mirrors(id) ON DELETE CASCADE,
			path            TEXT NOT NULL,
			status          TEXT NOT NULL,
			reason          TEXT NOT NULL DEFAULT '',
			attempts        INTEGER NOT NULL DEFAULT 0,
			next_attempt_at INTEGER NOT NULL DEFAULT 0,
			last_error      TEXT NOT NULL DEFAULT '',
			http_status     INTEGER NOT NULL DEFAULT 0,
			bytes_total     INTEGER NOT NULL DEFAULT -1,
			bytes_done      INTEGER NOT NULL DEFAULT 0,
			miss_count      INTEGER NOT NULL DEFAULT 1,
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL,
			started_at      INTEGER NOT NULL DEFAULT 0,
			finished_at     INTEGER NOT NULL DEFAULT 0,
			UNIQUE (mirror_id, path)
		)`,
		`CREATE INDEX jobs_queue ON jobs (status, next_attempt_at, id)`,
		`CREATE INDEX jobs_updated ON jobs (updated_at)`,
		`CREATE TABLE files (
			mirror_id     TEXT NOT NULL REFERENCES mirrors(id) ON DELETE CASCADE,
			path          TEXT NOT NULL,
			size          INTEGER NOT NULL,
			etag          TEXT NOT NULL DEFAULT '',
			last_modified INTEGER NOT NULL DEFAULT 0,
			content_type  TEXT NOT NULL DEFAULT '',
			sha256        TEXT NOT NULL DEFAULT '',
			fetched_at    INTEGER NOT NULL,
			PRIMARY KEY (mirror_id, path)
		)`,
	},
	{ // 2: revalidation, LRU/quota, bandwidth, rules, traffic statistics
		`ALTER TABLE mirrors ADD COLUMN revalidate_after INTEGER NOT NULL DEFAULT 86400`,
		`ALTER TABLE mirrors ADD COLUMN max_disk_bytes INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mirrors ADD COLUMN max_bandwidth INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mirrors ADD COLUMN rules TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE files ADD COLUMN last_access_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE files ADD COLUMN hits INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE files ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE files ADD COLUMN next_check_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE files ADD COLUMN check_error TEXT NOT NULL DEFAULT ''`,
		`UPDATE files SET next_check_at = fetched_at + 86400, last_access_at = fetched_at`,
		`CREATE INDEX files_next_check ON files (next_check_at) WHERE next_check_at > 0`,
		`CREATE INDEX files_lru ON files (mirror_id, MAX(last_access_at, fetched_at))`,
		`CREATE TABLE traffic_daily (
			mirror_id  TEXT NOT NULL REFERENCES mirrors(id) ON DELETE CASCADE,
			day        TEXT NOT NULL,
			hits       INTEGER NOT NULL DEFAULT 0,
			misses     INTEGER NOT NULL DEFAULT 0,
			hit_bytes  INTEGER NOT NULL DEFAULT 0,
			miss_bytes INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (mirror_id, day)
		)`,
	},
	{ // 3: web panel (settings, sessions, audit log)
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE sessions (
			id           TEXT PRIMARY KEY,
			created_at   INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL,
			expires_at   INTEGER NOT NULL,
			ip           TEXT NOT NULL DEFAULT '',
			user_agent   TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE audit_log (
			id     INTEGER PRIMARY KEY AUTOINCREMENT,
			at     INTEGER NOT NULL,
			ip     TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			ok     INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX audit_at ON audit_log (at)`,
	},
	{ // 4: monitoring and alerts
		`CREATE TABLE alerts (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			rule             TEXT NOT NULL,
			subject          TEXT NOT NULL DEFAULT '',
			severity         TEXT NOT NULL,
			status           TEXT NOT NULL,
			title            TEXT NOT NULL DEFAULT '',
			message          TEXT NOT NULL DEFAULT '',
			started_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL,
			resolved_at      INTEGER NOT NULL DEFAULT 0,
			last_notified_at INTEGER NOT NULL DEFAULT 0,
			notifications    INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE UNIQUE INDEX alerts_firing ON alerts (rule, subject) WHERE status = 'firing'`,
		`CREATE INDEX alerts_started ON alerts (started_at)`,
		`CREATE TABLE alert_deliveries (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			at           INTEGER NOT NULL,
			alert_id     INTEGER NOT NULL DEFAULT 0,
			channel_id   TEXT NOT NULL,
			channel_name TEXT NOT NULL DEFAULT '',
			kind         TEXT NOT NULL,
			title        TEXT NOT NULL DEFAULT '',
			ok           INTEGER NOT NULL,
			error        TEXT NOT NULL DEFAULT '',
			attempts     INTEGER NOT NULL DEFAULT 1
		)`,
	},
	{ // 5: per-mirror origin authentication (token in the request path)
		`ALTER TABLE mirrors ADD COLUMN origin_auth TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mirrors ADD COLUMN origin_auth_secret TEXT NOT NULL DEFAULT ''`,
	},
	{ // 6: the client that last requested a queued file
		`ALTER TABLE jobs ADD COLUMN client_ip TEXT NOT NULL DEFAULT ''`,
	},
	{ // 7: hand-edited nginx configuration of a mirror
		`ALTER TABLE mirrors ADD COLUMN nginx_conf TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mirrors ADD COLUMN nginx_conf_base TEXT NOT NULL DEFAULT ''`,
	},
	{ // 8: further servers with a copy of this one
		`CREATE TABLE nodes (
			id           TEXT PRIMARY KEY,
			name         TEXT NOT NULL,
			ip           TEXT NOT NULL UNIQUE,
			port         INTEGER NOT NULL,
			state        TEXT NOT NULL,
			options      TEXT NOT NULL DEFAULT '{}',
			host_key     TEXT NOT NULL DEFAULT '',
			error        TEXT NOT NULL DEFAULT '',
			status       TEXT NOT NULL DEFAULT '',
			created_at   INTEGER NOT NULL,
			updated_at   INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL DEFAULT 0
		)`,
	},
	{ // 9: files gone on the origin are deleted now; ask again for those kept so far
		`UPDATE files SET next_check_at = CAST(strftime('%s', 'now') AS INTEGER)
			WHERE next_check_at > 0 AND check_error LIKE 'HTTP 4% on origin; local copy kept'`,
	},
	{ // 10: files an admin keeps as they are
		`ALTER TABLE files ADD COLUMN locked_at INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX files_locked ON files (mirror_id, path) WHERE locked_at > 0`,
	},
	{ // 11: files an admin edited
		`ALTER TABLE files ADD COLUMN edited_at INTEGER NOT NULL DEFAULT 0`,
	},
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&cur); err != nil {
		return err
	}
	for v := cur; v < len(migrations); v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, stmt := range migrations[v] {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration %d: %w", v+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			v+1, time.Now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

func ptrUnix(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := time.Unix(v, 0).UTC()
	return &t
}

// ---------------------------------------------------------------- mirrors

const mirrorCols = `id, domains, origin, root, enabled, max_concurrency, max_file_size, tls_cert, tls_key,
	created_at, updated_at, revalidate_after, max_disk_bytes, max_bandwidth, rules, origin_auth, origin_auth_secret,
	nginx_conf, nginx_conf_base`

type scanner interface{ Scan(...any) error }

func scanMirror(sc scanner) (model.Mirror, error) {
	var m model.Mirror
	var domains, rules, auth string
	var created, updated, revalidate int64
	err := sc.Scan(&m.ID, &domains, &m.Origin, &m.Root, &m.Enabled, &m.MaxConcurrency, &m.MaxFileSize,
		&m.TLSCert, &m.TLSKey, &created, &updated, &revalidate, &m.MaxDiskBytes, &m.MaxBandwidth, &rules,
		&auth, &m.OriginAuthSecret, &m.NginxConf, &m.NginxConfBase)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal([]byte(domains), &m.Domains); err != nil {
		return m, fmt.Errorf("mirror %s: bad domains column: %w", m.ID, err)
	}
	if err := json.Unmarshal([]byte(rules), &m.Rules); err != nil {
		return m, fmt.Errorf("mirror %s: bad rules column: %w", m.ID, err)
	}
	if auth != "" {
		m.OriginAuth = &model.OriginAuth{}
		if err := json.Unmarshal([]byte(auth), m.OriginAuth); err != nil {
			return m, fmt.Errorf("mirror %s: bad origin_auth column: %w", m.ID, err)
		}
		m.OriginAuth.HasSecret = m.OriginAuthSecret != ""
	}
	m.RevalidateAfter = model.Duration(time.Duration(revalidate) * time.Second)
	m.CreatedAt, m.UpdatedAt = fromUnix(created), fromUnix(updated)
	m.CustomNginx = m.NginxConf != ""
	return m, nil
}

// marshalAuth renders the origin_auth column (without the secret, which lives
// in its own column).
func marshalAuth(a *model.OriginAuth) string {
	if a == nil {
		return ""
	}
	b, _ := json.Marshal(model.OriginAuth{TokenPrefixes: a.TokenPrefixes, TokenSegment: a.TokenSegment, PublicPrefixes: a.PublicPrefixes, Command: a.Command})
	return string(b)
}

func (s *Store) ListMirrors(ctx context.Context) ([]model.Mirror, error) {
	checks, err := s.CheckRules(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+mirrorCols+` FROM mirrors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Mirror
	for rows.Next() {
		m, err := scanMirror(rows)
		if err != nil {
			return nil, err
		}
		m.CheckRules = checks
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetMirror(ctx context.Context, id string) (model.Mirror, error) {
	checks, err := s.CheckRules(ctx)
	if err != nil {
		return model.Mirror{}, err
	}
	m, err := scanMirror(s.db.QueryRowContext(ctx, `SELECT `+mirrorCols+` FROM mirrors WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.CheckRules = checks
	return m, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Store) CreateMirror(ctx context.Context, m *model.Mirror) error {
	return createMirror(ctx, s.db, m)
}

func createMirror(ctx context.Context, db execer, m *model.Mirror) error {
	now := time.Now().UTC().Truncate(time.Second)
	m.CreatedAt, m.UpdatedAt = now, now
	domains, _ := json.Marshal(m.Domains)
	rules, _ := json.Marshal(m.Rules)
	_, err := db.ExecContext(ctx, `INSERT INTO mirrors (`+mirrorCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, string(domains), m.Origin, m.Root, m.Enabled, m.MaxConcurrency, m.MaxFileSize,
		m.TLSCert, m.TLSKey, now.Unix(), now.Unix(), int64(m.RevalidateAfter.D()/time.Second),
		m.MaxDiskBytes, m.MaxBandwidth, string(rules), marshalAuth(m.OriginAuth), m.OriginAuthSecret,
		m.NginxConf, m.NginxConfBase)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateMirror(ctx context.Context, m *model.Mirror) error {
	return updateMirror(ctx, s.db, m)
}

func updateMirror(ctx context.Context, db execer, m *model.Mirror) error {
	m.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	domains, _ := json.Marshal(m.Domains)
	rules, _ := json.Marshal(m.Rules)
	res, err := db.ExecContext(ctx, `UPDATE mirrors SET domains=?, origin=?, root=?, enabled=?,
		max_concurrency=?, max_file_size=?, tls_cert=?, tls_key=?, updated_at=?, revalidate_after=?,
		max_disk_bytes=?, max_bandwidth=?, rules=?, origin_auth=?, origin_auth_secret=?,
		nginx_conf=?, nginx_conf_base=? WHERE id=?`,
		string(domains), m.Origin, m.Root, m.Enabled, m.MaxConcurrency, m.MaxFileSize,
		m.TLSCert, m.TLSKey, m.UpdatedAt.Unix(), int64(m.RevalidateAfter.D()/time.Second),
		m.MaxDiskBytes, m.MaxBandwidth, string(rules), marshalAuth(m.OriginAuth), m.OriginAuthSecret,
		m.NginxConf, m.NginxConfBase, m.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceMirrors makes list the complete set of mirrors. Mirrors that stay
// keep their files, jobs and statistics.
func (s *Store) ReplaceMirrors(ctx context.Context, list []model.Mirror) error {
	have, err := s.ListMirrors(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	gone := map[string]bool{}
	for _, m := range have {
		gone[m.ID] = true
	}
	for i := range list {
		if gone[list[i].ID] {
			err = updateMirror(ctx, tx, &list[i])
		} else {
			err = createMirror(ctx, tx, &list[i])
		}
		if err != nil {
			return err
		}
		delete(gone, list[i].ID)
	}
	for id := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mirrors WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteMirror(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mirrors WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------- jobs

const jobCols = `id, mirror_id, path, status, reason, attempts, next_attempt_at, last_error, http_status,
	bytes_total, bytes_done, miss_count, created_at, updated_at, started_at, finished_at, client_ip`

func scanJob(sc scanner) (model.Job, error) {
	var j model.Job
	var status string
	var next, created, updated, started, finished int64
	err := sc.Scan(&j.ID, &j.MirrorID, &j.Path, &status, &j.Reason, &j.Attempts, &next, &j.LastError,
		&j.HTTPStatus, &j.BytesTotal, &j.BytesDone, &j.MissCount, &created, &updated, &started, &finished, &j.ClientIP)
	j.Status = model.JobStatus(status)
	j.NextAttemptAt = ptrUnix(next)
	j.CreatedAt, j.UpdatedAt = fromUnix(created), fromUnix(updated)
	j.StartedAt, j.FinishedAt = ptrUnix(started), ptrUnix(finished)
	return j, err
}

type EnqueueOutcome string

const (
	OutcomeCreated       EnqueueOutcome = "created"
	OutcomeRequeued      EnqueueOutcome = "requeued"
	OutcomeAlreadyQueued EnqueueOutcome = "already_queued"
	OutcomeSuppressed    EnqueueOutcome = "suppressed" // failed recently (negative cache)
	OutcomeExists        EnqueueOutcome = "exists"     // file already on disk
	OutcomeExcluded      EnqueueOutcome = "excluded"   // a no_store rule matches
)

// Enqueue records a request for (mirror, path). There is at most one job row
// per file, so concurrent misses for the same file collapse into one download.
// clientIP (may be empty) is the requester; the row keeps the latest one.
func (s *Store) Enqueue(ctx context.Context, mirrorID, path, reason string, now time.Time,
	negativeTTL time.Duration, force bool, clientIP string) (EnqueueOutcome, int64, error) {

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	var id, finished int64
	var status string
	err = tx.QueryRowContext(ctx, `SELECT id, status, finished_at FROM jobs WHERE mirror_id=? AND path=?`,
		mirrorID, path).Scan(&id, &status, &finished)
	ts := now.Unix()
	var outcome EnqueueOutcome
	misses := 0 // miss_count only counts real misses, not manual/refresh requests
	if reason == "miss" {
		misses = 1
	}

	switch {
	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx, `INSERT INTO jobs (mirror_id, path, status, reason, next_attempt_at,
			miss_count, created_at, updated_at, client_ip) VALUES (?,?,?,?,?,?,?,?,?)`,
			mirrorID, path, model.JobQueued, reason, ts, misses, ts, ts, clientIP)
		if err != nil {
			return "", 0, err
		}
		id, _ = res.LastInsertId()
		outcome = OutcomeCreated
	case err != nil:
		return "", 0, err
	default:
		requeue := false
		switch model.JobStatus(status) {
		case model.JobQueued, model.JobRunning:
			outcome = OutcomeAlreadyQueued
		case model.JobDone:
			// The caller saw the file missing on disk: fetch it again.
			requeue = true
		case model.JobFailed:
			requeue = force || now.Sub(time.Unix(finished, 0)) >= negativeTTL
			if !requeue {
				outcome = OutcomeSuppressed
			}
		}
		if requeue {
			_, err = tx.ExecContext(ctx, `UPDATE jobs SET status=?, reason=?, attempts=0, next_attempt_at=?,
				last_error='', http_status=0, bytes_total=-1, bytes_done=0, miss_count=miss_count+?,
				started_at=0, finished_at=0, updated_at=?, client_ip=? WHERE id=?`, model.JobQueued, reason, ts, misses, ts, clientIP, id)
			outcome = OutcomeRequeued
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE jobs SET miss_count=miss_count+?, updated_at=?,
				client_ip=CASE WHEN ?='' THEN client_ip ELSE ? END WHERE id=?`, misses, ts, clientIP, clientIP, id)
		}
		if err != nil {
			return "", 0, err
		}
	}
	return outcome, id, tx.Commit()
}

// ClaimNext atomically moves the next due job to running. Jobs of mirrors in
// exclude (at their concurrency limit) and of disabled mirrors are skipped.
func (s *Store) ClaimNext(ctx context.Context, now time.Time, exclude []string) (*model.Job, error) {
	args := []any{now.Unix(), now.Unix(), model.JobRunning, model.JobQueued, now.Unix()}
	notIn := ""
	if len(exclude) > 0 {
		notIn = ` AND j.mirror_id NOT IN (?` + strings.Repeat(",?", len(exclude)-1) + `)`
		for _, e := range exclude {
			args = append(args, e)
		}
	}
	row := s.db.QueryRowContext(ctx, `UPDATE jobs SET started_at=?, updated_at=?, status=?, attempts=attempts+1
		WHERE id = (SELECT j.id FROM jobs j JOIN mirrors m ON m.id = j.mirror_id
			WHERE j.status=? AND j.next_attempt_at<=? AND m.enabled=1`+notIn+`
			ORDER BY j.next_attempt_at, j.id LIMIT 1)
		RETURNING `+jobCols, args...)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// ResetRunning re-queues jobs left running by a crash or restart.
func (s *Store) ResetRunning(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, updated_at=? WHERE status=?`,
		model.JobQueued, time.Now().Unix(), model.JobRunning)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RequeueInterrupted puts a job cancelled by shutdown back in the queue
// without counting the attempt.
func (s *Store) RequeueInterrupted(ctx context.Context, id, done, total int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, attempts=MAX(attempts-1, 0), bytes_done=?,
		bytes_total=?, updated_at=? WHERE id=? AND status=?`,
		model.JobQueued, done, total, time.Now().Unix(), id, model.JobRunning)
	return err
}

func (s *Store) UpdateProgress(ctx context.Context, id, done, total int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET bytes_done=?, bytes_total=? WHERE id=? AND status=?`,
		done, total, id, model.JobRunning)
	return err
}

func (s *Store) MarkRetry(ctx context.Context, id int64, msg string, httpStatus int, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, last_error=?, http_status=?, next_attempt_at=?,
		updated_at=? WHERE id=?`, model.JobQueued, msg, httpStatus, next.Unix(), time.Now().Unix(), id)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, id int64, msg string, httpStatus int) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, last_error=?, http_status=?, finished_at=?,
		updated_at=? WHERE id=?`, model.JobFailed, msg, httpStatus, now, now, id)
	return err
}

type FileMeta struct {
	Size         int64
	ETag         string
	LastModified time.Time
	ContentType  string
	SHA256       string
	NextCheck    time.Time // zero = never revalidate
}

func (s *Store) MarkDone(ctx context.Context, job model.Job, meta FileMeta) error {
	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status=?, last_error='', http_status=0, bytes_done=?,
		bytes_total=?, finished_at=?, updated_at=? WHERE id=?`,
		model.JobDone, meta.Size, meta.Size, now, now, job.ID); err != nil {
		return err
	}
	if err := putFile(ctx, tx, job.MirrorID, job.Path, meta, now); err != nil {
		return err
	}
	return tx.Commit()
}

func putFile(ctx context.Context, db execer, mirrorID, path string, meta FileMeta, now int64) error {
	_, err := db.ExecContext(ctx, `INSERT INTO files (mirror_id, path, size, etag, last_modified,
		content_type, sha256, fetched_at, last_access_at, checked_at, next_check_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (mirror_id, path) DO UPDATE SET size=excluded.size, etag=excluded.etag,
		last_modified=excluded.last_modified, content_type=excluded.content_type,
		sha256=excluded.sha256, fetched_at=excluded.fetched_at, checked_at=excluded.checked_at,
		next_check_at=excluded.next_check_at, check_error='',
		edited_at=CASE excluded.sha256 WHEN '' THEN edited_at ELSE 0 END`, // no sum: found on disk, not downloaded
		mirrorID, path, meta.Size, meta.ETag, unix(meta.LastModified), meta.ContentType,
		meta.SHA256, now, now, now, unix(meta.NextCheck))
	return err
}

// PutFile records a file that was put in place without a download job.
func (s *Store) PutFile(ctx context.Context, mirrorID, path string, meta FileMeta) error {
	return putFile(ctx, s.db, mirrorID, path, meta, time.Now().Unix())
}

// AddMisses adds n to the miss counter of a job (burst-filtered misses).
func (s *Store) AddMisses(ctx context.Context, mirrorID, path string, n int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET miss_count=miss_count+? WHERE mirror_id=? AND path=?`, n, mirrorID, path)
	return err
}

// RetryJob re-queues a failed (or done) job on admin request.
func (s *Store) RetryJob(ctx context.Context, id int64) error {
	now := time.Now().Unix()
	// An automatic refresh becomes one the admin asked for.
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, reason=CASE reason WHEN 'refresh' THEN 'update' ELSE reason END, attempts=0, next_attempt_at=?, last_error='',
		http_status=0, started_at=0, finished_at=0, updated_at=? WHERE id=? AND status IN (?, ?)`,
		model.JobQueued, now, now, id, model.JobFailed, model.JobDone)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if s.db.QueryRowContext(ctx, `SELECT 1 FROM jobs WHERE id=?`, id).Scan(&exists) != nil {
			return ErrNotFound
		}
		return ErrConflict
	}
	return nil
}

// RemoveJob forgets a failed job. The next request for its file starts over.
func (s *Store) RemoveJob(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=? AND status=?`, id, model.JobFailed)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.JobByID(ctx, id); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

// DropJob forgets a job that must not run any more, whatever its state.
func (s *Store) DropJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, id)
	return err
}

type JobFilter struct {
	MirrorID string
	Status   model.JobStatus
	Search   string
	Limit    int
	Offset   int
}

func (s *Store) ListJobs(ctx context.Context, f JobFilter) ([]model.Job, int, error) {
	var where []string
	var args []any
	if f.MirrorID != "" {
		where = append(where, "mirror_id = ?")
		args = append(args, f.MirrorID)
	}
	if f.Status != "" {
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	if f.Search != "" {
		where = append(where, "(instr(path, ?) > 0 OR client_ip = ?)")
		args = append(args, f.Search, f.Search)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs`+cond+
		` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, max(f.Offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, j)
	}
	return out, total, rows.Err()
}

// MirrorStats aggregates the queue and stored files of one mirror.
type MirrorStats struct {
	Jobs       map[model.JobStatus]int `json:"jobs"`
	Files      int64                   `json:"files"`
	FilesBytes int64                   `json:"files_bytes"`
	Misses     int64                   `json:"misses"`
}

func (s *Store) Stats(ctx context.Context) (map[string]*MirrorStats, error) {
	out := map[string]*MirrorStats{}
	get := func(id string) *MirrorStats {
		if out[id] == nil {
			out[id] = &MirrorStats{Jobs: map[model.JobStatus]int{}}
		}
		return out[id]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT mirror_id, status, COUNT(*), SUM(miss_count) FROM jobs GROUP BY 1, 2`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, status string
		var n int
		var misses int64
		if err := rows.Scan(&id, &status, &n, &misses); err != nil {
			rows.Close()
			return nil, err
		}
		st := get(id)
		st.Jobs[model.JobStatus(status)] = n
		st.Misses += misses
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT mirror_id, COUNT(*), COALESCE(SUM(size), 0) FROM files GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n, size int64
		if err := rows.Scan(&id, &n, &size); err != nil {
			return nil, err
		}
		st := get(id)
		st.Files, st.FilesBytes = n, size
	}
	return out, rows.Err()
}

// Backup writes a consistent copy of the database to path (VACUUM INTO). The
// file must not exist yet.
func (s *Store) Backup(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}

// Check runs SQLite's integrity check and returns its findings ("ok" when
// the database is sound).
func (s *Store) Check(ctx context.Context) (string, error) {
	rows, err := s.db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), rows.Err()
}
