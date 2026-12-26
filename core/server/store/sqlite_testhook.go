package store

// SchemaBump records a schema version this binary does not know. It exists only so tests can prove that a
// database written by a newer Nebula is refused; production code never calls it.
func SchemaBump(s *SQLite) (int, error) {
	v := len(migrations) + 1
	_, err := s.db.Exec(`INSERT INTO schema_version (version) VALUES (?)`, v)
	return v, err
}
