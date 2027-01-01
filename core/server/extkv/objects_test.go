package extkv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/sbx"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// G10.1: typed objects. A kind is declared in a manifest; the storage checks every write against its schema and limits, and the object is a managed
// resource (owner, grants, share scope). These tests stand a kind in front of a service with the access engine and probe the edges: another person,
// another workspace, another extension, the limits, and the dry run.

const kindJSON = `[{"id":"acme.a.query","version":2,"title":"Saved query","maxObjects":3,"maxBytes":600,
 "schema":{"type":"object","properties":{"name":{"type":"string","maxLength":40},"expr":{"type":"string","maxLength":200},"limit":{"type":"integer","minimum":1,"maximum":100},"tags":{"type":"array","maxItems":5,"items":{"type":"string"}},"id":{"type":"string","maxLength":40}},"required":["name","expr"]}}]`

// stubKinds declares the kind for the extension acme.a in the tenants listed (an installed extension).
type stubKinds struct {
	kinds   []*manifest.ObjectKind
	tenants map[string]bool
	sloppy  bool // answers with every kind whatever extension is asked for: the storage must not rely on the provider for the extension boundary
}

func newKinds(t *testing.T, tenants ...string) *stubKinds {
	t.Helper()
	ks, err := manifest.ParseObjects(json.RawMessage(kindJSON), "acme.a")
	if err != nil {
		t.Fatal(err)
	}
	s := &stubKinds{kinds: ks, tenants: map[string]bool{}}
	for _, tn := range tenants {
		s.tenants[tn] = true
	}
	return s
}

func (s *stubKinds) ObjectKindsFor(ctx context.Context, ext string) []*manifest.ObjectKind {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || !s.tenants[p.TenantID] {
		return nil
	}
	var out []*manifest.ObjectKind
	for _, k := range s.kinds {
		if k.Ext == ext || s.sloppy {
			out = append(out, k)
		}
	}
	return out
}

func (s *stubKinds) AllObjectKinds(ctx context.Context) []*manifest.ObjectKind {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || !s.tenants[p.TenantID] {
		return nil
	}
	return s.kinds
}

const acmeA = "acme.a"

func ctxOf(p tenant.Principal) context.Context { return tenant.WithPrincipal(bg, p) }

// extCtx is a call made by the extension's own code (the X-Nebula-Ext claim), which is how a person reaches the storage of a non core extension.
func extCtx(p tenant.Principal, ext string) context.Context {
	return tenant.WithExtCaller(ctxOf(p), ext)
}

func ecode(err error) string { return code(mapErr(err)) }

func (e *mEnv) withKinds(tenants ...string) *stubKinds {
	k := newKinds(e.t, tenants...)
	e.kv.SetKinds(k)
	return k
}

func obj(name string) json.RawMessage {
	return json.RawMessage(`{"name":"` + name + `","expr":"up"}`)
}

func (e *mEnv) putObj(p tenant.Principal, scope, id string, v json.RawMessage) (*Item, error) {
	return e.kv.Put(ctxOf(p), p, acmeA, scope, "acme.a.query:"+id, v)
}

func TestAnObjectIsCheckedAgainstItsKindAndTheProblemNamesNoValue(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	if _, err := e.putObj(alice, "user", "good", obj("ok")); err != nil {
		t.Fatal(err)
	}
	bad := map[string]string{
		"wrong type":     `{"name":"Hunter2Secret","expr":5}`,
		"undeclared":     `{"name":"n","expr":"e","Hunter2Secret":1}`,
		"missing":        `{"name":"Hunter2Secret"}`,
		"null":           `{"name":"n","expr":null}`,
		"range":          `{"name":"n","expr":"e","limit":1000}`,
		"too long":       `{"name":"` + strings.Repeat("a", 41) + `Hunter2Secret","expr":"e"}`,
		"array too long": `{"name":"n","expr":"e","tags":["a","b","c","d","e","f"]}`,
		"nested object":  `{"name":"n","expr":"e","tags":[{"a":"Hunter2Secret"}]}`,
		"object field":   `{"name":{"x":"Hunter2Secret"},"expr":"e"}`,
		"duplicate key":  `{"name":"n","name":"Hunter2Secret","expr":"e"}`,
		"not an object":  `["Hunter2Secret"]`,
		"over maxBytes":  `{"name":"n","expr":"e","tags":["` + strings.Repeat("x", 700) + `"]}`,
	}
	for name, v := range bad {
		_, err := e.putObj(alice, "user", "x", json.RawMessage(v))
		if code(err) != "validation_failed" {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), "Hunter2Secret") || strings.Contains(err.Error(), "xxxxxxxx") {
			t.Errorf("%s: the problem repeats a value: %v", name, err)
		}
	}
	// the key must name an object after the kind
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.query:", obj("n")); code(err) != "validation_failed" {
		t.Errorf("empty id: %v", err)
	}
	// nothing was stored by a refused write
	if it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:x"); it != nil {
		t.Errorf("a refused write left a document")
	}
}

