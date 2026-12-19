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
}

func (e Event) IsHit() bool { return e.Cache == "HIT" }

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
	path string
	conn *net.UnixConn
	log  *slog.Logger
}

// Listen creates the datagram socket nginx writes to. The socket is made
// group-writable for group (the nginx worker group).
func Listen(path, group string, log *slog.Logger) (*Listener, error) {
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
func (l *Listener) Serve(ctx context.Context, handle func(context.Context, Event)) {
	go func() {
		<-ctx.Done()
		l.conn.Close()
	}()
	buf := make([]byte, 64<<10)
	for {
		n, _, err := l.conn.ReadFromUnix(buf)
		if err != nil {
			if ctx.Err() != nil {
				os.Remove(l.path)
				return
			}
			l.log.Error("notify socket read", "err", err)
			continue
		}
		ev, err := Parse(buf[:n])
		if err != nil {
			l.log.Warn("bad notification", "err", err, "raw", string(buf[:min(n, 300)]))
			continue
		}
		handle(ctx, ev)
	}
}
