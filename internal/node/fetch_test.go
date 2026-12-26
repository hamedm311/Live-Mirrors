package node

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The new server downloads the published package itself; whatever goes wrong
// there, this server sends its own.
func TestPackageFromGitHubFirst(t *testing.T) {
	const version = "v9.8.7"
	name := "livemirror_" + version + "_linux_" + runtime.GOARCH + ".tar.gz"
	pkg := make([]byte, 3<<20)
	_, _ = rand.Read(pkg)
	sum := sha256.Sum256(pkg)
	good := hex.EncodeToString(sum[:]) + "  " + name + "\n"
	files := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/dl/"+version+"/", func(w http.ResponseWriter, r *http.Request) { // GitHub redirects too
		http.Redirect(w, r, "/files/"+filepath.Base(r.URL.Path), http.StatusFound)
	})
	mux.HandleFunc("/files/", func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.Copy(w, strings.NewReader(body))
	})
	web := httptest.NewTLSServer(mux)
	defer web.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: web.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CURL_CA_BUNDLE", ca) // the test's SSH server runs commands here

	release := t.TempDir()
	for f, text := range map[string]string{"VERSION": version, "install.sh": "echo installer\n"} {
		if err := os.WriteFile(filepath.Join(release, f), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := startSSH(t, "root", "pw")
	r, _, err := dialSSH(t.Context(), "127.0.0.1", Login{User: "root", Password: "pw", Port: srv.port})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	for _, c := range []struct {
		name, sums, pkg, base, log string
		github                     bool
	}{
		{"published", "0000  other.tar.gz\n" + good, string(pkg), web.URL + "/dl", "", true},
		{"damaged", good, "something else", web.URL + "/dl", "checksum does not match", false},
		{"no package", "0000  other.tar.gz\n", string(pkg), web.URL + "/dl", "the release has no", false},
		{"no release", "", "", web.URL + "/none", "404", false},
		{"blocked", "", "", "https://127.0.0.1:1", "curl: (7)", false},
	} {
		clear(files)
		files["SHA256SUMS"], files[name] = c.sums, c.pkg
		m := &Manager{ManagerDeps: ManagerDeps{Version: version, Log: slog.New(slog.DiscardHandler), Releases: Releases{Version: version, Dir: release, BaseURL: c.base}}}
		s := newSetup(func() {}, "")
		s.begin("upload")
		dir, err := m.upload(t.Context(), r, runtime.GOARCH, s)
		if dir != "" {
			defer os.RemoveAll(dir)
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got, _ := os.ReadFile(filepath.Join(dir, name))
		if bytes.Equal(got, pkg) != c.github {
			t.Errorf("%s: from GitHub = %v", c.name, !c.github)
		}
		have := sha256.Sum256(got)
		sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
		if string(sums) != hex.EncodeToString(have[:])+"  "+name+"\n" {
			t.Errorf("%s: SHA256SUMS is %q", c.name, sums)
		}
		if script, _ := os.ReadFile(filepath.Join(dir, "install.sh")); string(script) != "echo installer\n" {
			t.Errorf("%s: install.sh is %q", c.name, script)
		}
		step := s.view().Steps[2]
		if step.ID != "upload" || strings.Contains(step.Note, "از GitHub") != c.github || !strings.Contains(strings.Join(step.Log, "\n"), c.log) {
			t.Errorf("%s: %+v", c.name, step)
		}
		if c.github && (step.Done == 0 || step.Total != int64(len(pkg))) {
			t.Errorf("%s: progress %d of %d", c.name, step.Done, step.Total)
		}
	}
}
