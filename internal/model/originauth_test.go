package model

import (
	"encoding/json"
	"testing"
)

func TestOriginAuthNormalize(t *testing.T) {
	ok := func(a OriginAuth) {
		t.Helper()
		if err := a.Normalize(); err != nil {
			t.Errorf("Normalize(%+v) = %v, want nil", a, err)
		}
	}
	bad := func(a OriginAuth) {
		t.Helper()
		if err := a.Normalize(); err == nil {
			t.Errorf("Normalize(%+v) = nil, want error", a)
		}
	}
	ok(OriginAuth{TokenPrefixes: []string{"/alt-php-els"}, Command: []string{"/opt/livemirror/token-helpers/cln.sh"}})
	ok(OriginAuth{TokenPrefixes: []string{"/alt-php-els/", "/alt-ruby-els", "/alt-common"}, Command: []string{"/x/h", "--watch"}})

	ok(OriginAuth{TokenPrefixes: nil, Command: []string{"/x/h"}})                      // automatic mode (no prefixes)
	bad(OriginAuth{TokenPrefixes: []string{"alt-php-els"}, Command: []string{"/x/h"}}) // no leading slash
	bad(OriginAuth{TokenPrefixes: []string{"/a//b"}, Command: []string{"/x/h"}})       // double slash
	bad(OriginAuth{TokenPrefixes: []string{"/alt-php-els"}})                           // no command
	bad(OriginAuth{TokenPrefixes: []string{"/alt-php-els"}, Command: []string{"relative"}})
	bad(OriginAuth{TokenPrefixes: []string{"/alt-php-els"}, Command: []string{"/x/../h"}}) // not clean
	bad(OriginAuth{TokenPrefixes: []string{"/alt-php-els"}, Command: []string{"/x/h\n"}})  // newline

	// Duplicates collapse; a mix of good + bad still fails.
	a := OriginAuth{TokenPrefixes: []string{"/alt-php-els", "/alt-php-els/"}, Command: []string{"/x/h"}}
	if err := a.Normalize(); err != nil || len(a.TokenPrefixes) != 1 {
		t.Errorf("dedupe: %v %v", err, a.TokenPrefixes)
	}
}

func TestOriginAuthLegacyJSON(t *testing.T) {
	var a OriginAuth
	if err := json.Unmarshal([]byte(`{"token_prefix":"/alt-php-els","command":["/x/h"]}`), &a); err != nil {
		t.Fatal(err)
	}
	if len(a.TokenPrefixes) != 1 || a.TokenPrefixes[0] != "/alt-php-els" {
		t.Fatalf("legacy token_prefix not migrated: %v", a.TokenPrefixes)
	}
}

func TestOriginAuthCanonical(t *testing.T) {
	a := &OriginAuth{TokenPrefixes: []string{"/alt-php-els"}}
	cases := []struct {
		in        string
		want      string
		wantUnder bool
	}{
		{"/alt-php-els/TOKEN/rpm/el/10/x.rpm", "/alt-php-els/rpm/el/10/x.rpm", true},
		{"/alt-php-els/TOKEN/", "/alt-php-els/", true},
		{"/alt-php-els/TOKEN", "/alt-php-els", true},
		{"/alt-php-els", "/alt-php-els", true},
		{"/other/file", "/other/file", false},
		{"/alt-php-elsX/file", "/alt-php-elsX/file", false},
	}
	for _, c := range cases {
		got, under := a.Canonical(c.in)
		if got != c.want || under != c.wantUnder {
			t.Errorf("Canonical(%q) = %q,%v want %q,%v", c.in, got, under, c.want, c.wantUnder)
		}
	}
}

func TestOriginAuthAutoMode(t *testing.T) {
	a := &OriginAuth{Command: []string{"/x/h"}} // no prefixes -> auto
	if err := a.Normalize(); err != nil {
		t.Fatal(err)
	}
	if !a.Auto() || a.TokenSegment != 2 {
		t.Fatalf("auto=%v segment=%d", a.Auto(), a.TokenSegment)
	}
	// Strip the 2nd segment (the token), whatever it is.
	if c, ok := a.Canonical("/alt-ruby-els/eyJ.payload.sig/deb/debian/10/x.deb"); !ok || c != "/alt-ruby-els/deb/debian/10/x.deb" {
		t.Fatalf("Canonical auto = %q %v", c, ok)
	}
	// Too shallow: no token.
	if _, ok := a.Canonical("/robots.txt"); ok {
		t.Fatalf("shallow path treated as token path")
	}
	// Insert our token back at position 2.
	if got := a.OriginURL("https://o", "/alt-ruby-els/deb/debian/10/x.deb", "A.B.C"); got != "https://o/alt-ruby-els/A.B.C/deb/debian/10/x.deb" {
		t.Fatalf("OriginURL auto = %q", got)
	}
	// TokenSegment=1: token is the first segment.
	b := &OriginAuth{Command: []string{"/x/h"}, TokenSegment: 1}
	if err := b.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c, ok := b.Canonical("/A.B.C/pool/x.deb"); !ok || c != "/pool/x.deb" {
		t.Fatalf("Canonical seg1 = %q %v", c, ok)
	}
	if got := b.OriginURL("https://o", "/pool/x.deb", "A.B.C"); got != "https://o/A.B.C/pool/x.deb" {
		t.Fatalf("OriginURL seg1 = %q", got)
	}
}

func TestOriginAuthOriginURL(t *testing.T) {
	a := &OriginAuth{TokenPrefixes: []string{"/alt-php-els"}}
	const origin = "https://repo.alt.tuxcare.com"
	got := a.OriginURL(origin, "/alt-php-els/rpm/el/10/x.rpm", "AAA.BBB.CCC")
	want := origin + "/alt-php-els/AAA.BBB.CCC/rpm/el/10/x.rpm"
	if got != want {
		t.Errorf("OriginURL = %q, want %q", got, want)
	}
	// A path outside the prefix is fetched with no token.
	if got := a.OriginURL(origin, "/robots.txt", "AAA.BBB.CCC"); got != origin+"/robots.txt" {
		t.Errorf("OriginURL(outside) = %q", got)
	}
	// Prefix root, no file.
	if got := a.OriginURL(origin, "/alt-php-els", "T.T.T"); got != origin+"/alt-php-els/T.T.T" {
		t.Errorf("OriginURL(root) = %q", got)
	}
}

func TestValidToken(t *testing.T) {
	if !ValidToken("eyJ0.eyJ1.sig-_AZ09") {
		t.Error("valid JWT rejected")
	}
	for _, s := range []string{"", "one.two", "a.b.c.d", "a..c", "a.b.c/d", "a.b.c "} {
		if ValidToken(s) {
			t.Errorf("ValidToken(%q) = true, want false", s)
		}
	}
}
