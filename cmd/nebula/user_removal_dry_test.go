package main

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// R150-01 through the real binary: the dry run of removing a person answers what the real call answers (status and code) for every refusal, erases
// nothing and leaves no audit row of the erase kind, and its counts are what the real call then removes (read from the databases before and after).
func TestDryRunRemovalCountsWhatTheRealCallRemoves(t *testing.T) {
	dir := t.TempDir()
	s := startRealServer(t, "NEBULA_DB="+filepath.Join(dir, "nebula.db"))
	root := s.Setup("root", removalPass)
	pat := s.AddUser(root, "pat@corp.example", removalPass, "admin")
	s.AddUser(root, "quinn", removalPass, "editor")
	ids := map[string]string{}
	for _, u := range items(s.Do("GET", "/v1/auth/users", "", nil, root...)) {
		ids[u["username"].(string)], _ = u["id"].(string)
	}
	patID, rootID := ids["pat@corp.example"], ids["root"]
	del := "/v1/auth/users/" + patID

	// refusals answer the same, dry or real
	type try struct {
		name, id string
		body     map[string]any
	}
	for _, c := range []try{
		{"wrong password", patID, map[string]any{"password": "not the password at all"}},
		{"yourself", rootID, map[string]any{"password": removalPass}},
		{"unknown person", "u_nobody", map[string]any{"password": removalPass}},
		{"unknown successor", patID, map[string]any{"password": removalPass, "successor": "u_nobody"}},
		{"the person as successor", patID, map[string]any{"password": removalPass, "successor": patID}},
	} {
		d := s.Do("DELETE", "/v1/auth/users/"+c.id+"?dryRun=true", "", c.body, root...)
		r := s.Do("DELETE", "/v1/auth/users/"+c.id, "", c.body, root...)
		if d.Status != r.Status || d.Code() != r.Code() || d.Status < 400 {
			t.Errorf("%s: dry %d %s, real %d %s", c.name, d.Status, d.Code(), r.Status, r.Code())
		}
	}

	// what pat stores: two tokens, a session, an agent conversation, feedback, a private and a shared dashboard, saved queries, a channel entry
	for i := 0; i < 2; i++ {
		s.mustStatus(t, "token", s.Do("POST", "/v1/tokens", "", map[string]any{"scopes": []string{"read"}, "label": "ci"}, pat...), 201)
	}
	s.mustStatus(t, "private dashboard", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:private1", "", map[string]any{"value": map[string]any{"id": "private1", "name": "P"}}, pat...), 200)
	s.mustStatus(t, "team dashboard", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:team1", "", map[string]any{"value": map[string]any{"id": "team1", "name": "T"}}, pat...), 200)
	s.mustStatus(t, "share it", s.Do("PUT", "/v1/resources/nebula.dashboards.dashboard/dashboards:team1/grants", "", map[string]any{"kind": "group", "principal": "viewer", "level": "read"}, pat...), 200)
	for _, k := range []string{"saved:q1", "saved:q2"} {
		s.mustStatus(t, "saved query", s.Do("PUT", "/v1/ext-storage/nebula.explorer/user/"+k, "", map[string]any{"value": map[string]any{"query": "x"}}, pat...), 200)
	}
	s.mustStatus(t, "feedback", s.Do("POST", "/v1/feedback", "", map[string]any{"category": "idea", "text": "hello", "route": "/home"}, pat...), 201)
	s.mustStatus(t, "agent session", s.Do("POST", "/v1/agent/sessions", "", map[string]any{}, pat...), 200, 201)
	var tn string
	if err := roDB(t, dir, "auth.db").QueryRow(`SELECT tenant_id FROM users WHERE id=?`, patID).Scan(&tn); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	w, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "notify.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Exec(`INSERT INTO nt_channel (tenant,id,name,type,config,egress_host,external,recipients,state,approved_at,last_reviewed_at,hash,created_by,created_at,updated_at,approved_hash)
		VALUES (?,'nc_a','a','x.missing','{}','h.example',0,?,'active',0,0,'h','u',0,0,'h')`, tn,
		`{"users":["`+patID+`","x"],"domains":[],"external":[{"address":"pat@corp.example","until":"`+until+`"}]}`); err != nil {
		t.Fatal(err)
	}

	// the numbers from the databases, before
	auth, agent, fb, kv := roDB(t, dir, "auth.db"), roDB(t, dir, "agent.db"), roDB(t, dir, "feedback.db"), roDB(t, dir, "extkv.db")
	want := map[string]int{
		"sessions":                countWhere(t, auth, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, patID),
		"tokens":                  countWhere(t, auth, `SELECT COUNT(*) FROM tokens WHERE owner_id=?`, patID),
		"agentConversations":      countWhere(t, agent, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, patID),
		"feedbackItems":           countWhere(t, fb, `SELECT COUNT(*) FROM feedback WHERE user_id=?`, patID),
		"personalStorage":         countWhere(t, kv, `SELECT COUNT(*) FROM ext_kv WHERE owner='u:'||?`, patID),
		"channelRecipientEntries": 2,
	}
	for k, v := range want {
		if v == 0 {
			t.Fatalf("the setup left nothing to count for %s", k)
		}
	}

	dry := s.Do("DELETE", del+"?dryRun=true", "", map[string]any{"password": removalPass}, root...)
	s.mustStatus(t, "dry run", dry, 200)
	counts := func(raw []byte) map[string]int {
		var out struct {
			DryRun bool           `json:"dryRun"`
			Counts map[string]int `json:"counts"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return out.Counts
	}
	got := counts(dry.Raw)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("dry run %s: %d, the database holds %d", k, got[k], v)
		}
	}
	if got["privateDashboards"] != 1 || got["sharedDashboardsHandedOver"] != 1 {
		t.Errorf("dashboards: %v", got)
	}
	// nothing was erased and no removal row was written
	if countWhere(t, auth, `SELECT COUNT(*) FROM users WHERE id=?`, patID) != 1 || countWhere(t, kv, `SELECT COUNT(*) FROM ext_kv WHERE owner='u:'||?`, patID) != want["personalStorage"] {
		t.Fatal("the dry run erased something")
	}
	au := s.Do("GET", "/v1/audit?limit=200", "", nil, root...)
	if n := countOutcome(au.Raw, "access.user.delete", "ok"); n != 0 {
		t.Errorf("the dry run wrote %d removal row(s)", n)
	}

	// the real call removes exactly that and says so
	real := s.Do("DELETE", del, "", map[string]any{"password": removalPass}, root...)
	s.mustStatus(t, "real", real, 200)
	gotReal := counts(real.Raw)
	for k, v := range got {
		if gotReal[k] != v {
			t.Errorf("real %s: %d, the dry run said %d", k, gotReal[k], v)
		}
	}
	for q, db := range map[string]*sql.DB{`SELECT COUNT(*) FROM sessions WHERE user_id=?`: auth, `SELECT COUNT(*) FROM tokens WHERE owner_id=?`: auth, `SELECT COUNT(*) FROM sessions WHERE user_id=? AND 1=1`: agent, `SELECT COUNT(*) FROM feedback WHERE user_id=?`: fb, `SELECT COUNT(*) FROM ext_kv WHERE owner='u:'||?`: kv} {
		if n := countWhere(t, db, q, patID); n != 0 {
			t.Errorf("%d row(s) remain: %s", n, q)
		}
	}
	if n := countOutcome(s.Do("GET", "/v1/audit?limit=200", "", nil, root...).Raw, "access.user.delete", "ok"); n != 1 {
		t.Errorf("the real call wrote %d removal row(s)", n) // also proves the reader above sees the rows
	}
	nd := roDB(t, dir, "notify.db")
	var rec string
	if err := nd.QueryRow(`SELECT recipients FROM nt_channel WHERE id='nc_a'`).Scan(&rec); err != nil || rec != `{"users":["x"],"domains":[],"external":[]}` {
		t.Errorf("channel: %s %v", rec, err)
	}
}

// countOutcome counts the audit rows of one action and outcome in a /v1/audit answer.
func countOutcome(raw []byte, action, outcome string) int {
	var out struct {
		Items []struct {
			Action  string `json:"action"`
			Outcome string `json:"outcome"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &out)
	n := 0
	for _, e := range out.Items {
		if e.Action == action && e.Outcome == outcome {
			n++
		}
	}
	return n
}
