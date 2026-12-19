package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"livemirror/internal/client"
	"livemirror/internal/panel"
)

func cmdPanel(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status":
		var st struct {
			Configured  bool     `json:"configured"`
			User        string   `json:"user"`
			TOTP        bool     `json:"totp_enabled"`
			URLs        []string `json:"urls"`
			TLS         string   `json:"tls"`
			Sessions    int      `json:"sessions"`
			Fingerprint string   `json:"cert_sha256"`
		}
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/panel/status", nil, &st, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, st)
			return nil
		}
		fmt.Printf("urls:        %s\n", strings.Join(st.URLs, "  "))
		fmt.Printf("tls:         %s\n", st.TLS)
		if st.Fingerprint != "" {
			fmt.Printf("certificate: SHA-256 %s\n", st.Fingerprint)
		}
		if st.Configured {
			fmt.Printf("admin:       %s (2FA %s)\n", st.User, map[bool]string{true: "on", false: "off"}[st.TOTP])
		} else {
			fmt.Println("admin:       NOT CONFIGURED, run: sudo livemirror panel passwd")
		}
		fmt.Printf("sessions:    %d\n", st.Sessions)
		return nil

	case "passwd", "password":
		fs := flag.NewFlagSet("panel passwd", flag.ContinueOnError)
		user := fs.String("user", "", "admin username (default: keep the current one, or admin)")
		stdin := fs.Bool("stdin", false, "read the password from standard input (for scripts)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		pw, err := readPassword(*stdin)
		if err != nil {
			return err
		}
		var res struct {
			User    string `json:"user"`
			Revoked int    `json:"revoked_sessions"`
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/panel/admin", map[string]string{"username": *user, "password": pw}, &res, nil); err != nil {
			return err
		}
		fmt.Printf("panel admin %q updated; %d sessions signed out\n", res.User, res.Revoked)
		return nil

	case "totp-disable", "2fa-disable":
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/panel/totp/disable", nil, nil, nil); err != nil {
			return err
		}
		fmt.Println("two-factor authentication disabled")
		return nil

	case "logout-all", "revoke-sessions":
		var res struct {
			Revoked int `json:"revoked"`
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/panel/sessions/revoke", nil, &res, nil); err != nil {
			return err
		}
		fmt.Printf("%d sessions signed out\n", res.Revoked)
		return nil
	}
	return fmt.Errorf("unknown panel command %q (status, passwd, totp-disable, logout-all)", args[0])
}

func readPassword(fromStdin bool) (string, error) {
	if fromStdin || !term.IsTerminal(int(os.Stdin.Fd())) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no password on standard input")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprintf(os.Stderr, "new panel password (min %d chars): ", panel.MinPasswordLen)
	a, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "repeat: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords do not match")
	}
	return string(a), nil
}

func cmdMirrorCert(g globals, c *client.Client, args []string) error {
	if len(args) < 1 {
		return errors.New("usage: mirror cert <id> [issue]")
	}
	path := "/api/v1/mirrors/" + url.PathEscape(args[0]) + "/certificate"
	var res map[string]any
	if len(args) > 1 && args[1] == "issue" {
		fmt.Println("requesting a Let's Encrypt certificate (this can take a minute)...")
		if err := c.Do(ctx(), http.MethodPost, path, nil, &res, nil); err != nil {
			return err
		}
	} else if err := c.Do(ctx(), http.MethodGet, path, nil, &res, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	cert, ok := res["certificate"].(map[string]any)
	if !ok {
		fmt.Println("no certificate yet: livemirror mirror cert", args[0], "issue")
		return nil
	}
	notAfter, _ := time.Parse(time.RFC3339, fmt.Sprint(cert["not_after"]))
	fmt.Printf("certificate: %v\nkey:         %v\nexpires:     %s (%v days)\nin use:      %v\n",
		cert["cert"], cert["key"], notAfter.Local().Format("2006-01-02"), cert["days_left"], cert["in_use"])
	return nil
}
