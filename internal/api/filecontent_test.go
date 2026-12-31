package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"livemirror/internal/model"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func TestFileContent(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := queue.New(queue.Config{}, st, nil, log)
	s := New(Deps{Store: st, Queue: q, Log: log})
	if err := st.CreateMirror(ctx, &model.Mirror{ID: "alma", Domains: []string{"alma.example.com"},
		Origin: "https://o.example.com", Root: root, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{"/a b.txt": "one\n", "/x.rpm": "\x00\x01"} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := st.PutFile(ctx, "alma", p, store.FileMeta{Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.ReloadMirrors(ctx); err != nil {
		t.Fatal(err)
	}
	do := func(want int, method, path string, in any) (out queue.TextFile) {
		t.Helper()
		b, _ := json.Marshal(in)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/mirrors/"+path, strings.NewReader(string(b))))
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	f := do(200, "GET", "alma/files/content?path=/a%20b.txt", nil)
	if f.Content != "one\n" || f.File.Path != "/a b.txt" {
		t.Fatalf("%+v", f)
	}
	do(415, "GET", "alma/files/content?path=/x.rpm", nil)
	do(404, "GET", "alma/files/content?path=/nope", nil)
	do(404, "GET", "nope/files/content?path=/x.rpm", nil)
	do(400, "GET", "alma/files/content?path=/../x", nil)

	in := fileContentInput{Path: "/a b.txt", Content: "two\n", BaseSHA256: f.SHA256}
	if f = do(200, "PUT", "alma/files/content", in); f.Content != "two\n" || f.File.EditedAt == nil || f.File.LockedAt == nil {
		t.Fatalf("%+v", f)
	}
	in.Content = "three\n"
	do(409, "PUT", "alma/files/content", in)
	in.Content = strings.Repeat("x", queue.MaxEditSize+1)
	do(413, "PUT", "alma/files/content", in)
	if b, _ := os.ReadFile(filepath.Join(root, "a b.txt")); string(b) != "two\n" {
		t.Fatalf("%q", b)
	}
}
