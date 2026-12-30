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

// X25.p27a (R129-02 and the lend-on question) on a real server: the use of an identity is lent by its owner alone. An administrator who was lent it cannot lend it
// to a person or a group; an administrator cannot put himself into a group that holds it; the owner can, and then the audit log marks the use as coming through
// the group. Direct use by a grant leaves no such mark.
func TestRealServerUseIsLentByTheOwnerAlone(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	root := s.Setup("root", "Setup-person-pass-2026-xyz!")
	pw := "Second-admin-pass-2026-xyz!"
	ada := s.AddUser(root, "ada", pw, "admin")
	gil := s.AddUser(root, "gil", pw, "admin")
	do := func(h []string) func(m, p string, b any) authzResp {
		return func(m, p string, b any) authzResp { return s.Do(m, p, "", b, h...) }
	}
	dRoot, dAda, dGil := do(root), do(ada), do(gil)
	dsr := dRoot("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := dRoot("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	grants := "/v1/resources/core.serviceidentity/" + id + "/grants"
	s.mustStatus(t, "the owner lends use to ada", dRoot("PUT", grants, map[string]any{"kind": "user", "principal": "ada", "level": "use"}), 200)

	// Ada holds share (an administrator) and use; she may not lend it on, to a person or a group, and cannot take back what the owner lent
	acc := dAda("GET", "/v1/resources/core.serviceidentity/"+id+"/access", nil)
	s.mustStatus(t, "ada reads her access", acc, 200)
	if oo, _ := acc.JSON["ownerOnly"].([]any); len(oo) != 1 || oo[0] != "use" {
		t.Errorf("the page can tell that use is hers alone: %s", acc.Raw)
	}
	for _, g := range []map[string]any{{"kind": "user", "principal": "gil", "level": "use"}, {"kind": "group", "principal": "local:ops", "level": "use"}} {
		r := dAda("PUT", grants, g)
		if r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
			t.Errorf("ada lends use on (%v): %d %s", g["kind"], r.Status, r.Raw)
		}
	}
	if r := dAda("DELETE", grants+"?kind=user&principal=ada", nil); r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
		t.Errorf("ada takes back her own lent use: %d %s", r.Status, r.Raw)
	}

	// a group that holds use: an administrator cannot add himself, the owner can
	s.mustStatus(t, "group", dRoot("POST", "/v1/access/groups", map[string]any{"name": "ops"}), 201)
	s.mustStatus(t, "the owner lends use to the group", dRoot("PUT", grants, map[string]any{"kind": "group", "principal": "local:ops", "level": "use"}), 200)
	if r := dGil("PUT", "/v1/access/groups/local:ops/members/gil", nil); r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
		t.Errorf("gil adds himself to a group that holds use: %d %s", r.Status, r.Raw)
	}
	if r := dAda("PUT", "/v1/access/groups/local:ops/members/gil", nil); r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
		t.Errorf("ada, who holds use, adds gil to it: %d %s", r.Status, r.Raw)
	}
	gg := dRoot("GET", "/v1/access/groups/local:ops", nil)
	if m, _ := gg.JSON["members"].([]any); len(m) != 0 {
		t.Fatalf("nobody joined: %s", gg.Raw)
	}
	s.mustStatus(t, "the owner adds gil", dRoot("PUT", "/v1/access/groups/local:ops/members/gil", nil), 200)

	// gil now binds and approves as himself through the group, and the log marks it
	gr := dRoot("POST", "/v1/alerting/groups", map[string]any{"name": "Core checks", "interval": "1m", "identity": id, "shared": true})
	s.mustStatus(t, "shared group", gr, 200)
	gid, _ := gr.JSON["id"].(string)
	s.mustStatus(t, "shared rule", dRoot("POST", "/v1/alerting/rules", map[string]any{"group": gid, "name": "Too many", "shared": true, "expr": map[string]any{"kind": "query", "datasource": dsID, "query": "x"}, "condition": map[string]any{"op": "gt", "value": 1, "reduce": "last"}, "severity": "critical"}), 200)
	g := dGil("GET", "/v1/alerting/groups/"+gid, nil)
	s.mustStatus(t, "gil reads the group", g, 200)
	hash, _ := g.JSON["hash"].(string)
	if ap := dGil("POST", "/v1/alerting/groups/"+gid+"/approve", map[string]any{"hash": hash}); ap.Status != 200 {
		t.Fatalf("gil approves through the group: %d %s", ap.Status, ap.Raw)
	}
	au := dRoot("GET", "/v1/audit?limit=200", nil)
	for _, want := range []string{"serviceidentity.use_via_group", "owner_only_grant", "lendsUseOf"} {
		if !strings.Contains(string(au.Raw), want) {
			t.Errorf("the audit log lacks %q", want)
		}
	}
}

