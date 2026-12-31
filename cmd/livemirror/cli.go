package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"livemirror/internal/api"
	"livemirror/internal/client"
	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
	"livemirror/internal/queue"
	"livemirror/internal/store"
	"livemirror/internal/units"
)

func runCLI(g globals, args []string) error {
	c := client.New(g.socketPath())
	switch args[0] {
	case "mirror", "mirrors":
		return cmdMirror(g, c, args[1:])
	case "prefetch":
		return cmdPrefetch(g, c, args[1:])
	case "jobs":
		return cmdJobs(g, c, args[1:])
	case "active":
		return cmdActive(g, c)
	case "stats":
		return cmdStats(g, c)
	case "files", "file":
		return cmdFiles(g, c, args[1:])
	case "rules", "rule":
		return cmdRules(g, c, args[1:])
	case "disk":
		return cmdDisk(g, c)
	case "traffic":
		return cmdTraffic(g, c, args[1:])
	case "panel":
		return cmdPanel(g, c, args[1:])
	case "nginx":
		return cmdNginx(g, c, args[1:])
	case "alerts", "alert":
		return cmdAlerts(g, c, args[1:])
	case "health":
		return cmdHealth(g, c, args[1:])
	case "backup":
		return cmdBackup(g, c, args[1:])
	case "node", "nodes":
		return cmdNode(g, c, args[1:])
	case "doctor":
		return cmdDoctor(g, c, args[1:])
	}
	return fmt.Errorf("unknown command %q (see livemirror help)", args[0])
}

func table() *tabwriter.Writer { return tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0) }

// ------------------------------------------------------------------ mirror

type mirrorView struct {
	model.Mirror
	Stats *store.MirrorStats `json:"stats"`
}

type mutation struct {
	Mirror *model.Mirror          `json:"mirror"`
	Nginx  *nginxconf.ApplyResult `json:"nginx"`
}

func cmdMirror(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list", "ls":
		var list []mirrorView
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/mirrors", nil, &list, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, list)
			return nil
		}
		w := table()
		fmt.Fprintln(w, "ID\tENABLED\tDOMAINS\tORIGIN\tROOT\tFILES\tSIZE\tQUOTA\tREVALIDATE\tRULES\tQUEUED\tFAILED")
		for _, m := range list {
			st := m.Stats
			if st == nil {
				st = &store.MirrorStats{}
			}
			fmt.Fprintf(w, "%s\t%v\t%s\t%s\t%s\t%d\t%s\t%s\t%s\t%d\t%d\t%d\n", m.ID, m.Enabled, strings.Join(m.Domains, ","),
				m.Origin, m.Root, st.Files, humanBytes(st.FilesBytes), limitText(m.MaxDiskBytes, ""),
				revalText(m.RevalidateAfter), len(m.Rules),
				st.Jobs[model.JobQueued]+st.Jobs[model.JobRunning], st.Jobs[model.JobFailed])
		}
		return w.Flush()

	case "show", "get":
		if len(args) != 2 {
			return errors.New("usage: mirror show <id>")
		}
		var m mirrorView
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/mirrors/"+url.PathEscape(args[1]), nil, &m, nil); err != nil {
			return err
		}
		printJSON(os.Stdout, m)
		return nil

	case "add", "create":
		return mirrorAddOrSet(g, c, "", args[1:])

	case "set", "update", "edit":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New("usage: mirror set <id> [flags]")
		}
		return mirrorAddOrSet(g, c, args[1], args[2:])

	case "ip":
		return cmdMirrorIP(g, c, args[1:])

	case "cert", "certificate":
		return cmdMirrorCert(g, c, args[1:])

	case "rm", "remove", "delete":
		if len(args) != 2 {
			return errors.New("usage: mirror rm <id>")
		}
		var res mutation
		if err := c.Do(ctx(), http.MethodDelete, "/api/v1/mirrors/"+url.PathEscape(args[1]), nil, &res, nil); err != nil {
			return err
		}
		fmt.Printf("mirror %s removed (files on disk were kept)\n", args[1])
		printApply(res.Nginx)
		return nil
	}
	return fmt.Errorf("unknown mirror command %q", args[0])
}

