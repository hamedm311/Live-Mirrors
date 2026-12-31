package queue

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"livemirror/internal/pathutil"
	"livemirror/internal/store"
)

// MaxEditSize bounds the files the admin can edit. Sent as JSON, a text of
// this size still fits the 1 MiB request limit of the panel and its nginx site.
const MaxEditSize = 512 << 10

var (
	ErrNotText     = errors.New("the file is not UTF-8 text")
	ErrTooLarge    = fmt.Errorf("the file is larger than %d KiB and cannot be edited", MaxEditSize>>10)
	ErrFileChanged = errors.New("the file changed since it was opened")
)

// TextFile is a stored text file, opened for editing.
type TextFile struct {
	File    store.FileRecord `json:"file"`
	Content string           `json:"content"`
	// SHA256 identifies the content; saving names the version it is based on.
	SHA256 string `json:"sha256"`
}

func isText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

func sumOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ReadText returns the content of a stored text file.
func (m *Manager) ReadText(ctx context.Context, mirrorID, reqPath string) (*TextFile, error) {
	_, f, b, err := m.readStored(ctx, mirrorID, reqPath)
	if err != nil {
		return nil, err
	}
	if !isText(b) {
		return nil, ErrNotText
	}
	return &TextFile{File: f, Content: string(b), SHA256: sumOf(b)}, nil
}

func (m *Manager) readStored(ctx context.Context, mirrorID, reqPath string) (dest string, f store.FileRecord, b []byte, err error) {
	mir, ok := m.mirror(mirrorID)
	if !ok {
		return "", f, nil, ErrUnknownMirror
	}
	p, err := pathutil.ValidateRequestPath(reqPath)
	if err != nil {
		return "", f, nil, err
	}
	if dest, err = pathutil.FSPath(mir.Root, p); err != nil {
		return "", f, nil, err
	}
	if f, err = m.st.GetFile(ctx, mirrorID, p); err != nil {
		return "", f, nil, err
	}
	st, err := os.Lstat(dest)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && !st.Mode().IsRegular():
		return "", f, nil, store.ErrNotFound
	case err != nil:
		return "", f, nil, err
	case st.Size() > MaxEditSize:
		return "", f, nil, ErrTooLarge
	}
	b, err = os.ReadFile(dest)
	return dest, f, b, err
}

// SaveText replaces the content of a stored text file with the admin's edit
// and locks the file, so the origin's version does not come back by itself.
// base is the SHA-256 of the content that was edited.
func (m *Manager) SaveText(ctx context.Context, mirrorID, reqPath, text, base string) (*TextFile, error) {
	body := []byte(text)
	if len(body) > MaxEditSize {
		return nil, ErrTooLarge
	}
	if !isText(body) {
		return nil, ErrNotText
	}
	m.lockMu.Lock() // nothing automatic changes or deletes the file meanwhile
	defer m.lockMu.Unlock()
	if m.isActive(mirrorID, reqPath) {
		return nil, ErrBusy
	}
	dest, f, old, err := m.readStored(ctx, mirrorID, reqPath)
	if errors.Is(err, ErrTooLarge) {
		return nil, ErrFileChanged
	}
	if err != nil {
		return nil, err
	}
	if sumOf(old) != base {
		return nil, ErrFileChanged
	}
	sum := sumOf(body)
	if sum == base { // nothing was edited
		return &TextFile{File: f, Content: text, SHA256: sum}, nil
	}

	mir, _ := m.mirror(mirrorID)
	tmpDir := filepath.Join(mir.Root, pathutil.TmpDirName)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(tmpDir, "edit-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name()) // fails after the rename
	_, err = tmp.Write(body)
	if err := errors.Join(err, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return nil, err
	}
	err = m.st.SaveEdit(ctx, mirrorID, f.Path, int64(len(body)), sum, time.Now(), func() error { return os.Rename(tmp.Name(), dest) })
	if err != nil {
		return nil, err
	}
	m.stopRefreshes(mirrorID, map[string]bool{f.Path: true})
	m.log.Info("file edited by admin", "mirror", mirrorID, "path", f.Path, "bytes", len(body), "old_sha256", base, "sha256", sum)
	if f, err = m.st.GetFile(ctx, mirrorID, f.Path); err != nil {
		return nil, err
	}
	return &TextFile{File: f, Content: text, SHA256: sum}, nil
}