// R131-01, R131-02: on a real server, the reviewer's probe. The owner cannot lend `use` to a role name (an administrator could bind the role to herself), a role
// bound to a person or to a group gives no `use`, a local group the owner lent it to still does, and an administrator cannot wipe the owner's lent `use` by
// replacing the grant.
func TestRealServerUseIsNotReachedThroughARole(t *testing.T) {
	s := startRealServer(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	root := s.Setup("root", "Setup-person-pass-2026-xyz!")
	pw := "Second-admin-pass-2026-xyz!"
	ada := s.AddUser(root, "ada", pw, "admin")
	gil := s.AddUser(root, "gil", pw, "admin")
	dRoot := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, root...) }
	dAda := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, ada...) }
	_ = gil
	dsr := dRoot("POST", "/v1/datasources", map[string]any{"name": "alert-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := dRoot("POST", "/v1/service-identities", map[string]any{"name": "alert-eval", "purpose": "evaluate alerts", "purposeKind": "alert", "scopes": []string{"query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "identity", idr, 200)
	id, _ := idr.JSON["id"].(string)
	grants := "/v1/resources/core.serviceidentity/" + id + "/grants"
	access := "/v1/resources/core.serviceidentity/" + id + "/access"
	holdsUse := func(do func(string, string, any) authzResp) bool {
		r := do("GET", access, nil)
		mine, _ := r.JSON["mine"].([]any)
		for _, a := range mine {
			if a == "use" {
				return true
			}
		}
		return false
	}
	s.mustStatus(t, "role", dRoot("PUT", "/v1/auth/roles/ops", map[string]any{"scopes": []string{"read"}}), 200)
	// the owner lends use to the role name: refused, and a dry run says the same
	for _, path := range []string{grants, grants + "?dryRun=true"} {
		if r := dRoot("PUT", path, map[string]any{"kind": "group", "principal": "ops", "level": "use"}); r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
			t.Errorf("use to a role name (%s): %d %s", path, r.Status, r.Raw)
		}
	}
	// ada binds the role to herself and to a group she is in: no use either way
	adaID := ""
	for _, u := range dRoot("GET", "/v1/auth/users", nil).JSON["items"].([]any) {
		if m, _ := u.(map[string]any); m["username"] == "ada" {
			adaID, _ = m["id"].(string)
		}
	}
	if adaID == "" {
		t.Fatal("no id for ada")
	}
	s.mustStatus(t, "ada binds ops to herself", dAda("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": adaID, "role": "ops"}), 200)
	if holdsUse(dAda) {
		t.Fatal("ada holds use through a role")
	}
	// read to the role name stays possible, and the role does not give use
	s.mustStatus(t, "read to the role", dRoot("PUT", grants, map[string]any{"kind": "group", "principal": "ops", "level": "read"}), 200)
	if holdsUse(dAda) {
		t.Fatal("ada holds use after read was lent to the role")
	}
	// a local group the owner lent it to works, and only its members hold use
	s.mustStatus(t, "group", dRoot("POST", "/v1/access/groups", map[string]any{"name": "team"}), 201)
	s.mustStatus(t, "use to the local group", dRoot("PUT", grants, map[string]any{"kind": "group", "principal": "local:team", "level": "use"}), 200)
	if holdsUse(dAda) {
		t.Fatal("ada holds use before she is a member")
	}
	s.mustStatus(t, "owner adds ada", dRoot("PUT", "/v1/access/groups/local:team/members/ada", nil), 200)
	if !holdsUse(dAda) {
		t.Error("a member of the local group holds use")
	}
	// R131-02: lend use to gil by name, then ada replaces gil's grant with read: refused, unchanged
	s.mustStatus(t, "use to gil", dRoot("PUT", grants, map[string]any{"kind": "user", "principal": "gil", "level": "use"}), 200)
	if r := dAda("PUT", grants, map[string]any{"kind": "user", "principal": "gil", "level": "read"}); r.Status != 403 || r.JSON["code"] != "owner_only_grant" {
		t.Errorf("ada replaces gil's use: %d %s", r.Status, r.Raw)
	}
	if !holdsUse(func(m, p string, b any) authzResp { return s.Do(m, p, "", b, gil...) }) {
		t.Error("gil lost use")
	}
}
