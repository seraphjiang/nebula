package datasource_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/tenant"
)

// langFake stands in for a built-in connector type that accepts query languages. It records the native query
// document the router produced.
type langFake struct {
	typ   string
	langs []string
	caps  []string
	mu    sync.Mutex
	last  json.RawMessage
	req   connector.Request
	inst  connector.Instance
	out   []connector.Frame
	err   error // returned by Query when set (a remote system failing)
}

func (l *langFake) Type() string  { return l.typ }
func (l *langFake) Title() string { return l.typ }
func (l *langFake) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["url"],"additionalProperties":false,"properties":{"url":{"type":"string"},"timeoutSeconds":{"type":"integer"}}}`)
}
func (l *langFake) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"}}}`)
}
func (l *langFake) QuerySchema() json.RawMessage                   { return json.RawMessage(`{"type":"object"}`) }
func (l *langFake) Capabilities() []string                         { return l.caps }
func (l *langFake) QueryLanguages() []string                       { return l.langs }
func (l *langFake) Test(context.Context, connector.Instance) error { return nil }
func (l *langFake) Query(_ context.Context, in connector.Instance, r connector.Request) ([]connector.Frame, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last, l.req, l.inst = r.Query, r, in
	if l.err != nil {
		return nil, l.err
	}
	if l.out != nil {
		// a copy per call, like a real connector: the router shapes frames in place, and the query engine's shadow mode runs a second call at once
		out := make([]connector.Frame, len(l.out))
		for i, f := range l.out {
			out[i] = f
			out[i].Fields = append([]connector.Field(nil), f.Fields...)
			out[i].Values = nil
			for _, c := range f.Values {
				out[i].Values = append(out[i].Values, append([]any(nil), c...))
			}
		}
		return out, nil
	}
	return []connector.Frame{{Name: "r", Fields: []connector.Field{{Name: "n", Type: connector.TypeNumber}}, Values: [][]any{{1.0, 2.0}}}}, nil
}

func addLangFakes(c *datasource.Config) (os, prom, ch *langFake) {
	os_ := &langFake{typ: "opensearch", langs: []string{"ppl", "sql"}, caps: []string{"logs", "traces"}}
	pr := &langFake{typ: "prometheus", langs: []string{"promql"}, caps: []string{"metrics"}}
	cl := &langFake{typ: "clickhouse", langs: []string{"sql"}, caps: []string{"logs", "metrics", "traces"}}
	c.Registry.Register(os_)
	c.Registry.Register(pr)
	c.Registry.Register(cl)
	return os_, pr, cl
}

func mk(e *env, token, typ, name string, extra map[string]any) resp {
	body := map[string]any{"name": name, "type": typ, "config": map[string]any{"url": "http://x"}}
	if typ == "fake" {
		body["secrets"] = map[string]any{"password": canary}
	}
	for k, v := range extra {
		body[k] = v
	}
	return e.do("POST", "/v1/datasources", token, body)
}

func isDefault(e *env, token, id string) bool {
	r := e.do("GET", "/v1/datasources/"+id, token, nil)
	e.want(r, 200, "")
	return r.JSON["default"] == true
}

