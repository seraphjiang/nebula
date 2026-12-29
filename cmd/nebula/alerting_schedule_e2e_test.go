package main

import (
	"strings"
	"testing"
)

// X25.p13-1 through the real binary: approving an alert group creates its `alert.evaluate` job, binds it to the group's service identity and
// approves it, as the approver; the group view says "scheduled" only because the job exists and is active. A person who may approve the group but
// not create jobs gets an approved group that says it is NOT scheduled, with the reason, and no job.
func TestApprovingAnAlertGroupSchedulesItsEvaluationJob(t *testing.T) {
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	seed := s.Login("admin", "local")
	const pw = "Approver-pass-2026-xyz!"
	s.mustStatus(t, "create the approver", s.Do("POST", "/v1/auth/users", seed, map[string]any{"username": "approver", "password": pw, "roles": []string{"admin"}}), 201)
	lg := s.Do("POST", "/auth/login", "", map[string]string{"username": "approver", "password": pw})
	s.mustStatus(t, "approver login", lg, 200)
	csrf, _ := lg.JSON["csrfToken"].(string)
	cookie := ""
	for _, c := range lg.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "nebula_session=") {
			cookie = strings.SplitN(c, ";", 2)[0]
		}
	}
	if cookie == "" {
		t.Fatalf("no session cookie: %v", lg.Header)
	}
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, "Cookie", cookie, "X-CSRF-Token", csrf) }

	dsr := do("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	gr := do("POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id})
	s.mustStatus(t, "group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	rr := do("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Too many", "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"})
	s.mustStatus(t, "rule", rr, 200)

	g := do("GET", "/v1/alerting/groups/"+gid, nil)
	s.mustStatus(t, "read group", g, 200)
	if g.JSON["schedule"] != nil {
		t.Fatalf("a group nobody approved has no schedule: %s", g.Raw)
	}
	jobsOf := func() []map[string]any { return items(do("GET", "/v1/jobs", nil)) }
	if n := len(jobsOf()); n != 0 {
		t.Fatalf("no job before approval: %d", n)
	}
	hash, _ := g.JSON["hash"].(string)
	ap := do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash})
	s.mustStatus(t, "approve", ap, 200)
	sch, _ := ap.JSON["schedule"].(map[string]any)
	if sch == nil || sch["state"] != "scheduled" || sch["jobId"] == "" {
		t.Fatalf("the approval says how the group is scheduled: %s", ap.Raw)
	}
	js := jobsOf()
	if len(js) != 1 {
		t.Fatalf("approving made one job: %v", js)
	}
	j := js[0]
	if j["kind"] != "alert.evaluate" || j["state"] != "active" || j["id"] != sch["jobId"] {
		t.Fatalf("the job: %v", j)
	}
	if ident, _ := j["identity"].(map[string]any); ident["id"] != id || ident["type"] != "service" {
		t.Fatalf("the job runs as the group's identity: %v", j["identity"])
	}
	// reading the group later says the same, and approving again does not make a second job
	if r := do("GET", "/v1/alerting/groups/"+gid, nil); r.JSON["schedule"].(map[string]any)["state"] != "scheduled" {
		t.Fatalf("read back: %s", r.Raw)
	}
	s.mustStatus(t, "approve again", do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash}), 200)
	if n := len(jobsOf()); n != 1 {
		t.Fatalf("still one job: %d", n)
	}
}
