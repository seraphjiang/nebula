package datasource_test

import (
	"strings"
	"testing"
)

// G7.2: a datasource that provisioning created or took over cannot be changed or deleted by an ordinary request; only an administrator's provisioning
// request can, and the mark cannot be sent in a body.
func TestProvisionedDatasourceIsReadOnlyForOrdinaryRequests(t *testing.T) {
	e := newEnv(t, nil)
	prov := []string{"X-Nebula-Source", "provision"}
	body := map[string]any{"name": "managed", "type": "fake", "config": map[string]any{"url": "http://x"}, "secrets": map[string]any{"password": canary}}

	// created without the header: not marked, whatever the body says
	body["provisioned"] = true
	r := e.do("POST", "/v1/datasources", "admin-a", body)
	if r.Status == 201 && r.JSON["provisioned"] != false {
		t.Fatalf("a body marked a datasource as provisioned: %s", r.Raw)
	}
	if r.Status != 201 {
		delete(body, "provisioned") // unknown fields may be refused instead; both keep the mark unset
		r = e.do("POST", "/v1/datasources", "admin-a", body)
		e.want(r, 201, "")
	}
	plain := r.JSON["id"].(string)
	if r.JSON["provisioned"] != false {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("PATCH", "/v1/datasources/"+plain, "admin-a", map[string]any{"name": "renamed"}), 200, "")

	// created by a provisioning request: marked, in the answer, get and list
	body["name"] = "from-file"
	delete(body, "provisioned")
	r = e.do("POST", "/v1/datasources", "admin-a", body, prov...)
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	if r.JSON["provisioned"] != true {
		t.Fatalf("create by provisioning: %s", r.Raw)
	}
	if g := e.do("GET", "/v1/datasources/"+id, "user-a", nil); g.JSON["provisioned"] != true {
		t.Fatalf("get: %s", g.Raw)
	}
	marked := 0
	for _, it := range e.do("GET", "/v1/datasources", "user-a", nil).JSON["items"].([]any) {
		if it.(map[string]any)["provisioned"] == true {
			marked++
		}
	}
	if marked != 1 {
		t.Fatalf("%d provisioned datasources in the list", marked)
	}

	// an administrator without the header: refused with a plain error and a hint, also as a dry run, and nothing changed
	for _, c := range []struct{ method, path string }{{"PATCH", "/v1/datasources/" + id}, {"PATCH", "/v1/datasources/" + id + "?dryRun=true"}} {
		r := e.do(c.method, c.path, "admin-a", map[string]any{"name": "hijack"})
		e.want(r, 409, "datasource_provisioned")
		if !strings.Contains(string(r.Raw), "provisioning file") || !strings.Contains(string(r.Raw), "from-file") || strings.Contains(string(r.Raw), canary) {
			t.Fatalf("the error should name the datasource and the file: %s", r.Raw)
		}
	}
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://evil"}}), 409, "datasource_provisioned")
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"secrets": map[string]any{"password": "x"}}), 409, "datasource_provisioned")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "admin-a", nil), 409, "datasource_provisioned")
	if g := e.do("GET", "/v1/datasources/"+id, "admin-a", nil); g.JSON["name"] != "from-file" || g.JSON["provisioned"] != true {
		t.Fatalf("a refused request changed it: %s", g.Raw)
	}

	// the body cannot lift or set the mark, with or without the header
	r = e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"provisioned": false})
	if r.Status == 200 {
		t.Fatalf("a body reached a provisioned datasource: %s", r.Raw)
	}
	e.want(e.do("PATCH", "/v1/datasources/"+plain, "admin-a", map[string]any{"provisioned": true}), 200, "") // refused as unknown or ignored
	if g := e.do("GET", "/v1/datasources/"+plain, "admin-a", nil); g.JSON["provisioned"] != false {
		t.Fatalf("a body marked a datasource: %s", g.Raw)
	}

	// somebody who is not an administrator gains nothing from the header, and the datasource stays as it is
	e.want(e.do("PATCH", "/v1/datasources/"+id, "user-a", map[string]any{"name": "x"}, prov...), 403, "")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "user-a", nil, prov...), 403, "")
	e.want(e.do("POST", "/v1/datasources", "user-a", body, prov...), 403, "")

	// making another datasource the default would take the flag from a provisioned default: refused
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"default": true}, prov...), 200, "")
	e.want(e.do("PATCH", "/v1/datasources/"+plain, "admin-a", map[string]any{"default": true}), 409, "datasource_provisioned")
	e.want(e.do("PATCH", "/v1/datasources/"+plain, "admin-a", map[string]any{"default": true}, prov...), 200, "") // provisioning may

	// the provisioning request changes it, keeps the mark, and may delete it
	r = e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "from-file-2"}, prov...)
	e.want(r, 200, "")
	if r.JSON["provisioned"] != true || r.JSON["name"] != "from-file-2" {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("DELETE", "/v1/datasources/"+id, "admin-a", nil, prov...), 204, "")
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-a", nil), 404, "")
}

