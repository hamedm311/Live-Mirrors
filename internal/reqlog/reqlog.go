// Package reqlog keeps the request log of all mirrors: who asked for what, and
// whether it was served from local disk (HIT) or from the origin (MISS).
//
// It lives in its own SQLite file: the log is large, disposable and written
// all the time, so it must not grow the main database (and its daily backups)
// or compete with the download queue for its single connection.
package reqlog

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Entry is one served request.
type Entry struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	MirrorID   string    `json:"mirror_id"`
	IP         string    `json:"ip"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	Hit        bool      `json:"hit"` // true: from local disk, false: from the origin
	Bytes      int64     `json:"bytes"`
	DurationMS int64     `json:"duration_ms"`
}

const (
	flushEvery = time.Second
	pruneEvery = 10 * time.Minute
	pruneBatch = 5000
	// maxPending bounds memory if the disk can not keep up.
	maxPending = 100000
	maxPath    = 2048
)

const schema = `
CREATE TABLE IF NOT EXISTS requests (
	id     INTEGER PRIMARY KEY,
	at     INTEGER NOT NULL,
	mirror TEXT NOT NULL,
	ip     TEXT NOT NULL,
	method TEXT NOT NULL,
	path   TEXT NOT NULL,
	status INTEGER NOT NULL,
	hit    INTEGER NOT NULL,
	bytes  INTEGER NOT NULL,
	ms     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_ip ON requests (ip);
CREATE INDEX IF NOT EXISTS requests_mirror ON requests (mirror);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL);`

// Log is the request log. Add never blocks on the disk.
type Log struct {
	db        *sql.DB
	log       *slog.Logger
	retention time.Duration
	maxRows   int64

	mu      sync.Mutex
	pending []Entry
	dropped int64

	writeMu sync.Mutex
	nextID  int64
}

// Open opens (or creates) the log. Entries older than retention, and the
// oldest ones beyond maxRows, are removed by Run.
func Open(ctx context.Context, path string, retention time.Duration, maxRows int64, log *slog.Logger) (*Log, error) {
	db, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4) // WAL: a slow search must not hold up the writer
	l := &Log{db: db, log: log, retention: retention, maxRows: maxRows}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// Live entries have positive ids, imported history negative ones (Import).
	if err := db.QueryRowContext(ctx, `SELECT MAX(COALESCE(MAX(id), 0), 0) + 1 FROM requests`).Scan(&l.nextID); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO meta (key, value) VALUES ('live_since', ?)`,
		time.Now().UnixMilli()); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0o640)
	return l, nil
}

func (l *Log) Close() error { return l.db.Close() }

// Add queues an entry; it becomes visible within flushEvery.
func (l *Log) Add(e Entry) {
	e = clean(e)
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) >= maxPending {
		l.dropped++
		return
	}
	l.pending = append(l.pending, e)
}