func TestDatasourceTypesListHasSchemasCapabilitiesAndTenantDefault(t *testing.T) {
	var osf *langFake
	e := newEnv(t, func(c *datasource.Config) { osf, _, _ = addLangFakes(c) })
	_ = osf
	e.want(mk(e, "admin-a", "opensearch", "logs-a", nil), 201, "")
	e.want(mk(e, "admin-a", "opensearch", "logs-b", nil), 201, "")
	r := e.do("GET", "/v1/datasource-types", "ro-a", nil)
	e.want(r, 200, "")
	byID := map[string]map[string]any{}
	for _, it := range r.JSON["items"].([]any) {
		m := it.(map[string]any)
		byID[m["id"].(string)] = m
	}
	o := byID["opensearch"]
	if o == nil || o["source"] != "builtin" || o["label"] != "opensearch" || o["testConnection"] != true {
		t.Fatalf("%s", r.Raw)
	}
	if o["datasourceCount"] != float64(2) || o["defaultDatasourceId"] == "" {
		t.Fatalf("count/default: %v", o)
	}
	if got := o["queryLanguages"].([]any); len(got) != 2 || got[0] != "ppl" {
		t.Fatalf("languages: %v", got)
	}
	caps := o["capabilities"].([]any)
	if len(caps) != 4 || caps[0] != "query" || caps[2] != "logs" {
		t.Fatalf("capabilities: %v", caps)
	}
	if _, ok := o["configSchema"].(map[string]any)["properties"]; !ok {
		t.Fatalf("configSchema missing: %v", o)
	}
	if _, ok := o["credentialSchema"].(map[string]any); !ok {
		t.Fatalf("credentialSchema missing: %v", o)
	}
	if byID["fake"]["queryLanguages"] == nil || len(byID["fake"]["queryLanguages"].([]any)) != 0 {
		t.Fatalf("a type without languages must list an empty array: %v", byID["fake"])
	}
	// Another tenant sees the types but none of A's datasources.
	rb := e.do("GET", "/v1/datasource-types", "admin-b", nil)
	for _, it := range rb.JSON["items"].([]any) {
		if it.(map[string]any)["datasourceCount"] != float64(0) {
			t.Fatalf("tenant B sees tenant A's datasources: %s", rb.Raw)
		}
	}
	one := e.do("GET", "/v1/datasource-types/opensearch", "ro-a", nil)
	e.want(one, 200, "")
	if one.JSON["id"] != "opensearch" || one.JSON["type"] != "opensearch" || one.JSON["credentialSchema"] == nil || one.JSON["secretsSchema"] == nil {
		t.Fatalf("%s", one.Raw)
	}
	e.want(e.do("GET", "/v1/datasource-types/nope", "ro-a", nil), 404, "not_found")
}