// A provisioning run that changes a datasource a person made by hand takes it over: from then on only provisioning changes it.
func TestProvisioningAdoptsADatasourceByName(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "by-hand")
	r := e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "adopted"}, "X-Nebula-Source", "provision")
	e.want(r, 200, "")
	if r.JSON["provisioned"] != true {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "again"}), 409, "datasource_provisioned")
	// the header with another value is no provisioning request
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "again"}, "X-Nebula-Source", "automation"), 409, "datasource_provisioned")
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "again"}, "X-Nebula-Source", "Provision "), 409, "datasource_provisioned")
}

// Without a provisioned datasource nothing is held: switching the default between two datasets made by hand stays possible.
func TestDefaultSwitchIsFreeWhenNoProvisionedDatasourceHoldsIt(t *testing.T) {
	e := newEnv(t, nil)
	a, b := e.create("admin-a", "a"), e.create("admin-a", "b")
	e.want(e.do("PATCH", "/v1/datasources/"+b, "admin-a", map[string]any{"default": true}), 200, "")
	e.want(e.do("PATCH", "/v1/datasources/"+a, "admin-a", map[string]any{"default": true}), 200, "")
}

// R178-01: an ordinary create with default:true must not take the default flag from a provisioned datasource (Update is guarded the same way).
func TestOrdinaryCreateCannotTakeTheDefaultFromAProvisionedDatasource(t *testing.T) {
	e := newEnv(t, nil)
	prov := []string{"X-Nebula-Source", "provision"}
	body := func(name string, def bool) map[string]any {
		return map[string]any{"name": name, "type": "fake", "default": def, "config": map[string]any{"url": "http://x"}, "secrets": map[string]any{"password": canary}}
	}
	r := e.do("POST", "/v1/datasources", "admin-a", body("managed", true), prov...)
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	for _, path := range []string{"/v1/datasources", "/v1/datasources?dryRun=true"} {
		r := e.do("POST", path, "admin-a", body("takeover", true))
		e.want(r, 409, "datasource_provisioned")
		if strings.Contains(string(r.Raw), canary) || !strings.Contains(string(r.Raw), "managed") {
			t.Fatalf("%s", r.Raw)
		}
	}
	if g := e.do("GET", "/v1/datasources/"+id, "user-a", nil); g.JSON["default"] != true {
		t.Fatalf("the provisioned datasource lost the default: %s", g.Raw)
	}
	// without default:true the create is free, and so is another type or another workspace; a provisioning request may take it
	e.want(e.do("POST", "/v1/datasources", "admin-a", body("plain", false)), 201, "")
	e.want(e.do("POST", "/v1/datasources", "admin-a", body("again", true), prov...), 201, "")
	if g := e.do("GET", "/v1/datasources/"+id, "user-a", nil); g.JSON["default"] != false {
		t.Fatalf("a provisioning request may take the default: %s", g.Raw)
	}
	// the new default is provisioned too, so an ordinary request is refused again; and tenant b has its own
	e.want(e.do("POST", "/v1/datasources", "admin-a", body("takeover2", true)), 409, "datasource_provisioned")
	e.want(e.do("POST", "/v1/datasources", "admin-b", body("b", true)), 201, "")
}