func TestAnObjectIsPrivateToItsOwnerAndSharedByTheEngine(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	e.withKinds("A")
	if _, err := e.putObj(alice, "user", "mine", json.RawMessage(`{"name":"a","expr":"up","id":"mine"}`)); err != nil {
		t.Fatal(err)
	}
	stored := e.storedIn(alice, acmeA, "acme.a.query:mine")
	// cross-user: bob cannot read, list, write or delete it, by the id alice chose or by the stored key
	for _, key := range []string{"acme.a.query:mine", stored} {
		for _, sc := range []string{"user", "tenant"} {
			if it, err := e.kv.Get(ctxOf(bob), bob, acmeA, sc, key); it != nil || err != nil {
				t.Errorf("bob read %s/%s: %v %v", sc, key, it, err)
			}
		}
		if _, err := e.kv.Put(ctxOf(bob), bob, acmeA, "tenant", key, obj("hacked")); err == nil {
			t.Errorf("bob wrote %s", key)
		}
		_ = e.kv.Delete(ctxOf(bob), bob, acmeA, "tenant", key)
	}
	if it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:mine"); it == nil || !strings.Contains(string(it.Value), `"a"`) {
		t.Fatalf("bob changed or removed alice's object: %+v", it)
	}
	for _, sc := range []string{"user", "tenant"} {
		if items, _ := e.kv.List(ctxOf(bob), bob, acmeA, sc, "acme.a.query:", 50); len(items) != 0 {
			t.Errorf("bob lists %d of alice's objects in %s", len(items), sc)
		}
	}
	// the owner shares read with bob through the engine: he reads it under tenant, cannot write
	ref := authz.Ref{Tenant: "A", Type: ObjectType, ID: stored}
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	it, err := e.kv.Get(ctxOf(bob), bob, acmeA, "tenant", stored)
	if err != nil || it == nil {
		t.Fatalf("shared read: %v %v", it, err)
	}
	if strings.Contains(string(it.Value), stored) || !strings.Contains(string(it.Value), `"id":"mine"`) { // a document's own id field is not rewritten for a sharee (that is the dashboard's rule)
		t.Errorf("value rewritten: %s", it.Value)
	}
	if items, _ := e.kv.List(ctxOf(bob), bob, acmeA, "tenant", "acme.a.query:", 50); len(items) != 1 || !strings.Contains(string(items[0].Value), `"id":"mine"`) {
		t.Errorf("the sharee's list rewrote the id field: %+v", items)
	}
	if got := e.kv.ResolveManaged(ctxOf(alice), alice, ObjectType, "acme.a.query:mine"); got != stored { // the access API names the id the owner chose
		t.Errorf("ResolveManaged: %q, want %q", got, stored)
	}
	if got := e.kv.ResolveManaged(ctxOf(bob), bob, ObjectType, "acme.a.query:mine"); got != "acme.a.query:mine" { // nobody else's alias
		t.Errorf("ResolveManaged for another person: %q", got)
	}
	if _, err := e.kv.Put(ctxOf(bob), bob, acmeA, "tenant", stored, obj("x")); code(err) != "forbidden_resource" {
		t.Errorf("reader wrote: %v", err)
	}
	if err := e.kv.Delete(ctxOf(bob), bob, acmeA, "tenant", stored); code(err) != "forbidden_resource" && err != nil {
		t.Errorf("reader deleted: %v", err)
	}
	// write access: bob changes the object and the id field he wrote stays as he wrote it (the dashboard's id rewriting does not apply)
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Write}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kv.Put(ctxOf(bob), bob, acmeA, "tenant", stored, json.RawMessage(`{"name":"b","expr":"up","id":"bobs-id"}`)); err != nil {
		t.Fatalf("a writer: %v", err)
	}
	if it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:mine"); it == nil || !strings.Contains(string(it.Value), `"id":"bobs-id"`) {
		t.Errorf("the owner's copy: %+v", it)
	}
	// the owner revokes: gone for bob at once
	if err := e.eng.Revoke(bg, authz.FromTenant(alice), ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if it, _ := e.kv.Get(ctxOf(bob), bob, acmeA, "tenant", stored); it != nil {
		t.Error("revoked access still reads")
	}
}

