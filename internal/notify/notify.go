// Package notify receives "miss" events from nginx. nginx writes one syslog
// datagram per successfully proxied miss (access_log syslog:server=unix:...),
// so the client request is never delayed by LiveMirror and a stopped daemon
// only costs lost notifications, never failed downloads for users.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Event is the JSON body produced by the livemirror_notify log_format.
// Cache is "HIT" (served from disk) or "MISS" (proxied from the origin).
type Event struct {
	Version  int    `json:"v"`
	Server   string `json:"server"`
	Host     string `json:"host"`
	URI      string `json:"uri"`
	Upstream string `json:"upstream"`
	Status   string `json:"status"`
	Cache    string `json:"cache"`
	Bytes    string `json:"bytes"`
	IP       string `json:"ip"` // client address; absent from older nginx configs
	Method   string `json:"method"`
	Time     string `json:"time"` // $request_time, seconds with ms resolution
}

func (e Event) IsHit() bool { return e.Cache == "HIT" }

// Delivered reports whether the client really got the file: a HIT that was
// served from disk, or a MISS the origin answered with the file. nginx reports
// every request, so errors must not count as traffic or be queued.
func (e Event) Delivered() bool {
	code := e.Status
	if !e.IsHit() {
		// After redirects or retries the last upstream answer counts.
		code = e.Upstream[strings.LastIndexAny(e.Upstream, " ,:")+1:]
	}
	switch code {
	case "", "200", "206", "304":
		return true
	}
	return false
}

// Duration parses the time field (0 when absent).
func (e Event) Duration() time.Duration {
	s, _ := strconv.ParseFloat(e.Time, 64)
	return time.Duration(max(s, 0) * float64(time.Second))
}

// BytesSent parses the bytes field (0 when absent).
func (e Event) BytesSent() int64 {
	n, _ := strconv.ParseInt(e.Bytes, 10, 64)
	return max(n, 0)
}

// Parse extracts the event from a syslog line such as
// `<190>Dec 19 12:00:00 livemirror: {"v":1,...}`.
func Parse(msg []byte) (Event, error) {
	var ev Event
	i := bytes.IndexByte(msg, '{')
	if i < 0 {
		return ev, errors.New("no JSON payload")
	}
	body := bytes.TrimSpace(msg[i:])
	if !utf8.Valid(body) {
		return ev, errors.New("payload is not valid UTF-8")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, fmt.Errorf("decode payload: %w", err)
	}
	if ev.URI == "" {
		return ev, errors.New("payload has no uri")
	}
	return ev, nil
}

type Listener struct {
	path      string
	conn      *net.UnixConn
	log       *slog.Logger
	activated bool // the socket belongs to systemd (livemirror.socket)
}

// Activated reports whether the socket was passed in by systemd.
func (l *Listener) Activated() bool { return l.activated }

// Listen returns the datagram socket nginx writes to. When systemd passes it
// in (socket activation, deploy/livemirror.socket) that socket is used: it
// outlives daemon restarts, so nginx keeps its connection and datagrams
// sent while the daemon restarts wait in the queue instead of being lost.
// Otherwise the socket is created here and made writable for group (the
// nginx worker group).
func Listen(path, group string, log *slog.Logger) (*Listener, error) {
	if c := activatedSocket(path, log); c != nil {
		_ = c.SetReadBuffer(4 << 20)
		// systemd made the file livemirror:<SocketGroup>, but starting
		// livemirror.service hands its RuntimeDirectory (/run/livemirror,
		// created root-owned by the socket unit on a fresh boot or install)
		// to livemirror:livemirror recursively - socket file included - and
		// nginx can then no longer write to it. Put the group back.
		if err := fixGroup(path, group); err != nil {
			log.Warn("notify socket: can not give it back to the nginx group", "socket", path, "group", group, "err", err)
		}
		return &Listener{path: path, conn: c, log: log, activated: true}, nil
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		os.Remove(path)
	}
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(4 << 20)
	if err := ShareSocket(path, group, log); err != nil {
		conn.Close()
		return nil, err
	}
	return &Listener{path: path, conn: conn, log: log}, nil
}

// activatedSocket returns the unix datagram socket bound to path among the
// file descriptors systemd passed (LISTEN_FDS), or nil.
func activatedSocket(path string, log *slog.Logger) *net.UnixConn {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return nil
	}
	n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	// Programs started later (sudo nginx -t, certbot) must not see them.
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_FDNAMES")
	return socketFromFDs(path, 3, n, log)
}

// socketFromFDs looks at descriptors first..first+n-1 (systemd starts at 3).
func socketFromFDs(path string, first, n int, log *slog.Logger) *net.UnixConn {
	for fd := first; fd < first+n; fd++ {
		f := os.NewFile(uintptr(fd), "systemd-socket")
		pc, err := net.FilePacketConn(f) // duplicates the descriptor
		f.Close()
		if err != nil {
			continue
		}
		if uc, ok := pc.(*net.UnixConn); ok && uc.LocalAddr() != nil && uc.LocalAddr().String() == path {
			return uc
		}
		log.Warn("ignoring unexpected socket from systemd", "fd", fd, "addr", pc.LocalAddr())
		pc.Close()
	}
	return nil
}

// fixGroup makes path group-owned by group with mode 0660 if it is not.
func fixGroup(path, group string) error {
	if group == "" {
		return nil
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return err
	}
	gid, _ := strconv.Atoi(g.Gid)
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Gid) == gid && fi.Mode().Perm()&0o060 == 0o060 {
		return nil
	}
	if err := os.Chown(path, -1, gid); err != nil {
		return err
	}
	return os.Chmod(path, 0o660)
}

// ShareSocket gives group read/write access to a socket file (mode 0660).
// If the group can not be applied the socket falls back to 0666 with a warning.
func ShareSocket(path, group string, log *slog.Logger) error {
	if group != "" {
		if g, err := user.LookupGroup(group); err == nil {
			gid, _ := strconv.Atoi(g.Gid)
			if err := os.Chown(path, -1, gid); err == nil {
				return os.Chmod(path, 0o660)
			} else {
				log.Warn("can not set socket group, falling back to mode 0666", "socket", path, "group", group, "err", err)
			}
		} else {
			log.Warn("socket group not found, falling back to mode 0666", "socket", path, "group", group)
		}
	}
	return os.Chmod(path, 0o666)
}

// Serve reads events until ctx is cancelled. handle runs sequentially.
//
// Reading and handling are decoupled by a buffer: nginx sends without
// blocking, so a datagram that does not fit in the kernel queue
// (net.unix.max_dgram_qlen) is dropped. The reader only drains the socket;
// parsing and handling happen in a second goroutine.
func (l *Listener) Serve(ctx context.Context, handle func(context.Context, Event)) {
	go func() {
		<-ctx.Done()
		l.conn.Close()
	}()
	raw := make(chan []byte, 65536)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for b := range raw {
			ev, err := Parse(b)
			if err != nil {
				l.log.Warn("bad notification", "err", err, "raw", string(b[:min(len(b), 300)]))
				continue
			}
			handle(ctx, ev)
		}
	}()
	defer func() { close(raw); <-done }()
	buf := make([]byte, 64<<10)
	for {
		n, _, err := l.conn.ReadFromUnix(buf)
		if err != nil {
			if ctx.Err() != nil {
				if !l.activated {
					os.Remove(l.path)
				}
				return
			}
			l.log.Error("notify socket read", "err", err)
			continue
		}
		raw <- append([]byte(nil), buf[:n]...)
	}
}
