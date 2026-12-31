package extsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

const extID = "acme.demo"

const declJSON = `{"type":"object","properties":{
 "title":   {"type":"string","scope":"tenant","default":"Hello","maxLength":20},
 "limit":   {"type":"integer","scope":"tenant","minimum":1,"maximum":100,"default":10},
 "dense":   {"type":"boolean","scope":"user","default":false},
 "theme":   {"type":"string","scope":"user","enum":["light","dark"]},
 "tags":    {"type":"array","scope":"user","items":{"type":"string"},"maxItems":3},
 "region":  {"type":"string","scope":"datasource","pattern":"^[a-z]{2}-[0-9]$"},
 "quota":   {"type":"integer","scope":"datasource","default":5}
}}`

type guard struct {
	mu      sync.Mutex
	schema  *manifest.SettingsSchema
	granted []string
	loaded  map[string]bool // tenant -> loads
	anyID   bool            // load every id (to test the id check of the service itself)
}

func (g *guard) SettingsFor(ctx context.Context, id string) (*manifest.SettingsSchema, []string, bool) {
	p, _ := tenant.PrincipalFrom(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if (id != extID && !g.anyID) || !g.loaded[p.TenantID] {
		return nil, nil, false
	}
	return g.schema, g.granted, true
}

type rec struct {
	mu sync.Mutex
	es []audit.Entry
}

func (r *rec) Record(_ context.Context, e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func setup(t *testing.T, maxBytes int) (*Service, *rec, *guard) {
	t.Helper()
	sc, err := manifest.ParseSettings(json.RawMessage(declJSON))
	if err != nil {
		t.Fatal(err)
	}
	g := &guard{schema: sc, granted: []string{"settings"}, loaded: map[string]bool{"t1": true, "t2": true}}
	r := &rec{}
	s, err := Open("", Options{Guard: g, Audit: r, MaxBytes: maxBytes})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, r, g
}

func who(tn, user string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, AuthMethod: tenant.AuthSession, Scopes: scopes})
}

func code(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err == nil {
		return ""
	}
	return "other:" + err.Error()
}

func put(s *Service, ctx context.Context, body string) (*Settings, error) {
	return s.Put(ctx, extID, []byte(body), false)
}

