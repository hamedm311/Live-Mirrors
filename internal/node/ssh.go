package node

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Login is what the installation needs to enter the new server. The password
// is kept in memory while the installation runs, never stored or logged.
type Login struct {
	User     string
	Password string
	Port     int
	// HostKey, when set, is the SHA256:... fingerprint the server must show.
	HostKey string
}

// remote runs commands as root on the new server.
type remote struct {
	c        *ssh.Client
	password string
	sudo     string // "" = logged in as root, "free" = no password, "ask"
	from     string // address of this server as the other one sees it
	stop     chan struct{}
	once     sync.Once
}

// sshError is a problem with entering the server, in words for the admin.
type sshError struct {
	Code string // unreachable | auth | hostkey | sudo | expired
	Err  error
}

func (e *sshError) Error() string { return e.Err.Error() }
func (e *sshError) Unwrap() error { return e.Err }

// hostKeyKinds are the kinds of host keys a server can have, besides the one
// that is negotiated by default.
var hostKeyKinds = [][]string{
	{ssh.KeyAlgoED25519},
	{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
	{ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521},
}

// dialSSH logs in with the password and returns the host key fingerprint the
// server showed. A server has several host keys, so an expected fingerprint is
// looked for among all of them. The password is sent only after a match.
func dialSSH(ctx context.Context, ip string, l Login) (*remote, string, error) {
	r, seen, err := dialWithKey(ctx, ip, l, nil)
	isMismatch := func(err error) bool {
		var se *sshError
		return errors.As(err, &se) && se.Code == "hostkey"
	}
	if !isMismatch(err) {
		return r, seen, err
	}
	for _, kind := range hostKeyKinds {
		if r, key, err := dialWithKey(ctx, ip, l, kind); key == l.HostKey {
			return r, key, err
		}
	}
	return nil, seen, err
}

func dialWithKey(ctx context.Context, ip string, l Login, algorithms []string) (*remote, string, error) {
	var seen string
	password := func() (string, error) { return l.Password, nil }
	cfg := &ssh.ClientConfig{
		User: l.User,
		Auth: []ssh.AuthMethod{
			ssh.PasswordCallback(password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				out := make([]string, len(questions))
				for i := range questions {
					if echos[i] { // not a password prompt (a one-time code...)
						return nil, fmt.Errorf("the server asks for %q", questions[i])
					}
					out[i] = l.Password
				}
				return out, nil
			}),
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(key)
			if l.HostKey != "" && seen != l.HostKey {
				return &sshError{"hostkey", fmt.Errorf("the server shows the host key %s, expected %s", seen, l.HostKey)}
			}
			return nil
		},
		HostKeyAlgorithms: algorithms,
		Timeout:           15 * time.Second,
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(l.Port))
	conn, err := (&net.Dialer{Timeout: cfg.Timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", &sshError{"unreachable", err}
	}
	// NewClientConn ignores ctx: closing the connection ends it.
	stopWatch := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopWatch()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		var se *sshError
		switch {
		case errors.As(err, &se):
			return nil, seen, se
		case strings.Contains(err.Error(), "unable to authenticate"):
			return nil, seen, &sshError{"auth", err}
		}
		return nil, seen, &sshError{"unreachable", err}
	}
	_ = conn.SetDeadline(time.Time{})
	r := &remote{c: ssh.NewClient(sc, chans, reqs), password: l.Password, stop: make(chan struct{})}
	go r.keepAlive()
	if err := r.findRoot(ctx); err != nil {
		r.Close()
		return nil, seen, err
	}
	return r, seen, nil
}

// keepAlive notices a dead connection during long, silent steps.
func (r *remote) keepAlive() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-t.C:
		}
		answer := make(chan error, 1)
		go func() {
			_, _, err := r.c.SendRequest("keepalive@openssh.com", true, nil)
			answer <- err
		}()
		select {
		case <-r.stop:
			return
		case err := <-answer:
			if err == nil {
				continue
			}
		case <-time.After(45 * time.Second):
		}
		r.c.Close()
		return
	}
}

