package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"livemirror/internal/model"
)

// FileRecord is a stored file of a mirror.
type FileRecord struct {
	MirrorID     string     `json:"mirror_id"`
	Path         string     `json:"path"`
	Size         int64      `json:"size"`
	ETag         string     `json:"etag,omitempty"`
	LastModified *time.Time `json:"last_modified,omitempty"`
	ContentType  string     `json:"content_type,omitempty"`
	SHA256       string     `json:"sha256,omitempty"`
	FetchedAt    time.Time  `json:"fetched_at"`
	LastAccessAt *time.Time `json:"last_access_at,omitempty"`
	Hits         int64      `json:"hits"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	NextCheckAt  *time.Time `json:"next_check_at,omitempty"`
	CheckError   string     `json:"check_error,omitempty"`
	// LockedAt is set while an admin keeps this version: nothing automatic
	// checks, replaces or deletes the file, so there is no next check either.
	LockedAt *time.Time `json:"locked_at,omitempty"`
	// EditedAt is set while the content is an admin's edit instead of what
	// the origin delivered.
	EditedAt *time.Time `json:"edited_at,omitempty"`
}

const fileCols = `mirror_id, path, size, etag, last_modified, content_type, sha256, fetched_at,
	last_access_at, hits, checked_at, next_check_at, check_error, locked_at, edited_at`

// lruExpr must match the files_lru index expression.
const lruExpr = `MAX(last_access_at, fetched_at)`

func scanFile(sc scanner) (FileRecord, error) {
	var f FileRecord
	var lm, fetched, access, checked, next, locked, edited int64
	err := sc.Scan(&f.MirrorID, &f.Path, &f.Size, &f.ETag, &lm, &f.ContentType, &f.SHA256, &fetched,
		&access, &f.Hits, &checked, &next, &f.CheckError, &locked, &edited)
	f.LastModified, f.FetchedAt, f.LastAccessAt = ptrUnix(lm), fromUnix(fetched), ptrUnix(access)
	f.CheckedAt, f.LockedAt, f.EditedAt = ptrUnix(checked), ptrUnix(locked), ptrUnix(edited)
	if locked == 0 {
		f.NextCheckAt = ptrUnix(next)
	}
	return f, err
}

func (s *Store) GetFile(ctx context.Context, mirrorID, path string) (FileRecord, error) {
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileCols+` FROM files WHERE mirror_id=? AND path=?`, mirrorID, path))
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

type FileFilter struct {
	MirrorID string
	// Dir ("/a/b/") keeps only files in that directory and below it.
	Dir    string
	Search string
	Locked bool // only locked files
	// Sort is a key of fileSorts; Order (asc, desc) overrides its direction.
	Sort   string
	Order  string
	Limit  int
	Offset int
}

type fileSort struct {
	expr string
	desc bool
}

var fileSorts = map[string]fileSort{
	"recent": {"fetched_at", true},
	"access": {"last_access_at", true},
	"lru":    {lruExpr, false},
	"size":   {"size", true},
	"hits":   {"hits", true},
	"check":  {"next_check_at", false},
	"path":   {"path", false},
}

// resolveSort returns the sort for a key and whether it runs descending.
func resolveSort(sort, order, def string) (string, fileSort) {
	fs, ok := fileSorts[sort]
	if !ok {
		sort, fs = def, fileSorts[def]
	}
	if order == "asc" || order == "desc" {
		fs.desc = order == "desc"
	}
	return sort, fs
}

func (fs fileSort) sql() string {
	out := fs.expr
	if fs.desc {
		out += " DESC"
	}
	if fs.expr == "next_check_at" { // never checked: always last
		out = "(next_check_at = 0 OR locked_at > 0), " + out
	}
	if fs.expr != "path" {
		out += ", path"
	}
	return out
}

// dirRange returns the bounds of the paths below dir, which ends in "/".
// '0' is the byte after '/', so the primary key index answers the range.
func dirRange(dir string) (from, to string) {
	return dir, dir[:len(dir)-1] + "0"
}

func (s *Store) ListFiles(ctx context.Context, f FileFilter) ([]FileRecord, int, error) {
	var where []string
	var args []any
	if f.MirrorID != "" {
		where = append(where, "mirror_id = ?")
		args = append(args, f.MirrorID)
	}
	if f.Dir != "" && f.Dir != "/" {
		from, to := dirRange(f.Dir)
		where = append(where, "path >= ? AND path < ?")
		args = append(args, from, to)
	}
	if f.Search != "" {
		where = append(where, "instr(path, ?) > 0")
		args = append(args, f.Search)
	}
	if f.Locked {
		where = append(where, "locked_at > 0")
	}
	_, order := resolveSort(f.Sort, f.Order, "recent")
	return s.queryFiles(ctx, where, args, order, f.Limit, f.Offset)
}

func (s *Store) queryFiles(ctx context.Context, where []string, args []any, order fileSort, limit, offset int) ([]FileRecord, int, error) {
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM files`+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileCols+` FROM files`+cond+` ORDER BY `+order.sql()+
		` LIMIT ? OFFSET ?`, append(args, limit, max(offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []FileRecord{}
	for rows.Next() {
		r, err := scanFile(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// Folder sums up every stored file below one directory.
type Folder struct {
	Name         string     `json:"name"`
	Path         string     `json:"path"`
	Files        int64      `json:"files"`
	Bytes        int64      `json:"bytes"`
	Hits         int64      `json:"hits"`
	LastAccessAt *time.Time `json:"last_access_at,omitempty"`
	FetchedAt    time.Time  `json:"fetched_at"`
}

// DirListing is one page of a directory: its folders first, then its files.
type DirListing struct {
	Dir         string       `json:"dir"`
	Folders     []Folder     `json:"folders"`
	Files       []FileRecord `json:"files"`
	FolderCount int          `json:"folder_count"`
	FileCount   int          `json:"file_count"`
	// TreeFiles and TreeBytes include everything in the subfolders.
	TreeFiles int64 `json:"tree_files"`
	TreeBytes int64 `json:"tree_bytes"`
}

// ListDir lists one directory of a mirror. Limit and Offset run over the
// folders and files together; Search is ignored.
func (s *Store) ListDir(ctx context.Context, f FileFilter) (DirListing, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	f.Offset = max(f.Offset, 0)
	out := DirListing{Dir: f.Dir, Folders: []Folder{}, Files: []FileRecord{}}
	key, order := resolveSort(f.Sort, f.Order, "path")
	from, to := dirRange(f.Dir)

	// name is the first segment after dir, or "" for a file directly in it.
	rows, err := s.db.QueryContext(ctx, `SELECT substr(rest, 1, max(instr(rest, '/') - 1, 0)) AS name,
			COUNT(*), SUM(size), SUM(hits), MAX(last_access_at), MAX(fetched_at)
		FROM (SELECT substr(path, length(?) + 1) AS rest, size, hits, last_access_at, fetched_at
			FROM files WHERE mirror_id = ? AND path >= ? AND path < ?)
		GROUP BY name ORDER BY name`, f.Dir, f.MirrorID, from, to)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var folders []Folder
	for rows.Next() {
		var d Folder
		var access, fetched int64
		if err := rows.Scan(&d.Name, &d.Files, &d.Bytes, &d.Hits, &access, &fetched); err != nil {
			return out, err
		}
		out.TreeFiles += d.Files
		out.TreeBytes += d.Bytes
		if d.Name == "" {
			continue
		}
		d.Path, d.LastAccessAt, d.FetchedAt = f.Dir+d.Name+"/", ptrUnix(access), fromUnix(fetched)
		folders = append(folders, d)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	sortFolders(folders, key, order.desc)
	out.FolderCount = len(folders)
	if f.Offset < len(folders) {
		out.Folders = folders[f.Offset:min(f.Offset+f.Limit, len(folders))]
	}

	// Always asked, even for a page full of folders: it also returns the count.
	left := f.Limit - len(out.Folders)
	files, n, err := s.queryFiles(ctx, []string{"mirror_id = ?", "path >= ?", "path < ?", "instr(substr(path, length(?) + 1), '/') = 0"},
		[]any{f.MirrorID, from, to, f.Dir}, order, max(left, 1), f.Offset-len(folders))
	if err != nil {
		return out, err
	}
	out.FileCount = n
	if left > 0 {
		out.Files = files
	}
	return out, nil
}

// sortFolders orders folders like the files below them; names break ties and
// compare numbers by value, so 9 comes before 10.
func sortFolders(folders []Folder, key string, desc bool) {
	unix := func(t *time.Time) int64 {
		if t == nil {
			return 0
		}
		return t.Unix()
	}
	slices.SortFunc(folders, func(a, b Folder) int {
		c := 0
		switch key {
		case "size":
			c = cmp.Compare(a.Bytes, b.Bytes)
		case "hits":
			c = cmp.Compare(a.Hits, b.Hits)
		case "recent":
			c = a.FetchedAt.Compare(b.FetchedAt)
		case "access", "lru":
			c = cmp.Compare(unix(a.LastAccessAt), unix(b.LastAccessAt))
		case "path":
			c = naturalCompare(a.Name, b.Name)
		}
		if desc {
			c = -c
		}
		if c == 0 {
			c = naturalCompare(a.Name, b.Name)
		}
		return c
	})
}

func naturalCompare(a, b string) int {
	digits := func(s string) int {
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		return n
	}
	x, y := a, b
	for x != "" && y != "" {
		i, j := digits(x), digits(y)
		if i > 0 && j > 0 {
			p, q := strings.TrimLeft(x[:i], "0"), strings.TrimLeft(y[:j], "0")
			if c := cmp.Or(cmp.Compare(len(p), len(q)), cmp.Compare(p, q)); c != 0 {
				return c
			}
			x, y = x[i:], y[j:]
			continue
		}
		if x[0] != y[0] {
			return cmp.Compare(x[0], y[0])
		}
		x, y = x[1:], y[1:]
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(a, b))
}

func (s *Store) DeleteFileRecord(ctx context.Context, mirrorID, path string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM files WHERE mirror_id=? AND path=?`, mirrorID, path)
	return err
}

// SetFileLocks locks or unlocks stored files and returns the paths that are
// not stored. A lock also drops automatic refreshes that still wait. The
// schedule of a file is kept, so checks go on where they were once unlocked.
func (s *Store) SetFileLocks(ctx context.Context, mirrorID string, paths []string, lock bool) (missing map[string]bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query, args := `UPDATE files SET locked_at=0 WHERE mirror_id=? AND path=?`, []any{}
	if lock { // locking twice keeps the first time
		query = `UPDATE files SET locked_at=CASE locked_at WHEN 0 THEN ? ELSE locked_at END, check_error=''
			WHERE mirror_id=? AND path=?`
		args = append(args, time.Now().Unix())
	}
	missing = map[string]bool{}
	for _, p := range paths {
		res, err := tx.ExecContext(ctx, query, append(slices.Clone(args), mirrorID, p)...)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			missing[p] = true
		} else if lock {
			if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE mirror_id=? AND path=? AND reason='refresh'
				AND status IN (?, ?)`, mirrorID, p, model.JobQueued, model.JobFailed); err != nil {
				return nil, err
			}
		}
	}
	return missing, tx.Commit()
}

// SaveEdit records that an admin replaced the content of a stored file, and
// locks the file. Downloads of it that still wait are dropped: they were asked
// for before the edit. place puts the new content in its place; when it fails,
// nothing is recorded.
func (s *Store) SaveEdit(ctx context.Context, mirrorID, path string, size int64, sha256 string, at time.Time, place func() error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := at.Unix()
	res, err := tx.ExecContext(ctx, `UPDATE files SET size=?, etag='', last_modified=?, sha256=?, check_error='', edited_at=?,
		locked_at=CASE locked_at WHEN 0 THEN ? ELSE locked_at END WHERE mirror_id=? AND path=?`,
		size, now, sha256, now, now, mirrorID, path)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE mirror_id=? AND path=?
		AND (status=? OR status=? AND reason='refresh')`, mirrorID, path, model.JobQueued, model.JobFailed); err != nil {
		return err
	}
	if err := place(); err != nil {
		return err
	}
	return tx.Commit()
}

// FileLocked reports whether a stored file is locked.
func (s *Store) FileLocked(ctx context.Context, mirrorID, path string) (bool, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT locked_at FROM files WHERE mirror_id=? AND path=?`, mirrorID, path).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return at > 0, err
}

// MirrorUsage returns the stored bytes of one mirror.
func (s *Store) MirrorUsage(ctx context.Context, mirrorID string) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM files WHERE mirror_id=?`, mirrorID).Scan(&n)
	return n, err
}

// EvictionCandidates returns least recently used files of the given mirrors
// that were fetched before olderThan. Locked files are never candidates.
func (s *Store) EvictionCandidates(ctx context.Context, mirrorIDs []string, olderThan time.Time, limit int) ([]FileRecord, error) {
	if len(mirrorIDs) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(mirrorIDs)+2)
	for _, id := range mirrorIDs {
		args = append(args, id)
	}
	args = append(args, olderThan.Unix(), limit)
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileCols+` FROM files
		WHERE mirror_id IN (?`+strings.Repeat(",?", len(mirrorIDs)-1)+`) AND fetched_at < ? AND locked_at = 0
		ORDER BY `+lruExpr+` ASC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileRecord
	for rows.Next() {
		r, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DueChecks returns files of enabled mirrors whose revalidation is due.
func (s *Store) DueChecks(ctx context.Context, now time.Time, limit int) ([]FileRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+prefixCols("f.", fileCols)+` FROM files f
		JOIN mirrors m ON m.id = f.mirror_id
		WHERE f.next_check_at > 0 AND f.next_check_at <= ? AND f.locked_at = 0 AND m.enabled = 1
		ORDER BY f.next_check_at LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileRecord
	for rows.Next() {
		r, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = prefix + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// RecordCheck stores the outcome of a revalidation.
func (s *Store) RecordCheck(ctx context.Context, mirrorID, path string, checked, next time.Time, checkErr string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE files SET checked_at=?, next_check_at=?, check_error=?
		WHERE mirror_id=? AND path=?`, unix(checked), unix(next), checkErr, mirrorID, path)
	return err
}

// ScheduleCheck makes the given files due for revalidation now.
func (s *Store) ScheduleCheck(ctx context.Context, mirrorID, path string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE files SET next_check_at=? WHERE mirror_id=? AND path=?`,
		time.Now().Unix(), mirrorID, path)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// The database has a single connection, so long scans and updates go in
// batches: downloads and the panel get their turn in between.
const (
	scanBatch   = 10000
	updateBatch = 2000
)

type pathCheck struct {
	path                    string
	fetched, checked, check int64
}

func (s *Store) checksAfter(ctx context.Context, mirrorID, after string) ([]pathCheck, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, fetched_at, checked_at, next_check_at FROM files
		WHERE mirror_id=? AND path>? ORDER BY path LIMIT ?`, mirrorID, after, scanBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pathCheck
	for rows.Next() {
		var c pathCheck
		if err := rows.Scan(&c.path, &c.fetched, &c.checked, &c.check); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EachPath calls fn with the path of every stored file of a mirror.
func (s *Store) EachPath(ctx context.Context, mirrorID string, fn func(path string)) error {
	for after := ""; ; {
		list, err := s.checksAfter(ctx, mirrorID, after)
		if err != nil {
			return err
		}
		for _, c := range list {
			fn(c.path)
		}
		if len(list) < scanBatch {
			return nil
		}
		after = list[len(list)-1].path
	}
}

// RecomputeNextChecks re-derives next_check_at for the files of a mirror
// (after its revalidation settings or rules changed) and returns how many got
// another time. ttl returns the interval of a file (0 = never) and whether its
// schedule should be touched at all.
func (s *Store) RecomputeNextChecks(ctx context.Context, mirrorID string, ttl func(path string) (time.Duration, bool)) (int, error) {
	changed := 0
	for after := ""; ; {
		list, err := s.checksAfter(ctx, mirrorID, after)
		if err != nil {
			return changed, err
		}
		updates := make([]pathCheck, 0, len(list))
		for _, c := range list {
			d, ok := ttl(c.path)
			if !ok {
				continue
			}
			var next int64
			if d > 0 {
				next = max(c.fetched, c.checked) + int64(d/time.Second)
			}
			if next != c.check {
				c.check = next
				updates = append(updates, c)
			}
		}
		for batch := range slices.Chunk(updates, updateBatch) {
			if err := s.setNextChecks(ctx, mirrorID, batch); err != nil {
				return changed, err
			}
			changed += len(batch)
		}
		if len(list) < scanBatch {
			return changed, nil
		}
		after = list[len(list)-1].path
	}
}

func (s *Store) setNextChecks(ctx context.Context, mirrorID string, list []pathCheck) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE files SET next_check_at=? WHERE mirror_id=? AND path=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range list {
		if _, err := stmt.ExecContext(ctx, c.check, mirrorID, c.path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FileTouch aggregates HITs of one file.
type FileTouch struct {
	MirrorID   string
	Path       string
	Hits       int64
	LastAccess time.Time
}

// TrafficDelta aggregates one mirror's traffic for one day (YYYY-MM-DD).
type TrafficDelta struct {
	MirrorID  string `json:"mirror_id"`
	Day       string `json:"day"`
	Hits      int64  `json:"hits"`
	Misses    int64  `json:"misses"`
	HitBytes  int64  `json:"hit_bytes"`
	MissBytes int64  `json:"miss_bytes"`
}

// ApplyAccess writes batched HIT counters and traffic in one transaction.
func (s *Store) ApplyAccess(ctx context.Context, touches []FileTouch, traffic []TrafficDelta) error {
	if len(touches) == 0 && len(traffic) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range touches {
		if _, err := tx.ExecContext(ctx, `UPDATE files SET hits=hits+?, last_access_at=MAX(last_access_at, ?)
			WHERE mirror_id=? AND path=?`, t.Hits, t.LastAccess.Unix(), t.MirrorID, t.Path); err != nil {
			return err
		}
	}
	for _, d := range traffic {
		// The mirror may have been deleted meanwhile: skip instead of failing the batch.
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_daily (mirror_id, day, hits, misses, hit_bytes, miss_bytes)
			SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM mirrors WHERE id = ?)
			ON CONFLICT (mirror_id, day) DO UPDATE SET hits=hits+excluded.hits, misses=misses+excluded.misses,
			hit_bytes=hit_bytes+excluded.hit_bytes, miss_bytes=miss_bytes+excluded.miss_bytes`,
			d.MirrorID, d.Day, d.Hits, d.Misses, d.HitBytes, d.MissBytes, d.MirrorID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Traffic returns daily traffic since day (YYYY-MM-DD), newest first.
func (s *Store) Traffic(ctx context.Context, mirrorID, since string) ([]TrafficDelta, error) {
	q := `SELECT mirror_id, day, hits, misses, hit_bytes, miss_bytes FROM traffic_daily WHERE day >= ?`
	args := []any{since}
	if mirrorID != "" {
		q += ` AND mirror_id = ?`
		args = append(args, mirrorID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY day DESC, mirror_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrafficDelta{}
	for rows.Next() {
		var d TrafficDelta
		if err := rows.Scan(&d.MirrorID, &d.Day, &d.Hits, &d.Misses, &d.HitBytes, &d.MissBytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DiskFile is a file found on disk by a reconcile scan.
type DiskFile struct {
	Size    int64
	ModTime time.Time
}

type ReconcileResult struct {
	Scanned int   `json:"scanned"`
	Added   int   `json:"added"`
	Updated int   `json:"updated"`
	Removed int   `json:"removed"`
	Bytes   int64 `json:"bytes"`
}

// ReconcileFiles makes the files table of a mirror match what is on disk:
// unknown files are added, changed sizes updated, vanished files removed.
func (s *Store) ReconcileFiles(ctx context.Context, mirrorID string, disk map[string]DiskFile,
	ttl func(path string) time.Duration) (ReconcileResult, error) {

	res := ReconcileResult{Scanned: len(disk)}
	known := map[string]int64{}
	rows, err := s.db.QueryContext(ctx, `SELECT path, size FROM files WHERE mirror_id=?`, mirrorID)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var p string
		var size int64
		if err := rows.Scan(&p, &size); err != nil {
			rows.Close()
			return res, err
		}
		known[p] = size
	}
	rows.Close()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for p, f := range disk {
		res.Bytes += f.Size
		size, ok := known[p]
		switch {
		case !ok:
			var next int64
			if d := ttl(p); d > 0 {
				next = now + int64(d/time.Second)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO files (mirror_id, path, size, last_modified, fetched_at,
				last_access_at, next_check_at) VALUES (?,?,?,?,?,?,?)`,
				mirrorID, p, f.Size, f.ModTime.Unix(), now, now, next); err != nil {
				return res, err
			}
			res.Added++
		case size != f.Size:
			if _, err := tx.ExecContext(ctx, `UPDATE files SET size=?, last_modified=?, etag='', sha256=''
				WHERE mirror_id=? AND path=?`, f.Size, f.ModTime.Unix(), mirrorID, p); err != nil {
				return res, err
			}
			res.Updated++
		}
	}
	for p := range known {
		if _, ok := disk[p]; !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE mirror_id=? AND path=?`, mirrorID, p); err != nil {
				return res, err
			}
			res.Removed++
		}
	}
	return res, tx.Commit()
}

// CancelQueued fails a queued job on admin request.
func (s *Store) CancelQueued(ctx context.Context, id int64) error {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, last_error='cancelled by admin', finished_at=?,
		updated_at=? WHERE id=? AND status=?`, model.JobFailed, now, now, id, model.JobQueued)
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

// JobByID returns one job.
func (s *Store) JobByID(ctx context.Context, id int64) (model.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}
