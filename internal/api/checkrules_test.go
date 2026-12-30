package api

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"livemirror/internal/model"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func TestCheckRules(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := queue.New(queue.Config{}, st, nil, log)
	s := New(Deps{Store: st, Queue: q, Log: log})

	six := model.Duration(6 * time.Hour)
	for id, rules := range map[string][]model.Rule{"alma": nil, "epel": {{Match: "*.xml", Revalidate: &six}}, "off": nil} {
		m := model.Mirror{ID: id, Domains: []string{id + ".example.com"}, Origin: "https://o.example.com", Root: "/srv/" + id,
			Enabled: id != "off", RevalidateAfter: model.DefaultRevalidate, Rules: rules}
		if err := st.CreateMirror(ctx, &m); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"/9/repodata/repomd.xml", "/9/a.rpm"} {
			if err := st.PutFile(ctx, id, p, store.FileMeta{Size: 1, NextCheck: time.Now().Add(24 * time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := q.ReloadMirrors(ctx); err != nil {
		t.Fatal(err)
	}
	// An admin asked for this one: no rule covers it, so it must stay due.
	if err := st.ScheduleCheck(ctx, "alma", "/9/a.rpm"); err != nil {
		t.Fatal(err)
	}

	must := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		code, out := call(t, s, method, path, body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		return out
	}
	due := func(mirror, p string) time.Duration {
		t.Helper()
		f, err := st.GetFile(ctx, mirror, p)
		if err != nil || f.NextCheckAt == nil {
			t.Fatalf("%s%s: %+v %v", mirror, p, f, err)
		}
		return time.Until(*f.NextCheckAt).Round(time.Hour)
	}
	wait := func(mirror, p string, want time.Duration) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); due(mirror, p) != want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s%s is due in %v, want %v", mirror, p, due(mirror, p), want)
			}
		}
	}

	const base = "/api/v1/check-rules"
	empty := must(200, "GET", base, nil)
	rule := map[string]any{"match": []string{"repomd.xml"}, "every": "1h", "enabled": true}

	pv := must(200, "POST", base+"/preview", map[string]any{"rules": []any{rule}})["rules"].([]any)[0].(map[string]any)
	if pv["files"] != 1.0 || pv["checks_per_day"] != 24.0 || len(pv["mirrors"].([]any)) != 2 || len(pv["samples"].([]any)) != 1 {
		t.Fatalf("preview: %v", pv)
	}
	if e := pv["mirrors"].([]any)[1].(map[string]any); e["id"] != "epel" || e["files"] != 0.0 || e["own"] != 1.0 {
		t.Fatalf("the own rule of epel is not reported: %v", e)
	}
	if got := must(200, "GET", base, nil); got["revision"] != empty["revision"] {
		t.Fatal("a preview was stored")
	}

	saved := must(200, "PUT", base, map[string]any{"rules": []any{rule}, "revision": empty["revision"]})
	wait("alma", "/9/repodata/repomd.xml", time.Hour)
	if d := due("epel", "/9/repodata/repomd.xml"); d != 24*time.Hour {
		t.Errorf("epel follows its own rule, but got %v", d)
	}
	if d := due("alma", "/9/a.rpm"); d != 0 {
		t.Errorf("a requested check was postponed by %v", d)
	}

	// Somebody else saved in between.
	must(409, "PUT", base, map[string]any{"rules": []any{}, "revision": empty["revision"]})
	must(400, "PUT", base, map[string]any{"rules": []any{map[string]any{"match": []string{"["}, "every": "1h"}}})
	must(400, "PUT", base, map[string]any{})

	rule["override"] = true
	saved = must(200, "PUT", base, map[string]any{"rules": []any{rule}, "revision": saved["revision"]})
	wait("epel", "/9/repodata/repomd.xml", time.Hour)

	must(200, "PUT", base, map[string]any{"rules": []any{}, "revision": saved["revision"]})
	wait("alma", "/9/repodata/repomd.xml", 24*time.Hour)
	wait("epel", "/9/repodata/repomd.xml", 6*time.Hour)
	if rules, err := st.CheckRules(context.Background()); err != nil || rules != nil {
		t.Errorf("rules left: %v %v", rules, err)
	}
}
