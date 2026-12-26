package node

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"livemirror/internal/store"
)

// sshServer is a small SSH server with two host keys. Commands run in a shell;
// "id -u" and sudo are answered by the test.
type sshServer struct {
	port      int
	ed, ec    string // fingerprints
	mu        sync.Mutex
	passwords []string // every password that arrived
	uid       string
}

func startSSH(t *testing.T, user, password string) *sshServer {
	t.Helper()
	s := &sshServer{uid: "0"}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		s.mu.Lock()
		s.passwords = append(s.passwords, string(p))
		s.mu.Unlock()
		if c.User() == user && string(p) == password {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	add := func(key any) string {
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		cfg.AddHostKey(signer)
		return ssh.FingerprintSHA256(signer.PublicKey())
	}
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	s.ec, s.ed = add(ec), add(ed)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.port = ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg)
		}
	}()
	return s
}

func (s *sshServer) serve(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, in, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			defer ch.Close()
			for req := range in {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var p struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &p)
				_ = req.Reply(true, nil)
				code := s.run(p.Command, ch)
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{uint32(code)}))
				return
			}
		}()
	}
}

func (s *sshServer) run(command string, ch ssh.Channel) int {
	if command == "id -u" {
		_, _ = io.WriteString(ch, s.uid+"\n")
		return 0
	}
	cmd := exec.Command("sh", "-c", command)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func TestSSHLogin(t *testing.T) {
	const password = `it's a "pass" $1`
	s := startSSH(t, "root", password)
	ctx := t.Context()
	login := func(pass, key string) (*remote, string, error) {
		s.mu.Lock()
		s.passwords = nil
		s.mu.Unlock()
		return dialSSH(ctx, "127.0.0.1", Login{User: "root", Password: pass, Port: s.port, HostKey: key})
	}
	code := func(err error) string {
		var se *sshError
		if errors.As(err, &se) {
			return se.Code
		}
		return ""
	}

	r, seen, err := login(password, "")
	if err != nil || (seen != s.ec && seen != s.ed) {
		t.Fatalf("login: key %q, %v", seen, err)
	}
	r.Close()

	// Whichever host key the admin looked up is accepted, and nothing else is.
	for _, key := range []string{s.ec, s.ed} {
		r, seen, err := login(password, key)
		if err != nil || seen != key {
			t.Fatalf("login with the key %s: saw %s, %v", key, seen, err)
		}
		r.Close()
	}
	_, _, err = login(password, "SHA256:"+strings.Repeat("A", 43))
	if code(err) != "hostkey" {
		t.Fatalf("another host key: %v", err)
	}
	if len(s.passwords) != 0 {
		t.Fatal("the password was sent to a server with another host key")
	}

	if _, seen, err = login("wrong", ""); code(err) != "auth" || seen == "" {
		t.Fatalf("wrong password: key %q, %v", seen, err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Fatal("the error holds the password")
	}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if _, _, err := dialSSH(ctx, "127.0.0.1", Login{User: "root", Password: "x", Port: port}); code(err) != "unreachable" {
		t.Fatalf("closed port: %v", err)
	}
}

func TestSSHUpload(t *testing.T) {
	s := startSSH(t, "root", "pw")
	r, _, err := dialSSH(t.Context(), "127.0.0.1", Login{User: "root", Password: "pw", Port: s.port})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	name := filepath.Join(t.TempDir(), "it's here")
	want := bytes.Repeat([]byte("mirror\x00\n"), 50000)
	if err := r.upload(t.Context(), name, bytes.NewReader(want)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("uploaded %d bytes, want %d (%v)", len(got), len(want), err)
	}
	if st, _ := os.Stat(name); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}

	var lines []string
	if _, err := r.run(t.Context(), "echo one; echo two >&2; exit 3", nil, func(l string) { lines = append(lines, l) }); err == nil {
		t.Error("a failed command reported success")
	}
	if len(lines) != 2 {
		t.Errorf("lines: %q", lines)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.run(ctx, "sleep 20", nil, nil); err == nil {
		t.Error("a cancelled command went on")
	}
}

// A user without root and without sudo cannot install anything.
func TestSSHNeedsRoot(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\necho 'user is not in the sudoers file' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	s := startSSH(t, "user", "pw")
	s.uid = "1000"
	_, _, err := dialSSH(t.Context(), "127.0.0.1", Login{User: "user", Password: "pw", Port: s.port})
	var se *sshError
	if !errors.As(err, &se) || se.Code != "sudo" {
		t.Fatalf("user without sudo: %v", err)
	}
}

// A server that shows another key than the expected one gets neither the
// password nor its key remembered: a second attempt has to fail too.
func TestWrongHostKeyIsNotPinned(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := NewManager(ManagerDeps{Store: st, Version: "v1.0.0", Log: slog.New(slog.DiscardHandler)})
	s := startSSH(t, "root", "secret")
	other := startSSH(t, "root", "secret").ed
	for i, stored := range []string{other, ""} {
		n := store.Node{ID: newID(), Name: "n", IP: "127.0.0.1", Port: 9000 + i, State: stateInstalling, HostKey: stored}
		if err := st.SaveNode(t.Context(), &n); err != nil {
			t.Fatal(err)
		}
		err := m.install(t.Context(), m.live(n.ID), newSetup(func() {}, "secret"), n.ID, &Login{User: "root", Password: "secret", Port: s.port, HostKey: other}, false)
		var e *Error
		if !errors.As(err, &e) || e.Code != "hostkey" {
			t.Fatalf("stored %q: %v", stored, err)
		}
		if got, _ := st.GetNode(t.Context(), n.ID); got.HostKey != stored {
			t.Errorf("the key %q of the other server was stored", got.HostKey)
		}
		if len(s.passwords) != 0 {
			t.Error("the other server got the password")
		}
		if err := st.DeleteNode(t.Context(), n.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckWant(t *testing.T) {
	for _, bad := range [][]int{{0, 0}, {2, 1}, {-1}, {3}} {
		if checkWant(bad, 3) == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	if err := errors.Join(checkWant(nil, 3), checkWant([]int{0, 2}, 3)); err != nil {
		t.Error(err)
	}
}

func TestLimitListener(t *testing.T) {
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := &limitListener{Listener: tcp, slots: make(chan struct{}, 1)}
	defer ln.Close()
	got := make(chan net.Conn)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			got <- c
		}
	}()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", tcp.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	dial()
	first := <-got
	if _, err := dial().Read(make([]byte, 1)); err == nil {
		t.Error("a connection above the limit stayed open")
	}
	first.Close()
	first.Close() // releases its place once
	dial()
	<-got
}