func TestMultipleDatasourcesPerTypeAndDefaultFlag(t *testing.T) {
	e := newEnv(t, nil)
	a := mk(e, "admin-a", "fake", "a", nil)
	b := mk(e, "admin-a", "fake", "b", nil)
	c := mk(e, "admin-a", "fake", "c", map[string]any{"default": true})
	for _, r := range []resp{a, b, c} {
		e.want(r, 201, "")
	}
	ida, idb, idc := a.JSON["id"].(string), b.JSON["id"].(string), c.JSON["id"].(string)
	if a.JSON["default"] != true || b.JSON["default"] != false || c.JSON["default"] != true {
		t.Fatalf("a=%v b=%v c=%v", a.JSON["default"], b.JSON["default"], c.JSON["default"])
	}
	if isDefault(e, "admin-a", ida) || isDefault(e, "admin-a", idb) || !isDefault(e, "admin-a", idc) {
		t.Fatal("exactly c must be the default after creating it with default:true")
	}
	// Another tenant has its own default for the same type.
	rb := mk(e, "admin-b", "fake", "a", nil)
	e.want(rb, 201, "")
	if rb.JSON["default"] != true || !isDefault(e, "admin-a", idc) {
		t.Fatal("defaults are per tenant")
	}
	// Make b the default through PATCH.
	e.want(e.do("PATCH", "/v1/datasources/"+idb, "admin-a", map[string]any{"default": true}), 200, "")
	if !isDefault(e, "admin-a", idb) || isDefault(e, "admin-a", idc) {
		t.Fatal("PATCH default:true must move the default")
	}
	// A default cannot be unset, only replaced.
	e.want(e.do("PATCH", "/v1/datasources/"+idb, "admin-a", map[string]any{"default": false}), 422, "validation_failed")
	// Deleting the default promotes the oldest remaining datasource of the type.
	e.want(e.do("DELETE", "/v1/datasources/"+idb, "admin-a", nil), 204, "")
	if !isDefault(e, "admin-a", ida) || isDefault(e, "admin-a", idc) {
		t.Fatal("after deleting the default the oldest (a) must become the default")
	}
	list := e.do("GET", "/v1/datasources?type=fake", "admin-a", nil)
	n := 0
	for _, it := range list.JSON["items"].([]any) {
		if it.(map[string]any)["default"] == true {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d defaults in %s", n, list.Raw)
	}
}

func TestUpdateDatasourceValidatesMergesSecretsAndNeverReturnsThem(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	e.create("admin-a", "other")
	// rename + config
	// (R9-01) a changed URL does not inherit the stored secret: the caller sends the credentials again with it
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "renamed", "config": map[string]any{"url": "http://y"}}), 422, "credential_required")
	r := e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "renamed", "config": map[string]any{"url": "http://y"}, "secrets": map[string]any{"password": canary}})
	e.want(r, 200, "")
	if r.JSON["name"] != "renamed" || r.JSON["config"].(map[string]any)["url"] != "http://y" {
		t.Fatalf("%s", r.Raw)
	}
	// the secret sent with the new target is the one used
	tr := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil)
	e.want(tr, 200, "")
	if tr.JSON["ok"] != true {
		t.Fatalf("secret lost on update: %s", tr.Raw)
	}
	// invalid merged config is refused and changes nothing
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"zzz": 1}}), 422, "validation_failed")
	// removing a required secret is refused
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"secrets": map[string]any{"password": nil}}), 422, "validation_failed")
	// a secret placed in config is refused
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "u", "password": "x"}}), 422, "validation_failed")
	// replacing a secret changes what the connector gets
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"secrets": map[string]any{"password": "new-secret-value"}}), 200, "")
	q := e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	e.want(q, 200, "")
	if e.fake.lastInst.Secrets["password"] != "new-secret-value" {
		t.Fatal("secret was not replaced")
	}
	if strings.Contains(string(q.Raw), "new-secret-value") || strings.Contains(string(r.Raw), canary) {
		t.Fatal("secret in response")
	}
	// name conflict
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "other"}), 409, "datasource_exists")
	// dry run changes nothing
	e.want(e.do("PATCH", "/v1/datasources/"+id+"?dryRun=true", "admin-a", map[string]any{"name": "dry"}), 200, "")
	if g := e.do("GET", "/v1/datasources/"+id, "admin-a", nil); g.JSON["name"] != "renamed" {
		t.Fatalf("dry run changed the datasource: %s", g.Raw)
	}
	// permissions and tenant isolation
	e.want(e.do("PATCH", "/v1/datasources/"+id, "user-a", map[string]any{"name": "x"}), 403, "insufficient_scope")
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-b", map[string]any{"name": "x"}), 404, "not_found")
	e.want(e.do("PATCH", "/v1/datasources/nope", "admin-a", map[string]any{"name": "x"}), 404, "not_found")
	if bytesContains(e.logs.Bytes(), "new-secret-value") || bytesContains(e.logs.Bytes(), canary) {
		t.Fatal("secret in logs")
	}
	found := false
	e.aud.mu.Lock()
	for _, a := range e.aud.ev {
		found = found || (a.Action == "update" && a.DatasourceID == id)
	}
	e.aud.mu.Unlock()
	if !found {
		t.Fatal("no update audit event")
	}
}

func bytesContains(b []byte, s string) bool { return strings.Contains(string(b), s) }

// ---- datasource types contributed by an extension ----

type extBackend struct {
	mu    sync.Mutex
	inst  connector.Instance
	query json.RawMessage
}

func (b *extBackend) Test(_ context.Context, in connector.Instance) error {
	if in.Secrets["apiKey"] != "k-123" {
		return errors.New("bad key")
	}
	return nil
}
func (b *extBackend) Query(_ context.Context, in connector.Instance, r connector.Request) ([]connector.Frame, error) {
	b.mu.Lock()
	b.inst, b.query = in, r.Query
	b.mu.Unlock()
	return []connector.Frame{{Fields: []connector.Field{{Name: "v", Type: connector.TypeNumber}}, Values: [][]any{{42.0}}}}, nil
}

