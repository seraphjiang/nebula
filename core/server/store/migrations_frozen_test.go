package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"
)

// frozenMigrations are the sha256 of the SQLite store migrations as deployed. A shipped migration must never change; append a new one and add
// its hash here (AGENTS.md rule 7a). This package cannot use store/migtest (it would import itself), so the checks are written out.
var frozenMigrations = []string{
	"ea9df6aafd7673a37a38190359f73aec2cf0b3f1892f63d6d66f41ae8a533dce",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	if len(migrations) < len(frozenMigrations) {
		t.Fatalf("migrations shrank: %d < %d", len(migrations), len(frozenMigrations))
	}
	for i, want := range frozenMigrations {
		sum := sha256.Sum256([]byte(migrations[i]))
		if hex.EncodeToString(sum[:]) != want {
			t.Fatalf("migration %d was edited after it shipped; append a new migration instead", i+1)
		}
	}
}

// A database left at any earlier version opens and upgrades: the first i migrations are applied the way an older binary did (one
// transaction each, a schema_version row after each), then the current binary opens the same file.
func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	for i := 1; i <= len(migrations); i++ {
		path := filepath.Join(t.TempDir(), "n.db")
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE schema_version (version INTEGER NOT NULL)`); err != nil {
			t.Fatal(err)
		}
		for v := 0; v < i; v++ {
			if _, err := db.Exec(migrations[v]); err != nil {
				t.Fatalf("migration %d: %v", v+1, err)
			}
			if _, err := db.Exec(`INSERT INTO schema_version (version) VALUES (?)`, v+1); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
		cur, err := OpenSQLite(path)
		if err != nil {
			t.Fatalf("upgrade from version %d: %v", i, err)
		}
		cur.Close()
	}
}
