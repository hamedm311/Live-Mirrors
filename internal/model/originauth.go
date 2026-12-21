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
	//
	// When empty, the mirror works in automatic mode: the token is the segment
	// at a fixed position (TokenSegment), whatever its value, so no prefix has
	// to be listed. This fits origins where every path is /<product>/<TOKEN>/...
	TokenPrefixes []string `json:"token_prefixes"`
	// TokenSegment is the 1-based path position of the token in automatic mode
	// (0 means the default, 2: the second segment, e.g. /alt-php-els/<TOKEN>/...).
	TokenSegment int `json:"token_segment,omitempty"`
	// PublicPrefixes (automatic mode only) are path prefixes the origin serves
	// without a token, e.g. ["/alt-common"]: their paths are cached and fetched
	// unchanged. Products not listed are classified automatically by asking the
	// origin once without a token (401/403 means a token is needed).
	PublicPrefixes []string `json:"public_prefixes,omitempty"`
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
		TokenPrefix    string   `json:"token_prefix"`
		TokenPrefixes  []string `json:"token_prefixes"`
		TokenSegment   int      `json:"token_segment"`
		PublicPrefixes []string `json:"public_prefixes"`
		Command        []string `json:"command"`
		HasSecret      bool     `json:"has_secret"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	a.TokenPrefixes = r.TokenPrefixes
	if r.TokenPrefix != "" {
		a.TokenPrefixes = append(a.TokenPrefixes, r.TokenPrefix)
	}
	a.TokenSegment = r.TokenSegment
	a.PublicPrefixes = r.PublicPrefixes
	a.Command = r.Command
	a.HasSecret = r.HasSecret
	return nil
}

// Auto reports whether the token is found by position (no prefixes).
func (a *OriginAuth) Auto() bool { return len(a.TokenPrefixes) == 0 }

// seg is the 1-based token position in automatic mode, defaulting to 2 so paths
// loaded from storage before Normalize never produce a bad index.
func (a *OriginAuth) seg() int {
	if a.TokenSegment < 1 {
		return 2
	}
	return a.TokenSegment
}

// Normalize validates and canonicalises the auth config.
func (a *OriginAuth) Normalize() error {
	var errs []error

	prefixes, err := cleanPrefixes(a.TokenPrefixes, "token prefix")
	if err != nil {
		errs = append(errs, err)
	}
	a.TokenPrefixes = prefixes
	if len(prefixes) == 0 {
		pub, err := cleanPrefixes(a.PublicPrefixes, "public path")
		if err != nil {
			errs = append(errs, err)
		}
		a.PublicPrefixes = pub
		// Automatic mode: the token is the TokenSegment-th path segment.
		if a.TokenSegment == 0 {
			a.TokenSegment = 2
		}
		if a.TokenSegment < 1 || a.TokenSegment > 8 {
			errs = append(errs, errors.New("token_segment must be between 1 and 8"))
		}
	} else {
		a.TokenSegment = 0     // not used in prefix mode
		a.PublicPrefixes = nil // prefix mode: everything else is already public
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

// cleanPrefixes trims, dedupes and validates a list of path prefixes.
func cleanPrefixes(in []string, what string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	var err error
	for _, p := range in {
		p = strings.TrimRight(strings.TrimSpace(p), "/")
		if p == "" || seen[p] {
			continue
		}
		if len(p) > 512 || !tokenPrefixRe.MatchString(p) {
			err = errors.New(what + " must be a path of /letters-digits-_- segments (e.g. /alt-php-els)")
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) > 50 {
		err = errors.Join(err, errors.New("at most 50 entries per "+what+" list"))
	}
	return out, err
}

// Product returns the part of p before the token position in automatic mode
// (e.g. "/alt-common" for /alt-common/rpm/x), or "" when p is too shallow to
// carry a token. The origin decides per product whether a token is needed.
func (a *OriginAuth) Product(p string) string {
	segs := splitPath(p)
	if len(segs) < a.seg() {
		return ""
	}
	return "/" + strings.Join(segs[:a.seg()-1], "/")
}

// ListedPublic reports whether p is under one of the configured public prefixes.
func (a *OriginAuth) ListedPublic(p string) bool {
	for _, pre := range a.PublicPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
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

// UnderPrefix reports whether a path carries (or should carry) a token: under a
// configured prefix, or — in automatic mode — deep enough to hold the token at
// TokenSegment.
func (a *OriginAuth) UnderPrefix(p string) bool {
	if a.Auto() {
		return len(splitPath(p)) >= a.seg()
	}
	return a.matchPrefix(p) != ""
}

// MatchPrefix returns the longest configured prefix that p is under, or "".
func (a *OriginAuth) MatchPrefix(p string) string { return a.matchPrefix(p) }

// Canonical strips the token segment from a client request path, returning the
// path the file is cached under. ok is false when the path carries no token
// (outside all prefixes, or too shallow in automatic mode).
//
//	prefix mode:    /alt-php-els/<token>/rpm/x -> /alt-php-els/rpm/x
//	automatic mode: /alt-php-els/<token>/rpm/x -> /alt-php-els/rpm/x (2nd segment)
func (a *OriginAuth) Canonical(reqPath string) (string, bool) {
	if a.Auto() {
		segs := splitPath(reqPath)
		if len(segs) <= a.seg() { // need a token segment and content after it
			return reqPath, false
		}
		out := append(append([]string{}, segs[:a.seg()-1]...), segs[a.seg():]...)
		return "/" + strings.Join(out, "/"), true
	}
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

// TokenOf returns the segment of a client request path that sits at the token
// position ("" when the path is too shallow or outside all prefixes). It may be
// a real token, or an ordinary path segment when the client sent its token
// another way (HTTP Basic auth) and the path carries none.
func (a *OriginAuth) TokenOf(reqPath string) string {
	if a.Auto() {
		segs := splitPath(reqPath)
		if len(segs) < a.seg() {
			return ""
		}
		return segs[a.seg()-1]
	}
	pre := a.matchPrefix(reqPath)
	if pre == "" {
		return ""
	}
	seg, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(reqPath, pre), "/"), "/")
	return seg
}

// OriginURL builds the absolute origin URL for a canonical path, inserting the
// current token at the matching prefix (prefix mode) or at TokenSegment
// (automatic mode). A path that carries no token is fetched unchanged.
func (a *OriginAuth) OriginURL(origin, canonical, token string) string {
	return origin + (&url.URL{Path: a.InsertToken(canonical, token)}).EscapedPath()
}

// InsertToken returns canonical with token inserted at the token position (the
// matching prefix, or TokenSegment in automatic mode). A path that carries no
// token, or an empty token, is returned unchanged.
func (a *OriginAuth) InsertToken(canonical, token string) string {
	if token == "" {
		return canonical
	}
	if a.Auto() {
		segs := splitPath(canonical)
		if len(segs) < a.seg() {
			return canonical
		}
		out := append(append([]string{}, segs[:a.seg()-1]...), token)
		return "/" + strings.Join(append(out, segs[a.seg()-1:]...), "/")
	}
	if pre := a.matchPrefix(canonical); pre != "" {
		return pre + "/" + token + strings.TrimPrefix(canonical, pre)
	}
	return canonical
}

// splitPath splits a path into its non-empty segments.
func splitPath(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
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