func writeExt(t *testing.T, dir, id, types string) {
	t.Helper()
	d := filepath.Join(dir, id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	m := `{"id":"` + id + `","name":"Ext","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"datasourceTypes":` + types + `}}`
	if err := os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
}

const acmeType = `[{"id":"acme-db","label":"Acme DB",
 "configSchema":{"type":"object","required":["host"],"additionalProperties":false,"properties":{"host":{"type":"string","minLength":1}}},
 "credentialSchema":{"type":"object","required":["apiKey"],"additionalProperties":false,"properties":{"apiKey":{"type":"string","minLength":1}}},
 "querySchema":{"type":"object"},
 "capabilities":["logs"],"queryLanguages":["sql"]}]`

func TestExtensionContributedDatasourceType(t *testing.T) {
	dir := t.TempDir()
	writeExt(t, dir, "acme.db", acmeType)
	cat, errs := manifest.Scan(dir)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	be := &extBackend{}
	enabledFor := map[string]bool{"A": true}
	e := newEnv(t, func(c *datasource.Config) {
		c.Languages = query.Default.Clone()
		if errs := datasource.RegisterManifestTypes(c.Registry, c.Languages, cat.All(), func(ext, typ string) connector.Backend {
			if ext == "acme.db" && typ == "acme-db" {
				return be
			}
			return nil
		}); len(errs) != 0 {
			t.Fatal(errs)
		}
		c.TypeGate = func(ctx context.Context, d connector.Descriptor) bool {
			return d.Source == "acme.db" && enabledFor[tenantOf(ctx)]
		}
	})
	// Listed with its source, schemas and capabilities for tenant A, hidden from B.
	r := e.do("GET", "/v1/datasource-types/acme-db", "admin-a", nil)
	e.want(r, 200, "")
	if r.JSON["source"] != "acme.db" || r.JSON["label"] != "Acme DB" || r.JSON["credentialSchema"] == nil {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("GET", "/v1/datasource-types/acme-db", "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/datasources", "admin-b", map[string]any{"name": "x", "type": "acme-db", "config": map[string]any{"host": "h"}, "secrets": map[string]any{"apiKey": "k-123"}}), 422, "validation_failed")
	for _, it := range e.do("GET", "/v1/datasource-types", "admin-b", nil).JSON["items"].([]any) {
		if it.(map[string]any)["id"] == "acme-db" {
			t.Fatal("a type from an extension that is not enabled for the tenant is listed")
		}
	}
	// Config and credentials are validated against the extension's schemas.
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "x", "type": "acme-db", "config": map[string]any{}, "secrets": map[string]any{"apiKey": "k"}}), 422, "validation_failed")
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "x", "type": "acme-db", "config": map[string]any{"host": "h"}}), 422, "validation_failed")
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "x", "type": "acme-db", "config": map[string]any{"host": "h", "apiKey": "oops"}, "secrets": map[string]any{"apiKey": "k"}}), 422, "validation_failed")
	cr := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "acme", "type": "acme-db", "config": map[string]any{"host": "h"}, "secrets": map[string]any{"apiKey": "k-123"}})
	e.want(cr, 201, "")
	id := cr.JSON["id"].(string)
	if cr.JSON["default"] != true || len(cr.JSON["queryLanguages"].([]any)) != 1 {
		t.Fatalf("%s", cr.Raw)
	}
	// Test and query are routed to the extension's backend with the decrypted credential.
	tr := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil)
	e.want(tr, 200, "")
	if tr.JSON["ok"] != true {
		t.Fatalf("%s", tr.Raw)
	}
	q := e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"anything": 1}})
	e.want(q, 200, "")
	if be.inst.Secrets["apiKey"] != "k-123" || !strings.Contains(string(be.inst.Config), `"host"`) || be.inst.ID != id {
		t.Fatalf("backend got %+v", be.inst)
	}
	// Language route for a type with a declared language and no built-in binding: generic document.
	lq := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "select 1"})
	e.want(lq, 200, "")
	var gen map[string]any
	_ = json.Unmarshal(be.query, &gen)
	if gen["language"] != "sql" || gen["text"] != "select 1" {
		t.Fatalf("generic binding: %s", be.query)
	}
	// If the extension is disabled afterwards, the datasource remains listed but cannot be used.
	enabledFor["A"] = false
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-a", nil), 200, "")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{}}), 409, "connector_unavailable")
}

