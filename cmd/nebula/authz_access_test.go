package main

import (
	"strings"
	"testing"
)

// X36.3b against the real binary: groups, roles and bindings as every kind of caller. The identity module here has no stored users
// (test mode logins are synthetic), so a person can never be named; the rules that need real people (last administrator, member
// roles) are in core/server/auth/access_test.go.
func TestAccessGroupsRolesBindingsAsEveryCaller(t *testing.T) {
	s := startAuthzServer(t)
	adminA, editorA, viewerA, adminB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")

	// who may call what
	for name, tok := range map[string]string{"editor": editorA, "viewer": viewerA, "anonymous": ""} {
		want := 403
		if tok == "" {
			want = 401
		}
		s.mustStatus(t, name+" lists groups", s.Do("GET", "/v1/access/groups", tok, nil), want)
		s.mustStatus(t, name+" lists bindings", s.Do("GET", "/v1/access/bindings", tok, nil), want)
		s.mustStatus(t, name+" creates a group", s.Do("POST", "/v1/access/groups", tok, map[string]any{"name": "x"}), want)
		s.mustStatus(t, name+" binds", s.Do("PUT", "/v1/access/bindings", tok, map[string]any{"kind": "group", "principal": "idp:x", "role": "viewer"}), want)
		s.mustStatus(t, name+" puts a role", s.Do("PUT", "/v1/access/roles/x", tok, map[string]any{"scopes": []string{"read"}}), want)
	}
	// the catalog is open to every credential with read; it names the workflow and job types with their execute action, dashboards have none
	r := s.Do("GET", "/v1/access/types", viewerA, nil)
	s.mustStatus(t, "types", r, 200)
	if !strings.Contains(string(r.Raw), `"core.workflow"`) || !strings.Contains(string(r.Raw), `"core.job"`) || strings.Count(string(r.Raw), `"execute"`) != 2 {
		t.Fatalf("types: %s", r.Raw)
	}
	s.mustStatus(t, "types anonymous", s.Do("GET", "/v1/access/types", "", nil), 401)

	// a group, a binding, a dry run
	s.mustStatus(t, "create group", s.Do("POST", "/v1/access/groups", adminA, map[string]any{"name": "ops"}), 201)
	s.mustStatus(t, "dry group", s.Do("POST", "/v1/access/groups?dryRun=true", adminA, map[string]any{"name": "dry"}), 201, 200)
	if r := s.Do("GET", "/v1/access/groups", adminA, nil); strings.Contains(string(r.Raw), `"local:dry"`) || !strings.Contains(string(r.Raw), `"local:ops"`) {
		t.Fatalf("groups: %s", r.Raw)
	}
	s.mustStatus(t, "bind", s.Do("PUT", "/v1/access/bindings", adminA, map[string]any{"kind": "group", "principal": "local:ops", "role": "editor"}), 200)
	s.mustStatus(t, "ghost person", s.Do("PUT", "/v1/access/bindings", adminA, map[string]any{"kind": "user", "principal": "u_0123456789abcdef", "role": "editor"}), 422)
	s.mustStatus(t, "ghost group", s.Do("PUT", "/v1/access/bindings", adminA, map[string]any{"kind": "group", "principal": "local:nope", "role": "editor"}), 422)
	s.mustStatus(t, "ghost role", s.Do("PUT", "/v1/access/bindings", adminA, map[string]any{"kind": "group", "principal": "local:ops", "role": "nope"}), 422)

	// escalation: an administrator does not hold run or approve:auto
	for _, sc := range []string{"run", "approve:auto"} {
		if r := s.Do("PUT", "/v1/access/roles/esc", adminA, map[string]any{"scopes": []string{"read", sc}}); r.Status != 403 || r.Code() != "escalation_refused" {
			t.Errorf("role with %s: %d %s", sc, r.Status, r.Raw)
		}
	}

	// a token never changes who has access, even with admin; it may read
	tok, _ := s.MintToken(adminA, "admin")
	if r := s.Do("POST", "/v1/access/groups", tok, map[string]any{"name": "viatoken"}); r.Status != 403 || r.Code() != "session_required" {
		t.Errorf("token created a group: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "token reads", s.Do("GET", "/v1/access/groups", tok, nil), 200)
	// the run scope exists and is not implied: an admin session cannot mint it
	if r := s.Do("POST", "/v1/tokens", adminA, map[string]any{"scopes": []string{"run"}}); r.Status != 403 {
		t.Errorf("admin minted a run token: %d %s", r.Status, r.Raw)
	}

	// tenant b sees nothing of tenant a and cannot touch it
	if r := s.Do("GET", "/v1/access/groups", adminB, nil); strings.Contains(string(r.Raw), "ops") {
		t.Errorf("tenant b lists tenant a's group: %s", r.Raw)
	}
	s.mustStatus(t, "tenant b reads the group", s.Do("GET", "/v1/access/groups/local:ops", adminB, nil), 404)
	s.mustStatus(t, "tenant b deletes the group", s.Do("DELETE", "/v1/access/groups/local:ops", adminB, nil), 404)
	if r := s.Do("GET", "/v1/access/bindings", adminB, nil); strings.Contains(string(r.Raw), "ops") {
		t.Errorf("tenant b lists tenant a's bindings: %s", r.Raw)
	}
	// same group name in tenant b is its own
	s.mustStatus(t, "tenant b own ops", s.Do("POST", "/v1/access/groups", adminB, map[string]any{"name": "ops"}), 201)

	// the alias still answers and shows the same thing
	s.mustStatus(t, "alias put", s.Do("PUT", "/v1/auth/group-mappings", adminA, map[string]any{"group": "corp", "role": "viewer"}), 200)
	if r := s.Do("GET", "/v1/access/bindings?principal=idp:corp", adminA, nil); !strings.Contains(string(r.Raw), `"idp:corp"`) {
		t.Errorf("alias not a binding: %s", r.Raw)
	}

	// every change is in the audit log, with no secret in it
	au := s.Do("GET", "/v1/audit?action=access.binding.put", adminA, nil)
	if au.Status != 200 || !strings.Contains(string(au.Raw), "access.binding.put") {
		t.Errorf("binding changes are not audited: %s", tail(string(au.Raw), 300))
	}
	au = s.Do("GET", "/v1/audit?action=access.group.create", adminA, nil)
	if !strings.Contains(string(au.Raw), "access.group.create") {
		t.Errorf("group creation is not audited: %s", tail(string(au.Raw), 300))
	}
}
