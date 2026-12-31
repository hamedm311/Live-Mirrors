package queue

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/store"
)

func open(t *testing.T, e *env, p string) *TextFile {
	t.Helper()
	f, err := e.q.ReadText(bg, "da", p)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// An edit stays until the admin downloads the file again, or unlocks it and
// the next check brings the origin's version back, changed there or not.
func TestEditedFile(t *testing.T) {
	v := &versioned{}
	e := setupWith(t, v.handler, nil, func(m *model.Mirror) { m.RevalidateAfter = model.Duration(time.Hour) })
	download(t, e, "/a")
	f := open(t, e, "/a")
	if f.Content != "/a@v0" || f.SHA256 != f.File.SHA256 || f.File.EditedAt != nil {
		t.Fatalf("%+v", f)
	}
	if same, err := e.q.SaveText(bg, "da", "/a", f.Content, f.SHA256); err != nil || same.File.LockedAt != nil {
		t.Fatalf("saving without a change: %+v %v", same, err)
	}
	const text = "سلام\r\n/a@v0" // line endings stay as sent
	got, err := e.q.SaveText(bg, "da", "/a", text, f.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if r := got.File; r.EditedAt == nil || r.LockedAt == nil || r.ETag != "" || r.Size != int64(len(text)) || r.SHA256 != got.SHA256 {
		t.Fatalf("%+v", r)
	}
	st, err := os.Stat(filepath.Join(e.root, "a"))
	if err != nil || st.Mode().Perm() != 0o644 || content(t, e, "a") != text {
		t.Fatalf("%v %v %q", st, err, content(t, e, "a"))
	}
	if left, _ := os.ReadDir(filepath.Join(e.root, ".lm-tmp")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if n := due(t, e); n != 0 {
		t.Errorf("%d checks due for an edited file", n)
	}
	if _, err := e.q.SaveText(bg, "da", "/a", "other", f.SHA256); !errors.Is(err, ErrFileChanged) {
		t.Errorf("saving over a newer version: %v", err)
	}

	if _, err := e.q.Enqueue(bg, "da", "/a", EnqueueOptions{Reason: ReasonUpdate, Refresh: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return content(t, e, "a") == "/a@v0" })
	waitFor(t, func() bool { return open(t, e, "/a").File.EditedAt == nil })

	// Same size as the origin's version, which did not change.
	f = open(t, e, "/a")
	if _, err := e.q.SaveText(bg, "da", "/a", "/a@me", f.SHA256); err != nil {
		t.Fatal(err)
	}
	lock(t, e, false, "/a")
	r, _ := e.st.GetFile(bg, "da", "/a")
	e.q.checkFile(bg, r)
	waitFor(t, func() bool { return content(t, e, "a") == "/a@v0" })
	waitFor(t, func() bool { return open(t, e, "/a").File.EditedAt == nil })
}

func TestEditDropsWaitingDownloads(t *testing.T) {
	v := &versioned{}
	e := setup(t, v.handler)
	download(t, e, "/a")
	f := open(t, e, "/a")
	// Waits for its next attempt while the admin edits the file.
	if _, _, err := e.st.Enqueue(bg, "da", "/a", ReasonUpdate, time.Now().Add(time.Hour), 0, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.SaveText(bg, "da", "/a", "mine", f.SHA256); err != nil {
		t.Fatal(err)
	}
	jobs, _, err := e.st.ListJobs(bg, store.JobFilter{Search: "/a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Status == model.JobQueued {
			t.Errorf("still waiting: %+v", j)
		}
	}
}

func TestOnlyStoredTextIsEdited(t *testing.T) {
	v := &versioned{}
	e := setup(t, v.handler)
	put := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(e.root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := e.st.PutFile(bg, "da", p, store.FileMeta{Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
	}
	put("/nul", "a\x00b")
	put("/latin1", "caf\xe9")
	put("/big", strings.Repeat("x", MaxEditSize+1))
	put("/ok", "ok")
	put("/link", "x")
	outside := filepath.Join(t.TempDir(), "secret")
	if err := errors.Join(os.WriteFile(outside, []byte("secret"), 0o600), os.Remove(filepath.Join(e.root, "link")),
		os.Symlink(outside, filepath.Join(e.root, "link"))); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]error{"/nul": ErrNotText, "/latin1": ErrNotText, "/big": ErrTooLarge,
		"/link": store.ErrNotFound, "/nope": store.ErrNotFound} {
		if _, err := e.q.ReadText(bg, "da", p); !errors.Is(err, want) {
			t.Errorf("read %s: %v, want %v", p, err, want)
		}
	}
	for _, p := range []string{"/../secret", "ok", "/", "/.lm-tmp/x"} {
		if _, err := e.q.ReadText(bg, "da", p); err == nil {
			t.Errorf("read %q", p)
		}
		if _, err := e.q.SaveText(bg, "da", p, "x", ""); err == nil {
			t.Errorf("wrote %q", p)
		}
	}
	base := open(t, e, "/ok").SHA256
	for text, want := range map[string]error{"a\x00": ErrNotText, strings.Repeat("x", MaxEditSize+1): ErrTooLarge} {
		if _, err := e.q.SaveText(bg, "da", "/ok", text, base); !errors.Is(err, want) {
			t.Errorf("save: %v, want %v", err, want)
		}
	}
	if _, err := e.q.ReadText(bg, "nope", "/ok"); !errors.Is(err, ErrUnknownMirror) {
		t.Errorf("unknown mirror: %v", err)
	}
}
