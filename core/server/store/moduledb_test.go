package store

import "testing"

func TestOpenModuleDBMigratesAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	m := []string{`CREATE TABLE a (x INTEGER)`, `ALTER TABLE a ADD COLUMN y TEXT`}
	db, err := OpenModuleDB(dir, "mod", m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO a (x, y) VALUES (1, 'k')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenModuleDB(dir, "mod", m) // reopen: no re-run of migrations
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM a`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
	db.Close()
	if _, err := OpenModuleDB(dir, "mod", m[:1]); err == nil {
		t.Fatal("opening a database from a newer schema must be refused")
	}
}
