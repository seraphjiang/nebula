package main

import (
	"strings"
	"testing"
)

// X25.p16-1 on a real server: no dev mode, no test mode, real sign-in, the first administrator holds only the `admin` role, and the operator set the
// interim level to `open` (NEBULA_SERVICEIDENTITY_LEVEL=open, the level at which identities and group approval work without step-up, which does not
// exist yet). Approving the group must leave a job that is approved and active in the same call; before the fix the job was created "pending_review"
// because the scheduler ignored that level and asked for a step-up nobody can give, so nothing was ever checked.
func TestRealServerAdminOnlyApprovalSchedulesTheJob(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	hdr := s.Setup("root", "Setup-person-pass-2026-xyz!")
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, hdr...) }
	if me := do("GET", "/v1/auth/me", nil); me.Status != 200 || me.JSON["roles"] == nil {
		t.Fatalf("who am I: %d %s", me.Status, me.Raw)
	}
	dsr := do("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	gr := do("POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id})
	s.mustStatus(t, "group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	s.mustStatus(t, "rule", do("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Too many", "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)
	g := do("GET", "/v1/alerting/groups/"+gid, nil)
	hash, _ := g.JSON["hash"].(string)
	ap := do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash})
	s.mustStatus(t, "approve the group", ap, 200)
	sch, _ := ap.JSON["schedule"].(map[string]any)
	if sch == nil || sch["state"] != "scheduled" {
		t.Fatalf("the approval must leave a scheduled job: %s", ap.Raw)
	}
	js := items(do("GET", "/v1/jobs", nil))
	if len(js) != 1 || js[0]["kind"] != "alert.evaluate" || js[0]["state"] != "active" {
		t.Fatalf("one approved, active evaluation job: %v", js)
	}
}

// At the default level (`standard`) the same person is refused up front at the first step that needs a step-up, with the reason, and nothing is
// half made: no group is approved and no job exists.
func TestRealServerStandardLevelRefusesUpFront(t *testing.T) {
	s := startRealServer(t)
	hdr := s.Setup("root", "Setup-person-pass-2026-xyz!")
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, hdr...) }
	dsr := do("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	if idr.Status != 403 || idr.Code() != "step_up_required" {
		t.Fatalf("at standard the identity is refused with the reason: %d %s", idr.Status, idr.Raw)
	}
	if n := len(items(do("GET", "/v1/jobs", nil))); n != 0 {
		t.Fatalf("no job: %d", n)
	}
}

// X25.p16-3 on a real server: the default alert identity (only "Read dashboards and data", no data source) is accepted when made, but approving a group
// that runs as it is refused with the reason, and nothing is approved or scheduled.
func TestRealServerRefusesAGroupWhoseIdentityCannotQuery(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	hdr := s.Setup("root", "Setup-person-pass-2026-xyz!")
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, hdr...) }
	dsr := do("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-checks", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"read"}, "datasources": []string{}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	gr := do("POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id})
	s.mustStatus(t, "group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	s.mustStatus(t, "rule", do("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Too many", "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)
	hash, _ := do("GET", "/v1/alerting/groups/"+gid, nil).JSON["hash"].(string)
	ap := do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash})
	if ap.Status != 422 || ap.Code() != "identity_cannot_query" {
		t.Fatalf("approval must be refused with the reason: %d %s", ap.Status, ap.Raw)
	}
	if n := len(items(do("GET", "/v1/jobs", nil))); n != 0 {
		t.Fatalf("no job: %d", n)
	}
}

