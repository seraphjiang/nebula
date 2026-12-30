package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// R149-01 through the real binary: a person who is on a channel's allowlist (by id, and by the address they sign in with) is removed. The
// channel no longer names them, the audit log says so without the address, and the queue and the rate records hold nothing of the address. A
// channel of another tenant with the same id is left alone. The channel rows are written straight into the module database because channel
// types come from extensions, which this server has none of; the notice itself is covered by the service test in core/server/notify.
func TestRemovingAPersonLeavesTheChannelAllowlists(t *testing.T) {
	dir := t.TempDir()
	s := startRealServer(t, "NEBULA_DB="+filepath.Join(dir, "nebula.db"))
	root := s.Setup("root", removalPass)
	s.AddUser(root, "pat@corp.example", removalPass, "editor")
	ids := map[string]string{}
	for _, u := range items(s.Do("GET", "/v1/auth/users", "", nil, root...)) {
		ids[u["username"].(string)], _ = u["id"].(string)
	}
	patID := ids["pat@corp.example"]
	if patID == "" {
		t.Fatalf("users: %v", ids)
	}
	var tn string
	if err := roDB(t, dir, "auth.db").QueryRow(`SELECT tenant_id FROM users WHERE id=?`, patID).Scan(&tn); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	rec := `{"users":["` + patID + `","someone-else"],"domains":[],"external":[{"address":"Pat@Corp.example","until":"` + until + `"},{"address":"ops@corp.example","until":"` + until + `"}]}`
	only := `{"users":["` + patID + `"],"domains":[],"external":[]}`

	w, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "notify.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, c := range []struct{ tn, id, rec string }{{tn, "nc_shared", rec}, {tn, "nc_only", only}, {"another-tenant", "nc_theirs", only}} {
		if _, err := w.Exec(`INSERT INTO nt_channel (tenant,id,name,type,config,egress_host,external,recipients,state,approved_at,last_reviewed_at,hash,created_by,created_at,updated_at,approved_hash)
			VALUES (?,?,?,'x.missing','{}','h.example',0,?,'active',0,0,'h','u',0,0,'h')`, c.tn, c.id, c.id, c.rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Exec(`INSERT INTO nt_recipient (tenant,addr,at) VALUES (?,?,?)`, tn, "pat@corp.example", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ id, st string }{{"nd_q", "queued"}, {"nd_s", "sent"}} {
		if _, err := w.Exec(`INSERT INTO nt_delivery (tenant,id,channel,template,class,purpose,sender,state,effect_key,body_hash,body_len,payload,created_at,next_at) VALUES (?,?,'nc_shared','test','test','p','_x',?,?,'h',1,?,1,9999999999999)`,
			tn, x.id, x.st, "ek"+x.id, []byte(`{"to":["pat@corp.example"]}`)); err != nil {
			t.Fatal(err)
		}
	}

	for _, x := range []struct{ id, to string }{{"nd_pre", "spat@corp.example"}, {"nd_suf", "pat@corp.example.net"}} { // other people whose address contains the removed one
		if _, err := w.Exec(`INSERT INTO nt_delivery (tenant,id,channel,template,class,purpose,sender,state,effect_key,body_hash,body_len,payload,created_at,next_at) VALUES (?,?,'nc_shared','test','test','p','_x','queued',?,'h',1,?,1,9999999999999)`,
			tn, x.id, "ek"+x.id, []byte(`{"to":["`+x.to+`"]}`)); err != nil {
			t.Fatal(err)
		}
	}
	s.mustStatus(t, "remove", s.Do("DELETE", "/v1/auth/users/"+patID, "", map[string]any{"password": removalPass}, root...), 200)

	nd := roDB(t, dir, "notify.db")
	recipients := func(tn, id string) string {
		var r string
		if err := nd.QueryRow(`SELECT recipients FROM nt_channel WHERE tenant=? AND id=?`, tn, id).Scan(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := recipients(tn, "nc_shared"); strings.Contains(r, patID) || strings.Contains(strings.ToLower(r), "pat@corp") || !strings.Contains(r, "someone-else") || !strings.Contains(r, "ops@corp.example") {
		t.Errorf("shared channel: %s", r)
	}
	if r := recipients(tn, "nc_only"); strings.Contains(r, patID) {
		t.Errorf("single recipient channel: %s", r)
	}
	if r := recipients("another-tenant", "nc_theirs"); !strings.Contains(r, patID) {
		t.Errorf("another tenant's channel was changed: %s", r)
	}
	if n := countWhere(t, nd, `SELECT COUNT(*) FROM nt_recipient WHERE lower(addr)='pat@corp.example'`); n != 0 {
		t.Errorf("%d rate row(s) with the address", n)
	}
	if n := countWhere(t, nd, `SELECT COUNT(*) FROM nt_delivery WHERE instr(lower(CAST(payload AS TEXT)),'"pat@corp.example"')>0`); n != 0 {
		t.Errorf("%d delivery body(ies) with the address", n)
	}
	if n := countWhere(t, nd, `SELECT COUNT(*) FROM nt_delivery WHERE id IN ('nd_pre','nd_suf') AND state='queued' AND payload IS NOT NULL`); n != 2 {
		t.Errorf("a message to somebody else whose address contains the removed one was touched (%d of 2 intact)", n)
	}
	if n := countWhere(t, nd, `SELECT COUNT(*) FROM nt_delivery WHERE id='nd_q' AND state='suppressed'`); n != 1 {
		t.Error("the queued message to the removed person was not suppressed")
	}
	au := s.Do("GET", "/v1/audit?limit=200", "", nil, root...)
	s.mustStatus(t, "audit", au, 200)
	raw := string(au.Raw)
	if !strings.Contains(raw, "notify.channel.recipient_erased") || !strings.Contains(raw, "notify.channel.no_recipients") {
		t.Errorf("audit rows missing: %s", raw)
	}
	for _, l := range strings.Split(raw, "},{") {
		if strings.Contains(l, "notify.channel") && strings.Contains(strings.ToLower(l), "pat@corp") {
			t.Errorf("an address in a notify audit row: %s", l)
		}
	}
}
