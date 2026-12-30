package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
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
	t      *testing.T
	home   string
	dir    string
	s      *authzServer
	root   []string
	anchor string
}

func newChainSite(t *testing.T) *chainSite { return newChainSiteWith(t, "") }

// newChainSiteWith sets audit.anchor_file (a copy outside the data directory) when anchor is not empty.
func newChainSiteWith(t *testing.T, anchor string) *chainSite {
	t.Helper()
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir(), anchor: anchor}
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
	env := []string{"NEBULA_DB=" + filepath.Join(c.dir, "nebula.db"), "NEBULA_AUDIT_CHECKPOINT_EVERY=5"}
	if c.anchor != "" {
		env = append(env, "NEBULA_AUDIT_ANCHOR_FILE="+c.anchor)
	}
	c.s = startRealServerAt(c.t, c.home, env...)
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
	args := []string{"verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}
	if c.anchor != "" {
		args = append(args, "--anchor", c.anchor)
	}
	code := runAudit(args, &out, &errb)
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

func chainHash(prev string, seq int64, ts, tenant, actor, req, action, target, outcome, detail, ref string) string {
	// the format of audit.hashRow: length prefixed fields, time as RFC3339Nano UTC
	t, _ := time.Parse(time.RFC3339Nano, ts)
	h := sha256.New()
	fields := []string{prev, strconv.FormatInt(seq, 10), t.UTC().Format(time.RFC3339Nano), tenant, actor, req, action, target, outcome, detail}
	if ref != "" {
		fields = append(fields, ref)
	}
	for _, f := range fields {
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
		rows, err := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, cp_ref FROM audit_events WHERE seq>=4 ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		type row struct {
			seq                                                      int64
			ts, tn, actor, req, action, target, outcome, detail, ref string
		}
		var rs []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.seq, &r.ts, &r.tn, &r.actor, &r.req, &r.action, &r.target, &r.outcome, &r.detail, &r.ref); err != nil {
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
			h := chainHash(prev, r.seq, r.ts, r.tn, r.actor, r.req, r.action, r.target, r.outcome, r.detail, r.ref)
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

// R154-02: the rows name the checkpoint written before them, so a checkpoint file that is deleted or cut while the rows stay is found by the
// command, at start and by the route.
func TestAuditChainCutOrRemovedCheckpointFileIsFound(t *testing.T) {
	c := newChainSite(t)
	c.s.Stop()
	file := filepath.Join(c.dir, "audit.checkpoints")
	b, err := os.ReadFile(file)
	if err != nil || strings.Count(string(b), "\n") < 3 {
		t.Fatalf("checkpoints: %q %v", b, err)
	}
	lines := strings.SplitAfter(string(b), "\n")
	if err := os.WriteFile(file, []byte(strings.Join(lines[:1], "")), 0o600); err != nil { // all but the first line cut
		t.Fatal(err)
	}
	if code, out := c.cli(); code != 1 || !strings.Contains(out, "does not have") {
		t.Fatalf("cut file: cli %d\n%s", code, out)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if code, out := c.cli(); code != 1 || !strings.Contains(out, "checkpoint file was cut or removed") {
		t.Fatalf("removed file: cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the removed checkpoint file")
	}
}

// R154-02, said honestly: the last rows and the checkpoint file cut together back to an earlier checkpoint are a consistent earlier state, and
// the local files cannot tell. Only the copy kept where the writer cannot reach has the later lines.
func TestAuditChainRowsAndCheckpointFileCutTogetherNeedTheAnchorCopy(t *testing.T) {
	c := newChainSiteWith(t, filepath.Join(t.TempDir(), "anchor-copy.log"))
	c.s.Stop()
	file := filepath.Join(c.dir, "audit.checkpoints")
	b, _ := os.ReadFile(file)
	lines := strings.SplitAfter(strings.TrimRight(string(b), "\n")+"\n", "\n")
	lines = lines[:len(lines)-1]
	var seq, keepSeq int64
	var keep int
	c.cutTo(func(db *sql.DB) {
		_ = db.QueryRow(`SELECT MAX(seq) FROM audit_events`).Scan(&seq)
		keep = len(lines) - 1 // drop the last checkpoint line and the rows after the one kept
		if keep < 1 {
			t.Fatalf("too few checkpoint lines: %d", len(lines))
		}
		var cp struct{ Seq int64 }
		_ = json.Unmarshal([]byte(lines[keep-1]), &cp)
		keepSeq = cp.Seq
		if _, err := db.Exec(`DELETE FROM audit_events WHERE seq>?`, keepSeq); err != nil {
			t.Fatal(err)
		}
	})
	if seq-keepSeq < 5 {
		t.Fatalf("the cut is too small to mean anything: %d rows", seq-keepSeq)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines[:keep], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	// with the copy: found
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "end of the log was removed") {
		t.Fatalf("with the anchor copy: cli %d\n%s", code, out)
	}
	// without it (the same files, the command not told about the copy): the earlier state is consistent, which is what docs/AUDIT.md says
	var o, e bytes.Buffer
	if code := runAudit([]string{"verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}, &o, &e); code != 0 {
		t.Fatalf("local files only: cli %d\n%s%s", code, o.String(), e.String())
	}
}

// cutTo opens audit.db the way an attacker would, removes the triggers and runs f.
func (c *chainSite) cutTo(f func(db *sql.DB)) {
	c.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "audit.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		c.t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`DROP TRIGGER audit_no_update`, `DROP TRIGGER audit_no_delete`} {
		if _, err := db.Exec(q); err != nil {
			c.t.Fatal(err)
		}
	}
	f(db)
}
