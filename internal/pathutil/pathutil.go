// Package pathutil validates request paths reported by nginx and maps them
// onto a mirror's root directory without ever escaping it.
package pathutil

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// TmpDirName is the per-mirror directory (inside the root, so renames are
// atomic on the same filesystem) holding partial downloads. nginx never serves it.
const TmpDirName = ".lm-tmp"

var ErrDirectory = errors.New("path refers to a directory")

// ValidateRequestPath accepts only canonical absolute file paths ($uri as
// nginx normalizes it). It returns the path unchanged when it is acceptable.
func ValidateRequestPath(p string) (string, error) {
	switch {
	case p == "" || p[0] != '/':
		return "", errors.New("path must start with /")
	case len(p) > 4096:
		return "", errors.New("path too long")
	case !utf8.ValidString(p):
		return "", errors.New("path is not valid UTF-8")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return "", errors.New("path contains control or invalid characters")
		}
	}
	if strings.HasSuffix(p, "/") {
		return "", ErrDirectory
	}
	if path.Clean(p) != p {
		return "", errors.New("path is not canonical")
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == TmpDirName {
			return "", errors.New("path uses a reserved directory")
		}
		if len(seg) > 255 {
			return "", errors.New("path segment too long")
		}
	}
	return p, nil
}

// FSPath joins a validated request path onto root and guarantees the result
// stays strictly inside root.
func FSPath(root, p string) (string, error) {
	root = filepath.Clean(root)
	full := filepath.Join(root, filepath.FromSlash(p))
	if !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", errors.New("path escapes mirror root")
	}
	return full, nil
}