func clean(e Entry) Entry {
	e.IP = NormalizeIP(e.IP)
	e.Path = StripTokens(e.Path)
	if len(e.Path) > maxPath {
		e.Path = e.Path[:maxPath]
	}
	e.Path = strings.ToValidUTF8(e.Path, "?")
	if len(e.Method) > 16 {
		e.Method = e.Method[:16]
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	return e
}

// NormalizeIP returns the canonical text of an address, or "" if it is none.
func NormalizeIP(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return a.Unmap().String()
}

// JWT parts are base64url of `{"...`, hence "eyJ". A badly pasted token with a
// damaged header still carries its payload and signature, so any segment with
// "eyJ<payload>.<signature>" goes. File names such as "a.tar.gz" also have
// three dot-separated parts and must be left alone.
var jwtSegment = regexp.MustCompile(`/[A-Za-z0-9_.-]*eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}[A-Za-z0-9_.-]*`)

// StripTokens removes access tokens carried as a path segment: client
// credentials must not end up in the log.
func StripTokens(p string) string {
	if !strings.Contains(p, "eyJ") {
		return p
	}
	if p = jwtSegment.ReplaceAllString(p, ""); p == "" {
		return "/"
	}
	return p
}

// Run writes queued entries and prunes old ones until ctx is cancelled.
func (l *Log) Run(ctx context.Context) {
	flush, prune := time.NewTicker(flushEvery), time.NewTicker(pruneEvery)
	defer flush.Stop()
	defer prune.Stop()
	l.prune(ctx)
	for {
		select {
		case <-ctx.Done():
			l.Flush(context.WithoutCancel(ctx))
			return
		case <-flush.C:
			l.Flush(ctx)
		case <-prune.C:
			l.prune(ctx)
		}
	}
}

// Flush writes the queued entries now.
func (l *Log) Flush(ctx context.Context) {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	l.mu.Lock()
	batch, dropped := l.pending, l.dropped
	l.pending, l.dropped = nil, 0
	l.mu.Unlock()
	if dropped > 0 {
		l.log.Warn("request log: entries dropped, the disk is too slow", "count", dropped)
	}
	if len(batch) == 0 {
		return
	}
	for i := range batch {
		batch[i].ID = l.nextID + int64(i)
	}
	if err := l.insert(ctx, batch); err != nil {
		l.log.Warn("request log: entries lost", "count", len(batch), "err", err)
		return
	}
	l.nextID += int64(len(batch))
}

func (l *Log) insert(ctx context.Context, batch []Entry) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertTx(ctx, tx, batch); err != nil {
		return err
	}
	return tx.Commit()
}

func insertTx(ctx context.Context, tx *sql.Tx, batch []Entry) error {
	st, err := tx.PrepareContext(ctx, `INSERT INTO requests
		(id, at, mirror, ip, method, path, status, hit, bytes, ms) VALUES (?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, e := range batch {
		if _, err := st.ExecContext(ctx, e.ID, e.At.UnixMilli(), e.MirrorID, e.IP, e.Method, e.Path,
			e.Status, e.Hit, e.Bytes, e.DurationMS); err != nil {
			return err
		}
	}
	return nil
}

// prune removes expired entries. Ids follow time, so the oldest rows are
// always at the start of the primary key and no index on the time is needed.
func (l *Log) prune(ctx context.Context) {
	del := func(cond string, arg int64) {
		for ctx.Err() == nil {
			l.writeMu.Lock()
			res, err := l.db.ExecContext(ctx, `DELETE FROM requests WHERE id IN
				(SELECT id FROM requests ORDER BY id LIMIT ?) AND `+cond, pruneBatch, arg)
			l.writeMu.Unlock()
			if err != nil {
				if ctx.Err() == nil {
					l.log.Warn("request log: prune", "err", err)
				}
				return
			}
			if n, _ := res.RowsAffected(); n < pruneBatch {
				return
			}
		}
	}
	if l.retention > 0 {
		del("at < ?", time.Now().Add(-l.retention).UnixMilli())
	}
	if l.maxRows > 0 {
		var newest int64
		if err := l.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM requests`).Scan(&newest); err == nil {
			del("id <= ?", newest-l.maxRows)
		}
	}
}

// Filter selects entries. IP is a full address, or the beginning of one.
type Filter struct {
	IP       string
	MirrorID string
	Source   string // "", "hit" or "miss"
	Search   string // part of the path
	// StatusMin and StatusMax bound the HTTP status, inclusive (0 = no bound).
	StatusMin, StatusMax int
	Before               *int64 // older than this id (paging)
	After                *int64 // newer than this id (live updates)
	Limit                int
}

