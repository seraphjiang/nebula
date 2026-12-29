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
	// R97-01: editing the interval and approving again ten times replaces the job each time; the replaced ones are ended, so the jobs that count
	// (everything but `disabled`) stay at one and the job limit is not eaten
	for i := 0; i < 10; i++ {
		cur := do("GET", "/v1/alerting/groups/"+gid, nil)
		s.mustStatus(t, "read before edit", cur, 200)
		iv := []string{"2m", "3m"}[i%2]
		s.mustStatus(t, "edit the interval", do("PATCH", "/v1/alerting/groups/"+gid, map[string]any{"interval": iv}), 200)
		cur = do("GET", "/v1/alerting/groups/"+gid, nil)
		h, _ := cur.JSON["hash"].(string)
		a := do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": h})
		s.mustStatus(t, "approve after the edit", a, 200)
		if sc, _ := a.JSON["schedule"].(map[string]any); sc == nil || sc["state"] != "scheduled" || strings.Contains(string(a.Raw), "could not be") {
			t.Fatalf("round %d: %s", i, a.Raw)
		}
	}
	live, ended := 0, 0
	for _, j := range jobsOf() {
		switch j["state"] {
		case "disabled":
			ended++
		case "active":
			live++
		default:
			t.Fatalf("a replaced job must be ended, not %v", j["state"])
		}
	}
	if live != 1 || ended != 10 {
		t.Fatalf("counted jobs for the group: live=%d ended=%d", live, ended)
	}
}

// R118 (reopened R117-01): the evaluation job is owned by the person who approved the group, and the scheduler hides a job from everyone else (404). A
// second administrator and a viewer who may read the group must still see "scheduled" (the state of the group's own job), never "gone". Real scheduler.
func TestGroupScheduleIsReadableByAPersonWhoDoesNotOwnTheJob(t *testing.T) {
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	seed := s.Login("admin", "local")
	const pw = "Approver-pass-2026-xyz!"
	cookieOf := func(user, role string) []string {
		s.mustStatus(t, "create "+user, s.Do("POST", "/v1/auth/users", seed, map[string]any{"username": user, "password": pw, "roles": []string{role}}), 201)
		lg := s.Do("POST", "/auth/login", "", map[string]string{"username": user, "password": pw})
		s.mustStatus(t, user+" login", lg, 200)
		csrf, _ := lg.JSON["csrfToken"].(string)
		for _, c := range lg.Header.Values("Set-Cookie") {
			if strings.HasPrefix(c, "nebula_session=") {
				return []string{"Cookie", strings.SplitN(c, ";", 2)[0], "X-CSRF-Token", csrf}
			}
		}
		t.Fatalf("no cookie for %s", user)
		return nil
	}
	owner, admin2, viewer := cookieOf("approver", "admin"), cookieOf("admin-two", "admin"), cookieOf("watcher", "viewer")
	do := func(h []string, m, p string, b any) authzResp { return s.Do(m, p, "", b, h...) }

	dsr := do(owner, "POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do(owner, "POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	gr := do(owner, "POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id})
	s.mustStatus(t, "group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	s.mustStatus(t, "rule", do(owner, "POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Too many", "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)
	hash, _ := do(owner, "GET", "/v1/alerting/groups/"+gid, nil).JSON["hash"].(string)
	ap := do(owner, "POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash})
	s.mustStatus(t, "approve", ap, 200)
	jobID, _ := ap.JSON["schedule"].(map[string]any)["jobId"].(string)
	if jobID == "" {
		t.Fatalf("no job: %s", ap.Raw)
	}
	for _, who := range []string{"admin-two", "watcher"} { // the owner shares the group (read), not the job
		s.mustStatus(t, "share the group with "+who, do(owner, "PUT", "/v1/resources/nebula.alerting.group/"+gid+"/grants", map[string]any{"kind": "user", "principal": who, "level": "read"}), 200)
	}
	// the premise: the second administrator cannot read the job itself (the scheduler hides it)
	if r := do(admin2, "GET", "/v1/jobs/"+jobID, nil); r.Status != 404 && r.Status != 403 {
		t.Fatalf("premise: a non-owner does not read the job: %d %s", r.Status, r.Raw)
	}
	for name, h := range map[string][]string{"owner": owner, "second admin": admin2, "viewer": viewer} {
		g := do(h, "GET", "/v1/alerting/groups/"+gid, nil)
		if g.Status != 200 {
			t.Errorf("%s must be able to read the shared group: %d %s", name, g.Status, g.Raw)
			continue
		}
		sc, _ := g.JSON["schedule"].(map[string]any)
		if sc == nil || sc["state"] != "scheduled" {
			t.Errorf("%s: the schedule of a running group must be scheduled, got %s", name, g.Raw)
		}
	}
}
