package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/manifest"
)

// R171-01: an extension Scan dropped gets an administrator notice in every workspace, waiting for the notification service, once per key.
func TestDroppedExtensionRaisesANoticePerWorkspace(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "bad")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, manifest.FileName), []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(dir)
	drops := cat.Dropped()
	if len(drops) != 1 {
		t.Fatalf("dropped %v", drops)
	}
	var mu sync.Mutex
	var ready bool
	got := map[string]map[string]any{}
	r := &dropNotices{
		tenants: func(context.Context) []string { return []string{"t1", "t2", audit.SystemTenant} },
		ready:   func() bool { mu.Lock(); defer mu.Unlock(); return ready },
		notice: func(_ context.Context, tn, key, _ string, vars map[string]any) {
			mu.Lock()
			got[key] = vars
			mu.Unlock()
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), wait: 5 * time.Millisecond, giveUp: 5 * time.Second,
	}
	done := make(chan struct{})
	go func() { r.raise(context.Background(), drops[0]); close(done) }()
	if drops[0].ID != "" || !drops[0].Local {
		t.Fatalf("a manifest without an id has no id, and a scanned drop is local: %+v", drops[0])
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		t.Error("a notice was written before the notification service was ready")
	}
	ready = true
	mu.Unlock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("raise never finished")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || keyed(got, "t1") == nil || keyed(got, "t1")["extension"] != "an extension directory" || keyed(got, "t2") == nil {
		t.Errorf("notices %v (one per workspace, none for the system workspace)", got)
	}
}

func keyed(m map[string]map[string]any, tn string) map[string]any {
	for k, v := range m {
		if strings.HasPrefix(k, "ext-dropped:"+tn+":") {
			return v
		}
	}
	return nil
}

func newRaiser(tenants []string) (*dropNotices, *map[string]map[string]any, *sync.Mutex) {
	var mu sync.Mutex
	got := map[string]map[string]any{}
	return &dropNotices{
		tenants: func(context.Context) []string { return tenants },
		ready:   func() bool { return true },
		notice: func(_ context.Context, tn, key, _ string, vars map[string]any) {
			mu.Lock()
			got[key] = vars
			mu.Unlock()
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), wait: time.Millisecond, giveUp: time.Second,
	}, &got, &mu
}

// R172-03: a drop of one workspace's content goes to that workspace only; a duplicate and a drop nobody ran say nothing; two different drops of one id are two notices.
func TestDropNoticesAreScopedToTheWorkspacesThatRanTheExtension(t *testing.T) {
	r, got, mu := newRaiser([]string{"A", "B", "C"})
	ctx := context.Background()
	r.raise(ctx, manifest.Dropped{ID: "acme.priv", Reason: "r1", Version: "1.0.0-x", Tenants: []string{"A"}})
	r.raise(ctx, manifest.Dropped{ID: "acme.dup", Reason: "duplicate", Duplicate: true, Local: true})
	r.raise(ctx, manifest.Dropped{ID: "acme.staged", Reason: "r", Version: "2"})
	mu.Lock()
	if len(*got) != 1 || keyed(*got, "A")["extension"] != "acme.priv" || keyed(*got, "B") != nil {
		t.Errorf("notices %v", *got)
	}
	mu.Unlock()
	r.raise(ctx, manifest.Dropped{ID: "acme.priv", Reason: "r2", Version: "1.1.0-y", Tenants: []string{"A"}})
	mu.Lock()
	if len(*got) != 2 {
		t.Errorf("a second, different drop of the same id must be a second notice: %v", *got)
	}
	mu.Unlock()
	r.raise(ctx, manifest.Dropped{ID: "acme.local", Reason: "bad", Local: true})
	mu.Lock()
	n := 0
	for k := range *got {
		if strings.Contains(k, ":acme.local:") {
			n++
		}
	}
	mu.Unlock()
	if n != 3 {
		t.Errorf("an entry of the server's own directory goes to every workspace: %d", n)
	}
}

// R172-05: starting a drop after the closer ran does nothing, and the closer does not race with a start.
func TestDropStartAfterCloseIsANoOpAndRaceFree(t *testing.T) {
	r, got, mu := newRaiser([]string{"A"})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.start(context.Background(), manifest.Dropped{ID: "a.b", Reason: "x", Local: true})
		}()
	}
	r.wait2()
	wg.Wait()
	r.start(context.Background(), manifest.Dropped{ID: "late.one", Reason: "y", Local: true})
	r.wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	for k := range *got {
		if strings.Contains(k, "late.one") {
			t.Errorf("a notice was started after close: %s", k)
		}
	}
}

func TestNoticeExtIDKeepsToWhatAVariableAccepts(t *testing.T) {
	if g := noticeExtID("acme.a b\n<x>"); g != "acme.a?b??x?" {
		t.Errorf("%q", g)
	}
	if g := noticeExtID(""); g != "an extension directory" {
		t.Errorf("%q", g)
	}
	if g := noticeExtID(string(make([]byte, 200))); len(g) != 63 {
		t.Errorf("%d", len(g))
	}
}

