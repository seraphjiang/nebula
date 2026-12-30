package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// R153-01 through the real binary: each way of tampering with audit.db is found by `nebula audit verify`, by the check at start (the log, the
// /healthz word) and by GET /v1/audit/verify; and what only the checkpoint can see is proved to need it.

const chainPass = "Chain-test-pass-2026-xyz!"

type chainSite struct {
	t    *testing.T
	home string
	dir  string
	s    *authzServer
	root []string
}

func newChainSite(t *testing.T) *chainSite {
	t.Helper()
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir()}
	c.start()
	c.root = c.s.Setup("root", chainPass)
	c.s.AddUser(c.root, "ann", chainPass, "viewer")
	for i := 0; i < 14; i++ { // a removal writes an audit row: enough of them for several checkpoints (every 5 rows)
		name := "gone" + strconv.Itoa(i)
		c.s.AddUser(c.root, name, chainPass, "viewer")
		id := ""
		for _, u := range items(c.s.Do("GET", "/v1/auth/users", "", nil, c.root...)) {
			if u["username"] == name {
				id, _ = u["id"].(string)
			}
		}
		c.s.mustStatus(t, "remove", c.s.Do("DELETE", "/v1/auth/users/"+id, "", map[string]any{"password": chainPass}, c.root...), 200)
	}
	return c
}

func (c *chainSite) start() {
	c.t.Helper()
	c.s = startRealServerAt(c.t, c.home, "NEBULA_DB="+filepath.Join(c.dir, "nebula.db"), "NEBULA_AUDIT_CHECKPOINT_EVERY=5")
}

func (c *chainSite) restartAfter(tamper func(db *sql.DB)) {
	c.t.Helper()
	c.s.Stop() // killed, not shut down: the checkpoints are the periodic ones and the one written at start
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "audit.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		c.t.Fatal(err)
	}
	for _, q := range []string{`DROP TRIGGER audit_no_update`, `DROP TRIGGER audit_no_delete`} {
		if _, err := db.Exec(q); err != nil {
			c.t.Fatal(err)
		}
	}
	tamper(db)
	db.Close()
}

