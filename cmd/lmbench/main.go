// Command lmbench load-tests a LiveMirror installation.
//
//	lmbench origin -listen 127.0.0.1:18080 [-rate 0] [-delay 0]
//	    A synthetic origin: GET /f/<size>/<name> returns <size> bytes
//	    (512, 64K, 10M...) of deterministic content, with a fixed
//	    Last-Modified and ETag. -rate limits each response (bytes/s).
//
//	lmbench load -url http://127.0.0.1/f/4K/hit-%d -host mirror.example -c 32 -d 20s [-n 100]
//	    Requests the URL from -c workers for -d (or -total requests). %d in
//	    the URL is replaced by a number cycling through 0..n-1 (-seq makes
//	    every request use the next number once). Prints throughput, latency
//	    percentiles, status codes and the X-LiveMirror-Cache split.
//
// It is a development tool: it is not installed on servers.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"livemirror/internal/units"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: lmbench origin|load [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "origin":
		err = origin(os.Args[2:])
	case "load":
		err = load(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- origin

var modTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// pattern is an io.ReadSeeker over size deterministic bytes.
type pattern struct{ off, size int64 }

func (p *pattern) Read(b []byte) (int, error) {
	if p.off >= p.size {
		return 0, io.EOF
	}
	n := int64(len(b))
	if r := p.size - p.off; n > r {
		n = r
	}
	for i := int64(0); i < n; i++ {
		b[i] = byte('a' + (p.off+i)%26)
	}
	p.off += n
	return int(n), nil
}

func (p *pattern) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += p.off
	case io.SeekEnd:
		off += p.size
	}
	if off < 0 {
		return 0, fmt.Errorf("negative offset")
	}
	p.off = off
	return off, nil
}

// slowWriter limits a response to rate bytes per second.
type slowWriter struct {
	http.ResponseWriter
	rate  int64
	start time.Time
	sent  int64
}

func (w *slowWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.sent += int64(n)
	if want := time.Duration(float64(w.sent) / float64(w.rate) * float64(time.Second)); want > time.Since(w.start) {
		time.Sleep(want - time.Since(w.start))
	}
	return n, err
}

