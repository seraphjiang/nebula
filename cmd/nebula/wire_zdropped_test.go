package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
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
	if err := os.WriteFile(filepath.Join(d, manifest.FileName), []byte(`{"id":"acme.bad"}`), 0o644); err != nil {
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
		notice: func(_ context.Context, tn, key string, vars map[string]any) {
			mu.Lock()
			got[key] = vars
			mu.Unlock()
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), wait: 5 * time.Millisecond, giveUp: 5 * time.Second,
	}
	done := make(chan struct{})
	go func() { r.raise(context.Background(), drops[0]); close(done) }()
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
	if len(got) != 2 || got["ext-dropped:t1:bad"]["extension"] != "bad" || got["ext-dropped:t2:bad"] == nil {
		t.Errorf("notices %v (one per workspace, none for the system workspace)", got)
	}
}

func TestNoticeExtIDKeepsToWhatAVariableAccepts(t *testing.T) {
	if g := noticeExtID("acme.a b\n<x>"); g != "acme.a?b??x?" {
		t.Errorf("%q", g)
	}
	if g := noticeExtID(string(make([]byte, 200))); len(g) != 80 {
		t.Errorf("%d", len(g))
	}
}
