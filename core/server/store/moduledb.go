package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
)

// OpenModuleDB opens (creating if needed) a SQLite database that belongs to one feature module
// (auth, vault, agent sessions, audit, ...), applying its own ordered migrations.
// Each module gets a separate file under dir, so modules can ship schema changes independently.
// Never edit a migration that has shipped; append a new one. An empty dir means in-memory (tests, no --db).
func OpenModuleDB(dir, name string, migrations []string) (*sql.DB, error) {
	dsn := "file:" + name + "?mode=memory&cache=shared"
	if dir != "" {
		q := url.Values{}
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "busy_timeout(5000)")
		q.Add("_pragma", "foreign_keys(1)")
		q.Add("_pragma", "synchronous(NORMAL)")
		dsn = "file:" + filepath.Join(dir, name+".db") + "?" + q.Encode()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrateDB(db, migrations); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s database: %w", name, err)
	}
	return db, nil
}

func migrateDB(db *sql.DB, migrations []string) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	if err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&cur); err != nil {
		return err
	}
	if cur > len(migrations) {
		return fmt.Errorf("schema is version %d but this binary only knows %d: refusing to open a database from a newer Nebula", cur, len(migrations))
	}
	for v := cur; v < len(migrations); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_version (version) VALUES (?)`, v+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
