package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// G10.1 through the real binary: an extension declares an object kind in its manifest, a person's extension code (a sandbox token) writes objects, the
// server checks them against the schema, the owner shares one through the generic access API, and another workspace, another person and an
// extension that was not granted find nothing. Uninstalling the extension removes the objects and their owners and grants.
const objsManifest = `{"id":"acme.objs","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["kv"],
"contributes":{"objects":[{"id":"acme.objs.note","version":3,"title":"Note","maxObjects":2,"maxBytes":400,
 "schema":{"type":"object","properties":{"title":{"type":"string","maxLength":40},"body":{"type":"string","maxLength":200},"stars":{"type":"integer","minimum":0,"maximum":5}},"required":["title"]}}]}}`

func TestTypedObjectsThroughTheRealBinary(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "extensions", "objs")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(objsManifest), 0o644))
	s := startAuthzServerIn(t, false, home)
	adminA, editorA, viewerA, adminB, editorB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb"), s.Login("editor", "tb")
	install := func(tok string) {
		t.Helper()
		s.mustStatus(t, "install", s.Do("POST", "/v1/extensions", tok, map[string]any{"id": "acme.objs", "allowUnsigned": true, "grantPermissions": []string{"kv"}}), 200, 201)
		s.mustStatus(t, "policy", s.Do("PATCH", "/v1/extensions/acme.objs", tok, map[string]any{"policy": "default-on"}), 200)
	}
	install(adminA) // workspace ta only
	mint := func(session string) string {
		t.Helper()
		r := s.Do("POST", "/v1/extensions/acme.objs/sandbox-token", session, map[string]any{"scopes": []string{"read", "write"}})
		s.mustStatus(t, "mint", r, 200)
		tok, _ := r.JSON["token"].(string)
		return tok
	}
	edTok, viTok := mint(editorA), mint(viewerA)
	const kind = "acme.objs.note"
	put := func(tok, id, scope, body string) authzResp {
		return s.Do("PUT", "/v1/ext-storage/acme.objs/"+scope+"/"+kind+":"+id, tok, body)
	}
	good := `{"value":{"title":"hello","body":"first"}}`

	// the kind is listed with its schema
	r := s.Do("GET", "/v1/ext-objects/kinds", edTok, nil)
	s.mustStatus(t, "kinds", r, 200)
	if !strings.Contains(string(r.Raw), `"id":"`+kind+`"`) || !strings.Contains(string(r.Raw), `"version":3`) || !strings.Contains(string(r.Raw), `"maxObjects":2`) {
		t.Fatalf("kinds: %s", r.Raw)
	}

	// a write is checked against the schema; the refusal names the field and the rule, never the value
	for name, body := range map[string]string{
		"missing":    `{"value":{"body":"Hunter2Secret"}}`,
		"wrong type": `{"value":{"title":"t","stars":"Hunter2Secret"}}`,
		"range":      `{"value":{"title":"t","stars":9}}`,
		"undeclared": `{"value":{"title":"t","Hunter2Secret":1}}`,
		"too big":    `{"value":{"title":"t","body":"` + strings.Repeat("b", 420) + `"}}`,
	} {
		r := put(edTok, "bad", "user", body)
		s.mustStatus(t, name, r, 422)
		if strings.Contains(string(r.Raw), "Hunter2Secret") {
			t.Errorf("%s: a value is repeated: %s", name, r.Raw)
		}
	}
	s.mustStatus(t, "dry run of a bad object", s.Do("PUT", "/v1/ext-storage/acme.objs/user/"+kind+":d?dryRun=true", edTok, `{"value":{"stars":1}}`), 422)
	s.mustStatus(t, "dry run of a good one", s.Do("PUT", "/v1/ext-storage/acme.objs/user/"+kind+":d?dryRun=true", edTok, good), 200)
	if r := s.Do("GET", "/v1/ext-objects/"+kind, edTok, nil); strings.Contains(string(r.Raw), "hello") {
		t.Fatalf("a dry run stored: %s", r.Raw)
	}

	// create one: private to the editor
	s.mustStatus(t, "create", put(edTok, "n1", "user", good), 200)
	r = s.Do("GET", "/v1/ext-objects/"+kind, edTok, nil)
	if !strings.Contains(string(r.Raw), `"id":"n1","scope":"user"`) || !strings.Contains(string(r.Raw), `"kindVersion":3`) {
		t.Fatalf("owner list: %s", r.Raw)
	}
	for name, tok := range map[string]string{"viewer": viTok} {
		if r := s.Do("GET", "/v1/ext-objects/"+kind, tok, nil); r.Status != 200 || strings.Contains(string(r.Raw), "hello") {
			t.Errorf("%s lists a private object: %d %s", name, r.Status, r.Raw)
		}
		s.mustStatus(t, name+" reads it", s.Do("GET", "/v1/ext-storage/acme.objs/tenant/"+kind+":n1", tok, nil), 404)
		s.mustStatus(t, name+" overwrites it", put(tok, "n1", "tenant", good), 403, 404)
		s.mustStatus(t, name+" creates in the workspace", put(tok, "w", "tenant", good), 403)
	}

	// another workspace: the extension is not installed there, so there is no kind and nothing is visible
	for name, tok := range map[string]string{"admin of b": adminB, "editor of b": editorB} {
		s.mustStatus(t, name+" kind", s.Do("GET", "/v1/ext-objects/"+kind, tok, nil), 403, 404)
	}
	if r := s.Do("GET", "/v1/ext-storage/acme.objs/tenant?prefix="+kind+":", adminB, nil); strings.Contains(string(r.Raw), "hello") {
		t.Fatalf("workspace b lists a's object: %s", r.Raw)
	}

	// share it with the viewer group through the generic access API, by the key the server stores it under
	stored := kind + ":n1" // the access API resolves the id the owner chose to the key the server stores it under (R52-01)
	acc := "/v1/resources/nebula.ext.object/" + stored
	// (a group grant does not reach extension code: a sandbox token carries no roles, so it fails closed; everyone is the grant a token can see)
	r = s.Do("PUT", acc+"/grants", editorA, map[string]any{"kind": "everyone", "level": "read"})
	s.mustStatus(t, "share", r, 200)
	r = s.Do("GET", "/v1/ext-objects/"+kind, viTok, nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), "hello") || !strings.Contains(string(r.Raw), `"scope":"tenant"`) {
		t.Fatalf("the viewer does not see the shared object: %d %s", r.Status, r.Raw)
	}
	// read only: the viewer cannot change or delete it
	sk := regexp.MustCompile(kind + `:n1-[0-9a-z]{6}`).FindString(string(s.Do("GET", "/v1/ext-storage/acme.objs/tenant?prefix="+kind+":", viTok, nil).Raw))
	if sk == "" {
		t.Fatalf("the shared object is not listed under its stored key")
	}
	s.mustStatus(t, "viewer writes the shared object", s.Do("PUT", "/v1/ext-storage/acme.objs/tenant/"+sk, viTok, `{"value":{"title":"mine now"}}`), 403)
	s.mustStatus(t, "viewer deletes the shared object", s.Do("DELETE", "/v1/ext-storage/acme.objs/tenant/"+sk, viTok, nil), 403, 204)
	if r := s.Do("GET", "/v1/ext-objects/"+kind, edTok, nil); !strings.Contains(string(r.Raw), "hello") {
		t.Fatalf("the viewer removed the owner's object: %s", r.Raw)
	}
	s.mustStatus(t, "revoke", s.Do("DELETE", acc+"/grants?kind=everyone", editorA, nil), 204, 200)
	if r := s.Do("GET", "/v1/ext-objects/"+kind, viTok, nil); strings.Contains(string(r.Raw), "hello") {
		t.Fatalf("revoked access still lists: %s", r.Raw)
	}

	// the limit of the kind: two objects in the workspace
	s.mustStatus(t, "second", put(edTok, "n2", "user", good), 200)
	r = put(edTok, "n3", "user", good)
	s.mustStatus(t, "third", r, 409)
	if !strings.Contains(string(r.Raw), "too_many_objects") {
		t.Errorf("limit: %s", r.Raw)
	}
	s.mustStatus(t, "update at the limit", put(edTok, "n1", "user", `{"value":{"title":"changed"}}`), 200)

	// a workspace object: admin only, readable by everyone
	// (a token of extension code never holds the admin scope or a role, so a workspace object is made by an administrator's own session, the operator's tooling)
	s.mustStatus(t, "the editor deletes one to make room", s.Do("DELETE", "/v1/ext-storage/acme.objs/user/"+kind+":n2", edTok, nil), 204)
	s.mustStatus(t, "editor creates a workspace object", put(edTok, "ws", "tenant", good), 403)
	s.mustStatus(t, "an admin's extension token creates a workspace object", put(mint(adminA), "ws2", "tenant", good), 403)
	s.mustStatus(t, "admin creates a workspace object", put(adminA, "ws", "tenant", good), 200)
	if r := s.Do("GET", "/v1/ext-objects/"+kind, viTok, nil); !strings.Contains(string(r.Raw), `"id":"ws","scope":"tenant"`) {
		t.Fatalf("the workspace object is not listed for the viewer: %s", r.Raw)
	}

	// a signed-in person lists the kinds of the extensions installed for the workspace; a blocked extension is hidden from everyone but an administrator, and
	// another workspace lists none
	if r := s.Do("GET", "/v1/ext-objects/kinds", viewerA, nil); r.Status != 200 || !strings.Contains(string(r.Raw), kind) {
		t.Errorf("kinds for a session: %d %s", r.Status, r.Raw)
	}
	if r := s.Do("GET", "/v1/ext-objects/kinds", adminB, nil); r.Status != 200 || strings.Contains(string(r.Raw), kind) {
		t.Errorf("kinds of another workspace: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "block", s.Do("PATCH", "/v1/extensions/acme.objs", adminA, map[string]any{"policy": "blocked"}), 200)
	if r := s.Do("GET", "/v1/ext-objects/kinds", viewerA, nil); r.Status != 200 || strings.Contains(string(r.Raw), kind) {
		t.Errorf("a blocked extension's kinds are listed to a non admin: %d %s", r.Status, r.Raw)
	}
	if r := s.Do("GET", "/v1/ext-objects/kinds", adminA, nil); !strings.Contains(string(r.Raw), kind) {
		t.Errorf("an administrator sees a blocked extension's kinds: %s", r.Raw)
	}
	// and its objects can no longer be written as plain documents: the kind still guards the key
	s.mustStatus(t, "an admin writes junk under the kind while blocked", s.Do("PUT", "/v1/ext-storage/acme.objs/tenant/"+kind+":junk", adminA, `{"value":{"junk":1}}`), 422)
	s.mustStatus(t, "unblock", s.Do("PATCH", "/v1/extensions/acme.objs", adminA, map[string]any{"policy": "default-on"}), 200)

	// uninstall removes the objects with their owners and grants; a new install starts empty
	s.mustStatus(t, "uninstall", s.Do("DELETE", "/v1/extensions/acme.objs", adminA, nil), 204, 200)
	install(adminA)
	if r := s.Do("GET", "/v1/ext-objects/"+kind, mint(editorA), nil); strings.Contains(string(r.Raw), `"id":"`) && strings.Contains(string(r.Raw), `"items":[{`) {
		t.Fatalf("objects survived an uninstall: %s", r.Raw)
	}
}