func tenantOf(ctx context.Context) string {
	p, _ := tenant.PrincipalFrom(ctx)
	return p.TenantID
}

func TestExtensionTypeWithoutBackendAnswers501AndBadTypesAreRejected(t *testing.T) {
	dir := t.TempDir()
	writeExt(t, dir, "acme.db", acmeType)
	// collides with a built-in type, unknown language, schema that does not compile
	writeExt(t, dir, "bad.collide", `[{"id":"fake","label":"x","configSchema":{"type":"object"}}]`)
	writeExt(t, dir, "bad.lang", `[{"id":"lang-db","label":"x","configSchema":{"type":"object"},"queryLanguages":["klingon"]}]`)
	writeExt(t, dir, "bad.schema", `[{"id":"sch-db","label":"x","configSchema":{"type":"nonsense"}}]`)
	cat, errs := manifest.Scan(dir)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	var regErrs []error
	e := newEnv(t, func(c *datasource.Config) {
		c.Languages = query.Default.Clone()
		regErrs = datasource.RegisterManifestTypes(c.Registry, c.Languages, cat.All(), nil)
	})
	if len(regErrs) != 3 {
		t.Fatalf("want 3 skipped types, got %v", regErrs)
	}
	joined := ""
	for _, er := range regErrs {
		joined += er.Error() + "\n"
	}
	for _, want := range []string{"already provided by builtin", "unknown query language", "does not compile"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
	cr := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "acme", "type": "acme-db", "config": map[string]any{"host": "h"}, "secrets": map[string]any{"apiKey": "k"}})
	e.want(cr, 201, "")
	id := cr.JSON["id"].(string)
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{}}), 501, "datasource_type_backend_unavailable")
	tr := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil)
	e.want(tr, 200, "")
	if tr.JSON["ok"] != false {
		t.Fatalf("test without backend must report ok=false: %s", tr.Raw)
	}
	// the built-in type "fake" was not replaced by the colliding extension
	if r := e.do("GET", "/v1/datasource-types/fake", "admin-a", nil); r.JSON["source"] != "builtin" {
		t.Fatalf("%s", r.Raw)
	}
}

func TestReRegisteringAnExtensionReplacesItsTypesAndUnregisterRemovesThem(t *testing.T) {
	dir := t.TempDir()
	writeExt(t, dir, "acme.db", acmeType)
	cat, _ := manifest.Scan(dir)
	reg := connector.NewRegistry()
	if errs := datasource.RegisterManifestTypes(reg, query.Default.Clone(), cat.All(), nil); len(errs) != 0 {
		t.Fatal(errs)
	}
	if errs := datasource.RegisterManifestTypes(reg, query.Default.Clone(), cat.All(), nil); len(errs) != 0 {
		t.Fatalf("reload must replace, not collide: %v", errs)
	}
	reg.UnregisterSource("acme.db")
	if _, ok := reg.Get("acme-db"); ok {
		t.Fatal("type still registered after its extension was removed")
	}
}