func mirrorAddOrSet(g globals, c *client.Client, id string, args []string) error {
	create := id == ""
	fs := flag.NewFlagSet("mirror", flag.ContinueOnError)
	fID := fs.String("id", "", "mirror id (a-z, 0-9, -)")
	fDomain := fs.String("domain", "", "comma separated domains; the first one is the primary")
	fOrigin := fs.String("origin", "", "origin base URL, e.g. https://files.directadmin.com")
	fRoot := fs.String("root", "", "local directory, e.g. /mnt/directadmin")
	fConc := fs.Int("concurrency", 0, "parallel downloads for this mirror (default 2)")
	fMax := fs.String("max-size", "", "maximum file size, e.g. 2G (0 = unlimited)")
	fCert := fs.String("tls-cert", "", "TLS certificate (fullchain) path")
	fKey := fs.String("tls-key", "", "TLS private key path")
	fDisabled := fs.Bool("disabled", false, "create the mirror disabled")
	fEnable := fs.Bool("enable", false, "enable the mirror")
	fDisable := fs.Bool("disable", false, "disable the mirror")
	fNoMkdir := fs.Bool("no-mkdir", false, "do not create the root directory")
	fReval := fs.String("revalidate", "", "re-check stored files against the origin after this long (e.g. 24h, 7d, 0 = never)")
	fQuota := fs.String("quota", "", "max stored bytes, LRU files are evicted beyond it (e.g. 50G, 0 = unlimited)")
	fBW := fs.String("bandwidth", "", "max background download speed per second (e.g. 10M, 0 = unlimited)")
	var fRules ruleFlags
	fs.Var(&fRules, "rule", "PATTERN:nostore or PATTERN:DURATION (repeatable; replaces the rule list)")
	fClear := fs.Bool("clear-rules", false, "remove all rules")
	if err := fs.Parse(args); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	in := api.MirrorInput{}
	str := func(name string, v *string) *string {
		if set[name] {
			return v
		}
		return nil
	}
	in.Origin, in.Root, in.TLSCert, in.TLSKey = str("origin", fOrigin), str("root", fRoot), str("tls-cert", fCert), str("tls-key", fKey)
	if set["domain"] {
		in.Domains = splitList(*fDomain)
	}
	if set["concurrency"] {
		in.MaxConcurrency = fConc
	}
	if set["max-size"] {
		n, err := parseSize(*fMax)
		if err != nil {
			return err
		}
		in.MaxFileSize = &n
	}
	if set["revalidate"] {
		d, err := model.ParseDuration(*fReval)
		if err != nil {
			return err
		}
		in.RevalidateAfter = &d
	}
	for name, dst := range map[string]**int64{"quota": &in.MaxDiskBytes, "bandwidth": &in.MaxBandwidth} {
		if set[name] {
			v := map[string]string{"quota": *fQuota, "bandwidth": *fBW}[name]
			n, err := parseSize(v)
			if err != nil {
				return err
			}
			*dst = &n
		}
	}
	if set["rule"] && *fClear {
		return errors.New("-rule and -clear-rules are mutually exclusive")
	}
	if set["rule"] || *fClear {
		rules := []model.Rule(fRules)
		if rules == nil {
			rules = []model.Rule{}
		}
		in.Rules = &rules
	}
	if set["enable"] && set["disable"] {
		return errors.New("-enable and -disable are mutually exclusive")
	}
	if set["enable"] {
		in.Enabled = fEnable
	}
	if set["disable"] {
		f := !*fDisable
		in.Enabled = &f
	}

	method, path := http.MethodPatch, "/api/v1/mirrors/"+url.PathEscape(id)
	if create {
		if *fID == "" || *fDomain == "" || *fOrigin == "" || *fRoot == "" {
			return errors.New("mirror add needs -id, -domain, -origin and -root")
		}
		in.ID = fID
		en := !*fDisabled
		in.Enabled = &en
		method, path = http.MethodPost, "/api/v1/mirrors"
	}
	if in.Root != nil && !*fNoMkdir {
		if err := prepareRoot(*in.Root, g.socketPath()); err != nil {
			return err
		}
	}

	var res mutation
	if err := c.Do(ctx(), method, path, in, &res, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	verb := "updated"
	if create {
		verb = "created"
	}
	m := res.Mirror
	fmt.Printf("mirror %s %s\n  domains:    %s\n  origin:     %s\n  root:       %s\n  enabled:    %v\n",
		m.ID, verb, strings.Join(m.Domains, ", "), m.Origin, m.Root, m.Enabled)
	fmt.Printf("  revalidate: %s\n  quota:      %s\n  bandwidth:  %s\n", revalText(m.RevalidateAfter),
		limitText(m.MaxDiskBytes, ""), limitText(m.MaxBandwidth, "/s"))
	for _, r := range m.Rules {
		fmt.Printf("  rule:       %s\n", r)
	}
	printApply(res.Nginx)
	return nil
}

// prepareRoot creates a missing root directory and hands it to the daemon's
// user (the owner of the admin socket). Only possible when running as root.
func prepareRoot(root, socket string) error {
	root = filepath.Clean(root)
	if _, err := os.Stat(root); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("root %s does not exist; run as root or create it for the livemirror user", root)
	}
	var uid, gid int = -1, -1
	if fi, err := os.Stat(socket); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if uid >= 0 {
		if err := os.Chown(root, uid, gid); err != nil {
			return err
		}
	}
	fmt.Printf("created %s\n", root)
	return nil
}

