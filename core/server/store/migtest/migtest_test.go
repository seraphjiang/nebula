package migtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A module that opens a database with store.OpenModuleDB must freeze its migrations. Without this a new module could ship without the test and
// its first edited statement would only show up on an instance that ran the old text.
func TestEveryModuleDatabaseHasFrozenMigrations(t *testing.T) {
	root := filepath.Join("..", "..") // core/server
	dirs := map[string]bool{}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.Contains(p, string(filepath.Separator)+"store"+string(filepath.Separator)) {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "store.OpenModuleDB(") {
			dirs[filepath.Dir(p)] = true
		}
		return nil
	})
	if len(dirs) < 20 {
		t.Fatalf("found only %d module databases; the walk is broken", len(dirs))
	}
	for dir := range dirs {
		frozen := false
		files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			if strings.Contains(string(b), "migtest.Frozen(") || strings.Contains(string(b), "shippedMigrationHashes") {
				frozen = true
			}
		}
		if !frozen {
			t.Errorf("%s opens a module database but has no frozen migrations test (copy core/server/store/migtest usage, e.g. core/server/report/migrations_frozen_test.go)", dir)
		}
	}
}
