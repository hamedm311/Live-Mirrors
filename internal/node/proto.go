package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"regexp"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/nginxconf"
)

// DefaultPort is where the agent of a node listens.
const DefaultPort = 8687

var idRe = regexp.MustCompile(`^n[0-9a-f]{12}$`)

// Desired is the configuration a node must have. Unknown fields are ignored
// by the node, so the two servers may run different versions.
type Desired struct {
	Revision string `json:"revision"`
	Name     string `json:"name"`    // what the primary calls the node
	Primary  string `json:"primary"` // host name of the primary
	PanelURL string `json:"panel_url,omitempty"`
	// DataDir, when set, holds one directory per mirror on the node; without
	// it a mirror uses the same directory as on the primary.
	DataDir string        `json:"data_dir,omitempty"`
	Mirrors []MirrorState `json:"mirrors"`
	// CheckRules are the primary's rules for all mirrors.
	CheckRules []model.CheckRule `json:"check_rules,omitempty"`
	// Paths are the primary's file locations, which hand-edited nginx
	// configurations contain and which may differ on the node.
	Paths nginxconf.Paths `json:"paths"`
}

// MirrorState is a mirror as a node must serve it.
type MirrorState struct {
	model.Mirror
	NginxConf string `json:"nginx_conf,omitempty"`
	// NginxOutdated: the edited configuration is older than the settings.
	NginxOutdated bool `json:"nginx_outdated,omitempty"`
	// CertSHA256 identifies the certificate the mirror must serve ("" = none).
	CertSHA256 string `json:"cert_sha256,omitempty"`
}

// revision is the fingerprint of everything in the desired state.
func (d Desired) revision() string {
	d.Revision = ""
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Certificate is a certificate with its key on the way to a node.
type Certificate struct {
	FullChain string `json:"fullchain"`
	Key       string `json:"key"`
}

func (c Certificate) SHA256() string {
	sum := sha256.Sum256([]byte(c.FullChain))
	return hex.EncodeToString(sum[:])
}

// parseBundle splits PEM text into the certificate chain and its key, without
// comments, so both servers see the same bytes.
func parseBundle(b []byte) (Certificate, error) {
	var c Certificate
	for {
		var blk *pem.Block
		if blk, b = pem.Decode(b); blk == nil {
			break
		}
		switch blk.Type {
		case "CERTIFICATE":
			c.FullChain += string(pem.EncodeToMemory(&pem.Block{Type: blk.Type, Bytes: blk.Bytes}))
		case "PRIVATE KEY", "EC PRIVATE KEY", "RSA PRIVATE KEY":
			if c.Key != "" {
				return c, errors.New("more than one private key")
			}
			c.Key = string(pem.EncodeToMemory(&pem.Block{Type: blk.Type, Bytes: blk.Bytes}))
		}
	}
	if c.FullChain == "" || c.Key == "" {
		return c, errors.New("certificate or key missing")
	}
	return c, nil
}

// Token is an origin token the primary obtained; the license key it is made
// from stays there.
type Token struct {
	Value     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Status is what a node reports about itself.
type Status struct {
	ID       string    `json:"id"`
	Version  string    `json:"version"`
	Now      time.Time `json:"now"`
	Uptime   int64     `json:"uptime_seconds"` // of the daemon
	System   System    `json:"system"`
	Revision string    `json:"revision"` // of the applied configuration
	// AppliedAt is when that configuration was put in place.
	AppliedAt time.Time            `json:"applied_at,omitzero"`
	Certs     map[string]Cert      `json:"certs"` // mirror id -> certificate in place
	Mirrors   []MirrorInfo         `json:"mirrors"`
	Today     Traffic              `json:"today"`
	Jobs      map[string]int       `json:"jobs"`
	Active    int                  `json:"active"`
	Alerts    []Alert              `json:"alerts"`
	Channel   time.Time            `json:"channel_not_after"` // end of the agent certificate
	PanelURL  string               `json:"panel_url"`
	Tokens    map[string]time.Time `json:"tokens,omitempty"` // mirror id -> expiry
	Update    string               `json:"update,omitempty"` // running | failed: the last requested update
}

type Cert struct {
	SHA256   string    `json:"sha256"`
	NotAfter time.Time `json:"not_after"`
}

type MirrorInfo struct {
	ID      string   `json:"id"`
	Domains []string `json:"domains"`
	Enabled bool     `json:"enabled"`
	Files   int      `json:"files"`
	Bytes   int64    `json:"bytes"`
}

type Traffic struct {
	Hits      int64 `json:"hits"`
	Misses    int64 `json:"misses"`
	HitBytes  int64 `json:"hit_bytes"`
	MissBytes int64 `json:"miss_bytes"`
}

// Alert is an alert that is firing on the node.
type Alert struct {
	Rule     string    `json:"rule"`
	Subject  string    `json:"subject"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Message  string    `json:"message"`
	Since    time.Time `json:"since"`
}

// FileInfo describes a cached file offered to a node.
type FileInfo struct {
	Path         string    `json:"path"`
	Size         int64     `json:"size"`
	ETag         string    `json:"etag,omitempty"`
	LastModified time.Time `json:"last_modified,omitzero"`
	ContentType  string    `json:"content_type,omitempty"`
}

// JoinRequest is what the primary answers to a certificate request.
type JoinRequest struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	PrimaryIP string `json:"primary_ip"`
	Primary   string `json:"primary"`
	CA        string `json:"ca"`
	Cert      string `json:"cert"`
}
