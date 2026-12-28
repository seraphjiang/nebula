package main

import (
	"regexp"
	"strings"
	"testing"
)

// X36.5a: dashboards are resources with an owner and grants. The whole path runs against the real binary as every kind of caller:
// private by default, share with a group or everyone, the credential ceiling, the policy that forbids everyone-can-edit, revoke at
// once, another tenant never sees a trace, and the three new operations refuse every caller that lacks the scope.
func TestPermissionMatrixSharingDashboards(t *testing.T) {
	s := startAuthzServer(t)
	adminA, editorA, viewerA, adminB, editorB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb"), s.Login("editor", "tb")
	const doc = "/v1/ext-storage/nebula.dashboards/user/dashboards:shared1"
	shared := "/v1/ext-storage/nebula.dashboards/tenant/dashboards:shared1" // until the document is shared: the server keeps it under another key (R52-01)
	accS := ""
	const acc = "/v1/resources/nebula.dashboards.dashboard/dashboards:shared1"

	// 1. created private
	s.mustStatus(t, "editor creates", s.Do("PUT", doc, editorA, map[string]any{"value": map[string]any{"id": "shared1", "name": "mine"}}), 200)
	for name, tok := range map[string]string{"viewer": viewerA, "admin": adminA, "admin of tenant b": adminB, "editor of tenant b": editorB} {
		s.mustStatus(t, name+" reads it", s.Do("GET", shared, tok, nil), 404)
		s.mustStatus(t, name+" reads its access", s.Do("GET", acc+"/access", tok, nil), 404)
		s.mustStatus(t, name+" shares it", s.Do("PUT", acc+"/grants", tok, map[string]any{"kind": "everyone", "level": "read"}), 404, 403)
		if r := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant?prefix=dashboards:", tok, nil); strings.Contains(string(r.Raw), "shared1") {
			t.Errorf("%s lists a private dashboard: %s", name, r.Raw)
		}
	}
	r := s.Do("GET", acc+"/access", editorA, nil)
	s.mustStatus(t, "owner reads its access", r, 200)
	if r.JSON["ownedByMe"] != true || strings.Contains(string(r.Raw), `"grants":[{`) {
		t.Fatalf("owner view: %s", r.Raw)
	}
	// anonymous and garbage credentials
	s.mustStatus(t, "anonymous", s.Do("GET", acc+"/access", "", nil), 401)
	s.mustStatus(t, "garbage token", s.Do("PUT", acc+"/grants", "nbl_not-a-real-token-0123456789", map[string]any{"kind": "everyone", "level": "read"}), 401)

	// 2. validation and dry run change nothing
	s.mustStatus(t, "unknown person", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "user", "principal": "nobody-here", "level": "read"}), 422)
	s.mustStatus(t, "unknown group", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "group", "principal": "no-such-group", "level": "read"}), 422)
	s.mustStatus(t, "bad level", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "root"}), 422)
	s.mustStatus(t, "person without a name", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "user", "level": "read"}), 422)
	s.mustStatus(t, "dry run", s.Do("PUT", acc+"/grants?dryRun=true", editorA, map[string]any{"kind": "group", "principal": "viewer", "level": "read"}), 200)
	s.mustStatus(t, "still private after the dry run", s.Do("GET", shared, viewerA, nil), 404)

	// 3. share with a group: the viewer role reads, cannot edit, cannot share, cannot delete
	r = s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "group", "principal": "viewer", "level": "read"})
	s.mustStatus(t, "share with the viewer group", r, 200)
	if !strings.Contains(string(r.Raw), `"viewer"`) {
		t.Fatalf("grant not listed: %s", r.Raw)
	}
	// R52-01: the owner's own id is only an alias; the person it is shared with finds the stored key in their list
	lr := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant?prefix=dashboards:", viewerA, nil)
	stored := regexp.MustCompile(`dashboards:shared1-[0-9a-z]{6}`).FindString(string(lr.Raw))
	if stored == "" {
		t.Fatalf("the shared document is not listed under a server key: %s", lr.Raw)
	}
	shared = "/v1/ext-storage/nebula.dashboards/tenant/" + stored
	accS = "/v1/resources/nebula.dashboards.dashboard/" + stored
	s.mustStatus(t, "group member reads", s.Do("GET", shared, viewerA, nil), 200)
	if r := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant?prefix=dashboards:", viewerA, nil); !strings.Contains(string(r.Raw), "shared1") {
		t.Errorf("shared dashboard is not listed for the group: %s", r.Raw)
	}
	s.mustStatus(t, "group member reads its access", s.Do("GET", accS+"/access", viewerA, nil), 200)
	if r := s.Do("GET", accS+"/access", viewerA, nil); strings.Contains(string(r.Raw), `"grants"`) {
		t.Errorf("a reader sees the access list: %s", r.Raw)
	}
	s.mustStatus(t, "reader edits", s.Do("PUT", shared, viewerA, map[string]any{"value": map[string]any{"x": 1}}), 403)
	s.mustStatus(t, "reader shares", s.Do("PUT", accS+"/grants", viewerA, map[string]any{"kind": "everyone", "level": "read"}), 403)
	s.mustStatus(t, "reader removes a grant", s.Do("DELETE", accS+"/grants?kind=group&principal=viewer", viewerA, nil), 403)
	s.mustStatus(t, "reader deletes", s.Do("DELETE", shared, viewerA, nil), 403)
	s.mustStatus(t, "admin is not in the group, still sees nothing", s.Do("GET", shared, adminA, nil), 404)
	s.mustStatus(t, "other tenant's viewer group member", s.Do("GET", shared, s.Login("viewer", "tb"), nil), 404)

	// 4. the credential is a ceiling: a read-only token of the owner cannot change who has access
	roTok, _ := s.MintToken(editorA, "read")
	s.mustStatus(t, "read token reads access", s.Do("GET", acc+"/access", roTok, nil), 200)
	s.mustStatus(t, "read token shares", s.Do("PUT", acc+"/grants", roTok, map[string]any{"kind": "everyone", "level": "read"}), 403)
	if r := s.Do("PUT", acc+"/grants", roTok, map[string]any{"kind": "everyone", "level": "read"}); r.Code() != "insufficient_scope" {
		t.Errorf("read token: %s", r.Raw)
	}
	s.mustStatus(t, "read token writes the document", s.Do("PUT", doc, roTok, map[string]any{"value": map[string]any{"x": 1}}), 403)

	// 5. everyone: view by the owner's choice, never delete or share, edit by the owner's choice while the policy allows it
	s.mustStatus(t, "everyone cannot manage", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "manage"}), 403)
	s.mustStatus(t, "everyone can view", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "read"}), 200)
	s.mustStatus(t, "admin reads as everyone", s.Do("GET", shared, adminA, nil), 200)
	s.mustStatus(t, "admin cannot edit through everyone-read", s.Do("PUT", shared, adminA, map[string]any{"value": map[string]any{"x": 1}}), 403)
	s.mustStatus(t, "everyone can edit (owner's choice)", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "write"}), 200)
	s.mustStatus(t, "another person edits", s.Do("PUT", shared, adminA, map[string]any{"value": map[string]any{"id": "shared1", "name": "edited"}}), 200)
	s.mustStatus(t, "a viewer cannot edit even when everyone may (credential ceiling)", s.Do("PUT", shared, viewerA, map[string]any{"value": map[string]any{"x": 1}}), 403)
	// the administrator forbids it: nothing new, and what exists stops counting beyond view
	s.mustStatus(t, "admin forbids everyone-can-edit", s.Do("PATCH", "/v1/config", adminA, map[string]any{"set": map[string]any{"sharing.everyone_write": false}}), 200)
	if r := s.Do("GET", acc+"/access", editorA, nil); !strings.Contains(string(r.Raw), `"everyoneWrite":false`) {
		t.Errorf("policy not reported: %s", r.Raw)
	}
	r = s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "write"})
	if r.Status != 403 || r.Code() != "everyone_edit_not_allowed" {
		t.Errorf("policy ignored: %d %s", r.Status, r.Raw)
	}
	// R50-06: a business preference, not a one way door: the admin may allow it again
	s.mustStatus(t, "admin allows everyone-can-edit again", s.Do("PATCH", "/v1/config", adminA, map[string]any{"set": map[string]any{"sharing.everyone_write": true}}), 200)
	s.mustStatus(t, "and forbids it once more", s.Do("PATCH", "/v1/config", adminA, map[string]any{"set": map[string]any{"sharing.everyone_write": false}}), 200)
	s.mustStatus(t, "an existing edit-for-everyone no longer lets a stranger write", s.Do("PUT", shared, adminA, map[string]any{"value": map[string]any{"x": 2}}), 403)
	s.mustStatus(t, "it still reads", s.Do("GET", shared, adminA, nil), 200)
	s.mustStatus(t, "the owner still edits", s.Do("PUT", doc, editorA, map[string]any{"value": map[string]any{"id": "shared1", "name": "owner edit"}}), 200)

	// 6. revoke at once, idempotent
	s.mustStatus(t, "revoke everyone", s.Do("DELETE", acc+"/grants?kind=everyone", editorA, nil), 200)
	s.mustStatus(t, "revoke again", s.Do("DELETE", acc+"/grants?kind=everyone", editorA, nil), 200)
	s.mustStatus(t, "admin lost it", s.Do("GET", shared, adminA, nil), 404)
	s.mustStatus(t, "revoke the group", s.Do("DELETE", acc+"/grants?kind=group&principal=viewer", editorA, nil), 200)
	s.mustStatus(t, "group member lost it", s.Do("GET", shared, viewerA, nil), 404)
	s.mustStatus(t, "revoke needs a principal", s.Do("DELETE", acc+"/grants?kind=user", editorA, nil), 422)

	// 7. the grant changes are in the audit log
	au := s.Do("GET", "/v1/audit?action=access.grant", adminA, nil)
	if au.Status != 200 || !strings.Contains(string(au.Raw), "access.grant") {
		t.Errorf("grant changes are not audited: %s", tail(string(au.Raw), 300))
	}

	// 8. the owner deletes it; the key is free again for another person, who gets a private one
	s.mustStatus(t, "owner deletes", s.Do("DELETE", doc, editorA, nil), 204)
	s.mustStatus(t, "gone", s.Do("GET", doc, editorA, nil), 404)
	s.mustStatus(t, "tenant b uses the same key", s.Do("PUT", doc, editorB, map[string]any{"value": map[string]any{"id": "shared1", "name": "b"}}), 200)
	s.mustStatus(t, "tenant a's editor does not see it", s.Do("GET", shared, editorA, nil), 404)

	// 9. workspace documents (tenant scope): admin only to create, readable by everyone, as before the access model
	const ws = "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ws1"
	s.mustStatus(t, "editor creates a workspace document", s.Do("PUT", ws, editorA, map[string]any{"value": map[string]any{"id": "ws1"}}), 403)
	s.mustStatus(t, "admin creates a workspace document", s.Do("PUT", ws, adminA, map[string]any{"value": map[string]any{"id": "ws1"}}), 200)
	s.mustStatus(t, "everyone reads it", s.Do("GET", ws, viewerA, nil), 200)
	s.mustStatus(t, "editor cannot edit it", s.Do("PUT", ws, editorA, map[string]any{"value": map[string]any{"id": "ws1", "x": 1}}), 403)
	s.mustStatus(t, "admin edits it", s.Do("PUT", ws, adminA, map[string]any{"value": map[string]any{"id": "ws1", "x": 1}}), 200)
	s.mustStatus(t, "tenant b does not see it", s.Do("GET", ws, adminB, nil), 404)
	s.mustStatus(t, "editor cannot delete it", s.Do("DELETE", ws, editorA, nil), 403)
}

