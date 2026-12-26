package nginxconf

import (
	"bytes"
	"slices"
	"strings"

	"livemirror/internal/model"
)

// Paths are the locations a site configuration refers to. They differ
// between servers (distributions, resolvers).
type Paths struct {
	TrustedCA    string `json:"trusted_ca"`
	LogDir       string `json:"log_dir"`
	AcmeRoot     string `json:"acme_root"`
	NotifySocket string `json:"notify_socket"`
	ProxySocket  string `json:"proxy_socket"`
	Resolver     string `json:"resolver"`
}

func (s Settings) Paths() Paths {
	r, _ := s.Resolvers()
	return Paths{TrustedCA: s.TrustedCA, LogDir: s.LogDir, AcmeRoot: s.AcmeRoot, NotifySocket: s.NotifySocket,
		ProxySocket: s.ProxySocket, Resolver: r}
}

// Translate rewrites a hand-edited configuration written on another server,
// where the mirror was from and the paths were there, for this server.
func (s Settings) Translate(text string, there Paths, from, to model.Mirror) (string, error) {
	here := s.Paths()
	pairs := [][2]string{
		{there.TrustedCA, here.TrustedCA}, {there.LogDir, here.LogDir}, {there.AcmeRoot, here.AcmeRoot},
		{there.NotifySocket, here.NotifySocket}, {there.ProxySocket, here.ProxySocket},
		{from.Root, to.Root}, {from.TLSCert, to.TLSCert}, {from.TLSKey, to.TLSKey},
	}
	if there.Resolver != "" && here.Resolver != "" {
		pairs = append(pairs, [2]string{"resolver " + there.Resolver, "resolver " + here.Resolver})
	}
	acme, err := s.acmeUpstream()
	if err != nil {
		return "", err
	}
	if acme != "" {
		// Before the paths: the block names the challenge directory.
		text = strings.Replace(text, acmeBlock(siteData{AcmeRoot: there.AcmeRoot}), acmeBlock(siteData{AcmeRoot: there.AcmeRoot, AcmeUpstream: acme}), 1)
	}
	return replaceWords(text, pairs), nil
}

// MoveChallenges makes a hand-edited configuration that sends the certbot
// challenges to the server at from send them to the one at to ("" = answer
// them here).
func (s Settings) MoveChallenges(text, from, to string) (string, error) {
	block := func(ip string) (string, error) {
		s.AcmeUpstream = func() string { return ip }
		up, err := s.acmeUpstream()
		return acmeBlock(siteData{AcmeRoot: s.AcmeRoot, AcmeUpstream: up}), err
	}
	old, err := block(from)
	if err != nil {
		return "", err
	}
	next, err := block(to)
	return strings.Replace(text, old, next, 1), err
}

func acmeBlock(d siteData) string {
	var b bytes.Buffer
	_ = siteTmpl.ExecuteTemplate(&b, "acme", d)
	return b.String()
}

// replaceWords replaces the first element of each pair by the second in one
// pass (a replacement is never replaced again), only where it stands as a
// whole path: /mnt/a is not found in /mnt/ab, but it is in /mnt/a/x.
func replaceWords(text string, pairs [][2]string) string {
	pairs = slices.DeleteFunc(slices.Clone(pairs), func(p [2]string) bool { return p[0] == "" || p[1] == "" || p[0] == p[1] })
	if len(pairs) == 0 {
		return text
	}
	// The longest match wins: a certificate inside a directory that moves too.
	slices.SortStableFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	inWord := func(c byte) bool {
		return c == '.' || c == '_' || c == '-' || c == '@' || c == '+' ||
			c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	var out strings.Builder
next:
	for i := 0; i < len(text); {
		if i == 0 || !inWord(text[i-1]) {
			for _, p := range pairs {
				if rest, ok := strings.CutPrefix(text[i:], p[0]); ok && (rest == "" || !inWord(rest[0])) {
					out.WriteString(p[1])
					i += len(p[0])
					continue next
				}
			}
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}
