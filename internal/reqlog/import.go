package reqlog

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// livemirror_main in deploy/nginx/livemirror.conf.
	accessLine = regexp.MustCompile(`^(\S+) - \[([^\]]+)\] "[^"]*" "([A-Z]+) (\S+)[^"]*" (\d{3}) (\d+) .* cache=(.*?) up=.*? rt=([\d.]+)`)
	accessFile = regexp.MustCompile(`^livemirror-(.+)\.access\.log`)
)

// parseAccessLine reads one line of a mirror's nginx access log. Requests that
// never reached a mirror file (redirects to HTTPS, rejected requests) have no
// cache state and are skipped, as they are in the live log.
func parseAccessLine(line, mirror string) (Entry, bool) {
	m := accessLine.FindStringSubmatch(line)
	if m == nil {
		return Entry{}, false
	}
	hit := strings.Contains(m[7], "HIT")
	if !hit && !strings.Contains(m[7], "MISS") {
		return Entry{}, false
	}
	at, err := time.Parse("02/Jan/2006:15:04:05 -0700", m[2])
	if err != nil {
		return Entry{}, false
	}
	p, _, _ := strings.Cut(m[4], "?")
	if u, err := url.PathUnescape(p); err == nil {
		p = u
	}
	e := Entry{At: at, MirrorID: mirror, IP: m[1], Method: m[3], Path: p, Hit: hit}
	e.Status, _ = strconv.Atoi(m[5])
	e.Bytes, _ = strconv.ParseInt(m[6], 10, 64)
	sec, _ := strconv.ParseFloat(m[8], 64)
	e.DurationMS = int64(sec * 1000)
	return clean(e), true
}

// Import loads the requests nginx logged before the live log existed from the
// access logs in dir (rotated and gzipped ones too). It runs once; later calls
// return done=false. Imported entries get negative ids so that they sort
// before the live ones. At most the newest max entries are kept.
func (l *Log) Import(ctx context.Context, dir string, max int) (n int, done bool, err error) {
	var have int
	if err := l.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM meta WHERE key='imported'`).Scan(&have); err != nil {
		return 0, false, err
	}
	if have > 0 {
		return 0, false, nil
	}
	var liveSince int64
	if err := l.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='live_since'`).Scan(&liveSince); err != nil {
		return 0, false, err
	}
	from := time.Time{}
	if l.retention > 0 {
		from = time.Now().Add(-l.retention)
	}
	files, err := filepath.Glob(filepath.Join(dir, "livemirror-*.access.log*"))
	if err != nil {
		return 0, false, err
	}
	var all []Entry
	trim := func() {
		sort.SliceStable(all, func(i, j int) bool { return all[i].At.Before(all[j].At) })
		if len(all) > max {
			all = append([]Entry(nil), all[len(all)-max:]...)
		}
	}
	for _, f := range files {
		m := accessFile.FindStringSubmatch(filepath.Base(f))
		if m == nil {
			continue
		}
		if fi, err := os.Stat(f); err != nil || fi.ModTime().Before(from) {
			continue // written last before the retention window
		}
		err := readLines(f, func(line string) {
			e, ok := parseAccessLine(line, m[1])
			if !ok || e.At.Before(from) || e.At.UnixMilli() >= liveSince {
				return
			}
			if all = append(all, e); len(all) >= 2*max {
				trim()
			}
		})
		if err != nil {
			return 0, false, fmt.Errorf("%s: %w", f, err)
		}
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
	}
	trim()
	for i := range all {
		all[i].ID = int64(i - len(all)) // ..., -2, -1
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('imported', ?)`, time.Now().UnixMilli()); err != nil {
		return 0, false, err
	}
	if err := insertTx(ctx, tx, all); err != nil {
		return 0, false, err
	}
	return len(all), true, tx.Commit()
}

func readLines(name string, fn func(string)) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(name, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}
	br := bufio.NewReaderSize(r, 256<<10)
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			fn(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