// R50-04: changing who has access is session only. A write-scoped API token of the owner reads the access but can neither add nor
// remove a grant (403 session_required), while the same person in a session can.
func TestSharingNeedsASessionNotAWriteToken(t *testing.T) {
	s := startAuthzServer(t)
	editorA := s.Login("editor", "ta")
	const doc = "/v1/ext-storage/nebula.dashboards/user/dashboards:tok1"
	const acc = "/v1/resources/nebula.dashboards.dashboard/dashboards:tok1"
	s.mustStatus(t, "editor creates", s.Do("PUT", doc, editorA, map[string]any{"value": map[string]any{"id": "tok1"}}), 200)
	wTok, _ := s.MintToken(editorA, "write")
	for name, r := range map[string]authzResp{
		"write token shares with everyone": s.Do("PUT", acc+"/grants", wTok, map[string]any{"kind": "everyone", "level": "read"}),
		"write token dry run":              s.Do("PUT", acc+"/grants?dryRun=true", wTok, map[string]any{"kind": "everyone", "level": "read"}),
		"write token revokes":              s.Do("DELETE", acc+"/grants?kind=everyone", wTok, nil),
	} {
		if r.Status != 403 || r.Code() != "session_required" {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	s.mustStatus(t, "still private", s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:tok1", s.Login("viewer", "ta"), nil), 404)
	s.mustStatus(t, "the session shares", s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "read"}), 200)
}
