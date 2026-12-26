package node

import (
	"context"
	"crypto/tls"

	"livemirror/internal/store"
)

// Invite stores a node and answers its certificate request, like an
// installation does after the packages.
func (m *Manager) Invite(ctx context.Context, ip string, port int, dataDir string, csr []byte) (string, JoinRequest, error) {
	n := store.Node{ID: newID(), Name: "test", IP: ip, Port: port, State: stateInstalling, Options: options{DataDir: dataDir}.String()}
	if n.IP == "127.0.0.1" { // several nodes on one address
		n.IP = "127.0.0." + map[bool]string{true: "1", false: "2"}[m.Count(ctx) == 0]
	}
	if err := m.Store.SaveNode(ctx, &n); err != nil {
		return "", JoinRequest{}, err
	}
	req, err := m.answer(ctx, n, csr, "127.0.0.1")
	if err != nil {
		return "", req, err
	}
	return n.ID, req, m.joined(ctx, n)
}

func (a *Agent) Certificate() tls.Certificate {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return *a.cert
}
