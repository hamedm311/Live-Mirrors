package queue

import (
	"context"
	"net/http"
	"sync"
	"time"

	"livemirror/internal/model"
)

// In automatic origin-auth mode the token sits at a fixed path position, but
// not every product of the origin is guarded: TuxCare serves /alt-common/...
// openly while /alt-php-els/<TOKEN>/... needs a token. Stripping a segment from
// a public path breaks it, so each product (the path before the token
// position) is classified: listed public prefixes are public, and an unknown
// product is asked once without a token. 401/403 means a token is needed; any
// other answer below 400 means the product is public. The verdict is kept in
// memory for authClassTTL.

const authClassTTL = 6 * time.Hour

type authVerdict struct {
	public bool
	at     time.Time
}

type authClasses struct {
	mu sync.Mutex
	m  map[string]authVerdict
}

func (c *authClasses) get(key string) (public, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[key]
	if !ok || time.Since(v.at) > authClassTTL {
		return false, false
	}
	return v.public, true
}

func (c *authClasses) set(key string, public bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]authVerdict{}
	}
	if len(c.m) > 4096 { // bounded: products per origin are few
		c.m = map[string]authVerdict{}
	}
	c.m[key] = authVerdict{public: public, at: time.Now()}
}

func authKey(mirrorID, product string) string { return mirrorID + "\x00" + product }

// needsToken classifies a status from a token-less origin request: known is
// false when the answer says nothing either way (404, 5xx, ...).
func needsToken(status int) (token, known bool) {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return true, true
	case status < 400:
		return false, true
	}
	return false, false
}

// publicPath reports whether path (canonical, token-free) of an automatic-mode
// mirror is fetched without a token. Unknown products are probed once.
func (m *Manager) publicPath(ctx context.Context, mir model.Mirror, path string) bool {
	a := mir.OriginAuth
	if a == nil || !a.Auto() {
		return false
	}
	if a.ListedPublic(path) {
		return true
	}
	prod := a.Product(path)
	if prod == "" {
		return true // too shallow to carry a token
	}
	key := authKey(mir.ID, prod)
	if pub, ok := m.authClass.get(key); ok {
		return pub
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, mir.FetchURL(path), nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", m.cfg.proxyUA())
	resp, err := m.probeClient().Do(req)
	if err != nil {
		return false // unknown: keep the token behaviour
	}
	resp.Body.Close()
	tok, known := needsToken(resp.StatusCode)
	if !known {
		return false
	}
	m.authClass.set(key, !tok)
	return !tok
}

func (m *Manager) probeClient() *http.Client {
	m.probeOnce.Do(func() { m.probe = m.proxyClient() })
	return m.probe
}
