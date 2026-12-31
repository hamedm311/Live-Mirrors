package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"livemirror/internal/pathutil"
	"livemirror/internal/store"
)

var (
	// ErrBusy: the file is being downloaded right now.
	ErrBusy = errors.New("the file is being downloaded")
	// ErrNoSpace: taking the file would leave less free space than configured,
	// or exceed the mirror's quota.
	ErrNoSpace = errors.New("not enough disk space for the file")
)

// Import stores a cached file received from another server. body must deliver
// exactly meta.Size bytes; sum returns the SHA-256 the sender computed and is
// called after the last byte. Unlike a download it never evicts other files.
func (m *Manager) Import(ctx context.Context, mirrorID, reqPath string, meta store.FileMeta, body io.Reader, sum func() string) error {
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return ErrUnknownMirror
	}
	p, err := pathutil.ValidateRequestPath(reqPath)
	if err != nil {
		return err
	}
	dest, err := pathutil.FSPath(mir.Root, p)
	if err != nil {
		return err
	}
	if m.isActive(mirrorID, p) {
		return ErrBusy
	}
	if m.isLocked(ctx, mirrorID, p) {
		return ErrLocked
	}
	if meta.Size < 0 || (mir.MaxFileSize > 0 && meta.Size > mir.MaxFileSize) {
		return errors.New("the file is larger than this mirror stores")
	}
	if q := mir.MaxDiskBytes; q > 0 {
		if used, err := m.st.MirrorUsage(ctx, mirrorID); err != nil || used+meta.Size > q {
			return ErrNoSpace
		}
	}
	if info, err := fsStat(mir.Root); err != nil || info.free-meta.Size < m.reserveFor(info.total) {
		return ErrNoSpace
	}

	tmpDir := filepath.Join(mir.Root, pathutil.TmpDirName)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(tmpDir, "import-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails after the rename
	defer tmp.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(body, meta.Size+1))
	if err != nil {
		return err
	}
	if n != meta.Size {
		return fmt.Errorf("received %d bytes instead of %d", n, meta.Size)
	}
	meta.SHA256 = hex.EncodeToString(h.Sum(nil))
	if sum() != meta.SHA256 {
		return errors.New("the checksum of the received file does not match")
	}
	if err := errors.Join(tmp.Chmod(0o644), tmp.Close()); err != nil {
		return err
	}
	if !meta.LastModified.IsZero() {
		_ = os.Chtimes(tmp.Name(), meta.LastModified, meta.LastModified)
	}
	if ttl := mir.Policy(p).Revalidate; ttl > 0 {
		meta.NextCheck = time.Now().Add(ttl)
	}
	for range 3 { // an eviction may prune the (empty) directory in between
		if err = os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err = os.Rename(tmp.Name(), dest); !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	if err != nil {
		return err
	}
	return m.st.PutFile(ctx, mirrorID, p, meta)
}
