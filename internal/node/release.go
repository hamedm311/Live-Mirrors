package node

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const defaultRepo = "hamedm311/Live-Mirrors"

// releaseRe matches the versions published on GitHub.
var releaseRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$`)

// Releases finds the package of the running version for another server.
type Releases struct {
	Version string
	// Dir is the installed release of this server.
	Dir string
	// EnvFile is written by install.sh and names the repository.
	EnvFile string
	BaseURL string // tests
}

// bundle is a package file with its checksum.
type bundle struct {
	Name   string
	Path   string
	Size   int64
	SHA256 string
}

func (b *bundle) Close() { os.Remove(b.Path) }

// Package returns the package for arch in a temporary file. The files this
// server was installed from are used when they fit; otherwise the published
// release is downloaded and its checksum verified.
func (r Releases) Package(ctx context.Context, arch string) (*bundle, error) {
	name := fmt.Sprintf("livemirror_%s_linux_%s.tar.gz", r.Version, arch)
	have, err := os.ReadFile(filepath.Join(r.Dir, "VERSION"))
	if err == nil && strings.TrimSpace(string(have)) == r.Version && arch == runtime.GOARCH {
		return r.pack(name)
	}
	if !releaseRe.MatchString(r.Version) {
		return nil, fmt.Errorf("no package of version %s for %s: this server does not run a published release", r.Version, arch)
	}
	return r.download(ctx, name)
}

func (r Releases) pack(name string) (*bundle, error) {
	return tempBundle(name, func(w io.Writer) error {
		gz := gzip.NewWriter(w)
		tw := tar.NewWriter(gz)
		top := strings.TrimSuffix(name, ".tar.gz")
		root, err := filepath.EvalSymlinks(r.Dir)
		if err != nil {
			return err
		}
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !d.IsDir() && !info.Mode().IsRegular() {
				return nil
			}
			h, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			h.Name = filepath.ToSlash(filepath.Join(top, rel))
			h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "root", "root"
			if d.IsDir() {
				h.Name += "/"
				return tw.WriteHeader(h)
			}
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(tw, f)
			return err
		})
		return errors.Join(err, tw.Close(), gz.Close())
	})
}

// url is where the published files of the running version are.
func (r Releases) url() string {
	base := r.BaseURL
	if base == "" {
		base = "https://github.com/" + r.repo() + "/releases/download"
	}
	return base + "/" + r.Version + "/"
}

func (r Releases) download(ctx context.Context, name string) (*bundle, error) {
	base := r.url()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	get := func(file string, max int64, w io.Writer) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+file, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s: HTTP %d", base+file, resp.StatusCode)
		}
		n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
		if err == nil && n > max {
			err = fmt.Errorf("%s is too large", file)
		}
		return err
	}
	var sums strings.Builder
	if err := get("SHA256SUMS", 64<<10, &sums); err != nil {
		return nil, fmt.Errorf("checksums of the release: %w", err)
	}
	want := ""
	for _, line := range strings.Split(sums.String(), "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("release %s has no package %s", r.Version, name)
	}
	b, err := tempBundle(name, func(w io.Writer) error { return get(name, 512<<20, w) })
	if err != nil {
		return nil, err
	}
	if b.SHA256 != want {
		b.Close()
		return nil, fmt.Errorf("the checksum of %s does not match", name)
	}
	return b, nil
}

func (r Releases) repo() string {
	b, _ := os.ReadFile(r.EnvFile)
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "REPO="); ok && regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(v) {
			return v
		}
	}
	return defaultRepo
}

func tempBundle(name string, write func(io.Writer) error) (*bundle, error) {
	f, err := os.CreateTemp("", "livemirror-node-*.tar.gz")
	if err != nil {
		return nil, err
	}
	b := &bundle{Name: name, Path: f.Name()}
	h := sha256.New()
	err = write(io.MultiWriter(f, h))
	if info, serr := f.Stat(); serr == nil {
		b.Size = info.Size()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		b.Close()
		return nil, err
	}
	b.SHA256 = hex.EncodeToString(h.Sum(nil))
	return b, nil
}
