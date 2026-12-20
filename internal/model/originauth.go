package model

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// tokenPrefixRe keeps each prefix to safe path segments: it is embedded verbatim
// in an nginx location and rewrite regex, so no regex metacharacters are allowed.
var tokenPrefixRe = regexp.MustCompile(`^(/[A-Za-z0-9_-]+)+$`)

// OriginAuth makes one mirror authenticate to its origin with a short-lived
// token that the origin expects as a path segment (CloudLinux / TuxCare style:
// https://origin/<prefix>/<TOKEN>/rest). It is an opt-in, per-mirror feature:
// most mirrors have no OriginAuth and keep proxying straight to the origin.
//
// The client's own token segment is ignored and stripped, so the cached file
// never carries the token in its path, and the mirror re-inserts its own
// current token (from a helper command) when it fetches from the origin.
//
// One origin can expose several token-guarded trees (alt-php-els, alt-ruby-els,
// alt-common, ...), so several prefixes are supported; a path outside all of
// them is proxied unchanged, with no token.
type OriginAuth struct {
	// TokenPrefixes are the path prefixes under which the first segment is a
	// token, e.g. ["/alt-php-els", "/alt-ruby-els"]. A request <prefix>/<tok>/x
	// is served from the canonical path <prefix>/x and fetched as
	// <prefix>/<ourtoken>/x.
	TokenPrefixes []string `json:"token_prefixes"`
	// Command is the argv of a helper that prints one current token to stdout.
	// The license key is handed to it out of band (never on the command line).
	Command []string `json:"command"`
	// HasSecret is read-only: it reports whether a license key is stored. It is
	// derived by the store/API and never persisted inside the JSON column.
	HasSecret bool `json:"has_secret"`
}

const maxTokenLen = 16384

// UnmarshalJSON accepts both the current token_prefixes list and the legacy
// single token_prefix string (stored data and older clients).
func (a *OriginAuth) UnmarshalJSON(b []byte) error {
	var r struct {
		TokenPrefix   string   `json:"token_prefix"`
		TokenPrefixes []string `json:"token_prefixes"`
		Command       []string `json:"command"`
		HasSecret     bool     `json:"has_secret"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	a.TokenPrefixes = r.TokenPrefixes
	if r.TokenPrefix != "" {
		a.TokenPrefixes = append(a.TokenPrefixes, r.TokenPrefix)
	}
	a.Command = r.Command
	a.HasSecret = r.HasSecret
	return nil
}

// Normalize validates and canonicalises the auth config.
func (a *OriginAuth) Normalize() error {
	var errs []error

	seen := map[string]bool{}
	var prefixes []string
	for _, p := range a.TokenPrefixes {
		p = strings.TrimRight(strings.TrimSpace(p), "/")
		if p == "" || seen[p] {
			continue
		}
		if len(p) > 512 || !tokenPrefixRe.MatchString(p) {
			errs = append(errs, errors.New("token prefix must be a path of /letters-digits-_- segments (e.g. /alt-php-els)"))
			continue
		}
		seen[p] = true
		prefixes = append(prefixes, p)
	}
	a.TokenPrefixes = prefixes
	switch {
	case len(prefixes) == 0:
		errs = append(errs, errors.New("at least one token prefix is required (e.g. /alt-php-els)"))
	case len(prefixes) > 50:
		errs = append(errs, errors.New("at most 50 token prefixes"))
	}

	var cmd []string
	for _, arg := range a.Command {
		if strings.ContainsAny(arg, "\x00\n\r") || len(arg) > 4096 {
			errs = append(errs, errors.New("helper command arguments must be printable and under 4096 bytes"))
			break
		}
		cmd = append(cmd, arg)
	}
	a.Command = cmd
	switch {
	case len(a.Command) == 0:
		errs = append(errs, errors.New("a token helper command is required"))
	case len(a.Command) > 16:
		errs = append(errs, errors.New("helper command has too many arguments"))
	default:
		if p := a.Command[0]; !strings.HasPrefix(p, "/") || path.Clean(p) != p || !fsPathRe.MatchString(p) {
			errs = append(errs, errors.New("the helper command must be an absolute, clean path"))
		}
	}
	return errors.Join(errs...)
}

// matchPrefix returns the longest configured prefix that p is under, or "".
func (a *OriginAuth) matchPrefix(p string) string {
	best := ""
	for _, pre := range a.TokenPrefixes {
		if (p == pre || strings.HasPrefix(p, pre+"/")) && len(pre) > len(best) {
			best = pre
		}
	}
	return best
}

// UnderPrefix reports whether a path belongs to one of the token prefixes.
func (a *OriginAuth) UnderPrefix(p string) bool { return a.matchPrefix(p) != "" }

// MatchPrefix returns the longest configured prefix that p is under, or "".
func (a *OriginAuth) MatchPrefix(p string) string { return a.matchPrefix(p) }

// Canonical strips the token segment from a client request path, returning the
// path the file is cached under. ok is false when the path is under none of the
// prefixes (such a request is proxied to the origin with no token).
//
//	/alt-php-els/<token>/rpm/x  ->  /alt-php-els/rpm/x
//	/alt-php-els/<token>        ->  /alt-php-els
func (a *OriginAuth) Canonical(reqPath string) (string, bool) {
	pre := a.matchPrefix(reqPath)
	if pre == "" {
		return reqPath, false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(reqPath, pre), "/") // "" or "<token>[/...]"
	if rest == "" {
		return pre, true
	}
	_, after, found := strings.Cut(rest, "/")
	if !found {
		return pre, true
	}
	return pre + "/" + after, true
}

// OriginURL builds the absolute origin URL for a canonical path, inserting the
// current token right after the matching prefix. A path outside all prefixes is
// fetched with no token.
func (a *OriginAuth) OriginURL(origin, canonical, token string) string {
	full := canonical
	if pre := a.matchPrefix(canonical); pre != "" && token != "" {
		full = pre + "/" + token + strings.TrimPrefix(canonical, pre)
	}
	return origin + (&url.URL{Path: full}).EscapedPath()
}

// ValidToken reports whether s has the shape of a JWT (three base64url parts).
// It does not verify the signature; the origin does that.
func ValidToken(s string) bool {
	if s == "" || len(s) > maxTokenLen {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.TrimLeft(p, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return false
		}
	}
	return true
}
