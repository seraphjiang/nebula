package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// userColumn is what can hold a person: ids and names of people, in any module database. Deliberately wide; a column that only looks like one
// is claimed with a `kept:` reason like any other.
var userColumn = regexp.MustCompile(`^(user|user_id|username|user_name|owner|owner_id|principal|pid|subject_id|actor|author|author_id|author_name|creator|reviewer|bound_user|display_name|contact|email|allowed_users|(created|updated|approved|resolved|ack|started|added|granted|verified|revoked|yanked|used|reviewed|installed|published|changed|set|decided)_by)$`)

// R143-02: every table of every module database that has a column which can hold a person is claimed by an erasure hook or listed as kept with a
// reason (erasure.go). The schemas are read from the databases of a real server, so a module added later is covered without editing this test.
func TestUserDataIsClaimed(t *testing.T) {
	dir := t.TempDir()
	s := startRealServer(t, "NEBULA_DB="+filepath.Join(dir, "nebula.db"))
	_ = s
	files, _ := filepath.Glob(filepath.Join(dir, "*.db"))
	if len(files) < 15 {
		t.Fatalf("only %d databases in the data directory: %v", len(files), files)
	}
	seen := map[string]bool{}
	var missing []string
	for _, f := range files {
		db, err := sql.Open("sqlite", "file:"+f+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query(`SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type='table' AND m.name NOT LIKE 'sqlite_%'`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var tb, col string
			if err := rows.Scan(&tb, &col); err != nil {
				t.Fatal(err)
			}
			if !userColumn.MatchString(col) {
				continue
			}
			key := filepath.Base(f) + "/" + tb + "." + col
			seen[key] = true
			if _, ok := userDataClaims[key]; !ok {
				missing = append(missing, key)
			}
		}
		rows.Close()
		db.Close()
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("columns that can hold a person are not claimed in cmd/nebula/erasure.go (add `hook:<name>` or `kept:<reason>`):\n  %s", strings.Join(missing, "\n  "))
	}
	for k := range userDataClaims {
		if !seen[k] {
			t.Errorf("claim %s names a column that does not exist (or does not look like a person column): remove or fix it", k)
		}
	}
}

// Every claim is well formed, hooks exist, kept reasons say why, and every hook is registered by some wire file.
func TestUserDataClaimsAreWellFormed(t *testing.T) {
	wire := ""
	files, _ := filepath.Glob("wire_*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		wire += string(b)
	}
	for k, v := range userDataClaims {
		switch {
		case strings.HasPrefix(v, hook):
			name := strings.TrimPrefix(v, hook)
			if _, ok := erasureHooks[name]; !ok {
				t.Errorf("%s: hook %q is not in erasureHooks", k, name)
			}
		case strings.HasPrefix(v, kept):
			r := strings.TrimPrefix(v, kept)
			if !(strings.HasPrefix(r, "attribution: ") || strings.HasPrefix(r, "chain: ") || strings.HasPrefix(r, "ended: ")) || len(r) < 20 {
				t.Errorf("%s: a kept claim starts with attribution:, chain: or ended: and gives the reason (%q)", k, r)
			}
		default:
			t.Errorf("%s: claim must start with hook: or kept: (%q)", k, v)
		}
	}
	for name := range erasureHooks {
		if name == "auth" {
			continue // DeleteUser itself
		}
		if !strings.Contains(wire, `claimUserData(env.Services.Identity, "`+name+`"`) && !strings.Contains(wire, `claimUserData(id, "`+name+`"`) {
			t.Errorf("erasure hook %q is not registered by any wire_*.go file", name)
		}
	}
}
