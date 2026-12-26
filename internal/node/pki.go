// Package node joins further servers ("nodes") to this one. A node is a
// complete LiveMirror installation that serves the same mirrors under the
// same domains and takes its configuration from the primary server.
//
// SSH is used once, to install the node. From then on the primary talks to
// the node's agent over HTTPS with mutual TLS 1.3: both ends hold a
// certificate of a private CA that lives in the primary's database, so
// passwords and SSH access of the node may change freely.
package node

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"livemirror/internal/store"
)

const (
	caKey = "node.ca" // settings key of the CA (primary only)

	// Names inside the certificates. They are never resolved: each end checks
	// that the other one holds the certificate for exactly this name.
	nameSuffix  = ".livemirror.internal"
	primaryName = "primary" + nameSuffix

	nodeCertLife = 397 * 24 * time.Hour
	// renewBefore is how early the primary replaces a node's certificate.
	renewBefore    = 60 * 24 * time.Hour
	clientCertLife = 7 * 24 * time.Hour
	// Clocks of freshly installed servers are often off.
	clockSkew = 24 * time.Hour
)

func certName(nodeID string) string { return nodeID + ".node" + nameSuffix }

// CA signs the certificates of the channel between the servers.
type CA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
	pool *x509.CertPool

	mu     sync.Mutex
	client *tls.Certificate
}

type storedCA struct {
	Cert string `json:"cert"`
	Key  string `json:"key"`
}

// loadCA returns the stored CA; without one it returns nil, or creates it
// when create is set.
func loadCA(ctx context.Context, st *store.Store, create bool) (*CA, error) {
	raw, ok, err := st.GetSetting(ctx, caKey)
	if err != nil {
		return nil, err
	}
	if ok {
		var s storedCA
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return nil, fmt.Errorf("stored node CA: %w", err)
		}
		return parseCA([]byte(s.Cert), []byte(s.Key))
	}
	if !create {
		return nil, nil
	}
	certPEM, keyPEM, err := newCA()
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(storedCA{Cert: string(certPEM), Key: string(keyPEM)})
	if err := st.SetSetting(ctx, caKey, string(b)); err != nil {
		return nil, err
	}
	return parseCA(certPEM, keyPEM)
}

func newCA() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "LiveMirror node CA"},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              now.AddDate(20, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
		// Useless outside the channel, even in a system trust store.
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{nameSuffix[1:]},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = encodeKey(key)
	return encodeCert(der), keyPEM, err
}

func parseCA(certPEM, keyPEM []byte) (*CA, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("node CA: %w", err)
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || !pair.Leaf.IsCA {
		return nil, errors.New("node CA: not an ECDSA CA certificate")
	}
	ca := &CA{cert: pair.Leaf, key: key, pem: certPEM, pool: x509.NewCertPool()}
	ca.pool.AddCert(pair.Leaf)
	return ca, nil
}

// PEM is the CA certificate.
func (ca *CA) PEM() []byte { return ca.pem }

func (ca *CA) sign(pub any, name string, usage x509.ExtKeyUsage, life time.Duration) ([]byte, error) {
	now := time.Now()
	return x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: name},
		DNSNames:              []string{name},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              now.Add(life),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{usage},
		BasicConstraintsValid: true,
	}, ca.cert, pub, ca.key)
}

// SignNode issues the certificate of a node. Only the key of the request is
// used: the name comes from the primary, never from the node.
func (ca *CA) SignNode(csrPEM []byte, nodeID string) ([]byte, error) {
	blk, _ := pem.Decode(csrPEM)
	if blk == nil || blk.Type != "CERTIFICATE REQUEST" {
		return nil, errors.New("the node did not send a certificate request")
	}
	csr, err := x509.ParseCertificateRequest(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("certificate request: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("certificate request: %w", err)
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, errors.New("certificate request: an ECDSA P-256 key is required")
	}
	der, err := ca.sign(pub, certName(nodeID), x509.ExtKeyUsageServerAuth, nodeCertLife)
	if err != nil {
		return nil, err
	}
	return encodeCert(der), nil
}

// clientCert is the certificate the primary shows to nodes. It is made on
// demand, lives in memory only and is replaced before it runs out.
func (ca *CA) clientCert(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if ca.client != nil && time.Until(ca.client.Leaf.NotAfter) > clientCertLife/2 {
		return ca.client, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := ca.sign(&key.PublicKey, primaryName, x509.ExtKeyUsageClientAuth, clientCertLife)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	ca.client = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	return ca.client, nil
}

// clientTLS is the primary's side of the channel to one node.
func (ca *CA) clientTLS(nodeID string) *tls.Config {
	return &tls.Config{
		MinVersion:           tls.VersionTLS13,
		RootCAs:              ca.pool,
		ServerName:           certName(nodeID),
		GetClientCertificate: ca.clientCert,
	}
}

// serverTLS is the node's side: only a certificate of this CA made for the
// primary is let in; the certificate of another node is not.
func serverTLS(caPEM []byte, cert func() *tls.Certificate) (*tls.Config, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("invalid CA certificate")
	}
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		ClientAuth:             tls.RequireAndVerifyClientCert,
		ClientCAs:              pool,
		SessionTicketsDisabled: true, // every connection proves itself again
		NextProtos:             []string{"http/1.1"},
		GetCertificate:         func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cert(), nil },
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no client certificate")
			}
			return cs.PeerCertificates[0].VerifyHostname(primaryName)
		},
	}, nil
}

// newRequest makes a key and the matching certificate request on the node.
// The key never leaves it.
func newRequest() (csrPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "livemirror node"}}, key)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = encodeKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), keyPEM, err
}

// checkNodeCert verifies that certPEM belongs to keyPEM and was signed by
// caPEM for nodeID.
func checkNodeCert(caPEM, certPEM, keyPEM []byte, nodeID string) (tls.Certificate, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return pair, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return pair, errors.New("invalid CA certificate")
	}
	_, err = pair.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: certName(nodeID),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return pair, err
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err)
	}
	return n.Add(n, big.NewInt(1))
}

func encodeCert(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func encodeKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
