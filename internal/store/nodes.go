package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Node is a server that holds a copy of this one.
type Node struct {
	ID    string
	Name  string
	IP    string
	Port  int
	State string // installing | active | failed
	// Options and Status are JSON owned by the node package.
	Options string
	Status  string
	// HostKey is the SSH host key fingerprint seen during the installation.
	HostKey    string
	Error      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastSeenAt time.Time
}

const nodeCols = `id, name, ip, port, state, options, status, host_key, error, created_at, updated_at, last_seen_at`

func scanNode(sc scanner) (Node, error) {
	var n Node
	var created, updated, seen int64
	err := sc.Scan(&n.ID, &n.Name, &n.IP, &n.Port, &n.State, &n.Options, &n.Status, &n.HostKey, &n.Error,
		&created, &updated, &seen)
	n.CreatedAt, n.UpdatedAt, n.LastSeenAt = fromUnix(created), fromUnix(updated), fromUnix(seen)
	return n, err
}

func (s *Store) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNode(ctx context.Context, id string) (Node, error) {
	n, err := scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrNotFound
	}
	return n, err
}

// SaveNode inserts or updates a node. ErrConflict: another node has its IP.
func (s *Store) SaveNode(ctx context.Context, n *Node) error {
	n.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	if n.CreatedAt.IsZero() {
		n.CreatedAt = n.UpdatedAt
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO nodes (`+nodeCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET name=excluded.name, ip=excluded.ip, port=excluded.port, state=excluded.state,
		options=excluded.options, status=excluded.status, host_key=excluded.host_key, error=excluded.error,
		updated_at=excluded.updated_at, last_seen_at=excluded.last_seen_at`,
		n.ID, n.Name, n.IP, n.Port, n.State, n.Options, n.Status, n.HostKey, n.Error,
		unix(n.CreatedAt), unix(n.UpdatedAt), unix(n.LastSeenAt))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrConflict
	}
	return err
}

func (s *Store) DeleteNode(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	return err
}
