package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/sampledata"
)

func TestIncidentNamesNeverTouchDemoData(t *testing.T) {
	n := drillNames
	for _, demo := range []string{osLogs, osSpans} {
		if n.OSLogs == demo || n.OSSpans == demo {
			t.Fatalf("drill index collides with demo index %q", demo)
		}
	}
	if n.OSLogs != "otel-logs-drill" || n.OSSpans != "otel-traces-drill" || n.PromJob != "drill" || n.PromJob == demoNames.PromJob {
		t.Fatalf("unexpected namespace %+v", n)
	}
	if n.CHDB != "drill" {
		t.Fatalf("db %q", n.CHDB)
	}
	for _, st := range chSetup(n) {
		switch {
		case strings.HasPrefix(st, "CREATE DATABASE"):
			if !strings.HasSuffix(st, " drill") {
				t.Errorf("bad statement %q", st)
			}
		case strings.HasPrefix(st, "TRUNCATE TABLE "):
			if !strings.HasPrefix(strings.TrimPrefix(st, "TRUNCATE TABLE "), "drill.") {
				t.Errorf("truncate outside drill: %q", st)
			}
		case strings.HasPrefix(st, "CREATE TABLE IF NOT EXISTS drill."):
		default:
			t.Errorf("unexpected statement %q", st)
		}
	}
	for _, st := range chSetup(demoNames) {
		if strings.Contains(st, "drill") {
			t.Errorf("demo setup mentions drill: %q", st)
		}
	}
	// the demo constants are unchanged
	if osLogs != "otel-logs-demo" || osSpans != "otel-traces-demo" || chLogs != "otel_logs" || chTraces != "otel_traces" {
		t.Fatal("demo names changed")
	}
}

func TestKeyFileMode0600AndShape(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	k := sampledata.IncidentKey{Service: "payment", FirstBad: now, CauseWords: []string{"deploy"}, AlertFiredAt: now.Add(time.Minute)}
	b, err := encodeIncidentKey(k)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "sub", "key.json")
	if err := writeKeyFile(p, b); err != nil {
		t.Fatal(err)
	}
	// rewriting over a looser file tightens it
	os.Chmod(p, 0o644)
	if err := writeKeyFile(p, b); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(p)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["service"] != "payment" || m["firstBad"] != "2026-12-29T10:00:00Z" || m["alertFiredAt"] != "2026-12-29T10:01:00Z" || len(m["causeWords"].([]any)) != 1 || len(m) != 4 {
		t.Fatalf("shape %v", m)
	}
}

// Live check against the running dev stack; needs the stack up and NEBULA_DEVDATA_LIVE=1.
func TestSeedIncidentLive(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA_LIVE") != "1" {
		t.Skip("set NEBULA_DEVDATA_LIVE=1 to seed the live dev stack")
	}
	key := filepath.Join(t.TempDir(), "key.json")
	e := endpointsFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := runSeedIncident(ctx, e, []string{"--key-out", key}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.osCount(ctx, drillNames.OSLogs); err != nil || n == 0 {
		t.Fatalf("drill logs %d %v", n, err)
	}
	if st, err := os.Stat(key); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", st, err)
	}
}
