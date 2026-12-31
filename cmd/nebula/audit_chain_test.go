package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"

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
	extra  []string // more environment for the servers started here
	every  string   // audit.checkpoint_every of the servers started here (default 5)
}

func newChainSite(t *testing.T) *chainSite { return newChainSiteWith(t, "") }

// newChainSiteWith sets audit.anchor_file (a copy outside the data directory) when anchor is not empty.
func newChainSiteWith(t *testing.T, anchor string) *chainSite {
	t.Helper()
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir(), anchor: anchor}
	c.start()
	c.root = c.s.Setup("root", chainPass)
	c.s.AddUser(c.root, "ann", chainPass, "viewer")
	c.churn(14, "gone") // a removal writes an audit row: enough of them for several checkpoints (every 5 rows)
	return c
}

// churn adds and removes n people: each removal is one audit row.
func (c *chainSite) churn(n int, prefix string) {
	c.t.Helper()
	for i := 0; i < n; i++ {
		name := prefix + strconv.Itoa(i)
		c.s.AddUser(c.root, name, chainPass, "viewer")
		id := ""
		for _, u := range items(c.s.Do("GET", "/v1/auth/users", "", nil, c.root...)) {
			if u["username"] == name {
				id, _ = u["id"].(string)
			}
		}
		c.s.mustStatus(c.t, "remove", c.s.Do("DELETE", "/v1/auth/users/"+id, "", map[string]any{"password": chainPass}, c.root...), 200)
	}
}

func (c *chainSite) everyOr(d string) string {
	if c.every != "" {
		return c.every
	}
	return d
}

func (c *chainSite) start() {
	c.t.Helper()
	env := []string{"NEBULA_DB=" + filepath.Join(c.dir, "nebula.db"), "NEBULA_AUDIT_CHECKPOINT_EVERY=" + c.everyOr("5"), "NEBULA_LOG_LEVEL=debug", "NEBULA_AUDIT_WATCH_FIRST_LOOK=50ms"}
	env = append(env, c.extra...)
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
	// the route is for administrators; a second call within 30 s is answered from the first check (p65a), never a 429
	viewer := c.s.SignIn("ann", chainPass)
	c.s.mustStatus(t, "viewer", c.route(viewer), 403)
	if r := c.route(c.root); r.Status != 200 || r.JSON["cached"] != true {
		t.Errorf("second check within 30 s: %d %s", r.Status, r.Raw)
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
	c.extra = append(c.extra, "NEBULA_AUDIT_WATCH_FIRST_LOOK=1h") // the watch must not write its verify row before the route check: it would take the cut row numbers
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`DELETE FROM audit_events WHERE seq>(SELECT MAX(seq)-3 FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
	})
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "ends before row") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the cut end")
	}
	r := c.route(c.root)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "head_rolled_back" { // the head sealed in the vault is ahead of the cut log (R155-01)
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
			// an attacker without the vault's keys can only make unkeyed hashes
			if _, err := db.Exec(`UPDATE audit_events SET actor=?, prev_hash=?, hash=?, hv=0, kid='' WHERE seq=?`, r.actor, prev, h, r.seq); err != nil {
				t.Fatal(err)
			}
			prev = h
		}
	})
	code, out := c.cli()
	if code != 1 || !strings.Contains(out, "without the vault's keys") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	r := c.route(c.root)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "scheme_downgrade" || c.healthz() != "degraded" {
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

// R154-02 said the last rows and the checkpoint file cut together back to an earlier checkpoint are a consistent earlier state. R155-01 seals the
// head in the vault, so it is found; what still hides it is an older copy of vault.db restored with it, and a copy kept elsewhere finds even that.
func TestAuditChainRowsAndCheckpointFileCutTogetherAreFoundBySealedHead(t *testing.T) {
	c := newChainSiteWith(t, filepath.Join(t.TempDir(), "anchor-copy.log"))
	c.extra = append(c.extra, "NEBULA_AUDIT_WATCH_FIRST_LOOK=1h") // the watch must not write its verify row before the route check: it would take the cut row numbers
	c.s.Stop()
	file := filepath.Join(c.dir, "audit.checkpoints")
	vaultCopy := copyVault(t, c.dir) // the vault as it is now: its sealed head is the head now
	lines0, head0 := checkpointLines(t, file), c.headSeq()
	c.start()           // more history: a start checkpoint and a few rows
	c.churn(12, "late") // enough rows for more checkpoints (every 5)
	c.s.Stop()
	if c.headSeq() < head0+10 {
		t.Fatalf("no new rows: %d -> %d", head0, c.headSeq())
	}
	c.cutTo(func(db *sql.DB) {
		if _, err := db.Exec(`DELETE FROM audit_events WHERE seq>?`, head0); err != nil {
			t.Fatal(err)
		}
	})
	if err := os.WriteFile(file, []byte(strings.Join(lines0, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	local := func() (int, string) {
		var o, e bytes.Buffer
		code := runAudit([]string{"verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}, &o, &e)
		return code, o.String() + e.String()
	}
	if code, out := local(); code != 1 || !strings.Contains(out, "the vault recorded") {
		t.Fatalf("sealed head: cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the cut")
	}
	if r := c.route(c.root); r.JSON["kind"] != "head_rolled_back" {
		t.Fatalf("%s", r.Raw)
	}
	c.s.Stop()
	// the residual: an older copy of the vault restored along with the files hides the cut from the local files
	restoreVault(t, c.dir, vaultCopy)
	if code, out := local(); code != 0 {
		t.Fatalf("with the old vault the earlier state is consistent: cli %d\n%s", code, out)
	}
	// the copy outside the server holds the later lines
	if code, out := c.cli(); code != 1 || !strings.Contains(out, "end of the log was removed") {
		t.Fatalf("with the anchor copy: cli %d\n%s", code, out)
	}
}

func (c *chainSite) headSeq() int64 {
	var n int64
	c.cutTo(func(db *sql.DB) { _ = db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM audit_events`).Scan(&n) })
	return n
}

