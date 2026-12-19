// Package certs runs the root certificate helper (deploy/livemirror-cert)
// through sudo and reads certificate expiry dates.
package certs

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Info is what the helper reports about a certificate.
type Info struct {
	Cert     string    `json:"cert"`
	Key      string    `json:"key"`
	NotAfter time.Time `json:"not_after"`
	DaysLeft int       `json:"days_left"`
	InUse    bool      `json:"in_use"` // configured on the mirror
}

// Helper is the argv prefix of the helper, e.g. sudo -n /usr/local/libexec/livemirror/livemirror-cert.
type Helper []string

// Run executes the helper and parses its cert=/key=/not_after= lines.
// The combined output is returned for error reporting.
func (h Helper) Run(ctx context.Context, args ...string) (*Info, string, error) {
	if len(h) == 0 {
		return nil, "", errors.New("certificate helper is not configured")
	}
	argv := append(append([]string{}, h...), args...)
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return nil, text, err
	}
	info := &Info{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "cert":
			info.Cert = v
		case "key":
			info.Key = v
		case "not_after":
			if t, err := time.Parse("Jan _2 15:04:05 2006 MST", v); err == nil {
				info.NotAfter = t
				info.DaysLeft = DaysLeft(t)
			}
		}
	}
	if info.Cert == "" || info.Key == "" {
		return nil, text, errors.New("helper did not report certificate paths")
	}
	return info, text, nil
}

// DaysLeft is the number of whole days until t (negative once expired).
func DaysLeft(t time.Time) int {
	d := time.Until(t)
	if d < 0 {
		return -int((-d).Hours()/24) - 1
	}
	return int(d.Hours() / 24)
}

// FileExpiry reads the leaf certificate of a PEM file.
func FileExpiry(path string) (time.Time, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return time.Time{}, errors.New("no certificate in " + path)
		}
		if blk.Type == "CERTIFICATE" {
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil {
				return time.Time{}, err
			}
			return c.NotAfter, nil
		}
	}
}