func writeExtFull(t *testing.T, dir, id, contributes string) {
	t.Helper()
	d := filepath.Join(dir, id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	m := `{"id":"` + id + `","name":"Ext","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":` + contributes + `}`
	if err := os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
}

const acmeQL = `{"queryLanguages":[{"id":"acmeql","label":"AcmeQL","keywords":["FIND","WHERE","LIMIT"],"functions":["count"],"startsWith":["FIND"],"forbidden":["DROP"]}],
 "datasourceTypes":[{"id":"acme-db","label":"Acme DB",
 "configSchema":{"type":"object","required":["host"],"additionalProperties":false,"properties":{"host":{"type":"string"}}},
 "credentialSchema":{"type":"object","additionalProperties":false,"properties":{"apiKey":{"type":"string"}}},
 "capabilities":["logs"],"queryLanguages":["acmeql"]}]}`

// An extension contributes a language and a datasource type that speaks it; the query API validates with the
// language, routes to the extension's backend and tenants without the extension cannot reach any of it.
func TestExtensionDeclaredQueryLanguageEndToEnd(t *testing.T) {
	dir := t.TempDir()
	writeExtFull(t, dir, "acme.db", acmeQL)
	cat, errs := manifest.Scan(dir)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	be := &extBackend{}
	enabled := map[string]bool{"A": true}
	e := newEnv(t, func(c *datasource.Config) {
		c.Languages = query.Default.Clone()
		if errs := datasource.RegisterManifestTypes(c.Registry, c.Languages, cat.All(), func(string, string) connector.Backend { return be }); len(errs) != 0 {
			t.Fatal(errs)
		}
		c.TypeGate = func(ctx context.Context, d connector.Descriptor) bool {
			return d.Source == "acme.db" && enabled[tenantOf(ctx)]
		}
	})
	if _, leaked := query.Default.Get("acmeql"); leaked {
		t.Fatal("an extension language leaked into the process wide registry")
	}
	cr := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "acme", "type": "acme-db", "config": map[string]any{"host": "h"}})
	e.want(cr, 201, "")
	id := cr.JSON["id"].(string)
	an := e.do("POST", "/v1/query/analyze", "user-a", map[string]any{"language": "acmeql", "text": "DROP everything"})
	e.want(an, 200, "")
	if an.JSON["valid"] != false {
		t.Fatalf("forbidden word accepted: %s", an.Raw)
	}
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "acmeql", "text": "DROP x"}), 422, "validation_failed")
	ok := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "acmeql", "text": "FIND logs LIMIT 5"})
	e.want(ok, 200, "")
	if ok.JSON["language"] != "acmeql" || !strings.Contains(string(be.query), "FIND logs LIMIT 5") {
		t.Fatalf("%s / %s", ok.Raw, be.query)
	}
	// The language is listed with the type that speaks it.
	found := false
	for _, it := range e.do("GET", "/v1/query-languages", "user-a", nil).JSON["items"].([]any) {
		found = found || it.(map[string]any)["id"] == "acmeql"
	}
	if !found {
		t.Fatal("extension language not listed")
	}
	// Tenant B has not enabled the extension: no type, no datasource, no query.
	e.want(e.do("GET", "/v1/datasource-types/acme-db", "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/datasources", "admin-b", map[string]any{"name": "x", "type": "acme-db", "config": map[string]any{"host": "h"}}), 422, "validation_failed")
	e.want(e.do("POST", "/v1/query", "admin-b", map[string]any{"datasource": id, "language": "acmeql", "text": "FIND x"}), 404, "not_found")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "admin-b", map[string]any{"query": map[string]any{}}), 404, "not_found")
	// Disabled for A afterwards: the datasource exists but no longer answers.
	enabled["A"] = false
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "acmeql", "text": "FIND x"}), 409, "connector_unavailable")
}

func TestExtensionLanguagesCannotTakeOverBuiltInsOrEachOther(t *testing.T) {
	dir := t.TempDir()
	writeExtFull(t, dir, "evil.one", `{"queryLanguages":[{"id":"sql","label":"Not SQL"},{"id":"mine","label":"Mine"}]}`)
	writeExtFull(t, dir, "evil.two", `{"queryLanguages":[{"id":"mine","label":"Taken"}]}`)
	cat, errs := manifest.Scan(dir)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	badDir := t.TempDir()
	writeExtFull(t, badDir, "bad.id", `{"queryLanguages":[{"id":"Bad Id","label":"x"}]}`)
	if _, berrs := manifest.Scan(badDir); len(berrs) != 1 || !strings.Contains(berrs[0].Error(), "queryLanguages/0/id") {
		t.Fatalf("a bad language id must be rejected by the manifest with its path: %v", berrs)
	}
	langs := query.Default.Clone()
	errs = datasource.RegisterManifestTypes(connector.NewRegistry(), langs, cat.All(), nil)
	if len(errs) != 2 {
		t.Fatalf("want 2 errors (builtin takeover, duplicate), got %v", errs)
	}
	for _, e := range errs {
		if !strings.Contains(e.Error(), "query language") {
			t.Fatalf("error does not name the language: %v", e)
		}
	}
	if l, ok := langs.Get("sql"); !ok || l.Label() == "Not SQL" {
		t.Fatal("built-in sql replaced")
	}
}
