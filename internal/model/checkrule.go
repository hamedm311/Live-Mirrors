package model

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

var checkRuleIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

const (
	maxCheckRules    = 100
	maxCheckPatterns = 50
	maxCheckInterval = 3650 * 24 * time.Hour
)

// CheckRule sets how often files are compared with the origin, for every
// mirror at once. Among the rules of the server the first match decides; a
// rule of the mirror itself is more specific and wins, unless Override is set.
type CheckRule struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Match lists the files; one matching pattern is enough. Forms:
	//   - "repomd.xml", "*.db"  no slash: the file name, in any directory
	//   - "repodata/*.xml"      the end of the path, in any directory
	//   - "repodata/"           everything below a directory of that name
	//   - "/a/*/b.tgz", "/a/"   from the top: a full path, or a prefix
	Match   []string `json:"match"`
	Every   Duration `json:"every"` // 0 = never
	Enabled bool     `json:"enabled"`
	// Mirrors limits the rule to these, Except leaves these out; with
	// neither it covers every mirror, also ones created later.
	Mirrors []string `json:"mirrors,omitempty"`
	Except  []string `json:"except,omitempty"`
	// Override: also decide for files a rule of the mirror itself matches.
	Override bool `json:"override,omitempty"`
}

// Covers reports whether the rule is meant for a mirror.
func (r CheckRule) Covers(mirrorID string) bool {
	if len(r.Mirrors) > 0 {
		return slices.Contains(r.Mirrors, mirrorID)
	}
	return !slices.Contains(r.Except, mirrorID)
}

func (r CheckRule) Matches(p string) bool {
	for _, pat := range r.Match {
		if matchAnywhere(pat, p) {
			return true
		}
	}
	return false
}

// matchAnywhere is Rule.Matches plus patterns with a slash that do not start
// at the top: mirrors keep the same files in different directories.
func matchAnywhere(pat, p string) bool {
	if strings.HasPrefix(pat, "/") || !strings.Contains(pat, "/") {
		return Rule{Match: pat}.Matches(p)
	}
	if strings.HasSuffix(pat, "/") {
		return strings.Contains(p, "/"+pat)
	}
	// Compare as many trailing segments as the pattern has.
	i := len(p)
	for range strings.Count(pat, "/") + 1 {
		if i = strings.LastIndexByte(p[:i], '/'); i < 0 {
			return false
		}
	}
	ok, _ := path.Match(pat, p[i+1:])
	return ok
}

// NormalizeCheckRules validates the rules and brings them into canonical
// form. Rules without an id get one.
func NormalizeCheckRules(rules []CheckRule) ([]CheckRule, error) {
	if len(rules) > maxCheckRules {
		return nil, fmt.Errorf("at most %d rules", maxCheckRules)
	}
	out := make([]CheckRule, 0, len(rules))
	var errs []error
	ids := map[string]bool{}
	for _, r := range rules {
		ids[r.ID] = true
	}
	seen := map[string]bool{}
	for i, r := range rules {
		fail := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("rule %d: "+format, append([]any{i + 1}, a...)...))
		}
		if r.ID == "" {
			for n := 1; r.ID == "" || ids[r.ID]; n++ {
				r.ID = fmt.Sprintf("r%d", n)
			}
			ids[r.ID] = true
		}
		if !checkRuleIDRe.MatchString(r.ID) {
			fail("invalid id %q", r.ID)
		} else if seen[r.ID] {
			fail("duplicate id %q", r.ID)
		}
		seen[r.ID] = true
		r.Name = strings.TrimSpace(r.Name)
		if len([]rune(r.Name)) > 80 || strings.ContainsFunc(r.Name, func(c rune) bool { return c < ' ' }) {
			fail("the name must be one line of at most 80 characters")
		}
		r.Match = cleanList(r.Match)
		if len(r.Match) == 0 {
			fail("at least one file pattern is required")
		} else if len(r.Match) > maxCheckPatterns {
			fail("at most %d file patterns", maxCheckPatterns)
		}
		for _, pat := range r.Match {
			if !validPattern(pat) {
				fail("invalid pattern %q", pat)
			}
		}
		if r.Every != 0 && (r.Every.D() < time.Minute || r.Every.D() > maxCheckInterval) {
			fail("the interval must be 0 (never) or between 1m and 3650d")
		}
		r.Mirrors, r.Except = cleanList(r.Mirrors), cleanList(r.Except)
		if len(r.Mirrors) > 0 && len(r.Except) > 0 {
			fail("mirrors and except are exclusive")
		}
		for _, id := range append(slices.Clone(r.Mirrors), r.Except...) {
			if !idRe.MatchString(id) {
				fail("invalid mirror id %q", id)
			}
		}
		out = append(out, r)
	}
	return out, errors.Join(errs...)
}

func validPattern(pat string) bool {
	_, err := path.Match(pat, "")
	return err == nil && pat != "" && len(pat) <= 512 && !strings.ContainsAny(pat, "\x00\n\r")
}

// cleanList trims the entries and drops empty and repeated ones.
func cleanList(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// CheckDecision tells which rule sets the interval of a file.
type CheckDecision struct {
	Policy
	// Rule is the index in the rules given to Decide of the first match, or
	// -1. Own is set when a rule of the mirror itself decides instead of it.
	Rule int
	Own  bool
}

// Decide applies the server's rules on top of the mirror's own settings. Rules
// that are disabled or not meant for this mirror are skipped.
func (m *Mirror) Decide(rules []CheckRule, p string) CheckDecision {
	d := CheckDecision{Rule: -1}
	d.Policy, d.Own = m.ownPolicy(p)
	for i, r := range rules {
		if !r.Enabled || !r.Covers(m.ID) || !r.Matches(p) {
			continue
		}
		d.Rule = i
		// Only the interval is set here: what a mirror does not store stays so.
		if !d.NoStore && (!d.Own || r.Override) {
			d.Revalidate, d.Own = r.Every.D(), false
		}
		break
	}
	return d
}