func printApply(r *nginxconf.ApplyResult) {
	if r == nil {
		return
	}
	if r.Changed {
		fmt.Println("nginx: configuration tested and reloaded")
	} else {
		fmt.Println("nginx: configuration unchanged")
	}
}

// ------------------------------------------------------------------ queue

func cmdPrefetch(g globals, c *client.Client, args []string) error {
	fs := flag.NewFlagSet("prefetch", flag.ContinueOnError)
	force := fs.Bool("force", false, "ignore the negative cache of failed paths")
	if err := fs.Parse(args); err != nil {
		return err
	}
	args = fs.Args()
	if len(args) < 2 {
		return errors.New("usage: prefetch [-force] <mirror-id> <path>...")
	}
	var out []struct {
		Path    string `json:"path"`
		Outcome string `json:"outcome"`
		Error   string `json:"error"`
	}
	body := map[string]any{"paths": args[1:], "force": *force}
	if err := c.Do(ctx(), http.MethodPost, "/api/v1/mirrors/"+url.PathEscape(args[0])+"/prefetch", body, &out, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, out)
		return nil
	}
	w := table()
	for _, r := range out {
		res := r.Outcome
		if r.Error != "" {
			res = "error: " + r.Error
		}
		fmt.Fprintf(w, "%s\t%s\n", r.Path, res)
	}
	return w.Flush()
}

func cmdJobs(g globals, c *client.Client, args []string) error {
	if len(args) > 0 && args[0] == "cancel" {
		if len(args) != 2 {
			return errors.New("usage: jobs cancel <job-id>")
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/jobs/"+url.PathEscape(args[1])+"/cancel", nil, nil, nil); err != nil {
			return err
		}
		fmt.Printf("job %s cancelled\n", args[1])
		return nil
	}
	if len(args) > 0 && args[0] == "rm" {
		if len(args) != 2 {
			return errors.New("usage: jobs rm <job-id>")
		}
		if err := c.Do(ctx(), http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(args[1]), nil, nil, nil); err != nil {
			return err
		}
		fmt.Printf("job %s removed\n", args[1])
		return nil
	}
	if len(args) > 0 && args[0] == "retry" {
		if len(args) != 2 {
			return errors.New("usage: jobs retry <job-id>")
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/jobs/"+url.PathEscape(args[1])+"/retry", nil, nil, nil); err != nil {
			return err
		}
		fmt.Printf("job %s queued again\n", args[1])
		return nil
	}
	fs := flag.NewFlagSet("jobs", flag.ContinueOnError)
	status := fs.String("status", "", "queued|running|done|failed")
	mirror := fs.String("mirror", "", "mirror id")
	search := fs.String("q", "", "path contains")
	limit := fs.Int("limit", 50, "rows")
	offset := fs.Int("offset", 0, "skip rows")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("status", *status)
	q.Set("mirror", *mirror)
	q.Set("q", *search)
	q.Set("limit", strconv.Itoa(*limit))
	q.Set("offset", strconv.Itoa(*offset))
	var res struct {
		Total int         `json:"total"`
		Jobs  []model.Job `json:"jobs"`
	}
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/jobs?"+q.Encode(), nil, &res, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	w := table()
	fmt.Fprintln(w, "ID\tMIRROR\tSTATUS\tTRIES\tMISSES\tSIZE\tUPDATED\tPATH\tERROR")
	for _, j := range res.Jobs {
		size := humanBytes(j.BytesDone)
		if j.BytesTotal > 0 && j.Status != model.JobDone {
			size = humanBytes(j.BytesDone) + "/" + humanBytes(j.BytesTotal)
		}
		errText := j.LastError
		if j.Status == model.JobQueued && j.NextAttemptAt != nil && j.NextAttemptAt.After(time.Now()) {
			errText = fmt.Sprintf("retry in %s: %s", time.Until(*j.NextAttemptAt).Round(time.Second), j.LastError)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", j.ID, j.MirrorID, j.Status, j.Attempts, j.MissCount,
			size, j.UpdatedAt.Local().Format("01-02 15:04:05"), j.Path, truncate(errText, 80))
	}
	w.Flush()
	fmt.Printf("%d of %d jobs\n", len(res.Jobs), res.Total)
	return nil
}