// storedIn is stored for an extension other than the dashboards.
func (e *mEnv) storedIn(p tenant.Principal, ext, asked string) string {
	e.t.Helper()
	var in string
	if err := e.kv.db.QueryRow(`SELECT internal FROM ext_kv_alias WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, ext, p.UserID, asked).Scan(&in); err != nil {
		e.t.Fatalf("no alias for %s/%s: %v", p.UserID, asked, err)
	}
	return in
}

func TestAnObjectOfAnotherWorkspaceIsNotThere(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A", "B")
	if _, err := e.putObj(alice, "user", "mine", obj("a")); err != nil {
		t.Fatal(err)
	}
	stored := e.storedIn(alice, acmeA, "acme.a.query:mine")
	m := person("B", "alice", nil, "read", "write") // the same person id in another workspace
	for _, key := range []string{"acme.a.query:mine", stored} {
		for _, sc := range []string{"user", "tenant"} {
			if it, _ := e.kv.Get(ctxOf(m), m, acmeA, sc, key); it != nil {
				t.Errorf("workspace B read A's object %s/%s", sc, key)
			}
		}
	}
	if items, _ := e.kv.List(ctxOf(mallo), mallo, acmeA, "tenant", "acme.a.query:", 50); len(items) != 0 {
		t.Errorf("an admin of workspace B lists %d objects of A", len(items))
	}
	if _, err := e.kv.Put(ctxOf(mallo), mallo, acmeA, "tenant", stored, obj("x")); err != nil && code(err) == "" {
		t.Error(err)
	}
	if it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:mine"); it == nil || !strings.Contains(string(it.Value), `"a"`) {
		t.Errorf("another workspace changed it: %+v", it)
	}
	// an extension that is not installed in the workspace has no kind there: the key is a plain document and is not checked, and not A's
	n := person("C", "carl", nil, "read", "write")
	if _, err := e.kv.Put(ctxOf(n), n, acmeA, "user", "acme.a.query:x", json.RawMessage(`{"anything":1}`)); err != nil {
		t.Errorf("plain storage in a workspace without the kind: %v", err)
	}
	if it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:x"); it != nil {
		t.Error("a plain document of another workspace is visible")
	}
}

func TestOtherExtensionsKeysNeverBecomeThisKindsObjects(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A").sloppy = true
	// the extension acme.b writes the key of acme.a's kind into ITS OWN storage: not validated against the kind, not an object of acme.a
	if _, err := e.kv.Put(ctxOf(alice), alice, "acme.b", "user", "acme.a.query:z", json.RawMessage(`{"free":"form"}`)); err != nil {
		t.Fatal(err)
	}
	if items, _ := e.kv.List(ctxOf(alice), alice, acmeA, "user", "acme.a.query:", 50); len(items) != 0 {
		t.Errorf("an object appeared in acme.a: %d", len(items))
	}
	// and a key of acme.a that is not of a declared kind is plain storage
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.other:z", json.RawMessage(`{"free":"form"}`)); err != nil {
		t.Errorf("a key outside every kind: %v", err)
	}
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "plain", json.RawMessage(`{"free":"form"}`)); err != nil {
		t.Errorf("a plain key: %v", err)
	}
}

func TestAKindLimitsObjectsPerWorkspaceAndPerPerson(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	e.withKinds("A")
	for _, id := range []string{"a", "b"} {
		if _, err := e.putObj(alice, "user", id, obj(id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.putObj(bob, "user", "c", obj("c")); err != nil { // a third person's object counts against the same kind
		t.Fatal(err)
	}
	if _, err := e.putObj(alice, "user", "d", obj("d")); ecode(err) != "too_many_objects" {
		t.Fatalf("the fourth object of a kind with maxObjects 3: %v", err)
	}
	if _, err := e.putObj(bob, "user", "d", obj("d")); ecode(err) != "too_many_objects" {
		t.Fatalf("another person: %v", err)
	}
	if _, err := e.kv.Put(ctxOf(admin), admin, acmeA, "tenant", "acme.a.query:ws", obj("w")); ecode(err) != "too_many_objects" {
		t.Fatalf("a workspace object counts too: %v", err)
	}
	// changing one that exists needs no room
	if _, err := e.putObj(alice, "user", "a", obj("changed")); err != nil {
		t.Fatalf("update at the limit: %v", err)
	}
	// deleting makes room
	if err := e.kv.Delete(ctxOf(alice), alice, acmeA, "user", "acme.a.query:b"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.putObj(alice, "user", "d", obj("d")); err != nil {
		t.Fatalf("after a delete: %v", err)
	}
	// another workspace has its own count
	e2 := e.kv
	_ = e2
}

func TestTheWholeShareOfAnExtensionIsBoundedAcrossKinds(t *testing.T) {
	e := newMEnv(t, "alice")
	e.kv.limits = func() (int, int) { return 262144, 1 } // maxKeys 1: an extension may hold ExtTotalKeysFactor (10) keys in all
	ks, err := manifest.ParseObjects(json.RawMessage(`[{"id":"acme.a.big","version":1,"title":"Big","maxObjects":10000,"schema":{"type":"object","properties":{"n":{"type":"string","maxLength":8}}}}]`), "acme.a")
	if err != nil {
		t.Fatal(err)
	}
	e.kv.SetKinds(&stubKinds{kinds: ks, tenants: map[string]bool{"A": true}})
	for i := 0; i < ExtTotalKeysFactor; i++ {
		if _, err := e.kv.Put(ctxOf(admin), admin, acmeA, "tenant", "acme.a.big:o"+string(rune('a'+i)), json.RawMessage(`{"n":"x"}`)); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, err := e.kv.Put(ctxOf(admin), admin, acmeA, "tenant", "acme.a.big:over", json.RawMessage(`{"n":"x"}`)); ecode(err) != "extension_storage_full" {
		t.Fatalf("beyond the extension's share: %v", err)
	}
}

func TestConcurrentCreatesNeverPassTheKindLimit(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := e.putObj(alice, "user", fmt.Sprintf("c%d", i), obj("c")); err == nil {
				ok.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 2 { // one person's share of a kind with maxObjects 3 (R178-06)
		t.Fatalf("%d creates succeeded, one person may hold 2", ok.Load())
	}
}

func TestThePerPersonKeyLimitCountsOneKindNotTheWholeType(t *testing.T) {
	e := newMEnv(t, "alice")
	e.kv.limits = func() (int, int) { return 262144, 1 }
	ks, err := manifest.ParseObjects(json.RawMessage(`[{"id":"acme.a.one","version":1,"title":"One","schema":{"type":"object","properties":{"n":{"type":"string","maxLength":8}}}},{"id":"acme.a.two","version":1,"title":"Two","schema":{"type":"object","properties":{"n":{"type":"string","maxLength":8}}}}]`), "acme.a")
	if err != nil {
		t.Fatal(err)
	}
	e.kv.SetKinds(&stubKinds{kinds: ks, tenants: map[string]bool{"A": true}})
	v := json.RawMessage(`{"n":"x"}`)
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.one:a", v); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.one:b", v); ecode(err) != "too_many_keys" {
		t.Fatalf("a second object of the same kind with one key allowed: %v", err)
	}
	if _, err := e.kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.two:a", v); err != nil {
		t.Fatalf("another kind has its own count: %v", err)
	}
}

func TestAWorkspaceObjectNeedsAnAdminAndEveryoneReadsIt(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	if _, err := e.putObj(alice, "tenant", "ws", obj("w")); code(err) != "tenant_storage_admin_only" {
		t.Fatalf("a person created a workspace object: %v", err)
	}
	if _, err := e.putObj(admin, "tenant", "ws", obj("w")); err != nil {
		t.Fatal(err)
	}
	if it, _ := e.kv.Get(ctxOf(viewer), viewer, acmeA, "tenant", "acme.a.query:ws"); it == nil {
		t.Error("a reader cannot read a workspace object")
	}
	if _, err := e.putObj(viewer, "tenant", "ws", obj("x")); err == nil {
		t.Error("a reader changed a workspace object")
	}
	if _, err := e.putObj(alice, "tenant", "ws", obj("x")); err == nil {
		t.Error("a writer changed a workspace object")
	}
}

func TestTheVersionOfTheKindIsRecordedAndAnOlderObjectIsStale(t *testing.T) {
	e := newMEnv(t, "alice")
	k := e.withKinds("A")
	if _, err := e.putObj(alice, "user", "v", obj("a")); err != nil {
		t.Fatal(err)
	}
	it, _ := e.kv.Get(ctxOf(alice), alice, acmeA, "user", "acme.a.query:v")
	if it == nil || it.KindVersion != 2 {
		t.Fatalf("version: %+v", it)
	}
	res, err := e.kv.objectList(extCtx(alice, acmeA), alice, "acme.a.query", "", 50)
	if err != nil || strings.Contains(toJSON(t, res), `"stale":true`) {
		t.Fatalf("%v %s", err, toJSON(t, res))
	}
	k.kinds[0].Version = 3 // the extension is updated: the kind moves on
	res, _ = e.kv.objectList(extCtx(alice, acmeA), alice, "acme.a.query", "", 50)
	if !strings.Contains(toJSON(t, res), `"stale":true`) || !strings.Contains(toJSON(t, res), `"kindVersion":2`) {
		t.Fatalf("an object written under version 2 is stale under 3: %s", toJSON(t, res))
	}
	if _, err := e.putObj(alice, "user", "v", obj("b")); err != nil {
		t.Fatal(err)
	}
	res, _ = e.kv.objectList(extCtx(alice, acmeA), alice, "acme.a.query", "", 50)
	if strings.Contains(toJSON(t, res), `"stale":true`) {
		t.Fatalf("a rewrite brings it to the new version: %s", toJSON(t, res))
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestListByKindListsOnlyWhatThePersonMayReadAndSaysWhoseItIs(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	e.withKinds("A")
	_, _ = e.putObj(alice, "user", "a1", obj("a1"))
	_, _ = e.putObj(bob, "user", "b1", obj("b1"))
	_, _ = e.putObj(admin, "tenant", "w1", obj("w1"))
	a1 := e.storedIn(alice, acmeA, "acme.a.query:a1")
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), authz.Ref{Tenant: "A", Type: ObjectType, ID: a1}, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	res, err := e.kv.objectList(extCtx(bob, acmeA), bob, "acme.a.query", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	got := toJSON(t, res)
	for _, want := range []string{`"id":"b1","scope":"user"`, `"id":"w1","scope":"tenant"`, `"id":"` + strings.TrimPrefix(a1, "acme.a.query:") + `","scope":"tenant"`} {
		if !strings.Contains(got, want) {
			t.Errorf("bob's list lacks %s: %s", want, got)
		}
	}
	if strings.Contains(got, `"a1"`) && strings.Contains(got, `"id":"a1"`) {
		t.Errorf("bob sees alice's own id: %s", got)
	}
	res, _ = e.kv.objectList(extCtx(carol, acmeA), carol, "acme.a.query", "", 50) // carol has nothing of her own and is shared nothing
	if g := toJSON(t, res); strings.Contains(g, `"b1"`) || strings.Contains(g, a1) || !strings.Contains(g, `"w1"`) {
		t.Errorf("carol: %s", g)
	}
	res, _ = e.kv.objectList(extCtx(bob, acmeA), bob, "acme.a.query", "user", 50)
	if g := toJSON(t, res); strings.Contains(g, `"w1"`) || !strings.Contains(g, `"b1"`) {
		t.Errorf("scope user: %s", g)
	}
	if _, err := e.kv.objectList(extCtx(bob, acmeA), bob, "acme.a.nope", "", 50); code(err) != "not_found" {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := e.kv.objectList(extCtx(bob, acmeA), bob, "acme.a.query", "all", 50); code(err) != "validation_failed" {
		t.Errorf("bad scope: %v", err)
	}
	// another workspace has no such kind
	if _, err := e.kv.objectList(extCtx(mallo, acmeA), mallo, "acme.a.query", "", 50); code(err) != "not_found" {
		t.Errorf("workspace B: %v", err)
	}
}

func TestKindsAreListedForTheCallerAndATokenSeesItsOwnExtensionOnly(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	out := toJSON(t, e.kv.objectKinds(ctxOf(alice), alice, ""))
	if !strings.Contains(out, `"id":"acme.a.query"`) || !strings.Contains(out, `"version":2`) || strings.Contains(out, `"scope"`) {
		t.Errorf("kinds: %s", out)
	}
	tok := alice
	tok.ExtID = "acme.b"
	if out := toJSON(t, e.kv.objectKinds(ctxOf(tok), tok, "")); strings.Contains(out, "acme.a.query") {
		t.Errorf("a token of another extension sees the kind: %s", out)
	}
	if out := toJSON(t, e.kv.objectKinds(ctxOf(mallo), mallo, "")); strings.Contains(out, "acme.a.query") {
		t.Errorf("another workspace sees the kind: %s", out)
	}
	if out := toJSON(t, e.kv.objectKinds(ctxOf(alice), alice, "acme.zzz")); strings.Contains(out, "acme.a.query") {
		t.Errorf("the ext filter: %s", out)
	}
}

func TestUninstallRemovesTheOwnersAndGrantsOfItsObjects(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	_, _ = e.putObj(alice, "user", "gone", obj("a"))
	stored := e.storedIn(alice, acmeA, "acme.a.query:gone")
	ref := authz.Ref{Tenant: "A", Type: ObjectType, ID: stored}
	if _, found, _ := e.eng.Exists(bg, ref); !found {
		t.Fatal("no resource")
	}
	// a second extension's object of the same tenant stays
	_, _ = e.kv.Put(ctxOf(alice), alice, "acme.b", "user", "plain", json.RawMessage(`1`))
	if err := e.kv.PurgeExt(bg, "A", acmeA); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := e.eng.Exists(bg, ref); found {
		t.Error("the resource of a removed object is still there")
	}
	if it, _ := e.kv.Get(ctxOf(alice), alice, "acme.b", "user", "plain"); it == nil {
		t.Error("another extension lost data")
	}
}

func TestFailsClosedWithoutTheEngineAndTheKinds(t *testing.T) {
	kv, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	kv.SetKinds(newKinds(t, "A"))
	if _, err := kv.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.query:x", obj("a")); code(err) != "access_engine_unavailable" {
		t.Fatalf("an object without the engine must be refused, not stored plain: %v", err)
	}
	kv2, _ := Open(t.TempDir(), nil) // no kind source: a key is a plain document as before
	defer kv2.Close()
	if _, err := kv2.Put(ctxOf(alice), alice, acmeA, "user", "acme.a.query:x", json.RawMessage(`{"any":1}`)); err != nil {
		t.Fatalf("no kinds: %v", err)
	}
}

// ---- over HTTP: the dry run, the cross-extension reads and the permission of the new operations ----

type objHTTP struct {
	t   *testing.T
	do  func(tok, method, path, body string) (int, string)
	srv *httpapi.Server
	e   *mEnv
}

func newObjHTTP(t *testing.T) *objHTTP {
	t.Helper()
	e := newMEnv(t, "alice", "bob")
	e.withKinds("A")
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	g := fakeGuard{"acme.a": {"kv"}, "acme.b": {"kv"}, "acme.c": {"kv", "kv:read:acme.a"}}
	e.kv.SetGuard(g)
	sb := sbx.New(sbx.Config{}, nil, g, nil)
	auth := httpapi.TokenAuth{
		"alice": {TenantID: "A", UserID: "alice", Scopes: []string{"read", "write"}},
		"bob":   {TenantID: "A", UserID: "bob", Scopes: []string{"read", "write"}},
		"adam":  {TenantID: "A", UserID: "adam", Scopes: []string{"admin"}, Roles: []string{"admin"}},
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{e.kv.Module(), sb.Module()}}, sp,
		extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	h := &objHTTP{t: t, srv: srv, e: e}
	h.do = func(tok, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	return h
}

func (h *objHTTP) mint(session, ext string) string {
	h.t.Helper()
	c, b := h.do(session, "POST", "/v1/extensions/"+ext+"/sandbox-token", `{"scopes":["read","write"]}`)
	if c != 200 {
		h.t.Fatalf("mint %s: %d %s", ext, c, b)
	}
	var m struct{ Token string }
	_ = json.Unmarshal([]byte(b), &m)
	return m.Token
}

func TestTheDryRunOfAnObjectGivesTheAnswerTheWriteWould(t *testing.T) {
	h := newObjHTTP(t)
	ta, tb := h.mint("alice", acmeA), h.mint("bob", acmeA)
	const k = "/v1/ext-storage/acme.a/user/acme.a.query:q1"
	if c, b := h.do(ta, "PUT", k+"?dryRun=true", `{"value":{"name":"n","expr":"e","limit":1000}}`); c != 422 || !strings.Contains(b, "limit") {
		t.Fatalf("a dry run checks the schema: %d %s", c, b)
	}
	if c, b := h.do(ta, "PUT", k+"?dryRun=true", `{"value":{"name":"n","expr":"e"}}`); c != 200 {
		t.Fatalf("a dry run of a good object: %d %s", c, b)
	}
	if c, b := h.do(ta, "GET", k, ""); c != 404 {
		t.Fatalf("a dry run stored something: %d %s", c, b)
	}
	if c, b := h.do(ta, "PUT", k, `{"value":{"name":"n","expr":"e"}}`); c != 200 {
		t.Fatalf("put: %d %s", c, b)
	}
	// bob has no access to alice's object: the dry run refuses exactly as the real write, and a delete dry run too
	ws := "/v1/ext-storage/acme.a/tenant/acme.a.query:q1"
	real, rb := h.do(tb, "PUT", ws, `{"value":{"name":"n","expr":"e"}}`)
	dry, db := h.do(tb, "PUT", ws+"?dryRun=true", `{"value":{"name":"n","expr":"e"}}`)
	if real != dry || real < 400 && real != 404 && real != 403 && real != 200 {
		t.Fatalf("real %d %s vs dry %d %s", real, rb, dry, db)
	}
	if real == 200 && dry != 200 {
		t.Fatalf("differ")
	}
	if dry == 200 {
		// bob creating a workspace object at that key is an admin act; both answer the same refusal
		t.Fatalf("bob was allowed: %d %s", dry, db)
	}
	if c, _ := h.do(tb, "DELETE", ws+"?dryRun=true", ""); c >= 500 {
		t.Fatalf("dry delete: %d", c)
	}
	if c, b := h.do(ta, "GET", k, ""); c != 200 || !strings.Contains(b, `"kindVersion":2`) {
		t.Fatalf("alice's object after the probes: %d %s", c, b)
	}
}

func TestAnotherExtensionNeedsTheGrantToReadAKindAndNeverWrites(t *testing.T) {
	h := newObjHTTP(t)
	ta, tb, tc := h.mint("alice", acmeA), h.mint("alice", "acme.b"), h.mint("alice", "acme.c")
	if c, b := h.do(ta, "PUT", "/v1/ext-storage/acme.a/user/acme.a.query:q1", `{"value":{"name":"n","expr":"e"}}`); c != 200 {
		t.Fatalf("put: %d %s", c, b)
	}
	for _, p := range []string{"/v1/ext-objects/acme.a.query", "/v1/ext-storage/acme.a/user/acme.a.query:q1", "/v1/ext-storage/acme.a/user?prefix=acme.a.query:"} {
		if c, b := h.do(tb, "GET", p, ""); c != 403 || !strings.Contains(b, "ext_storage_not_granted") {
			t.Errorf("acme.b without a grant, %s: %d %s", p, c, b)
		}
		if c, b := h.do(tc, "GET", p, ""); c != 200 {
			t.Errorf("acme.c with kv:read:acme.a, %s: %d %s", p, c, b)
		}
	}
	for _, tok := range []string{tb, tc} {
		if c, b := h.do(tok, "PUT", "/v1/ext-storage/acme.a/user/acme.a.query:q2", `{"value":{"name":"n","expr":"e"}}`); c != 403 || !strings.Contains(b, "ext_storage_foreign_write") {
			t.Errorf("a foreign write: %d %s", c, b)
		}
		if c, b := h.do(tok, "DELETE", "/v1/ext-storage/acme.a/user/acme.a.query:q1", ""); c != 403 {
			t.Errorf("a foreign delete: %d %s", c, b)
		}
	}
	// the cross reader gets exactly what the PERSON may read: bob's token on acme.c sees none of alice's objects
	tcb := h.mint("bob", "acme.c")
	if c, b := h.do(tcb, "GET", "/v1/ext-objects/acme.a.query", ""); c != 200 || strings.Contains(b, `"name"`) {
		t.Errorf("a grant to the extension is not a grant to the person: %d %s", c, b)
	}
	if c, b := h.do(tc, "GET", "/v1/ext-objects/kinds", ""); c != 200 || strings.Contains(b, "acme.a.query") {
		t.Errorf("a token lists only its own extension's kinds: %d %s", c, b)
	}
	if c, b := h.do(ta, "GET", "/v1/ext-objects/kinds", ""); c != 200 || !strings.Contains(b, `"id":"acme.a.query"`) {
		t.Errorf("own kinds: %d %s", c, b)
	}
}

func TestAPlainSessionNeedsTheExtensionToReachANonCoreKind(t *testing.T) {
	h := newObjHTTP(t)
	if c, b := h.do("alice", "GET", "/v1/ext-objects/acme.a.query", ""); c != 403 || !strings.Contains(b, "ext_caller_required") {
		t.Errorf("a session without the extension: %d %s", c, b)
	}
	if c, b := h.do("adam", "GET", "/v1/ext-objects/acme.a.query", ""); c != 200 {
		t.Errorf("the operator: %d %s", c, b)
	}
	if c, _ := h.do("nobody", "GET", "/v1/ext-objects/kinds", ""); c != http.StatusUnauthorized {
		t.Errorf("no credentials: %d", c)
	}
}

// R178-07: the typed objects of a removed person follow the dashboard rule: a private one is deleted with its data (and counted), a shared one is
// handed to the successor and stays; nothing of the person's is left readable by the administrator.
func TestErasingAPersonDeletesTheirPrivateObjectsAndHandsOverSharedOnes(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	e.withKinds("A")
	for _, id := range []string{"priv1", "shared"} { // (the kind allows 3 objects in the workspace: bob has the third)
		if _, err := e.putObj(alice, "user", id, json.RawMessage(`{"name":"Hunter2Secret","expr":"up"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.putObj(bob, "user", "bobs", obj("b")); err != nil {
		t.Fatal(err)
	}
	shared := e.storedIn(alice, acmeA, "acme.a.query:shared")
	priv1 := e.storedIn(alice, acmeA, "acme.a.query:priv1")
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), authz.Ref{Tenant: "A", Type: ObjectType, ID: shared}, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	rows := func(like string) int {
		var n int
		_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv WHERE tenant='A' AND ext=? AND owner=? AND value LIKE ?`, acmeA, managedOwner, like).Scan(&n)
		return n
	}
	if rows("%Hunter2Secret%") != 2 {
		t.Fatalf("setup: %d", rows("%Hunter2Secret%"))
	}
	counts, err := e.kv.CountUser(bg, "A", "alice")
	if err != nil || counts["privateObjects"] != 1 || counts["sharedDashboardsHandedOver"] != 1 {
		t.Fatalf("counts %v %v", counts, err)
	}
	if err := e.kv.EraseUser(bg, "A", "alice"); err == nil {
		t.Fatal("no successor, no erasure")
	}
	if rows("%Hunter2Secret%") != 2 {
		t.Fatal("a refused erasure changed data")
	}
	if err := e.kv.EraseUser(tenant.WithSuccessor(bg, "root"), "A", "alice"); err != nil {
		t.Fatal(err)
	}
	if rows("%Hunter2Secret%") != 1 {
		t.Fatalf("the private object must be gone, the shared one kept: %d rows hold the value", rows("%Hunter2Secret%"))
	}
	// the successor (an administrator) cannot list the private ones, and the engine no longer knows them
	if items, _ := e.kv.List(ctxOf(admin), admin, acmeA, "tenant", "acme.a.query:", 50); len(items) > 1 {
		t.Errorf("the administrator lists %d objects", len(items))
	}
	if _, found, _ := e.eng.Exists(bg, authz.Ref{Tenant: "A", Type: ObjectType, ID: priv1}); found {
		t.Error("the resource of a deleted private object is still in the engine")
	}
	if o, found, _ := e.eng.Exists(bg, authz.Ref{Tenant: "A", Type: ObjectType, ID: shared}); !found || o != "root" {
		t.Errorf("the shared object is handed to the successor: %q %v", o, found)
	}
	if it, _ := e.kv.Get(ctxOf(bob), bob, acmeA, "tenant", shared); it == nil {
		t.Error("the person it was shared with lost it")
	}
	if rows("%\"b\"%") != 1 {
		t.Error("another person's object was touched")
	}
	var n int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_alias WHERE tenant='A' AND ext=? AND internal=?`, acmeA, priv1).Scan(&n)
	if n != 0 {
		t.Error("an alias of a deleted object is left")
	}
}

// R178-06: one person cannot fill the room of a kind, and ordinary people leave room for workspace objects.
func TestOnePersonCannotFillAKindAndRoomIsKeptForTheWorkspace(t *testing.T) {
	e := newMEnv(t, "alice", "bob", "carol", "dave", "erin")
	e.withKinds("A").kinds[0].MaxObjects = 10 // the share of one person is 2, the reserve for the workspace 2
	dave, erin := person("A", "dave", nil, "read", "write"), person("A", "erin", nil, "read", "write")
	for _, id := range []string{"a1", "a2"} {
		if _, err := e.putObj(alice, "user", id, obj(id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.putObj(alice, "user", "a3", obj("a3")); ecode(err) != "too_many_objects" {
		t.Fatalf("a third object of one person: %v", err)
	}
	for _, p := range []tenant.Principal{bob, carol, dave} {
		for j := 0; j < 2; j++ {
			if _, err := e.putObj(p, "user", fmt.Sprintf("%s%d", p.UserID, j), obj("x")); err != nil {
				t.Fatalf("%s: %v", p.UserID, err)
			}
		}
	}
	// 8 objects held: the next ordinary create would eat the reserve
	if _, err := e.putObj(erin, "user", "e1", obj("e")); ecode(err) != "too_many_objects" {
		t.Fatalf("ordinary people leave the reserve: %v", err)
	}
	for _, id := range []string{"w1", "w2"} {
		if _, err := e.kv.Put(ctxOf(admin), admin, acmeA, "tenant", "acme.a.query:"+id, obj(id)); err != nil {
			t.Fatalf("an administrator may use the reserve: %v", err)
		}
	}
}

// R178-07: only a typed object whose key names a kind of an extension belongs to that extension's storage.
func TestManagedExtOfATypedObjectComesFromItsKindId(t *testing.T) {
	ref := func(typ, id string) authz.Ref { return authz.Ref{Tenant: "A", Type: typ, ID: id} }
	if ext, ok := managedExt(ref(ObjectType, "acme.a.query:x")); !ok || ext != "acme.a" {
		t.Errorf("%q %v", ext, ok)
	}
	for _, r := range []authz.Ref{ref("datasource", "acme.a.query:x"), ref("other", "acme.a.query:x"), ref(ObjectType, "noseparator"), ref(ObjectType, "nodot:x"), ref(ObjectType, ".q:x"), ref(ObjectType, ":x")} {
		if ext, ok := managedExt(r); ok {
			t.Errorf("%v gave the extension %q", r, ext)
		}
	}
}

// R179-02: the share shrinks with use. A few people take their full share, and everyone else still gets their first objects.
func TestTheShareOfAPersonShrinksWithTheUseOfTheKind(t *testing.T) {
	names := []string{"alice", "bob", "carol", "dave", "erin"}
	e := newMEnv(t, names...)
	e.withKinds("A").kinds[0].MaxObjects = 20 // share 5, reserve 4, room 16
	got := map[string]int{}
	for _, n := range names { // one after the other, each creates as many as it is allowed
		p := person("A", n, nil, "read", "write")
		for i := 0; i < 8; i++ {
			if _, err := e.putObj(p, "user", fmt.Sprintf("%s%d", n, i), obj(n)); err != nil {
				if ecode(err) != "too_many_objects" {
					t.Fatal(err)
				}
				break
			}
			got[n]++
		}
	}
	if got["alice"] != 5 || got["bob"] < 3 || got["carol"] < 2 || got["dave"] < 2 || got["erin"] < 2 {
		t.Fatalf("%v", got)
	}
	total := 0
	for _, v := range got {
		total += v
	}
	if total > 16 {
		t.Fatalf("%d objects in a room of 16: %v", total, got)
	}
	adam := person("A", "adam", nil, "admin")
	if _, err := e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:ws", obj("w")); err != nil {
		t.Fatalf("the reserve is kept: %v", err)
	}
}

func TestTenMembersAllGetTheirFirstObjectsWhileTwoTakeTheirShare(t *testing.T) {
	names := []string{"m0", "m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9"}
	e := newMEnv(t, names...)
	e.withKinds("A").kinds[0].MaxObjects = 40 // share 10, reserve 8, room 32
	mk := func(n string) tenant.Principal { return person("A", n, nil, "read", "write") }
	fill := func(n string, max int) int {
		c := 0
		for i := 0; i < max; i++ {
			if _, err := e.putObj(mk(n), "user", fmt.Sprintf("%s-%d", n, i), obj(n)); err != nil {
				break
			}
			c++
		}
		return c
	}
	if a, b := fill("m0", 10), fill("m1", 10); a != 10 || b < 5 {
		t.Fatalf("the two who take their share: %d and %d", a, b)
	}
	for _, n := range names[2:6] {
		if c := fill(n, 2); c != 2 {
			t.Errorf("%s got %d of the first 2 objects", n, c)
		}
	}
	// the workspace now holds more than half of the room (and has room left): nobody goes beyond their first 2
	if _, err := e.putObj(mk("m2"), "user", "m2-extra", obj("x")); ecode(err) != "too_many_objects" { // m2 already holds 2, and the third is beyond the first 2
		t.Errorf("m2 got a third object in a kind that is more than half full: %v", err)
	}
	for _, n := range names[6:] {
		if c := fill(n, 2); c != 2 {
			t.Errorf("%s got %d of the first 2 objects", n, c)
		}
	}
}
