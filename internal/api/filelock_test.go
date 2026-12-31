package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func TestFileLocks(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := queue.New(queue.Config{}, st, nil, log)
	s := New(Deps{Store: st, Queue: q, Log: log})
	if err := st.CreateMirror(ctx, &model.Mirror{ID: "alma", Domains: []string{"alma.example.com"},
		Origin: "https://o.example.com", Root: t.TempDir(), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{"/a", "/b", "/c"} {
		if err := st.PutFile(ctx, "alma", p, store.FileMeta{Size: 1, NextCheck: time.Now().Add(time.Duration(i+1) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.ReloadMirrors(ctx); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string, out any) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	outcomes := func(action, body string) string {
		t.Helper()
		var res []pathResult
		do(http.MethodPost, "/api/v1/mirrors/alma/files/"+action, body, &res)
		var out []string
		for _, r := range res {
			out = append(out, r.Outcome+r.Error)
		}
		return strings.Join(out, ",")
	}
	list := func(query string) string {
		t.Helper()
		var res struct{ Files []store.FileRecord }
		do(http.MethodGet, "/api/v1/files?mirror=alma&"+query, "", &res)
		var out []string
		for _, f := range res.Files {
			if (f.LockedAt != nil) != (f.NextCheckAt == nil) {
				t.Errorf("%+v", f)
			}
			out = append(out, f.Path)
		}
		return strings.Join(out, ",")
	}
	for _, c := range [][3]string{
		{"lock", `{"paths":["/a","/nope"]}`, "locked," + store.ErrNotFound.Error()},
		{"lock", `{"paths":["/a"]}`, "locked"},
		{"delete", `{"paths":["/a"]}`, "kept_locked"},
		{"refresh", `{"paths":["/a","/b"],"check_only":true}`, "kept_locked,check_scheduled"},
		{"refresh", `{"paths":["/a"]}`, "created"}, // the admin may always update it
	} {
		if got := outcomes(c[0], c[1]); got != c[2] {
			t.Errorf("%s %s: %s, want %s", c[0], c[1], got, c[2])
		}
	}
	if got := list("locked=1"); got != "/a" {
		t.Errorf("locked files: %s", got)
	}
	if got := list("sort=check"); got != "/b,/c,/a" {
		t.Errorf("by next check: %s", got)
	}
	if got := outcomes("unlock", `{"paths":["/a"]}`); got != "unlocked" {
		t.Errorf("unlock: %s", got)
	}
	if got := list("locked=1"); got != "" {
		t.Errorf("still locked: %s", got)
	}
}
