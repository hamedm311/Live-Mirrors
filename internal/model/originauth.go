package model

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// tokenPrefixRe keeps the prefix to safe path segments: it is embedded verbatim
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
type OriginAuth struct {
	// TokenPrefix is the path prefix under which the first segment is a token,
	// e.g. "/alt-php-els". A request <prefix>/<clienttoken>/rest is served from
	// the canonical path <prefix>/rest and fetched as <prefix>/<ourtoken>/rest.
	TokenPrefix string `json:"token_prefix"`
	// Command is the argv of a helper that prints one current token to stdout.
	// The license key is handed to it out of band (never on the command line).
	Command []string `json:"command"`
	// HasSecret is read-only: it reports whether a license key is stored. It is
	// derived by the store/API and never persisted inside the JSON column.
	HasSecret bool `json:"has_secret"`
}

const maxTokenLen = 16384

// Normalize validates and canonicalises the auth config.
func (a *OriginAuth) Normalize() error {
	var errs []error

	a.TokenPrefix = strings.TrimSpace(a.TokenPrefix)
	a.TokenPrefix = strings.TrimRight(a.TokenPrefix, "/")
	switch {
	case a.TokenPrefix == "":
		errs = append(errs, errors.New("token_prefix is required (e.g. /alt-php-els)"))
	case len(a.TokenPrefix) > 512 || !tokenPrefixRe.MatchString(a.TokenPrefix):
		errs = append(errs, errors.New("token_prefix must be a path of /letters-digits-_- segments (e.g. /alt-php-els)"))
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

// UnderPrefix reports whether a canonical path belongs to the token prefix.
func (a *OriginAuth) UnderPrefix(p string) bool {
	return p == a.TokenPrefix || strings.HasPrefix(p, a.TokenPrefix+"/")
}

// Canonical strips the token segment from a client request path, returning the
// path the file is cached under. ok is false when the path is not under the
// prefix (such a request is proxied to the origin with no token).
//
//	/alt-php-els/<token>/rpm/x  ->  /alt-php-els/rpm/x
//	/alt-php-els/<token>        ->  /alt-php-els
func (a *OriginAuth) Canonical(reqPath string) (string, bool) {
	if !a.UnderPrefix(reqPath) {
		return reqPath, false
	}
	rest := strings.TrimPrefix(reqPath, a.TokenPrefix) // "" or "/<token>[/...]"
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return a.TokenPrefix, true // no token segment present; nothing to strip
	}
	_, after, found := strings.Cut(rest, "/")
	if !found {
		return a.TokenPrefix, true // only the token segment, no file after it
	}
	return a.TokenPrefix + "/" + after, true
}

// OriginURL builds the absolute origin URL for a canonical path, inserting the
// current token right after the prefix. A path outside the prefix is fetched
// with no token. token must be non-empty when the path is under the prefix.
func (a *OriginAuth) OriginURL(origin, canonical, token string) string {
	full := canonical
	if a.UnderPrefix(canonical) && token != "" {
		rest := strings.TrimPrefix(canonical, a.TokenPrefix) // "" or "/rest"
		full = a.TokenPrefix + "/" + token + rest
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