func (f Filter) where() (string, []any) {
	var w []string
	var args []any
	add := func(c string, a ...any) { w, args = append(w, c), append(args, a...) }
	if ip := strings.ToLower(strings.TrimSpace(f.IP)); ip != "" {
		if full := NormalizeIP(ip); full != "" {
			add("ip = ?", full)
		} else {
			add("ip >= ? AND ip < ?", ip, ip+"\x7f")
		}
	}
	if f.MirrorID != "" && len(w) > 0 && NormalizeIP(f.IP) != "" {
		add("+mirror = ?", f.MirrorID) // "+": search by the far more selective IP
	} else if f.MirrorID != "" {
		add("mirror = ?", f.MirrorID)
	}
	switch f.Source {
	case "hit":
		add("hit = 1")
	case "miss":
		add("hit = 0")
	}
	if f.StatusMin > 0 {
		add("status >= ?", f.StatusMin)
	}
	if f.StatusMax > 0 {
		add("status <= ?", f.StatusMax)
	}
	if f.Search != "" {
		add("instr(path, ?) > 0", f.Search)
	}
	if len(w) == 0 {
		return "1", nil
	}
	return strings.Join(w, " AND "), args
}

// ParseStatus reads a status filter: a code ("404"), a class ("4xx"), "ok"
// (below 400) or "error" (400 and above). "" means any status.
func ParseStatus(s string) (lo, hi int, err error) {
	switch s {
	case "":
		return 0, 0, nil
	case "ok":
		return 100, 399, nil
	case "error":
		return 400, 599, nil
	}
	if len(s) == 3 && s[0] >= '1' && s[0] <= '5' {
		if s[1:] == "xx" {
			lo = int(s[0]-'0') * 100
			return lo, lo + 99, nil
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n, n, nil
		}
	}
	return 0, 0, fmt.Errorf("unknown status %q (use 404, 4xx, ok or error)", s)
}

// Page is a list of entries, newest first.
type Page struct {
	Entries []Entry `json:"entries"`
	// Cursor is the newest id the query looked at: the next After.
	Cursor int64 `json:"cursor"`
	// More reports that Limit cut the list short.
	More bool `json:"more"`
}

func (l *Log) List(ctx context.Context, f Filter) (Page, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	p := Page{Entries: []Entry{}}
	if err := l.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM requests`).Scan(&p.Cursor); err != nil {
		return p, err
	}
	cond, args := f.where()
	cond += " AND id <= ?"
	args = append(args, p.Cursor)
	if f.Before != nil {
		cond += " AND id < ?"
		args = append(args, *f.Before)
	}
	if f.After != nil {
		cond += " AND id > ?"
		args = append(args, *f.After)
	}
	rows, err := l.db.QueryContext(ctx, `SELECT id, at, mirror, ip, method, path, status, hit, bytes, ms
		FROM requests WHERE `+cond+` ORDER BY id DESC LIMIT ?`, append(args, f.Limit+1)...)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.MirrorID, &e.IP, &e.Method, &e.Path, &e.Status, &e.Hit, &e.Bytes, &e.DurationMS); err != nil {
			return p, err
		}
		e.At = time.UnixMilli(at).UTC()
		p.Entries = append(p.Entries, e)
	}
	if len(p.Entries) > f.Limit {
		p.Entries, p.More = p.Entries[:f.Limit], true
	}
	return p, rows.Err()
}

// Summary adds up everything a filter matches (Before, After and Limit are
// ignored).
type Summary struct {
	Hits      int64 `json:"hits"`
	Misses    int64 `json:"misses"`
	HitBytes  int64 `json:"hit_bytes"`
	MissBytes int64 `json:"miss_bytes"`
}

func (l *Log) Summary(ctx context.Context, f Filter) (Summary, error) {
	var s Summary
	cond, args := f.where()
	err := l.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(hit), 0), COALESCE(SUM(1 - hit), 0),
		COALESCE(SUM(hit * bytes), 0), COALESCE(SUM((1 - hit) * bytes), 0) FROM requests WHERE `+cond, args...).
		Scan(&s.Hits, &s.Misses, &s.HitBytes, &s.MissBytes)
	return s, err
}