// R173-02: the same broken directory scanned again and again is one notice key; a different problem, version or id is another.
func TestDropKeyIsStableAcrossScansAndDistinguishesDrops(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "multi")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, manifest.FileName), []byte(`{"id":"acme.multi","name":5,"version":3,"engines":7,"web":{"entry":1},"contributes":{"nav":5},"permissions":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for i := 0; i < 40; i++ {
		cat, _ := manifest.Scan(dir)
		for _, x := range cat.Dropped() {
			keys[dropKey(x)] = true
		}
	}
	if len(keys) != 1 {
		t.Errorf("%d keys for one broken directory", len(keys))
	}
	base := manifest.Dropped{ID: "acme.x", Version: "1.0.0", Category: "name", Dir: "/a/b"}
	for name, other := range map[string]manifest.Dropped{
		"id": {ID: "acme.y", Version: "1.0.0", Category: "name", Dir: "/a/b"}, "version": {ID: "acme.x", Version: "1.1.0", Category: "name", Dir: "/a/b"},
		"category": {ID: "acme.x", Version: "1.0.0", Category: "title", Dir: "/a/b"}, "directory when there is no id": {Category: "name", Dir: "/a/c"},
	} {
		if dropKey(other) == dropKey(base) && name != "directory when there is no id" {
			t.Errorf("a different %s is the same key", name)
		}
	}
	if dropKey(manifest.Dropped{Category: "schema", Dir: "/x/one"}) == dropKey(manifest.Dropped{Category: "schema", Dir: "/x/two"}) {
		t.Error("two unreadable directories are one key")
	}
	same := base
	same.Reason = "other words"
	same.Dir = "/elsewhere"
	if dropKey(same) != dropKey(base) {
		t.Error("the reason text or the path changed the key of a drop with an id")
	}
}

// R174-04: a second, different refusal of the same category (two titles taken one after another) is its own notice; the same refusal worded again is not.
func TestDropKeyNamesWhatWasRefused(t *testing.T) {
	a := manifest.Dropped{ID: "acme.x", Version: "1.0.0", Category: "title", Reason: `contributes.nav[0].title: "Search" reads as a first-party page`}
	b := manifest.Dropped{ID: "acme.x", Version: "1.0.0", Category: "title", Reason: `contributes.nav[1].title: "Metrics" reads as a first-party page`}
	if dropKey(a) == dropKey(b) {
		t.Error("two different titles refused in turn are one key")
	}
	a2 := a
	a2.Reason = `contributes.nav[0].title: it must not read as a first-party page: "Search"`
	if dropKey(a) != dropKey(a2) {
		t.Error("the same refusal worded another way is a new key")
	}
	s1 := manifest.Dropped{ID: "acme.x", Version: "1.0.0", Category: "schema", Reason: `jsonschema validation failed: "a" "b"`}
	s2 := manifest.Dropped{ID: "acme.x", Version: "1.0.0", Category: "schema", Reason: `jsonschema validation failed: "b" "c"`}
	if dropKey(s1) != dropKey(s2) {
		t.Error("a schema drop must stay keyed by its category (its findings come in map order)")
	}
}

// R177-02b: an extension that loads under an id over the install limit is told as its own notice (it still runs), once per workspace.
func TestALongIDRaisesItsOwnNoticeNotTheNotLoadedOne(t *testing.T) {
	dir := t.TempDir()
	long := "acme." + strings.Repeat("a", 115)
	d := filepath.Join(dir, "long")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, manifest.FileName), []byte(`{"id":"`+long+`","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(dir)
	drops := cat.Dropped()
	if len(drops) != 1 || !drops[0].Loaded {
		t.Fatalf("%+v", drops)
	}
	var mu sync.Mutex
	type n struct{ tmpl, ext string }
	got := map[string]n{}
	r := &dropNotices{
		tenants: func(context.Context) []string { return []string{"t1", audit.SystemTenant} },
		ready:   func() bool { return true },
		notice: func(_ context.Context, tn, key, tmpl string, vars map[string]any) {
			mu.Lock()
			got[key] = n{tmpl, vars["extension"].(string)}
			mu.Unlock()
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), wait: time.Millisecond, giveUp: time.Second,
	}
	r.raise(context.Background(), drops[0])
	r.raise(context.Background(), drops[0]) // a restart: the same key, one row
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("notices %v", got)
	}
	for _, v := range got {
		if v.tmpl != "store.extension_id_long" || len(v.ext) != 63 || !strings.HasPrefix(long, strings.TrimSuffix(v.ext, "...")) || !strings.HasSuffix(v.ext, "...") {
			t.Errorf("%+v", v)
		}
	}
}

// R179-01: an id is shortened to 60 characters and an ellipsis once it is longer than 60; a shorter one is named whole.
func TestNoticeExtIDShortensFromSixtyOne(t *testing.T) {
	for n, want := range map[int]int{10: 10, 60: 60, 61: 63, 80: 63, 81: 63, 400: 63} {
		if got := noticeExtID("a" + strings.Repeat("b", n-1)); len(got) != want {
			t.Errorf("%d characters gave %d (%q), want %d", n, len(got), got, want)
		}
	}
	if got := noticeExtID(strings.Repeat("a", 90)); !strings.HasSuffix(got, "...") {
		t.Errorf("%q", got)
	}
}
