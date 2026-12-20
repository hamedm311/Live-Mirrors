package queue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"strings"
	"time"

	"livemirror/internal/model"
)

// Origin-auth mirrors can not be proxied straight from nginx, because the token
// nginx would need sits in the request path and changes every few hours. Their
// misses are routed to this handler instead: it inserts the current token,
// fetches from the origin (following redirects), streams the file to the
// client, and queues the background download that saves it under the token-free
// cache path. HITs are still served by nginx from disk.

const proxyUserAgentFallback = "LiveMirror"

func (m *Manager) proxyClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// ProxyHandler serves origin-auth misses. nginx reaches it over a unix socket.
func (m *Manager) ProxyHandler() http.Handler {
	client := m.proxyClient()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.serveProxy(client, w, r)
	})
}

func (m *Manager) serveProxy(client *http.Client, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mir, ok := m.proxyMirror(r)
	if !ok || mir.OriginAuth == nil {
		// nginx should only route origin-auth mirrors here.
		http.Error(w, "not an origin-auth mirror", http.StatusBadGateway)
		return
	}
	// nginx has already stripped the client's token segment (see the rewrite in
	// the generated server block), so the path we receive is the canonical,
	// token-free cache path. We must not strip again.
	canonical := r.URL.Path
	origin, err := m.fetchURL(mir, canonical)
	if err != nil {
		m.log.Warn("origin-auth proxy: no token", "mirror", mir.ID)
		http.Error(w, "origin authentication is temporarily unavailable", http.StatusServiceUnavailable)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, origin, nil)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", m.cfg.proxyUA())
	req.Header.Set("Accept-Encoding", "identity")
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Accept"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		m.log.Warn("origin-auth proxy: origin request failed", "mirror", mir.ID, "path", canonical, "err", err)
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	copyProxyHeaders(w.Header(), resp.Header)
	w.Header().Set("X-LiveMirror-Cache", "MISS")
	w.WriteHeader(resp.StatusCode)
	n, _ := io.Copy(w, resp.Body)

	m.recordMiss(mir.ID, n)
	if r.Method == http.MethodGet && resp.StatusCode == http.StatusOK &&
		!strings.HasSuffix(canonical, "/") && !mir.Policy(canonical).NoStore {
		if _, err := m.Enqueue(context.WithoutCancel(r.Context()), mir.ID, canonical, EnqueueOptions{Reason: ReasonMiss}); err != nil {
			m.log.Debug("origin-auth proxy: miss not queued", "mirror", mir.ID, "path", canonical, "err", err)
		}
	}
}

func (m *Manager) proxyMirror(r *http.Request) (model.Mirror, bool) {
	if id := r.Header.Get("X-LiveMirror-Mirror"); id != "" {
		if mir, ok := m.mirror(id); ok {
			return mir, true
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return m.mirrorByDomain(host)
}

// copyProxyHeaders copies the safe response headers, dropping anything that
// carries origin cookies, caching hints or HSTS to the client.
func copyProxyHeaders(dst, src http.Header) {
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges",
		"Last-Modified", "ETag", "Content-Disposition", "Date", "Expires", "Cache-Control"} {
		if v := src.Get(h); v != "" {
			dst.Set(h, v)
		}
	}
}

func (c Config) proxyUA() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return proxyUserAgentFallback
}

// ServeProxy serves origin-auth misses on a unix socket for nginx. Only members
// of group (the nginx group) may connect.
func (m *Manager) ServeProxy(ctx context.Context, path, group string) error {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if g, err := user.LookupGroup(group); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err = os.Chown(path, -1, gid); err == nil {
			err = os.Chmod(path, 0o660)
		}
		if err != nil {
			ln.Close()
			os.Remove(path)
			return fmt.Errorf("origin-auth proxy socket %s: can not give it to group %q: %w", path, group, err)
		}
	} else {
		ln.Close()
		os.Remove(path)
		return fmt.Errorf("origin-auth proxy socket %s: group %q: %w", path, group, err)
	}
	hs := &http.Server{Handler: m.ProxyHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	m.log.Info("origin-auth proxy socket listening", "socket", path, "group", group)
	err = hs.Serve(ln)
	os.Remove(path)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
