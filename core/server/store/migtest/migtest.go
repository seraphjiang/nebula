// Package migtest is the test side of the append only rule for module databases (store.OpenModuleDB): a migration that has shipped must never
// change, and a database made by any earlier schema must upgrade to the current one. A module freezes its migrations with Frozen and Upgrades in
// a test file (see core/server/center/migrations_test.go for the first user and docs in AGENTS.md rule 7a).
package migtest

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"nebula.dev/nebula/core/server/store"
)

// Hashes returns the sha256 of every migration, for writing the frozen list the first time.
func Hashes(migrations []string) []string {
	out := make([]string, len(migrations))
	for i, m := range migrations {
		s := sha256.Sum256([]byte(m))
		out[i] = hex.EncodeToString(s[:])
	}
	return out
}

// Frozen fails when a shipped migration (one with a hash in frozen) was edited or removed. New migrations are appended after the frozen ones;
// add their hashes to frozen in the commit that ships them.
func Frozen(t *testing.T, migrations, frozen []string) {
	t.Helper()
	if len(migrations) < len(frozen) {
		t.Fatalf("migrations shrank: %d < %d", len(migrations), len(frozen))
	}
	got := Hashes(migrations)
	for i, want := range frozen {
		if got[i] != want {
			t.Fatalf("migration %d was edited after it shipped; append a new migration instead", i+1)
		}
	}
}

// Upgrades opens one database file through every prefix of the migration list in turn (the schema as an instance that stopped at version i
// would have it) and finally through the whole list, so every step runs on a database that an older binary created, not only on an empty one.
func Upgrades(t *testing.T, name string, migrations []string) {
	t.Helper()
	dir := t.TempDir()
	for i := 1; i <= len(migrations); i++ {
		db, err := store.OpenModuleDB(dir, name, migrations[:i])
		if err != nil {
			t.Fatalf("upgrade to version %d of %d: %v", i, len(migrations), err)
		}
		db.Close()
	}
	db, err := store.OpenModuleDB(dir, name, migrations)
	if err != nil {
		t.Fatalf("reopen at the current version: %v", err)
	}
	var v int
	if err := db.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Fatalf("schema version %d (%v), want %d", v, err, len(migrations))
	}
	db.Close()
}