func TestDefaultsAreAppliedOnRead(t *testing.T) {
	s, _, _ := setup(t, 0)
	got, err := s.Get(who("t1", "u1", "read"), extID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Values["title"] != "Hello" || fmt.Sprint(got.Values["limit"]) != "10" || got.Values["dense"] != false {
		t.Fatalf("defaults: %v", got.Values)
	}
	if _, has := got.Values["theme"]; has {
		t.Fatal("no default, no value")
	}
	if _, has := got.Values["region"]; has {
		t.Fatal("datasource settings are left out without a datasource")
	}
	if _, has := got.Values["quota"]; has {
		t.Fatal("datasource settings, defaults included, are left out without a datasource")
	}
	if d, _ := s.Get(who("t1", "u1", "read"), extID, "ds1"); fmt.Sprint(d.Values["quota"]) != "5" {
		t.Fatalf("with a datasource the default shows: %v", d.Values)
	}
	if len(got.Set) != 0 || len(got.Schema) != 7 {
		t.Fatalf("set/schema: %v %d", got.Set, len(got.Schema))
	}
	for _, p := range got.Schema {
		if p.Writable != (p.Scope == manifest.ScopeUser) {
			t.Fatalf("a reader may write only user scope settings: %s %v", p.Key, p.Writable)
		}
	}
}

func TestScopesAndWriters(t *testing.T) {
	s, _, _ := setup(t, 0)
	admin, user := who("t1", "adm", "admin"), who("t1", "u1", "read", "write")
	// a person writes their own user scope
	if _, err := put(s, user, `{"values":{"dense":true,"theme":"dark","tags":["a"]}}`); err != nil {
		t.Fatal(err)
	}
	// but not tenant or datasource scope
	for _, b := range []string{`{"values":{"title":"X"}}`, `{"values":{"region":"eu-1"},"datasource":"ds1"}`, `{"values":{"dense":false,"title":"X"}}`} {
		if _, err := put(s, user, b); code(err) != "ext_settings_forbidden" {
			t.Fatalf("%s: %v", b, err)
		}
	}
	if g, _ := s.Get(user, extID, ""); g.Values["dense"] != true || g.Values["title"] != "Hello" {
		t.Fatalf("a refused write changed nothing (all or none): %v", g.Values)
	}
	// an admin writes tenant and datasource scope
	if _, err := put(s, admin, `{"values":{"title":"Welcome","limit":50}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := put(s, admin, `{"values":{"region":"eu-1"},"datasource":"ds1"}`); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Get(user, extID, "ds1")
	if g.Values["title"] != "Welcome" || g.Values["region"] != "eu-1" {
		t.Fatalf("%v", g.Values)
	}
	if g2, _ := s.Get(user, extID, "ds2"); g2.Values["region"] != nil {
		t.Fatal("datasource values are per datasource")
	}
	// cross user: another person sees their own user scope (defaults), never u1's
	g3, _ := s.Get(who("t1", "u2", "read"), extID, "")
	if g3.Values["dense"] != false || g3.Values["theme"] != nil || g3.Values["title"] != "Welcome" {
		t.Fatalf("u2 sees %v", g3.Values)
	}
	// an admin writing user scope writes their own row, not anybody else's
	if _, err := put(s, admin, `{"values":{"theme":"light"}}`); err != nil {
		t.Fatal(err)
	}
	if g4, _ := s.Get(user, extID, ""); g4.Values["theme"] != "dark" {
		t.Fatalf("admin's own write leaked to u1: %v", g4.Values)
	}
	// null resets to the default
	if _, err := put(s, user, `{"values":{"dense":null}}`); err != nil {
		t.Fatal(err)
	}
	if g5, _ := s.Get(user, extID, ""); g5.Values["dense"] != false || len(g5.Set) != 4 {
		t.Fatalf("reset: %v %v", g5.Values, g5.Set)
	}
}

func TestCrossTenantAndNotLoaded(t *testing.T) {
	s, _, g := setup(t, 0)
	if _, err := put(s, who("t1", "adm", "admin"), `{"values":{"title":"T1"}}`); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(who("t2", "adm", "admin"), extID, ""); got.Values["title"] != "Hello" {
		t.Fatalf("tenant t2 saw t1's value: %v", got.Values)
	}
	g.loaded["t2"] = false
	if _, err := s.Get(who("t2", "adm", "admin"), extID, ""); code(err) != "not_found" {
		t.Fatalf("a tenant without the extension: %v", err)
	}
	if _, err := put(s, who("t2", "adm", "admin"), `{"values":{"title":"x"}}`); code(err) != "not_found" {
		t.Fatalf("%v", err)
	}
	g.anyID = true
	for _, id := range []string{"", "x", "../a.b", "Acme.Demo", "acme.demo/../x", "acme.demo\x00"} {
		if _, err := s.Get(who("t1", "u", "read"), id, ""); code(err) != "not_found" {
			t.Fatalf("id %q: %v", id, err)
		}
	}
	if _, err := s.Get(context.Background(), extID, ""); code(err) != "unauthorized" && code(err) == "" {
		t.Fatal("no principal")
	}
}

func TestAnExtensionTouchesOnlyItself(t *testing.T) {
	s, r, g := setup(t, 0)
	u := who("t1", "u1", "read", "write")
	if _, err := s.Get(tenant.WithExtCaller(u, "acme.other"), extID, ""); code(err) != "ext_settings_foreign" {
		t.Fatalf("header caller of another extension: %v", err)
	}
	tok := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", AuthMethod: tenant.AuthExtBound, ExtID: "acme.other", Scopes: []string{"read", "write"}, ExtPerms: []string{"settings"}})
	if _, err := put(s, tok, `{"values":{"dense":true}}`); code(err) != "ext_settings_foreign" {
		t.Fatalf("token of another extension: %v", err)
	}
	own := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", AuthMethod: tenant.AuthExtBound, ExtID: extID, Scopes: []string{"read", "write"}, ExtPerms: []string{"settings"}})
	if _, err := put(s, own, `{"values":{"dense":true}}`); err != nil {
		t.Fatalf("its own user setting: %v", err)
	}
	if _, err := put(s, own, `{"values":{"title":"hijack"}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("an extension-bound token never writes tenant scope: %v", err)
	}
	// even with an admin scope in the token (never minted, but the guard does not rely on that)
	adminTok := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", AuthMethod: tenant.AuthExtBound, ExtID: extID, Scopes: []string{"admin"}})
	if _, err := put(s, adminTok, `{"values":{"title":"hijack"}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("admin scope on an extension token: %v", err)
	}
	pa := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", AuthMethod: tenant.AuthSession, ExtID: extID, Scopes: []string{"admin"}})
	if _, err := put(s, pa, `{"values":{"title":"hijack"}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("a principal that carries an extension id is never an administrator here: %v", err)
	}
	pb := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", AuthMethod: tenant.AuthExtBound, Scopes: []string{"admin"}})
	if _, err := put(s, pb, `{"values":{"title":"hijack"}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("an extension-bound credential is never an administrator here: %v", err)
	}
	g.granted = nil
	if _, err := s.Get(tenant.WithExtCaller(u, extID), extID, ""); code(err) != "ext_settings_permission" {
		t.Fatalf("an extension without the permission: %v", err)
	}
	if _, err := s.Get(u, extID, ""); err != nil {
		t.Fatalf("the shell itself needs no permission: %v", err)
	}
	denied := 0
	for _, e := range r.es {
		if e.Outcome == "denied" {
			denied++
		}
	}
	if denied < 5 {
		t.Fatalf("refusals are audited: %d", denied)
	}
}

func TestServiceIdentityHasNoUserScope(t *testing.T) {
	s, _, _ := setup(t, 0)
	svc := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "svc1", AuthMethod: tenant.AuthService, Scopes: []string{"admin"}})
	if _, err := put(s, svc, `{"values":{"dense":true}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("%v", err)
	}
	if _, err := put(s, svc, `{"values":{"title":"x"}}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("a service identity is no administrator: %v", err)
	}
}

func TestValidationAndHostileBodies(t *testing.T) {
	s, _, _ := setup(t, 0)
	admin := who("t1", "adm", "admin")
	huge := strings.Repeat("a", 100000)
	for name, b := range map[string]string{
		"unknown key":        `{"values":{"nope":1}}`,
		"proto key":          `{"values":{"__proto__":{"x":1}}}`,
		"constructor":        `{"values":{"constructor":{"prototype":{"x":1}}}}`,
		"prototype":          `{"values":{"prototype":1}}`,
		"wrong type":         `{"values":{"limit":"5"}}`,
		"range":              `{"values":{"limit":1000}}`,
		"fraction":           `{"values":{"limit":5.5}}`,
		"enum":               `{"values":{"theme":"purple"}}`,
		"too long":           `{"values":{"title":"` + strings.Repeat("x", 21) + `"}}`,
		"huge value":         `{"values":{"title":"` + huge + `"}}`,
		"pattern":            `{"values":{"region":"EU1"},"datasource":"d"}`,
		"object value":       `{"values":{"title":{"a":1}}}`,
		"array too long":     `{"values":{"tags":["a","b","c","d"]}}`,
		"array of arrays":    `{"values":{"tags":[["a"]]}}`,
		"missing datasource": `{"values":{"region":"eu-1"}}`,
		"bad datasource":     `{"values":{"region":"eu-1"},"datasource":"../x"}`,
		"empty":              `{"values":{}}`,
		"no values":          `{}`,
		"values null":        `{"values":null}`,
		"extra field":        `{"values":{"title":"x"},"admin":true}`,
		"dup key":            `{"values":{"title":"a","title":"b"}}`,
		"dup top":            `{"values":{"title":"a"},"values":{"title":"b"}}`,
		"not json":           `[1]`,
		"secret text":        `{"values":{"title":"AKIAIOSFODNN7EXAMPLE"}}`,
		"password dsn":       `{"values":{"title":"postgres://u:hunter2@h/db"}}`,
		"too many keys":      `{"values":{` + strings.Repeat(`"k":1,`, 40) + `"title":"x"}}`,
	} {
		_, err := put(s, admin, b)
		if c := code(err); c != "validation_failed" && c != "invalid" && !strings.Contains(c, "valid") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if g, _ := s.Get(admin, extID, ""); len(g.Set) != 0 {
		t.Fatalf("nothing was stored: %v", g.Set)
	}
	padded := `{"values":{"title":"x"}` + strings.Repeat(" ", MaxBody) + `}`
	if _, err := put(s, admin, padded); code(err) == "" {
		t.Error("an oversized body was accepted")
	}
	if _, err := put(s, admin, `{"values":{"title":"a\u0000b"}}`); code(err) == "" {
		t.Error("NUL in text was accepted")
	}
	// the stored value is exactly what was validated (numbers keep their form)
	if _, err := put(s, admin, `{"values":{"limit":7}}`); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get(admin, extID, ""); fmt.Sprint(g.Values["limit"]) != "7" {
		t.Fatal(g.Values)
	}
}

func TestDryRunStoresNothing(t *testing.T) {
	s, r, _ := setup(t, 0)
	if _, err := s.Put(who("t1", "adm", "admin"), extID, []byte(`{"values":{"title":"D"}}`), true); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get(who("t1", "adm", "admin"), extID, ""); g.Values["title"] != "Hello" {
		t.Fatal("dry run stored")
	}
	if len(r.es) != 0 {
		t.Fatalf("a dry run of a valid change writes no audit row: %v", r.es)
	}
}

func TestAuditNeverHoldsValues(t *testing.T) {
	s, r, _ := setup(t, 0)
	admin := who("t1", "adm", "admin")
	if _, err := put(s, admin, `{"values":{"title":"SENTINEL-VALUE-1","limit":42}}`); err != nil {
		t.Fatal(err)
	}
	_, _ = put(s, admin, `{"values":{"title":"SENTINEL-VALUE-2","limit":"SENTINEL-VALUE-3","bogus":"SENTINEL-VALUE-4"}}`)
	_, _ = put(s, who("t1", "u1", "read"), `{"values":{"title":"SENTINEL-VALUE-5"}}`)
	if len(r.es) < 3 {
		t.Fatalf("expected audit rows: %d", len(r.es))
	}
	for _, e := range r.es {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "SENTINEL") || strings.Contains(string(b), "42,") {
			t.Fatalf("a value reached the audit log: %s", b)
		}
		if e.Action != "extsettings.put" || e.Target != extID {
			t.Fatalf("%+v", e)
		}
	}
	first := r.es[0]
	if first.Outcome != "ok" || fmt.Sprint(first.Detail["set"]) != "[limit title]" {
		t.Fatalf("the row names the keys: %+v", first)
	}
}

func TestStaleValueFallsBackToDefault(t *testing.T) {
	s, _, g := setup(t, 0)
	admin := who("t1", "adm", "admin")
	if _, err := put(s, admin, `{"values":{"limit":90}}`); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	g.schema, _ = manifest.ParseSettings(json.RawMessage(strings.Replace(declJSON, `"maximum":100`, `"maximum":50`, 1)))
	g.mu.Unlock()
	got, _ := s.Get(admin, extID, "")
	if fmt.Sprint(got.Values["limit"]) != "10" || len(got.Stale) != 1 || got.Stale[0] != "limit" {
		t.Fatalf("%v %v", got.Values, got.Stale)
	}
}

func totalBytes(t *testing.T, s *Service, where string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(LENGTH(value)+LENGTH(key)+LENGTH(owner)),0) FROM ext_setting WHERE ` + where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R175-05: what administrators write has its own cap, and what a person writes is capped per person, so many people's values can never make an
// administrator's change answer 409.
func TestAdminBudgetIsNotUsedUpByUsers(t *testing.T) {
	s, _, _ := setup(t, 400)
	s.o.MaxOwnerBytes = 120
	admin := who("t1", "adm", "admin")
	if _, err := put(s, admin, `{"values":{"title":"`+strings.Repeat("a", 18)+`"}}`); err != nil {
		t.Fatal(err)
	}
	// many people fill their own shares: 300 people, each at the per person cap, far over the admin cap in total
	refusedOwn := 0
	for i := 0; i < 300; i++ {
		ctx := who("t1", fmt.Sprintf("u%d", i), "read")
		if _, err := put(s, ctx, `{"values":{"theme":"light","tags":["aaaaaaaaaaaaaaaa","bbbbbbbbbbbbbbbb"]}}`); err != nil {
			t.Fatalf("a person within their own share: %v", err)
		}
		if _, err := put(s, ctx, `{"values":{"tags":["`+strings.Repeat("c", 100)+`"]}}`); code(err) == "ext_settings_too_large" {
			refusedOwn++
		}
	}
	if refusedOwn != 300 {
		t.Fatalf("the per person cap held for %d of 300", refusedOwn)
	}
	if n := totalBytes(t, s, `scope='user'`); n <= 400 {
		t.Fatalf("test setup: user values (%d bytes) must exceed the shared cap to prove they do not count against it", n)
	}
	// the administrator still changes tenant settings, and still hits their own cap
	if _, err := put(s, admin, `{"values":{"title":"changed by admin"}}`); err != nil {
		t.Fatalf("an administrator's change refused after many people stored values: %v", err)
	}
	if _, err := put(s, admin, `{"values":{"region":"eu-1"},"datasource":"d1"}`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		_, _ = put(s, admin, fmt.Sprintf(`{"values":{"region":"eu-%d"},"datasource":"ds%d"}`, i%10, i))
	}
	if n := totalBytes(t, s, `scope!='user'`); n > 400 {
		t.Fatalf("administrator scopes stored %d bytes over a 400 byte cap", n)
	}
	if _, err := put(s, admin, `{"values":{"region":"eu-1"},"datasource":"dzzz"}`); code(err) != "ext_settings_too_large" {
		t.Fatalf("the administrator cap holds: %v", err)
	}
	// another tenant has its own budget
	if _, err := put(s, who("t2", "adm", "admin"), `{"values":{"title":"x"}}`); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentWritesHoldBothCaps(t *testing.T) {
	s, _, _ := setup(t, 300)
	s.o.MaxOwnerBytes = 200
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := who("t1", "adm", "admin")
			_, err := put(s, ctx, fmt.Sprintf(`{"values":{"region":"eu-%d"},"datasource":"ds%d"}`, i%10, i))
			if err != nil && code(err) != "ext_settings_too_large" {
				t.Errorf("a concurrent admin write failed other than by the cap: %v", err)
			}
			for k := 0; k < 3; k++ {
				_, err := put(s, who("t1", "u1", "read"), fmt.Sprintf(`{"values":{"tags":["%s"]}}`, strings.Repeat(string(rune('a'+k)), 60+i)))
				if err != nil && code(err) != "ext_settings_too_large" {
					t.Errorf("a concurrent user write failed other than by the cap: %v", err)
				}
			}
		}(i)
	}
	wg.Wait()
	if n := totalBytes(t, s, `scope!='user'`); n > 300 {
		t.Fatalf("administrator scopes stored %d bytes over a 300 byte cap", n)
	}
	if n := totalBytes(t, s, `scope='user' AND owner='u1'`); n > 200 {
		t.Fatalf("one person stored %d bytes over a 200 byte cap", n)
	}
}

func TestEraseUserRemovesOnlyThatPersonsRows(t *testing.T) {
	s, _, _ := setup(t, 0)
	_, _ = put(s, who("t1", "u1", "read"), `{"values":{"dense":true}}`)
	_, _ = put(s, who("t1", "u2", "read"), `{"values":{"dense":true}}`)
	_, _ = put(s, who("t2", "u1", "read"), `{"values":{"dense":true}}`)
	_, _ = put(s, who("t1", "adm", "admin"), `{"values":{"title":"keep"}}`)
	if n, _ := s.CountUser(context.Background(), "t1", "u1"); n["extension settings"] != 1 {
		t.Fatalf("%v", n)
	}
	if err := s.EraseUser(context.Background(), "t1", "u1"); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM ext_setting`).Scan(&n)
	if n != 3 {
		t.Fatalf("rows left: %d", n)
	}
}

func TestDatasourceAllowlist(t *testing.T) {
	s, _, _ := setup(t, 0)
	p := tenant.Principal{TenantID: "t1", UserID: "adm", AuthMethod: tenant.AuthSession, Scopes: []string{"admin"}, Datasources: []string{"ds1"}}
	ctx := tenant.WithPrincipal(context.Background(), p)
	if _, err := put(s, ctx, `{"values":{"region":"eu-1"},"datasource":"ds2"}`); code(err) != "ext_settings_forbidden" {
		t.Fatalf("%v", err)
	}
	if _, err := s.Get(ctx, extID, "ds2"); code(err) != "datasource_forbidden" {
		t.Fatalf("%v", err)
	}
	if _, err := put(s, ctx, `{"values":{"region":"eu-1"},"datasource":"ds1"}`); err != nil {
		t.Fatal(err)
	}
}

// R176-05: only the budget of the scope a request writes to is checked. After a limit change a person who sits over their own cap can still change a tenant
// value, and shared values over the cap do not stop a person from changing their own.
func TestOnlyTheWrittenScopeBudgetIsChecked(t *testing.T) {
	s, _, _ := setup(t, 400)
	admin := who("t1", "adm", "admin")
	if _, err := put(s, admin, `{"values":{"tags":["`+strings.Repeat("c", 90)+`"]}}`); err != nil {
		t.Fatal(err)
	}
	s.o.MaxOwnerBytes = 50 // the limit was lowered; the administrator's own values are now over it
	if _, err := put(s, admin, `{"values":{"title":"still writable"}}`); err != nil {
		t.Fatalf("a tenant value refused because the person's own budget is over: %v", err)
	}
	if _, err := put(s, admin, `{"values":{"theme":"dark"}}`); code(err) != "ext_settings_too_large" {
		t.Fatalf("the own budget no longer holds for an own value: %v", err)
	}
	// a reset only frees room: it is not a write against the budget even while what is left is still over the cap
	if _, err := put(s, admin, `{"values":{"theme":"dark"}}`); code(err) != "ext_settings_too_large" {
		t.Fatalf("setup: %v", err)
	}
	s.o.MaxOwnerBytes = 4000
	if _, err := put(s, admin, `{"values":{"theme":"dark"}}`); err != nil {
		t.Fatal(err)
	}
	s.o.MaxOwnerBytes = 50
	if _, err := put(s, admin, `{"values":{"theme":null}}`); err != nil {
		t.Fatalf("a reset refused while the person's own values are over the cap: %v", err)
	}
	// the other way: tenant values over the shared cap do not stop a person from writing their own
	s.o.MaxBytes = 10
	s.o.MaxOwnerBytes = 4000
	ctx := who("t1", "u1", "read")
	if _, err := put(s, ctx, `{"values":{"theme":"light"}}`); err != nil {
		t.Fatalf("an own value refused because the shared budget is over: %v", err)
	}
	if _, err := put(s, admin, `{"values":{"title":"xxxxxxxxxxxxxxxxxx"}}`); code(err) != "ext_settings_too_large" {
		t.Fatalf("the shared budget no longer holds for a tenant value: %v", err)
	}
}

// p112b: the operation needs only the read scope, so a viewer can set their own preferences; the handler decides what each credential may write.
func TestWhoMayWriteWhichScopeByCredential(t *testing.T) {
	s, rc, _ := setup(t, 0)
	pr := func(user string, m tenant.AuthMethod, scopes ...string) context.Context {
		p := tenant.Principal{TenantID: "t1", UserID: user, AuthMethod: m, Scopes: scopes}
		if m == tenant.AuthExtBound {
			p.ExtID = extID
		}
		return tenant.WithPrincipal(context.Background(), p)
	}
	const user, tenantW, ds = `{"values":{"theme":"dark"}}`, `{"values":{"title":"X"}}`, `{"values":{"region":"eu-1"},"datasource":"ds1"}`
	cases := []struct {
		name                 string
		ctx                  context.Context
		wantUser, wantTenant bool
	}{
		{"viewer session (read only)", pr("v", tenant.AuthSession, "read"), true, false},
		{"member session (read, write)", pr("m", tenant.AuthSession, "read", "write"), true, false},
		{"admin session", pr("a", tenant.AuthSession, "admin"), true, true},
		{"read only API token", pr("v", tenant.AuthToken, "read"), false, false},
		{"read only OAuth grant", pr("v", tenant.AuthOAuth, "read"), false, false},
		{"read only extension token", pr("v", tenant.AuthExtBound, "read"), false, false},
		{"read only static credential", pr("v", tenant.AuthUnset, "read"), false, false},
		{"write API token", pr("w", tenant.AuthToken, "read", "write"), true, false},
		{"write extension token", pr("w", tenant.AuthExtBound, "read", "write"), true, false},
		{"admin API token", pr("a", tenant.AuthToken, "admin"), true, true},
		{"admin extension token", pr("a", tenant.AuthExtBound, "admin"), true, false},
		{"service identity", pr("svc", tenant.AuthService, "read", "write", "admin"), false, false},
		{"session without a person", pr("", tenant.AuthSession, "read", "write"), false, false},
	}
	for _, c := range cases {
		for scope, body := range map[string]string{"user": user, "tenant": tenantW, "datasource": ds} {
			want := map[string]bool{"user": c.wantUser, "tenant": c.wantTenant, "datasource": c.wantTenant}[scope]
			_, err := s.Put(c.ctx, extID, []byte(body), true) // a dry run decides exactly as the write
			if want && err != nil {
				t.Errorf("%s writes %s scope: %v", c.name, scope, err)
			}
			if !want && code(err) != "ext_settings_forbidden" {
				t.Errorf("%s must not write %s scope: %v", c.name, scope, err)
			}
			if _, err := s.Put(c.ctx, extID, []byte(body), false); (err == nil) != want {
				t.Errorf("%s real write of %s scope: %v (want allowed=%v)", c.name, scope, err, want)
			}
		}
	}
	// a viewer's write is theirs alone: another person, another tenant, and the tenant value do not move
	if g, _ := s.Get(who("t1", "v", "read"), extID, ""); g.Values["theme"] != "dark" || g.Values["title"] != "X" { // the title is the admin session's, written in the loop
		t.Fatalf("the viewer's own values: %v", g.Values)
	}
	if g, _ := s.Get(who("t1", "other2", "read"), extID, ""); g.Values["theme"] != nil {
		t.Fatalf("another person sees the viewer's value: %v", g.Values)
	}
	if g, _ := s.Get(who("t2", "v", "read"), extID, ""); g.Values["theme"] != nil {
		t.Fatalf("another tenant sees the viewer's value: %v", g.Values)
	}
	// a refusal is audited as a denial and names no value
	rc.mu.Lock()
	defer rc.mu.Unlock()
	denied := 0
	for _, e := range rc.es {
		if e.Outcome == "denied" {
			denied++
		}
		if strings.Contains(fmt.Sprint(e.Detail), "dark") {
			t.Errorf("an audit row holds a value: %v", e.Detail)
		}
	}
	if denied == 0 {
		t.Error("refusals were not audited")
	}
}
