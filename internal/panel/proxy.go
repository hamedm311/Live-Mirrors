package panel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"time"

	"livemirror/internal/model"
)

// ServeProxy serves the panel on a unix socket for nginx (the panel
// domain, see nginxconf.RenderPanel). Only members of group (nginx) can
// connect, so the X-Real-IP header nginx sets is trusted here, and only
// here: the client address drives the allow list, login rate limiting,
// sessions and the audit log.
func (s *Server) ServeProxy(ctx context.Context, path, group string) error {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// Never fall back to a world-writable socket: anyone able to connect
	// could pose as any client address.
	g, err := user.LookupGroup(group)
	if err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err = os.Chown(path, -1, gid); err == nil {
			err = os.Chmod(path, 0o660)
		}
	}
	if err != nil {
		ln.Close()
		os.Remove(path)
		return fmt.Errorf("panel proxy socket %s: can not give it to group %q: %w", path, group, err)
	}
	hs := &http.Server{
		Handler:           trustRealIP(s.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	s.startHousekeeping(ctx)
	s.log.Info("panel proxy socket listening", "socket", path, "group", group)
	err = hs.Serve(ln)
	os.Remove(path)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// trustRealIP replaces the (unix socket) peer address by the client
// address nginx reports. A request without it did not come through the
// panel server block and is refused.
func trustRealIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := net.ParseIP(r.Header.Get("X-Real-IP"))
		if ip == nil {
			http.Error(w, "missing client address", http.StatusBadRequest)
			return
		}
		r.RemoteAddr = net.JoinHostPort(ip.String(), "0")
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxiedKey{}, true)))
	})
}

// proxiedKey marks requests that came through the panel domain.
type proxiedKey struct{}

// site returns the panel domain stored in the database.
func (s *Server) site() model.PanelSite {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p, _ := s.st.PanelSite(ctx)
	return p
}