// The Alerting page saves the data source by NAME; identities list data source ids. Approving must hold both spellings the same way.
func TestRealServerApprovalResolvesADataSourceNameOrID(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	hdr := s.Setup("root", "Setup-person-pass-2026-xyz!")
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, hdr...) }
	mk := func(name string) string {
		r := do("POST", "/v1/datasources", map[string]any{"name": name, "type": "static", "config": map[string]any{}})
		s.mustStatus(t, "datasource "+name, r, 201)
		id, _ := r.JSON["id"].(string)
		return id
	}
	held, other := mk("held-ds"), mk("other-ds")
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{held}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	for _, c := range []struct {
		ref  string
		want int
	}{{"held-ds", 200}, {held, 200}, {"other-ds", 422}, {other, 422}} {
		gr := do("POST", "/v1/alerting/groups", map[string]any{"name": "G " + c.ref, "interval": "1m", "identity": id})
		s.mustStatus(t, "group", gr, 200)
		gid, _ := gr.JSON["id"].(string)
		s.mustStatus(t, "rule", do("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Rule", "expr": map[string]any{"kind": "query", "datasource": c.ref, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)
		hash, _ := do("GET", "/v1/alerting/groups/"+gid, nil).JSON["hash"].(string)
		if ap := do("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash}); ap.Status != c.want {
			t.Errorf("rule on %q: approve answered %d (%s), want %d", c.ref, ap.Status, ap.Raw, c.want)
		}
	}
}

// X25.p18-1 / X25.p24-edge on a real server: the first administrator makes a group shared with every administrator that runs as an identity only they own. A second
// administrator reads the group and every rule but may not use the identity: the group view says so, approving (dry run too) is refused naming the missing right,
// nothing is scheduled, and no rule or query text is in the refusal. The identity's owner grants use with the documented call and the same approval then works.
func TestRealServerSecondAdministratorNeedsUseOfTheIdentity(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	root := s.Setup("root", "Setup-person-pass-2026-xyz!")
	second := s.AddUser(root, "second", "Second-admin-pass-2026-xyz!", "admin")
	as := func(h []string) func(m, p string, b any) authzResp {
		return func(m, p string, b any) authzResp { return s.Do(m, p, "", b, h...) }
	}
	do, do2 := as(root), as(second)
	dsr := do("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	gr := do("POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id, "shared": true})
	s.mustStatus(t, "shared group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	s.mustStatus(t, "shared rule", do("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Secret rule name", "shared": true, "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "secret_query_text"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)

	g := do2("GET", "/v1/alerting/groups/"+gid, nil)
	s.mustStatus(t, "the second administrator reads the shared group", g, 200)
	hash, _ := g.JSON["hash"].(string)
	if ap, _ := g.JSON["approve"].(map[string]any); ap == nil || ap["can"] != false || ap["reason"] != "identity_use_missing" {
		t.Fatalf("the view says approving is not possible and why: %s", g.Raw)
	}
	for _, path := range []string{"/v1/alerting/groups/" + gid + "/approve?dryRun=true", "/v1/alerting/groups/" + gid + "/approve"} {
		ap := do2("POST", path, map[string]any{"hash": hash})
		if ap.Status != 403 || ap.JSON["code"] != "forbidden_resource" || !strings.Contains(string(ap.Raw), `"serviceIdentity"`) {
			t.Errorf("%s: want 403 naming the missing use: %d %s", path, ap.Status, ap.Raw)
		}
		if strings.Contains(string(ap.Raw), "Secret rule name") || strings.Contains(string(ap.Raw), "secret_query_text") {
			t.Errorf("%s: the refusal leaks rule text: %s", path, ap.Raw)
		}
	}
	if js := items(do("GET", "/v1/jobs", nil)); len(js) != 0 {
		t.Fatalf("nothing is scheduled by a refused approval: %v", js)
	}
	// the owner grants use, and the same approval works
	s.mustStatus(t, "grant use", do("PUT", "/v1/resources/core.serviceidentity/"+id+"/grants", map[string]any{"kind": "user", "principal": "second", "level": "use"}), 200)
	if ap := do2("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash}); ap.Status != 200 {
		t.Fatalf("approve after the grant: %d %s", ap.Status, ap.Raw)
	}
}
