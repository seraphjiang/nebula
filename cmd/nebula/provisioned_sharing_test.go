package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R180-03: the provisioned mark covers who may see a document as well as its content. The grant operations refuse a provisioned workspace object
// (409 dashboard_provisioned, also as a dry run), a provisioning request may change it, and a provisioning write of the object puts the workspace's
// read access back.
func TestProvisionedObjectSharingIsFixedToo(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "extensions", "objs")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(objsManifest), 0o644))
	s := startAuthzServerIn(t, false, home)
	adminA, editorA := s.Login("admin", "ta"), s.Login("editor", "ta")
	s.mustStatus(t, "install", s.Do("POST", "/v1/extensions", adminA, map[string]any{"id": "acme.objs", "allowUnsigned": true, "grantPermissions": []string{"kv"}}), 200, 201)
	s.mustStatus(t, "policy", s.Do("PATCH", "/v1/extensions/acme.objs", adminA, map[string]any{"policy": "default-on"}), 200)
	const kind = "acme.objs.note"
	key := kind + ":ops"
	path := "/v1/ext-storage/acme.objs/tenant/" + key
	acc := "/v1/resources/nebula.ext.object/" + key
	prov := []string{"X-Nebula-Source", "provision"}
	body := `{"value":{"title":"ops"}}`
	s.mustStatus(t, "provision the object", s.Do("PUT", path, adminA, body, prov...), 200)
	grants := func() string { return string(s.Do("GET", acc+"/access", adminA, nil).Raw) }
	if !strings.Contains(grants(), `"kind":"everyone"`) {
		t.Fatalf("a provisioned object is not shared with the workspace: %s", grants())
	}

	// an ordinary administrator session cannot change the sharing, for a grant, a removal or a dry run
	for _, q := range []string{"", "?dryRun=true"} {
		r := s.Do("DELETE", acc+"/grants?kind=everyone"+strings.Replace(q, "?", "&", 1), adminA, nil)
		if r.Status != 409 || !strings.Contains(string(r.Raw), "dashboard_provisioned") {
			t.Fatalf("remove the workspace grant%s: %d %s", q, r.Status, r.Raw)
		}
		r = s.Do("PUT", acc+"/grants"+q, adminA, map[string]any{"kind": "everyone", "level": "write"})
		if r.Status != 409 || !strings.Contains(string(r.Raw), "dashboard_provisioned") {
			t.Fatalf("widen the workspace grant%s: %d %s", q, r.Status, r.Raw)
		}
	}
	if !strings.Contains(grants(), `"kind":"everyone"`) {
		t.Fatal("the grant went away")
	}
	// someone who may not share learns nothing from the mark: the engine's own answer
	if r := s.Do("DELETE", acc+"/grants?kind=everyone", editorA, nil); r.Status == 409 {
		t.Fatalf("a person without the share right was told about the mark: %s", r.Raw)
	}
	// an object that is not provisioned is untouched by the guard
	s.mustStatus(t, "an ordinary object", s.Do("PUT", "/v1/ext-storage/acme.objs/tenant/"+kind+":plain", adminA, body), 200)
	s.mustStatus(t, "its grant", s.Do("PUT", "/v1/resources/nebula.ext.object/"+kind+":plain/grants", adminA, map[string]any{"kind": "everyone", "level": "read"}), 200)

	// a provisioning request may change it; a run of provisioning puts it back
	s.mustStatus(t, "provisioning removes the grant", s.Do("DELETE", acc+"/grants?kind=everyone", adminA, nil, prov...), 200, 204)
	if strings.Contains(grants(), `"kind":"everyone"`) {
		t.Fatal("the provisioning request did not remove the grant")
	}
	s.mustStatus(t, "provision again", s.Do("PUT", path, adminA, body, prov...), 200)
	if !strings.Contains(grants(), `"kind":"everyone"`) {
		t.Fatalf("provisioning did not put the workspace read access back: %s", grants())
	}
	// an everyone grant of another level is the file's business and stays
	s.mustStatus(t, "provisioning widens", s.Do("PUT", acc+"/grants", adminA, map[string]any{"kind": "everyone", "level": "write"}, prov...), 200)
	s.mustStatus(t, "provision once more", s.Do("PUT", path, adminA, body, prov...), 200)
	if !strings.Contains(grants(), `"level":"write"`) {
		t.Fatalf("a declared level was replaced: %s", grants())
	}
}
