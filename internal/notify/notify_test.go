package notify

import (
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	ev, err := Parse([]byte(`<190>Dec 19 12:00:00 livemirror: {"v":1,"server":"directadmin.hostbaran.com","host":"directadmin.hostbaran.com","uri":"/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz","upstream":"200","status":"200"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Server != "directadmin.hostbaran.com" || ev.URI != "/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz" {
		t.Fatalf("%+v", ev)
	}
	for _, bad := range []string{"no json", `<1>x: {"v":1}`, "<1>x: {\"uri\":\"/\xff\"}"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSocketFromFDs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "n.sock")
	other := filepath.Join(dir, "other.sock")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mk := func(p string) *os.File {
		c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: p, Net: "unixgram"})
		if err != nil {
			t.Fatal(err)
		}
		f, err := c.File()
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		return f
	}
	// Two consecutive descriptors, as systemd would pass them.
	const base = 200
	for i, p := range []string{other, path} {
		f := mk(p)
		if err := syscall.Dup2(int(f.Fd()), base+i); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	c := socketFromFDs(path, base, 2, log)
	if c == nil {
		t.Fatal("activated socket not found")
	}
	defer c.Close()
	w, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("ping"))
	buf := make([]byte, 16)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := c.ReadFromUnix(buf)
	if err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("read %q %v", buf[:n], err)
	}
	if socketFromFDs(filepath.Join(dir, "missing.sock"), base, 0, log) != nil {
		t.Fatal("found a socket in an empty set")
	}
}
