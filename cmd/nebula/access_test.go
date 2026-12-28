package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/extkv"
)

// R51-01: `nebula access snapshot purge` deletes the pre-move copies.
func TestAccessSnapshotPurgeCommand(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "nebula.db")
	_ = db
	kv, err := extkv.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.SeedSnapshotForTest("20200101T000000.000000000Z"); err != nil {
		t.Fatal(err)
	}
	kv.Close()
	var out, errb bytes.Buffer
	if code := runAccess([]string{"snapshot", "purge", "--db", db}, &out, &errb); code != 0 || !strings.Contains(out.String(), "deleted 1 ") {
		t.Fatalf("default purge: %d %q %q", code, out.String(), errb.String())
	}
	if code := runAccess([]string{"snapshot", "purge", "--all", "--older-than", "1h", "--db", db}, &out, &errb); code == 0 {
		t.Fatal("--all with --older-than must be refused")
	}
	kv, _ = extkv.Open(dir, nil)
	defer kv.Close()
	if n, _ := kv.PurgeSnapshots(context.Background(), time.Time{}); n != 0 {
		t.Fatalf("rows left: %d", n)
	}
}