func checkpointLines(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func copyVault(t *testing.T, dir string) string {
	t.Helper()
	to := t.TempDir()
	for _, n := range []string{"vault.db", "vault.db-wal", "vault.db-shm"} {
		if b, err := os.ReadFile(filepath.Join(dir, n)); err == nil {
			if err := os.WriteFile(filepath.Join(to, n), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return to
}

func restoreVault(t *testing.T, dir, from string) {
	t.Helper()
	for _, n := range []string{"vault.db", "vault.db-wal", "vault.db-shm"} {
		_ = os.Remove(filepath.Join(dir, n))
		if b, err := os.ReadFile(filepath.Join(from, n)); err == nil {
			if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// R155-01: the whole chain rewritten without the vault's keys, empty references, and the checkpoint file removed. The reviewer's run verified.
func TestAuditChainFullUnkeyedRewriteAndNoCheckpointFileIsFound(t *testing.T) {
	c := newChainSite(t)
	c.restartAfter(func(db *sql.DB) {
		rows, err := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail FROM audit_events ORDER BY seq`)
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
		prev := ""
		for i, r := range rs {
			if i == 4 {
				r.outcome = "ok"
				r.actor = "mallory"
			}
			h := chainHash(prev, r.seq, r.ts, r.tn, r.actor, r.req, r.action, r.target, r.outcome, r.detail, "")
			if _, err := db.Exec(`UPDATE audit_events SET actor=?, outcome=?, prev_hash=?, hash=?, cp_ref='', hv=0, kid='' WHERE seq=?`, r.actor, r.outcome, prev, h, r.seq); err != nil {
				t.Fatal(err)
			}
			prev = h
		}
	})
	if err := os.Remove(filepath.Join(c.dir, "audit.checkpoints")); err != nil {
		t.Fatal(err)
	}
	if code, out := c.cli(); code != 1 {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the rewrite")
	}
	if r := c.route(c.root); r.JSON["state"] != "broken" {
		t.Fatalf("%s", r.Raw)
	}
}

// R155-01: a wiped vault. Its new keys cannot verify the old rows, and the old checkpoint lines fail their MAC.
func TestAuditChainWipedVaultIsFound(t *testing.T) {
	c := newChainSite(t)
	c.s.Stop()
	for _, n := range []string{"vault.db", "vault.db-wal", "vault.db-shm"} {
		_ = os.Remove(filepath.Join(c.dir, n))
	}
	if code, out := c.cli(); code != 1 || !strings.Contains(out, "key") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	c.start()
	if c.healthz() != "degraded" {
		t.Error("start up did not see the wiped vault")
	}
}

// R155-01: restoring the data from a backup is an explicit act: `nebula audit reseal --confirm`, which is audited and says the old head.
func TestAuditChainResealAfterARestoreIsAuditedAndOnlyForASoundLog(t *testing.T) {
	c := newChainSite(t)
	c.s.Stop()
	file := filepath.Join(c.dir, "audit.checkpoints")
	lines0, head0 := checkpointLines(t, file), c.headSeq()
	c.start()
	c.churn(12, "late") // enough rows for more checkpoints (every 5)
	c.s.Stop()
	if c.headSeq() <= head0 {
		t.Fatal("no new rows")
	}
	c.cutTo(func(db *sql.DB) { _, _ = db.Exec(`DELETE FROM audit_events WHERE seq>?`, head0) }) // the database and checkpoint file restored, the vault not
	if err := os.WriteFile(file, []byte(strings.Join(lines0, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	reseal := func(args ...string) (int, string) {
		var o, e bytes.Buffer
		code := runAudit(append([]string{"reseal", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}, args...), &o, &e)
		return code, o.String() + e.String()
	}
	if code, out := c.cli(); code != 1 || !strings.Contains(out, "the vault recorded") {
		t.Fatalf("before: cli %d\n%s", code, out)
	}
	if code, out := reseal(); code != 2 || !strings.Contains(out, "Nothing was changed") {
		t.Fatalf("without --confirm: %d\n%s", code, out)
	}
	if code, _ := c.cli(); code != 1 {
		t.Fatal("a reseal without --confirm changed something")
	}
	code, out := reseal("--confirm")
	if code != 0 || !strings.Contains(out, "RESEALED") {
		t.Fatalf("reseal %d\n%s", code, out)
	}
	if code, out := c.cli(); code != 0 {
		t.Fatalf("after: cli %d\n%s", code, out)
	}
	var detail string
	var actor string
	c.cutTo(func(db *sql.DB) {
		_ = db.QueryRow(`SELECT actor, detail FROM audit_events WHERE action='audit.reseal'`).Scan(&actor, &detail)
	})
	if actor != "cli" || !strings.Contains(detail, `"oldSealedSeq":`) || strings.Contains(detail, `"oldSealedSeq":0`) || strings.Contains(detail, `"oldSealedSeq":`+strconv.FormatInt(head0, 10)+",") || !strings.Contains(detail, `"headSeqBefore":`+strconv.FormatInt(head0, 10)) {
		t.Fatalf("the reseal row does not name the old and new head: %s %s", actor, detail)
	}
	c.start()
	if c.healthz() != "ok" {
		t.Error("the server does not start sound after a reseal")
	}
	c.s.Stop()
	// a log that is broken for another reason is not resealed
	c.cutTo(func(db *sql.DB) { _, _ = db.Exec(`UPDATE audit_events SET target='forged' WHERE seq=3`) })
	if code, out := reseal("--confirm"); code != 1 || !strings.Contains(out, "REFUSED") {
		t.Fatalf("a broken log was resealed: %d\n%s", code, out)
	}
}

// R155-01 (c): the route says whether an external anchor is configured, whether rows are keyed and the head compared.
func TestAuditChainRouteSaysWhatItRestsOn(t *testing.T) {
	c := newChainSite(t)
	r := c.route(c.root)
	c.s.mustStatus(t, "route", r, 200)
	notes, _ := r.JSON["notes"].([]any)
	has := false
	for _, n := range notes {
		has = has || strings.HasPrefix(n.(string), "no_external_anchor: no external anchor is configured")
	}
	if r.JSON["rowsKeyed"] != true || r.JSON["headSealed"] != true || r.JSON["anchorConfigured"] != false || !has {
		t.Fatalf("%s", r.Raw)
	}
	c2 := newChainSiteWith(t, filepath.Join(t.TempDir(), "copy.log"))
	r = c2.route(c2.root)
	if r.JSON["anchorConfigured"] != true || len(r.JSON["notes"].([]any)) != 0 {
		t.Fatalf("%s", r.Raw)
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
		_, _ = db.Exec(q) // gone already when an earlier call dropped them
	}
	f(db)
}

// p22-5: the broken chain reaches the administrator inside the product, on a site that has no notification channel at all. The inbox is
// administrators only and the notice can be marked read.
func TestAuditChainBrokenNoticeIsInTheAdminInbox(t *testing.T) {
	c := newChainSite(t)
	ann := c.s.SignIn("ann", chainPass)
	if r := c.s.Do("GET", "/v1/notices", "", nil, c.root...); r.Status != 200 || len(items(r)) != 0 || r.JSON["unread"] != float64(0) {
		t.Fatalf("a sound site has notices: %d %s", r.Status, r.Raw)
	}
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target='forged' WHERE seq=(SELECT MAX(seq)-1 FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
	})
	c.start()
	root := c.s.SignIn("root", chainPass)
	r := c.s.Do("GET", "/v1/notices", "", nil, root...)
	c.s.mustStatus(t, "notices", r, 200)
	its := items(r)
	if len(its) != 1 || its[0]["kind"] != "audit.chain_broken" || r.JSON["unread"] != float64(1) || its[0]["read"] != false {
		t.Fatalf("%s", r.Raw)
	}
	for _, k := range []string{"forged", "mallory", "@"} {
		if strings.Contains(string(r.Raw), k) {
			t.Errorf("the notice says %q: %s", k, r.Raw)
		}
	}
	if x := c.s.Do("GET", "/v1/notices", "", nil, ann...); x.Status != 403 {
		t.Fatalf("a viewer reads the inbox: %d", x.Status)
	}
	id, _ := its[0]["id"].(string)
	if x := c.s.Do("POST", "/v1/notices/"+id+"/read", "", nil, ann...); x.Status != 403 {
		t.Fatalf("a viewer marks a notice: %d", x.Status)
	}
	c.s.mustStatus(t, "read", c.s.Do("POST", "/v1/notices/"+id+"/read", "", nil, root...), 204)
	r = c.s.Do("GET", "/v1/notices", "", nil, root...)
	if r.JSON["unread"] != float64(0) || items(r)[0]["read"] != true {
		t.Fatalf("%s", r.Raw)
	}
	if x := c.s.Do("POST", "/v1/notices/ni_"+strings.Repeat("a", 26)+"/read", "", nil, root...); x.Status != 404 {
		t.Fatalf("unknown notice: %d", x.Status)
	}
}

// A clean shutdown writes the last checkpoint and seals the head in the vault before the vault closes (it used to log "sql: database is closed"
// and leave the sealed head behind the log by up to audit.checkpoint_every rows). The vault is the last thing to close.
func TestAuditChainCleanShutdownSealsTheFinalHead(t *testing.T) {
	c := newChainSite(t)
	c.s.StopClean()
	log := c.s.stderr.String()
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "level=ERROR") || strings.Contains(l, `"level":"ERROR"`) || strings.Contains(l, "ERROR ") {
			t.Errorf("an error at shutdown: %s", l)
		}
	}
	if strings.Contains(log, "database is closed") {
		t.Errorf("a write after a close:\n%s", tail(log, 2000))
	}
	// the checkpoint file's last line is the shutdown line: it names the head of the log
	var head int64
	var hash string
	c.cutTo(func(db *sql.DB) {
		_ = db.QueryRow(`SELECT seq, hash FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&head, &hash)
	})
	lines := checkpointLines(t, filepath.Join(c.dir, "audit.checkpoints"))
	var last struct {
		Seq  int64  `json:"seq"`
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last.Seq != head || last.Hash != hash {
		t.Fatalf("the last checkpoint line is not the shutdown head: %+v, head %d %s (%v)", last, head, hash, err)
	}
	// and the head sealed in the vault is the same head: the read-only command compares it and says so
	code, out := c.cli()
	if code != 0 || !strings.Contains(out, "head sealed in the vault: compared") {
		t.Fatalf("cli %d\n%s", code, out)
	}
	sealed := sealedHeadOf(t, c)
	if sealed.Seq != head || sealed.Hash != hash {
		t.Fatalf("the sealed head %+v is not the head %d %s", sealed, head, hash)
	}
}

// sealedHeadOf reads the head sealed in the vault of the stopped site, the way the command line does.
func sealedHeadOf(t *testing.T, c *chainSite) audit.Head {
	t.Helper()
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	config.Default.BindFlags(fs)
	if err := fs.Parse([]string{"--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := cliAuditSecrets(cfg, c.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer sec.close()
	h, err := readSealedHead(context.Background(), sec.vault)
	if err != nil || h == nil {
		t.Fatalf("no sealed head: %v", err)
	}
	return *h
}

func (c *chainSite) reseal(args ...string) (int, string) {
	var o, e bytes.Buffer
	code := runAudit(append([]string{"reseal", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}, args...), &o, &e)
	return code, o.String() + e.String()
}

// R156-01: reseal while the server runs would fork the checkpoint chain the server keeps in memory. It refuses (exit 2) and changes nothing; on
// a stopped, sound site it says there is nothing to reseal (exit 0) and writes no row.
func TestAuditResealRefusesWhileTheServerRunsAndWhenThereIsNothingToReseal(t *testing.T) {
	c := newChainSite(t)
	before, _ := os.ReadFile(filepath.Join(c.dir, "audit.checkpoints"))
	rows := c.headSeq()
	code, out := c.reseal("--confirm")
	if code != 2 || !strings.Contains(out, "server is running") {
		t.Fatalf("while running: %d\n%s", code, out)
	}
	after, _ := os.ReadFile(filepath.Join(c.dir, "audit.checkpoints"))
	if !bytes.Equal(before, after) || c.headSeq() != rows {
		t.Fatal("a refused reseal changed something")
	}
	// the server is still sound after the refused attempt, and a later checkpoint still chains
	c.churn(6, "more")
	if r := c.route(c.root); r.JSON["state"] != "ok" {
		t.Fatalf("%s", r.Raw)
	}
	c.s.StopClean()
	if code, out := c.cli(); code != 0 {
		t.Fatalf("verify after a clean stop: %d\n%s", code, out)
	}
	code, out = c.reseal("--confirm")
	if code != 0 || !strings.Contains(out, "Nothing to reseal") {
		t.Fatalf("sound site: %d\n%s", code, out)
	}
	n := 0
	c.cutTo(func(db *sql.DB) {
		_ = db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='audit.reseal'`).Scan(&n)
	})
	if n != 0 {
		t.Fatal("a reseal with nothing to do wrote a row")
	}
	// the lock is the server's: it is free again once the server is gone, and a new server takes it
	c.start()
	if code, out := c.reseal("--confirm"); code != 2 || !strings.Contains(out, "server is running") {
		t.Fatalf("second server: %d\n%s", code, out)
	}
}

// Remark 1: a site written by an older version and not yet opened by the new server says so plainly, not a raw SQL error.
func TestAuditVerifyOnAnUnmigratedSiteSaysToStartTheNewServer(t *testing.T) {
	c := newChainSite(t)
	c.s.StopClean()
	c.cutTo(func(db *sql.DB) {
		for _, col := range []string{"hv", "kid", "cp_ref"} {
			if _, err := db.Exec(`ALTER TABLE audit_events DROP COLUMN ` + col); err != nil {
				t.Fatal(err)
			}
		}
	})
	code, out := c.cli()
	if code != 2 || !strings.Contains(out, "written by an older version") || strings.Contains(out, "no such column") {
		t.Fatalf("%d\n%s", code, out)
	}
}

// Remark 2: when the row key cannot be read at start the keyed log refuses its rows, and says why: /healthz degraded, the route kind, a notice
// in the inbox.
func TestAuditRowKeyUnreadableIsDegradedAndSaysWhy(t *testing.T) {
	c := newChainSite(t)
	c.s.StopClean()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "vault.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`UPDATE secrets SET sealed=zeroblob(64) WHERE tenant='_system' AND name='audit/row-key'`)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("the row key secret was not found: %d", n)
	}
	db.Close()
	c.start()
	if c.healthz() != "degraded" {
		t.Error("an unreadable row key does not degrade /healthz")
	}
	r := c.route(c.root)
	if r.JSON["state"] != "broken" || r.JSON["kind"] != "row_key_unreadable" {
		t.Fatalf("%s", r.Raw)
	}
	n := c.s.Do("GET", "/v1/notices", "", nil, c.root...)
	found := false
	for _, it := range items(n) {
		found = found || it["kind"] == "audit.row_key_unreadable"
		if it["kind"] == "audit.chain_broken" {
			t.Errorf("an unreadable key is reported as tampering: %s", n.Raw)
		}
	}
	if !found {
		t.Fatalf("no notice: %s", n.Raw)
	}
}

// A sealed head that disagrees with the log at its row number is a different history, not a restore: reseal refuses it (the other checks alone
// would pass).
func TestAuditResealRefusesADifferentHistory(t *testing.T) {
	c := newChainSite(t)
	c.s.StopClean()
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	config.Default.BindFlags(fs)
	if err := fs.Parse([]string{"--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := cliAuditSecrets(cfg, c.dir)
	if err != nil {
		t.Fatal(err)
	}
	h := sealedHeadOf(t, c)
	if err := writeSealedHead(context.Background(), sec.vault, audit.Head{Seq: h.Seq, Hash: strings.Repeat("0", 64), At: h.At}); err != nil {
		t.Fatal(err)
	}
	sec.close()
	code, out := c.reseal("--confirm")
	if code != 1 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, "chain_rewritten") {
		t.Fatalf("%d\n%s", code, out)
	}
}

// p65a: Home and Settings open /v1/audit/verify on every page view; the second view within 30 seconds used to be a 429 that failed the page's
// console gate. Now every call is a 200: the first runs the check, the rest read its result.
func TestAuditVerifyRouteNeverAnswers429(t *testing.T) {
	c := newChainSite(t)
	r1 := c.route(c.root)
	r2 := c.route(c.root)
	c.s.mustStatus(t, "first", r1, 200)
	c.s.mustStatus(t, "second", r2, 200)
	if r1.JSON["cached"] != false || r2.JSON["cached"] != true || r1.JSON["checkedAt"] != r2.JSON["checkedAt"] {
		t.Fatalf("first %s\nsecond %s", r1.Raw, r2.Raw)
	}
	f := c.s.Do("GET", "/v1/audit/verify?fresh=1", "", nil, c.root...)
	c.s.mustStatus(t, "fresh within 30 s", f, 200)
	if f.JSON["cached"] != true || f.JSON["state"] != "ok" {
		t.Fatalf("%s", f.Raw)
	}
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := "/v1/audit/verify"
			if i%2 == 0 {
				path += "?fresh=true"
			}
			codes[i] = c.s.Do("GET", path, "", nil, c.root...).Status
		}()
	}
	wg.Wait()
	for i, st := range codes {
		if st != 200 {
			t.Errorf("caller %d: %d", i, st)
		}
	}
	if x := c.s.Do("GET", "/v1/audit/verify", "", nil, c.s.SignIn("ann", chainPass)...); x.Status != 403 {
		t.Fatalf("a viewer: %d", x.Status)
	}
}

// noticeStates reads the admin inbox: kind -> "open" or "resolved", and the unread count.
func (c *chainSite) noticeStates(root []string) (map[string]string, float64) {
	c.t.Helper()
	r := c.s.Do("GET", "/v1/notices", "", nil, root...)
	c.s.mustStatus(c.t, "notices", r, 200)
	out := map[string]string{}
	for _, it := range items(r) {
		k, _ := it["kind"].(string)
		if it["resolved"] == true {
			out[k] = "resolved"
		} else {
			out[k] = "open"
		}
	}
	u, _ := r.JSON["unread"].(float64)
	return out, u
}

// waitNotice waits for the server's first settled look of the audit watch (the log line "audit watch pass" with ready=true: the notification
// service existed, so the notices were raised and closed from the state of the check), then reads the inbox ONCE and requires kind in the wanted
// state. The wait is on that event, not on the inbox changing, and not on a timer: the watch is told to look at once (audit.watch_first_look) and
// the test never depends on its 2 second default.
func (c *chainSite) waitNotice(kind, want string) map[string]string {
	c.t.Helper()
	settled := regexp.MustCompile(`"msg":"audit watch pass"[^\n]*"ready":true`)
	for deadline := time.Now().Add(60 * time.Second); !settled.MatchString(c.s.stderr.String()); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("the audit watch never settled:\n%s", tail(c.s.stderr.String(), 2000))
		}
	}
	root := c.s.SignIn("root", chainPass) // once: sign-ins are rate limited per address
	st, _ := c.noticeStates(root)
	if st[kind] != want {
		c.t.Fatalf("notice %s: want %s, have %v", kind, want, st)
	}
	return st
}

// R157-03: the fix flow is stop, repair, start. The new process has no memory of the break, so the notices must be closed from the state of the
// check, for the chain notice and for the unreadable row key notice, and a later incident opens a fresh unread notice (R157-02 over a restart).
func TestAuditNoticesResolveAfterARestart(t *testing.T) {
	c := newChainSite(t)
	var orig string
	var seq int64
	if rd, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "audit.db")+"?mode=ro&_pragma=busy_timeout(5000)"); err != nil {
		t.Fatal(err)
	} else {
		_ = rd.QueryRow(`SELECT seq, target FROM audit_events WHERE seq=(SELECT MAX(seq)-1 FROM audit_events)`).Scan(&seq, &orig)
		rd.Close()
	}
	c.restartAfter(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target='forged' WHERE seq=?`, seq); err != nil {
			t.Fatal(err)
		}
	})
	c.start()
	c.waitNotice("audit.chain_broken", "open")
	// repair the row and restart: a process with no earlier state closes the notice
	c.s.StopClean()
	c.cutTo(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target=? WHERE seq=?`, orig, seq); err != nil {
			t.Fatal(err)
		}
	})
	c.start()
	if c.healthz() != "ok" {
		t.Fatalf("the repaired site is %s", c.healthz())
	}
	c.waitNotice("audit.chain_broken", "resolved")
	// the same kind of break again: the notice is open and unread again
	c.s.StopClean()
	c.cutTo(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target='forged-again' WHERE seq=?`, seq); err != nil {
			t.Fatal(err)
		}
	})
	c.start()
	c.waitNotice("audit.chain_broken", "open")
	if _, unread := c.noticeStates(c.s.SignIn("root", chainPass)); unread < 1 {
		t.Fatalf("a repeated break raised no unread notice")
	}
	c.s.StopClean()
	c.cutTo(func(db *sql.DB) {
		_, _ = db.Exec(`UPDATE audit_events SET target=? WHERE seq=?`, orig, seq)
	})

	// the row key: unreadable, then readable again after a restart
	good := copyVault(t, c.dir)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "vault.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE secrets SET sealed=zeroblob(64) WHERE tenant='_system' AND name='audit/row-key'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	c.start()
	c.waitNotice("audit.row_key_unreadable", "open")
	c.s.StopClean()
	restoreVault(t, c.dir, good)
	c.start()
	c.waitNotice("audit.row_key_unreadable", "resolved")
	if c.healthz() != "ok" {
		t.Fatalf("after the key is back: %s", c.healthz())
	}
}

// R158-03: `nebula auth unlock <username>` on the server host clears a sign-in lock while the server runs, writes the audit row (keyed like the
// others, so the chain still verifies), refuses an unknown name, and never creates a database.
func TestAuthUnlockCommandClearsALockAndAuditsIt(t *testing.T) {
	c := newChainSite(t)
	login := func(pw string) int {
		return c.s.Do("POST", "/auth/login", "", map[string]string{"username": "ann", "password": pw}).Status
	}
	for i := 0; i < 5; i++ {
		if st := login("wrong-password-x"); st != 401 {
			t.Fatalf("try %d: %d", i, st)
		}
	}
	if st := login(chainPass); st != 429 {
		t.Fatalf("not locked: %d", st)
	}
	run := func(args ...string) (int, string) {
		var o, e bytes.Buffer
		code := runAuth(append([]string{"unlock"}, args...), &o, &e)
		return code, o.String() + e.String()
	}
	site := []string{"--home", c.home, "--db", filepath.Join(c.dir, "nebula.db"), "--auth-tenant", "local"}
	code, out := run(append([]string{"ann"}, site...)...) // the server keeps running
	if code != 0 || !strings.Contains(out, "UNLOCKED") || strings.Contains(out, chainPass) {
		t.Fatalf("unlock: %d\n%s", code, out)
	}
	if st := login(chainPass); st != 200 {
		t.Fatalf("still locked after the unlock: %d", st)
	}
	if code, out := run(append([]string{"nobody-here"}, site...)...); code != 1 || !strings.Contains(out, "no person") {
		t.Fatalf("unknown name: %d\n%s", code, out)
	}
	if code, out := run("ann", "--data", t.TempDir()); code != 2 || !strings.Contains(out, "cannot open") {
		t.Fatalf("no database: %d\n%s", code, out)
	}
	empty := t.TempDir()
	run("ann", "--data", empty)
	if _, err := os.Stat(filepath.Join(empty, "auth.db")); err == nil {
		t.Fatal("the command created a database")
	}
	// the audit row is there, by the cli, naming the opaque id and not the name; the chain verifies
	var n int
	var actor, target, detail string
	rd, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "audit.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	_ = rd.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='access.user.unlock'`).Scan(&n)
	_ = rd.QueryRow(`SELECT actor, target, detail FROM audit_events WHERE action='access.user.unlock'`).Scan(&actor, &target, &detail)
	if n != 1 || actor != "cli" || !strings.HasPrefix(target, "user/") || strings.Contains(target+detail, "ann") && strings.Contains(detail, `"ann"`) || !strings.Contains(detail, `"signInLocked":true`) {
		t.Fatalf("audit rows %d: %s %s %s", n, actor, target, detail)
	}
	if code, out := c.cli(); code != 0 {
		t.Fatalf("the chain after the unlock: %d\n%s", code, out)
	}
	if c.healthz() != "ok" {
		t.Fatal("the server is not sound after the unlock row")
	}
}

// p70a (p23-1): Check now (GET /v1/audit/verify) found a broken chain and Settings said so, but the Notices page stayed empty because only the
// scheduled and start-up checks raised the notice. Every check that runs, from the route too, takes the same path: the state word, the log
// line and the notice. The row is edited while the server runs, so nothing but the route's own check can find it.
func TestAuditVerifyRouteRaisesTheBrokenNoticeOnce(t *testing.T) {
	c := newChainSite(t)
	if st, _ := c.noticeStates(c.root); len(st) != 0 {
		t.Fatalf("a sound site has notices: %v", st)
	}
	c.cutTo(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target='forged' WHERE seq=(SELECT MAX(seq)-1 FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
	})
	r := c.s.Do("GET", "/v1/audit/verify?fresh=1", "", nil, c.root...)
	c.s.mustStatus(t, "verify", r, 200)
	if r.JSON["state"] != "broken" {
		t.Fatalf("the route did not find the edit: %s", r.Raw)
	}
	st, unread := c.noticeStates(c.root)
	if st["audit.chain_broken"] != "open" || unread != 1 {
		t.Fatalf("the notice was not raised by the route's check: %v unread %v", st, unread)
	}
	if h := c.healthz(); h != "degraded" {
		t.Fatalf("healthz = %q after the route found a break", h)
	}
	// marked read, then asked again (cached answer, then the same break): no second notice, and the read one stays read
	its := items(c.s.Do("GET", "/v1/notices", "", nil, c.root...))
	id, _ := its[0]["id"].(string)
	c.s.mustStatus(t, "read", c.s.Do("POST", "/v1/notices/"+id+"/read", "", nil, c.root...), 204)
	c.s.mustStatus(t, "verify again", c.s.Do("GET", "/v1/audit/verify", "", nil, c.root...), 200)
	st, unread = c.noticeStates(c.root)
	if len(items(c.s.Do("GET", "/v1/notices", "", nil, c.root...))) != 1 || unread != 0 {
		t.Fatalf("a second check raised another notice or reopened it: %v unread %v", st, unread)
	}
}

// p73a (R159-04): Idempotency-Key on POST /v1/auth/users/{id}/unlock. A replay with the same key and body answers the first answer and writes no
// second audit row; a different key is a new unlock; the same key with a wrong password is still checked.
func TestUnlockRouteReplayWritesOneAuditRow(t *testing.T) {
	c := newChainSite(t)
	ann := ""
	for _, u := range items(c.s.Do("GET", "/v1/auth/users", "", nil, c.root...)) {
		if u["username"] == "ann" {
			ann, _ = u["id"].(string)
		}
	}
	lock := func() {
		for i := 0; i < 5; i++ {
			c.s.Do("POST", "/auth/login", "", map[string]string{"username": "ann", "password": "wrong-password-x"})
		}
	}
	rows := func() int {
		rd, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "audit.db")+"?mode=ro&_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer rd.Close()
		var n int
		if err := rd.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='access.user.unlock' AND outcome='ok'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	lock()
	path := "/v1/auth/users/" + ann + "/unlock"
	key := []string{"Idempotency-Key", "unlock-ann-1"}
	first := c.s.Do("POST", path, "", map[string]any{"password": chainPass}, append(append([]string{}, c.root...), key...)...)
	c.s.mustStatus(t, "unlock", first, 200)
	second := c.s.Do("POST", path, "", map[string]any{"password": chainPass}, append(append([]string{}, c.root...), key...)...)
	c.s.mustStatus(t, "replay", second, 200)
	if string(first.Raw) != string(second.Raw) {
		t.Fatalf("the replay answered something else:\n%s\n%s", first.Raw, second.Raw)
	}
	if n := rows(); n != 1 {
		t.Fatalf("audit rows after a replay: %d, want 1", n)
	}
	// the same key with another body is refused, not run
	bad := c.s.Do("POST", path, "", map[string]any{"password": "wrong-password-x"}, append(append([]string{}, c.root...), key...)...)
	if bad.Status != 422 && bad.Status != 403 {
		t.Fatalf("same key, other body: %d %s", bad.Status, bad.Raw)
	}
	if n := rows(); n != 1 {
		t.Fatalf("audit rows after a bad replay: %d", n)
	}
	// a new key is a new unlock
	lock()
	c.s.mustStatus(t, "unlock again", c.s.Do("POST", path, "", map[string]any{"password": chainPass}, append(append([]string{}, c.root...), "Idempotency-Key", "unlock-ann-2")...), 200)
	if n := rows(); n != 2 {
		t.Fatalf("audit rows after a second unlock: %d, want 2", n)
	}
}

// X25.p25-2: a row edited while the server runs and then restored to the exact original. It is not latched: Security, /healthz and the notice follow
// the check. A Check now right after the repair is answered from the last result (one new check per 30 seconds for the instance), and the answer says when
// a new one runs (nextCheckAt); the first check after that finds the chain sound and everything clears without a restart.
func TestAnEditedRowRestoredWhileTheServerRunsClearsEverywhere(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the 30 second bound between checks")
	}
	c := newChainSite(t)
	var seq int64
	var orig string
	c.cutTo(func(db *sql.DB) {
		if err := db.QueryRow(`SELECT seq, target FROM audit_events WHERE tenant='local' AND seq>3 LIMIT 1`).Scan(&seq, &orig); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE audit_events SET target='forged' WHERE seq=?`, seq); err != nil {
			t.Fatal(err)
		}
	})
	r := c.s.Do("GET", "/v1/audit/verify?fresh=1", "", nil, c.root...)
	if r.JSON["state"] != "broken" || c.healthz() != "degraded" {
		t.Fatalf("not broken: %s / %s", r.Raw, c.healthz())
	}
	if st, _ := c.noticeStates(c.root); st["audit.chain_broken"] != "open" {
		t.Fatalf("no open notice: %v", st)
	}
	c.cutTo(func(db *sql.DB) {
		if _, err := db.Exec(`UPDATE audit_events SET target=? WHERE seq=?`, orig, seq); err != nil {
			t.Fatal(err)
		}
	})
	// Check now at once: the last result, with the time a new check runs
	r = c.s.Do("GET", "/v1/audit/verify?fresh=1", "", nil, c.root...)
	next, _ := r.JSON["nextCheckAt"].(string)
	at, err := time.Parse(time.RFC3339, next)
	if r.JSON["state"] != "broken" || r.JSON["cached"] != true || err != nil {
		t.Fatalf("a check right after the repair: %s", r.Raw)
	}
	if h := c.healthz(); h != "degraded" {
		t.Fatalf("healthz moved without a new check: %s", h)
	}
	time.Sleep(time.Until(at.Add(500 * time.Millisecond)))
	r = c.s.Do("GET", "/v1/audit/verify?fresh=1", "", nil, c.root...)
	if r.JSON["state"] != "ok" || r.JSON["cached"] != false {
		t.Fatalf("after the restore a new check says %s", r.Raw)
	}
	if _, has := r.JSON["nextCheckAt"]; has {
		t.Fatalf("nextCheckAt on a check that ran: %s", r.Raw)
	}
	if h := c.healthz(); h != "ok" {
		t.Fatalf("healthz after the restore and a new check: %s", h)
	}
	waitPasses(t, c.s, 2)
	if st, _ := c.noticeStates(c.root); st["audit.chain_broken"] != "resolved" {
		t.Fatalf("the notice after the restore: %v", st)
	}
}