func (r *remote) Close() {
	r.once.Do(func() {
		close(r.stop)
		r.c.Close()
		r.password = ""
	})
}

// findRoot works out how to become root.
func (r *remote) findRoot(ctx context.Context) error {
	out, err := r.exec(ctx, "id -u", nil, nil)
	if err != nil {
		if strings.Contains(strings.ToLower(out), "password") {
			return &sshError{"expired", errors.New(lastLines(out, 3))}
		}
		return &sshError{"unreachable", withOutput(err, out)}
	}
	if env, err := r.exec(ctx, "echo $SSH_CONNECTION", nil, nil); err == nil {
		if f := strings.Fields(env); len(f) > 0 && net.ParseIP(f[0]) != nil {
			r.from = f[0]
		}
	}
	if r.from == "" {
		r.from, _, _ = net.SplitHostPort(r.c.LocalAddr().String())
	}
	if strings.TrimSpace(out) == "0" {
		return nil
	}
	// -k ignores a cached password, so the answer holds for later commands.
	if _, err := r.exec(ctx, "sudo -n -k true", nil, nil); err == nil {
		r.sudo = "free"
		return nil
	}
	r.sudo = "ask"
	if out, err := r.run(ctx, "id -u", nil, nil); err != nil || strings.TrimSpace(out) != "0" {
		return &sshError{"sudo", withOutput(errors.New("the user can not become root with sudo"), out)}
	}
	return nil
}

// run runs a shell script as root. The script ends up in the process list of
// the server: secrets belong into stdin. onLine sees the output as it comes.
func (r *remote) run(ctx context.Context, script string, stdin io.Reader, onLine func(string)) (string, error) {
	cmd := "sh -c " + quote("export LC_ALL=C LANG=C; "+script)
	switch r.sudo {
	case "free":
		cmd = "sudo -n " + cmd
	case "ask":
		// sudo reads the first line, the script gets the rest.
		cmd = "sudo -k -S -p '' " + cmd
		first := strings.NewReader(r.password + "\n")
		if stdin == nil {
			stdin = first
		} else {
			stdin = io.MultiReader(first, stdin)
		}
	}
	return r.exec(ctx, cmd, stdin, onLine)
}

const maxRemoteOutput = 256 << 10

func (r *remote) exec(ctx context.Context, cmd string, stdin io.Reader, onLine func(string)) (string, error) {
	s, err := r.c.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	pr, pw := io.Pipe()
	s.Stdout, s.Stderr, s.Stdin = pw, pw, stdin
	var out bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		br := bufio.NewReaderSize(pr, 64<<10)
		for {
			line, err := br.ReadString('\n')
			if out.Len()+len(line) <= maxRemoteOutput {
				out.WriteString(line)
			}
			if line = strings.TrimRight(line, "\r\n"); onLine != nil && strings.TrimSpace(line) != "" {
				onLine(line)
			}
			if err != nil {
				return
			}
		}
	}()
	if err = s.Start(cmd); err == nil {
		done := make(chan error, 1)
		go func() { done <- s.Wait() }()
		select {
		case err = <-done:
		case <-ctx.Done():
			_ = s.Signal(ssh.SIGTERM)
			s.Close()
			err = context.Cause(ctx)
		}
	}
	pw.Close()
	<-read
	return out.String(), err
}

// upload writes a file (0600) as root.
func (r *remote) upload(ctx context.Context, path string, body io.Reader) error {
	out, err := r.run(ctx, "umask 077; cat > "+quote(path), body, nil)
	if err != nil {
		return withOutput(err, out)
	}
	return nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func withOutput(err error, out string) error {
	if out = lastLines(out, 12); out != "" {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return err
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(strings.Join(lines[max(0, len(lines)-n):], "\n"))
}