func origin(args []string) error {
	fs := flag.NewFlagSet("origin", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:18080", "listen address")
	rate := fs.String("rate", "0", "per-response bandwidth limit, e.g. 2M (0 = none)")
	delay := fs.Duration("delay", 0, "delay before each response")
	fs.Parse(args)
	lim, err := units.ParseSize(*rate)
	if err != nil {
		return err
	}
	var gets, heads atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/f/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/f/"), "/", 2)
		size, err := units.ParseSize(parts[0])
		if err != nil || len(parts) != 2 || parts[1] == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodHead {
			heads.Add(1)
		} else {
			gets.Add(1)
		}
		time.Sleep(*delay)
		w.Header().Set("ETag", `"`+strconv.FormatInt(size, 16)+`"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		var rw http.ResponseWriter = w
		if lim > 0 && r.Method == http.MethodGet {
			rw = &slowWriter{ResponseWriter: w, rate: lim, start: time.Now()}
		}
		http.ServeContent(rw, r, parts[1], modTime, &pattern{size: size})
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "get %d\nhead %d\n", gets.Load(), heads.Load())
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.WriteHeader(http.StatusOK) // health probe target
			return
		}
		http.NotFound(w, r)
	})
	fmt.Printf("synthetic origin on http://%s (rate %s/s, delay %s)\n", *listen, *rate, *delay)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

// ---------------------------------------------------------------- load

type result struct {
	lat   time.Duration
	code  int
	cache string
	bytes int64
	err   bool
}

func load(args []string) error {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	rawURL := fs.String("url", "", "URL; %d is replaced by the request number")
	host := fs.String("host", "", "Host header (and TLS server name)")
	conc := fs.Int("c", 16, "concurrent workers")
	dur := fs.Duration("d", 10*time.Second, "duration")
	total := fs.Int("total", 0, "stop after this many requests (overrides -d)")
	n := fs.Int("n", 1, "distinct numbers for %d")
	seq := fs.Bool("seq", false, "use each number once (0..n-1), then stop")
	method := fs.String("method", "GET", "GET or HEAD")
	fs.Parse(args)
	if *rawURL == "" {
		return fmt.Errorf("-url is required")
	}
	if *seq {
		*total = *n
	}

	tr := &http.Transport{
		MaxIdleConns: *conc * 2, MaxIdleConnsPerHost: *conc * 2, IdleConnTimeout: 30 * time.Second,
		DisableCompression: true,
		DialContext:        (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:    &tls.Config{ServerName: *host, InsecureSkipVerify: true}, //nolint:gosec // load test against own server
	}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() { <-sig; cancel() }()
	if *total == 0 {
		var c2 context.CancelFunc
		ctx, c2 = context.WithTimeout(ctx, *dur)
		defer c2()
	}

	var next atomic.Int64
	results := make([][]result, *conc)
	start := time.Now()
	var wg sync.WaitGroup
	buf := make([][]byte, *conc)
	for w := 0; w < *conc; w++ {
		buf[w] = make([]byte, 256<<10)
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if *total > 0 && i >= int64(*total) {
					return
				}
				u := *rawURL
				if strings.Contains(u, "%d") {
					u = strings.ReplaceAll(u, "%d", strconv.FormatInt(i%int64(*n), 10))
				}
				req, _ := http.NewRequestWithContext(ctx, *method, u, nil)
				if *host != "" {
					req.Host = *host
				}
				t0 := time.Now()
				resp, err := client.Do(req)
				r := result{}
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					r.err = true
				} else {
					for {
						k, e := resp.Body.Read(buf[w])
						r.bytes += int64(k)
						if e != nil {
							break
						}
					}
					resp.Body.Close()
					r.code = resp.StatusCode
					r.cache = resp.Header.Get("X-LiveMirror-Cache")
				}
				r.lat = time.Since(t0)
				results[w] = append(results[w], r)
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	var all []result
	for _, r := range results {
		all = append(all, r...)
	}
	report(all, elapsed, *conc)
	return nil
}

func report(all []result, elapsed time.Duration, conc int) {
	if len(all) == 0 {
		fmt.Println("no requests completed")
		return
	}
	lats := make([]time.Duration, 0, len(all))
	codes := map[string]int{}
	cache := map[string]int{}
	var bytes int64
	errs := 0
	for _, r := range all {
		if r.err {
			errs++
			continue
		}
		lats = append(lats, r.lat)
		codes[strconv.Itoa(r.code)]++
		c := r.cache
		if c == "" {
			c = "-"
		}
		cache[c]++
		bytes += r.bytes
	}
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	pct := func(p float64) time.Duration {
		if len(lats) == 0 {
			return 0
		}
		return lats[min(len(lats)-1, int(p*float64(len(lats))))]
	}
	sec := elapsed.Seconds()
	fmt.Printf("requests   %d in %.1fs with %d workers (%d errors)\n", len(all), sec, conc, errs)
	fmt.Printf("throughput %.0f req/s, %s/s\n", float64(len(all))/sec, units.FormatBytes(int64(float64(bytes)/sec)))
	fmt.Printf("latency    p50 %s  p90 %s  p99 %s  max %s\n", round(pct(.50)), round(pct(.90)), round(pct(.99)), round(pct(1)))
	fmt.Printf("status     %s\n", mapText(codes))
	fmt.Printf("cache      %s\n", mapText(cache))
}

func round(d time.Duration) time.Duration {
	switch {
	case d > time.Second:
		return d.Round(10 * time.Millisecond)
	case d > time.Millisecond:
		return d.Round(10 * time.Microsecond)
	}
	return d.Round(time.Microsecond)
}

func mapText(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}
