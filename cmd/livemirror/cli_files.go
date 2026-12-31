package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"livemirror/internal/client"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func cmdFiles(g globals, c *client.Client, args []string) error {
	sub := "list"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list", "ls":
		return filesList(g, c, args)
	case "rm", "delete":
		return filesPaths(g, c, "delete", args, false)
	case "refresh":
		fs := flag.NewFlagSet("files refresh", flag.ContinueOnError)
		check := fs.Bool("check", false, "only revalidate now; download again only if the origin changed")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return filesPaths(g, c, "refresh", fs.Args(), *check)
	case "lock", "unlock":
		return filesPaths(g, c, sub, args, false)
	case "reconcile", "scan":
		if len(args) != 1 {
			return errors.New("usage: files reconcile <mirror-id>")
		}
		var res store.ReconcileResult
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/mirrors/"+url.PathEscape(args[0])+"/reconcile", nil, &res, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, res)
			return nil
		}
		fmt.Printf("scanned %d files (%s): %d added, %d updated, %d removed from the index\n",
			res.Scanned, humanBytes(res.Bytes), res.Added, res.Updated, res.Removed)
		return nil
	}
	return fmt.Errorf("unknown files command %q (list, rm, refresh, lock, unlock, reconcile)", sub)
}

func filesList(g globals, c *client.Client, args []string) error {
	fs := flag.NewFlagSet("files", flag.ContinueOnError)
	mirror := fs.String("mirror", "", "mirror id")
	search := fs.String("q", "", "path contains")
	sort := fs.String("sort", "recent", "recent|lru|size|hits|check|path")
	locked := fs.Bool("locked", false, "only locked files")
	limit := fs.Int("limit", 50, "rows")
	offset := fs.Int("offset", 0, "skip rows")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := url.Values{"mirror": {*mirror}, "q": {*search}, "sort": {*sort},
		"limit": {strconv.Itoa(*limit)}, "offset": {strconv.Itoa(*offset)}}
	if *locked {
		q.Set("locked", "1")
	}
	var res struct {
		Total int                `json:"total"`
		Files []store.FileRecord `json:"files"`
	}
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/files?"+q.Encode(), nil, &res, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	ts := func(t *time.Time) string {
		if t == nil {
			return "-"
		}
		return t.Local().Format("01-02 15:04")
	}
	w := table()
	fmt.Fprintln(w, "MIRROR\tSIZE\tHITS\tFETCHED\tLAST ACCESS\tNEXT CHECK\tPATH\tNOTE")
	for _, f := range res.Files {
		fetched, note := f.FetchedAt, truncate(f.CheckError, 60)
		if f.LockedAt != nil {
			note = "locked"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", f.MirrorID, humanBytes(f.Size), f.Hits, ts(&fetched),
			ts(f.LastAccessAt), ts(f.NextCheckAt), f.Path, note)
	}
	w.Flush()
	fmt.Printf("%d of %d files\n", len(res.Files), res.Total)
	return nil
}

func filesPaths(g globals, c *client.Client, action string, args []string, checkOnly bool) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: files %s <mirror-id> <path>...", map[string]string{"delete": "rm", "refresh": "refresh [-check]", "lock": "lock", "unlock": "unlock"}[action])
	}
	var out []struct {
		Path    string `json:"path"`
		Outcome string `json:"outcome"`
		Bytes   int64  `json:"bytes"`
		Error   string `json:"error"`
	}
	body := map[string]any{"paths": args[1:], "check_only": checkOnly}
	if err := c.Do(ctx(), http.MethodPost, "/api/v1/mirrors/"+url.PathEscape(args[0])+"/files/"+action, body, &out, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, out)
		return nil
	}
	w := table()
	for _, r := range out {
		res := r.Outcome
		if r.Bytes > 0 {
			res += " (" + humanBytes(r.Bytes) + ")"
		}
		if r.Error != "" {
			res = "error: " + r.Error
		}
		fmt.Fprintf(w, "%s\t%s\n", r.Path, res)
	}
	return w.Flush()
}

func cmdDisk(g globals, c *client.Client) error {
	var list []queue.MirrorDisk
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/disk", nil, &list, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, list)
		return nil
	}
	w := table()
	fmt.Fprintln(w, "MIRROR\tROOT\tUSED\tQUOTA\tFS FREE\tFS TOTAL\tKEEP FREE")
	for _, d := range list {
		quota := limitText(d.QuotaBytes, "")
		if d.QuotaBytes > 0 {
			quota = fmt.Sprintf("%s (%.0f%%)", quota, float64(d.UsedBytes)*100/float64(d.QuotaBytes))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.MirrorID, d.Root, humanBytes(d.UsedBytes), quota,
			humanBytes(d.FSFree), humanBytes(d.FSTotal), humanBytes(d.FSReserve))
	}
	return w.Flush()
}

func cmdTraffic(g globals, c *client.Client, args []string) error {
	fs := flag.NewFlagSet("traffic", flag.ContinueOnError)
	mirror := fs.String("mirror", "", "mirror id")
	days := fs.Int("days", 14, "days back")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var list []store.TrafficDelta
	q := url.Values{"mirror": {*mirror}, "days": {strconv.Itoa(*days)}}
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/traffic?"+q.Encode(), nil, &list, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, list)
		return nil
	}
	w := table()
	fmt.Fprintln(w, "DAY\tMIRROR\tHITS\tMISSES\tHIT RATIO\tFROM DISK\tFROM ORIGIN")
	for _, d := range list {
		ratio := "-"
		if d.Hits+d.Misses > 0 {
			ratio = fmt.Sprintf("%.1f%%", float64(d.Hits)*100/float64(d.Hits+d.Misses))
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\t%s\n", d.Day, d.MirrorID, d.Hits, d.Misses, ratio,
			humanBytes(d.HitBytes), humanBytes(d.MissBytes))
	}
	return w.Flush()
}