func cmdActive(g globals, c *client.Client) error {
	var list []queue.ActiveJob
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/jobs/active", nil, &list, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, list)
		return nil
	}
	if len(list) == 0 {
		fmt.Println("no downloads in progress")
		return nil
	}
	w := table()
	fmt.Fprintln(w, "JOB\tMIRROR\tPROGRESS\tSPEED\tELAPSED\tPATH")
	for _, a := range list {
		prog := humanBytes(a.BytesDone)
		if a.BytesTotal > 0 {
			prog = fmt.Sprintf("%5.1f%% %s/%s", float64(a.BytesDone)*100/float64(a.BytesTotal),
				humanBytes(a.BytesDone), humanBytes(a.BytesTotal))
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s/s\t%s\t%s\n", a.JobID, a.MirrorID, prog, humanBytes(a.SpeedBps),
			time.Since(a.StartedAt).Round(time.Second), a.Path)
	}
	return w.Flush()
}

func cmdStats(g globals, c *client.Client) error {
	var res struct {
		Mirrors    map[string]*store.MirrorStats `json:"mirrors"`
		SinceStart map[string]int64              `json:"since_start"`
		Uptime     int64                         `json:"uptime_seconds"`
	}
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/stats", nil, &res, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	fmt.Printf("uptime: %s\n", (time.Duration(res.Uptime) * time.Second).String())
	s := res.SinceStart
	ratio := "-"
	if s["hits"]+s["misses"] > 0 {
		ratio = fmt.Sprintf("%.1f%%", float64(s["hits"])*100/float64(s["hits"]+s["misses"]))
	}
	fmt.Printf("requests:  %d hits (%s from disk), %d misses (%s proxied), hit ratio %s\n",
		s["hits"], humanBytes(s["hit_bytes"]), s["misses"], humanBytes(s["miss_bytes"]), ratio)
	fmt.Printf("downloads: %d queued, %d completed (%s), %d failed, %d retries, %d cancelled\n",
		s["enqueued"], s["completed"], humanBytes(s["bytes_fetched"]), s["failed"], s["retried"], s["cancelled"])
	fmt.Printf("checks:    %d revalidations, %d changed on origin, %d gone there and deleted, %d errors\n", s["checks"], s["check_changed"], s["check_gone"], s["check_errors"])
	fmt.Printf("evictions: %d files (%s)\n\n", s["evicted"], humanBytes(s["evicted_bytes"]))
	w := table()
	fmt.Fprintln(w, "MIRROR\tFILES\tSIZE\tQUEUED\tRUNNING\tDONE\tFAILED\tMISSES")
	for id, st := range res.Mirrors {
		fmt.Fprintf(w, "%s\t%d\t%s\t%d\t%d\t%d\t%d\t%d\n", id, st.Files, humanBytes(st.FilesBytes),
			st.Jobs[model.JobQueued], st.Jobs[model.JobRunning], st.Jobs[model.JobDone], st.Jobs[model.JobFailed], st.Misses)
	}
	return w.Flush()
}

// ------------------------------------------------------------------ nginx

func cmdNginx(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nginx apply [-force] | nginx preview <id>")
	}
	switch args[0] {
	case "apply":
		fs := flag.NewFlagSet("apply", flag.ContinueOnError)
		force := fs.Bool("force", false, "test and reload even if nothing changed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var res nginxconf.ApplyResult
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/nginx/apply", map[string]bool{"force": *force}, &res, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, res)
			return nil
		}
		printApply(&res)
		fmt.Printf("server blocks: %s\n", strings.Join(res.Files, ", "))
		return nil
	case "preview":
		if len(args) != 2 {
			return errors.New("usage: nginx preview <id>")
		}
		return c.Do(ctx(), http.MethodGet, "/api/v1/mirrors/"+url.PathEscape(args[1])+"/nginx", nil, nil, os.Stdout)
	}
	return fmt.Errorf("unknown nginx command %q", args[0])
}

// ------------------------------------------------------------------ helpers

func humanBytes(n int64) string { return units.FormatBytes(n) }

func parseSize(s string) (int64, error) { return units.ParseSize(s) }

func limitText(n int64, suffix string) string {
	if n <= 0 {
		return "unlimited"
	}
	return units.FormatBytes(n) + suffix
}

func revalText(d model.Duration) string {
	if d == 0 {
		return "never"
	}
	return d.String()
}

type ruleFlags []model.Rule

func (r *ruleFlags) String() string { return fmt.Sprint(*r) }

func (r *ruleFlags) Set(v string) error {
	rule, err := model.ParseRule(v)
	if err != nil {
		return err
	}
	*r = append(*r, rule)
	return nil
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