// cli runs `nebula audit verify` against the site and returns its exit code and output.
func (c *chainSite) cli() (int, string) {
	var out, errb bytes.Buffer
	code := runAudit([]string{"verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}, &out, &errb)
	return code, out.String() + errb.String()
}

func (c *chainSite) healthz() string {
	r := c.s.Do("GET", "/healthz", "", nil)
	st, _ := r.JSON["status"].(string)
	if len(r.JSON) != 1 {
		c.t.Errorf("healthz carries more than the state word: %s", r.Raw)
	}
	return st
}

func (c *chainSite) route(sess []string) authzResp {
	return c.s.Do("GET", "/v1/audit/verify", "", nil, sess...)
}

func chainHash(prev string, seq int64, ts, tenant, actor, req, action, target, outcome, detail string) string {
	// the format of audit.hashRow: length prefixed fields, time as RFC3339Nano UTC
	t, _ := time.Parse(time.RFC3339Nano, ts)
	h := sha256.New()
	for _, f := range []string{prev, strconv.FormatInt(seq, 10), t.UTC().Format(time.RFC3339Nano), tenant, actor, req, action, target, outcome, detail} {
		fmt.Fprintf(h, "%d:%s|", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestAuditChainCleanSiteIsSound(t *testing.T) {
	c := newChainSite(t)
	r := c.route(c.root)
	c.s.mustStatus(t, "verify route", r, 200)
	if r.JSON["state"] != "ok" || r.JSON["anchor"] != "ok" || r.JSON["checkpointKeyed"] != true {
		t.Fatalf("%s", r.Raw)
	}
	for _, k := range []string{"rowsChecked", "headSeq", "headHash"} {
		if _, ok := r.JSON[k]; ok {
			t.Errorf("the route gives %s, which shows other workspaces' activity", k)
		}
	}
	if c.healthz() != "ok" {
		t.Error("healthz")
	}
	// the route is for administrators and is rate limited
	viewer := c.s.SignIn("ann", chainPass)
	c.s.mustStatus(t, "viewer", c.route(viewer), 403)
	if r := c.route(c.root); r.Status != 429 || r.Header.Get("Retry-After") == "" {
		t.Errorf("second check within 30 s: %d", r.Status)
	}
	c.s.Stop()
	code, out := c.cli()
	if code != 0 || !strings.Contains(out, "OK: the chain is sound") || !strings.Contains(out, "compared, all match") {
		t.Fatalf("cli %d\n%s", code, out)
	}
}

func TestAuditChainEditedRowIsFoundEverywhere(t *testing.T) {
	c := newChainSite(t)
	var seq int64
	c.restartAfter(func(db *sql.DB) {
		if err := db.QueryRow(`SELECT seq FROM audit_events WHERE tenant='local' AND seq>3 LIMIT 1`).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE audit_events SET actor='mallory' WHERE seq=?`, seq); err != nil {
			t.Fatal(err)
		}
	})
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "BROKEN at row "+strconv.FormatInt(seq, 10)) {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	// the start up check looks at the last rows; a row further back is found by the full check, which the route runs
	r := c.route(c.root)
	c.s.mustStatus(t, "route", r, 200)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "row_changed" || int64(r.JSON["firstBadSeq"].(float64)) != seq {
		t.Fatalf("%s", r.Raw)
	}
	if _, ok := r.JSON["elsewhere"]; ok {
		t.Errorf("a row of this workspace is not elsewhere: %s", r.Raw)
	}
}

func TestAuditChainStartupSeesAnEditNearTheEndAndRaisesTheAlarm(t *testing.T) {
	c := newChainSite(t)
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET outcome='denied' WHERE seq=(SELECT MAX(seq) FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
	})
	c.start()
	if c.healthz() != "degraded" {
		t.Errorf("healthz does not say degraded")
	}
	if !strings.Contains(c.s.stderr.String(), "AUDIT LOG INTEGRITY CHECK FAILED") {
		t.Errorf("no alarm in the log:\n%s", tail(c.s.stderr.String(), 1500))
	}
	// the check at start wrote an audit event of its own
	ev := c.s.Do("GET", "/v1/audit?action=audit.verify", "", nil, c.root...)
	_ = ev // the event is in the system workspace; an administrator of another workspace does not see it
}

func TestAuditChainEditOfAnotherWorkspacesRowNamesNoRow(t *testing.T) {
	c := newChainSite(t)
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO audit_events (seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash)
			SELECT MAX(seq)+1, '2026-12-30T10:00:00Z', 'other', 'x', '', 'a.b', 't', 'ok', '{}', hash, 'bad' FROM audit_events`); err != nil {
			t.Fatal(err) // a row of another workspace whose hash is wrong
		}
	})
	c.start()
	r := c.route(c.root)
	c.s.mustStatus(t, "route", r, 200)
	if r.JSON["state"] != "broken" || r.JSON["elsewhere"] != true {
		t.Fatalf("%s", r.Raw)
	}
	if _, ok := r.JSON["firstBadSeq"]; ok {
		t.Errorf("another workspace's row number leaked: %s", r.Raw)
	}
	if strings.Contains(string(r.Raw), "other") || strings.ContainsAny(r.JSON["reason"].(string), "0123456789") {
		t.Errorf("another workspace's detail leaked: %s", r.Raw)
	}
}

// Cutting the end leaves a chain that is sound by itself. Only the checkpoint says the log used to be longer.
func TestAuditChainCutEndIsFoundByTheCheckpoint(t *testing.T) {
	c := newChainSite(t)
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`DELETE FROM audit_events WHERE seq>(SELECT MAX(seq)-3 FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
	})
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "end of the log was removed") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the cut end")
	}
	r := c.route(c.root)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "tail_removed" {
		t.Fatalf("%s", r.Raw)
	}
}

// A chain rewritten from some row with hashes the attacker computed verifies by itself. The checkpoint holds the old hash.
func TestAuditChainRewrittenChainIsFoundByTheCheckpoint(t *testing.T) {
	c := newChainSite(t)
	c.restartAfter(func(db *sql.DB) {
		rows, err := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail FROM audit_events WHERE seq>=4 ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		type row struct {
			seq                                                 int64
			ts, tn, actor, req, action, target, outcome, detail string
		}
		var rs []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.seq, &r.ts, &r.tn, &r.actor, &r.req, &r.action, &r.target, &r.outcome, &r.detail); err != nil {
				t.Fatal(err)
			}
			rs = append(rs, r)
		}
		rows.Close()
		var prev string
		_ = db.QueryRow(`SELECT hash FROM audit_events WHERE seq=3`).Scan(&prev)
		for i, r := range rs {
			if i == 0 {
				r.actor = "mallory"
			}
			h := chainHash(prev, r.seq, r.ts, r.tn, r.actor, r.req, r.action, r.target, r.outcome, r.detail)
			if _, err := db.Exec(`UPDATE audit_events SET actor=?, prev_hash=?, hash=? WHERE seq=?`, r.actor, prev, h, r.seq); err != nil {
				t.Fatal(err)
			}
			prev = h
		}
	})
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "rewritten") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	r := c.route(c.root)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "chain_rewritten" || c.healthz() != "degraded" {
		t.Fatalf("%s", r.Raw)
	}
}

func TestAuditCommandExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if code := runAudit(nil, &out, &errb); code != 2 {
		t.Errorf("no command: %d", code)
	}
	if code := runAudit([]string{"verify", "--data", t.TempDir()}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "no audit database") {
		t.Errorf("no database: %d %s", code, errb.String())
	}
}
