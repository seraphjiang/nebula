package extkv

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// G10.2: export and import of the objects of one kind as a bundle. The import is a put of every object, so these tests mostly prove that nothing a
// put refuses gets in through a bundle, and that a bundle crosses no person, workspace or extension boundary a single object would not.

const (
	expURL = "/v1/ext-objects/acme.a.query/export"
	impURL = "/v1/ext-objects/acme.a.query/import"
	sQuery = "/v1/ext-storage/acme.a/user/acme.a.query:"
)

type bundleOut struct {
	Format string
	Kind   struct {
		ID      string
		Version int
	}
	Truncated bool
	Items     []struct {
		ID    string
		Value json.RawMessage
	}
}

func (h *objHTTP) put(tok, id, name string) {
	h.t.Helper()
	if c, b := h.do(tok, "PUT", sQuery+id, `{"value":{"name":"`+name+`","expr":"up"}}`); c != 200 {
		h.t.Fatalf("put %s: %d %s", id, c, b)
	}
}

func (h *objHTTP) exportRaw(tok, q string) string {
	h.t.Helper()
	c, b := h.do(tok, "GET", expURL+q, "")
	if c != 200 {
		h.t.Fatalf("export: %d %s", c, b)
	}
	return b
}

func (h *objHTTP) export(tok, q string) bundleOut {
	h.t.Helper()
	b := h.exportRaw(tok, q)
	var out bundleOut
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func imp(bundle string, opts string) string { return `{"bundle":` + bundle + opts + `}` }

func bun(ver int, items ...string) string {
	return fmt.Sprintf(`{"format":"nebula.objects/1","kind":{"id":"acme.a.query","version":%d},"items":[%s]}`, ver, strings.Join(items, ","))
}

func it(id, name string) string {
	return `{"id":"` + id + `","value":{"name":"` + name + `","expr":"up"}}`
}

func TestExportAndImportRoundTripAcrossPeopleAndWorkspaces(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A", "B").kinds[0].MaxObjects = 20
	ta, tb := h.mint("alice", acmeA), h.mint("bob", acmeA)
	h.put(ta, "q1", "one")
	h.put(ta, "q2", "two")
	b := h.export(ta, "?scope=user")
	if b.Format != "nebula.objects/1" || b.Kind.ID != "acme.a.query" || b.Kind.Version != 2 || len(b.Items) != 2 || b.Items[0].ID != "q1" {
		t.Fatalf("%+v", b)
	}
	// bob imports alice's bundle as his own private objects; the values are the same
	raw := `{"bundle":` + h.exportRaw(ta, "?scope=user") + `}`
	if c, r := h.do(tb, "POST", impURL, raw); c != 200 || !strings.Contains(r, `"created":2`) || !strings.Contains(r, `"applied":true`) {
		t.Fatalf("import: %d %s", c, r)
	}
	got := h.export(tb, "?scope=user")
	if len(got.Items) != 2 || string(got.Items[1].Value) != string(b.Items[1].Value) {
		t.Fatalf("round trip: %+v", got)
	}
	// they are bob's: alice still has hers, and changing bob's leaves alice's alone
	if c, r := h.do(tb, "PUT", sQuery+"q1", `{"value":{"name":"bobs","expr":"up"}}`); c != 200 {
		t.Fatal(c, r)
	}
	if a := h.export(ta, "?scope=user"); !strings.Contains(string(a.Items[0].Value), `"one"`) {
		t.Fatalf("alice's changed: %+v", a)
	}
	// another workspace: the bundle goes into the workspace of an administrator of B as a workspace object (plain session, admin)
	mb := person("B", "mallory", nil, "admin")
	if _, err := h.e.kv.Get(ctxOf(mb), mb, acmeA, "tenant", "acme.a.query:q1"); err != nil {
		t.Fatal(err)
	}
	items, _ := h.e.kv.List(ctxOf(mb), mb, acmeA, "tenant", "acme.a.query:", 50)
	if len(items) != 0 {
		t.Fatalf("workspace B saw objects of A: %d", len(items))
	}
}

func TestImportDryRunStoresNothingAndAnswersTheReport(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	h.put(ta, "old", "old")
	body := imp(bun(2, it("old", "x"), it("n1", "a")), "")
	c, r := h.do(ta, "POST", impURL+"?dryRun=true", body)
	if c != 200 || !strings.Contains(r, `"dryRun":true`) || !strings.Contains(r, `"applied":false`) || !strings.Contains(r, `"created":1`) || !strings.Contains(r, `"skipped":1`) {
		t.Fatalf("%d %s", c, r)
	}
	if n := len(h.export(ta, "").Items); n != 1 {
		t.Fatalf("a dry run stored %d objects", n)
	}
	// the real import answers the same counts
	if c, r2 := h.do(ta, "POST", impURL, body); c != 200 || !strings.Contains(r2, `"created":1`) || !strings.Contains(r2, `"skipped":1`) || !strings.Contains(r2, `"applied":true`) {
		t.Fatalf("%d %s", c, r2)
	}
	// replace changes an existing one; without it the value stays
	if v := h.export(ta, "?scope=user").Items[1].Value; !strings.Contains(string(v), `"old"`) {
		t.Fatalf("skipped was changed: %s", v)
	}
	if c, r2 := h.do(ta, "POST", impURL, imp(bun(2, it("old", "x")), `,"replace":true`)); c != 200 || !strings.Contains(r2, `"updated":1`) {
		t.Fatalf("%d %s", c, r2)
	}
	if v := h.export(ta, "?scope=user").Items[1].Value; !strings.Contains(string(v), `"x"`) {
		t.Fatalf("replace: %s", v)
	}
}

func TestOneInvalidObjectRefusesTheWholeImportAndNamesNoValue(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	const secret = "SENTINEL-SECRET-VALUE"
	bad := `{"id":"bad","value":{"name":"` + secret + `","expr":"up","limit":5000}}`
	body := imp(bun(2, it("ok1", "a"), bad, `{"id":"bad2","value":{"name":"n"}}`), "")
	c, r := h.do(ta, "POST", impURL, body)
	if c != 422 || strings.Contains(r, secret) || !strings.Contains(r, "nothing was written") {
		t.Fatalf("%d %s", c, r)
	}
	if n := len(h.export(ta, "").Items); n != 0 {
		t.Fatalf("the good object was written: %d", n)
	}
	// the dry run lists every problem
	c, r = h.do(ta, "POST", impURL+"?dryRun=true", body)
	if c != 200 || strings.Contains(r, secret) || !strings.Contains(r, `"invalid":2`) || !strings.Contains(r, `"status":"invalid"`) {
		t.Fatalf("%d %s", c, r)
	}
}

func TestABundleIsCheckedForShapeSizeAndKind(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	many := make([]string, BundleMaxItems+1)
	for i := range many {
		many[i] = it(fmt.Sprintf("m%d", i), "n")
	}
	cases := map[string]string{
		"format":      imp(strings.Replace(bun(2, it("a", "n")), "nebula.objects/1", "other/1", 1), ""),
		"other kind":  imp(strings.Replace(bun(2, it("a", "n")), `"acme.a.query"`, `"acme.a.other"`, 1), ""),
		"newer":       imp(bun(3, it("a", "n")), ""),
		"empty":       imp(bun(2), ""),
		"too many":    imp(bun(2, many...), ""),
		"scope":       imp(bun(2, it("a", "n")), `,"scope":"role"`),
		"unknown key": imp(bun(2, it("a", "n")), `,"owner":"bob"`),
		"dup id":      imp(bun(2, it("a", "n"), it("a", "m")), ""),
		"path id":     imp(bun(2, it("../x", "n")), ""),
		"colon id":    imp(bun(2, it("k:x", "n")), ""),
		"long id":     imp(bun(2, it(strings.Repeat("a", 81), "n")), ""),
		"empty id":    imp(bun(2, it("", "n")), ""),
		"not an obj":  imp(bun(2, `{"id":"a","value":[1]}`), ""),
		"extra field": imp(bun(2, `{"id":"a","value":{"name":"n","expr":"e","owner":"bob"}}`), ""),
		"null value":  imp(bun(2, `{"id":"a","value":null}`), ""),
		"no bundle":   `{}`,
		"not json":    `[`,
		"wrong type":  imp(bun(2, it("a", "n")), `,"replace":"yes"`),
	}
	for name, body := range cases {
		if c, r := h.do(ta, "POST", impURL, body); c != 422 && c != 400 {
			t.Errorf("%s: %d %s", name, c, r)
		}
	}
	if n := len(h.export(ta, "").Items); n != 0 {
		t.Fatalf("a refused bundle wrote %d objects", n)
	}
	// an older bundle is checked against the installed schema and written under the installed version
	if c, r := h.do(ta, "POST", impURL, imp(bun(1, it("old", "n")), "")); c != 200 {
		t.Fatalf("older version: %d %s", c, r)
	}
	if c, r := h.do(ta, "GET", "/v1/ext-objects/acme.a.query", ""); c != 200 || strings.Contains(r, `"stale":true`) {
		t.Fatalf("%d %s", c, r)
	}
}

func TestImportRespectsTheKindRoomAsAWhole(t *testing.T) {
	h := newObjHTTP(t)
	h.e.kv.limits = func() (int, int) { return 262144, 1000 }
	ta := h.mint("alice", acmeA)
	// maxObjects 3: one person may hold 2; three new objects together do not fit although each would alone
	c, r := h.do(ta, "POST", impURL, imp(bun(2, it("a", "n"), it("b", "n"), it("c", "n")), ""))
	if c != 409 || !strings.Contains(r, "too_many_objects") {
		t.Fatalf("%d %s", c, r)
	}
	if n := len(h.export(ta, "").Items); n != 0 {
		t.Fatalf("a refused import wrote %d", n)
	}
	if c, r := h.do(ta, "POST", impURL+"?dryRun=true", imp(bun(2, it("a", "n"), it("b", "n"), it("c", "n")), "")); c != 409 {
		t.Fatalf("the dry run answers as the import: %d %s", c, r)
	}
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("a", "n"), it("b", "n")), "")); c != 200 {
		t.Fatalf("two fit: %d %s", c, r)
	}
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("c", "n")), "")); c != 409 || !strings.Contains(r, "one person may hold") {
		t.Fatalf("a third: %d %s", c, r)
	}
}

func TestImportNeverWidensAccess(t *testing.T) {
	h := newObjHTTP(t)
	ta, tb, tab := h.mint("alice", acmeA), h.mint("bob", acmeA), h.mint("alice", "acme.b")
	tc, tcb := h.mint("alice", "acme.c"), h.mint("bob", "acme.c")
	h.put(ta, "q1", "alices")
	// a workspace object needs an administrator: an extension token carries none, and a plain member session is no extension
	for _, tok := range []string{ta, tb} {
		if c, r := h.do(tok, "POST", impURL, imp(bun(2, it("w", "n")), `,"scope":"tenant"`)); c != 403 && c != 422 {
			t.Errorf("a member imported a workspace object: %d %s", c, r)
		}
	}
	if c, r := h.do("alice", "POST", impURL, imp(bun(2, it("s", "n")), "")); c != 403 || !strings.Contains(r, "ext_caller_required") {
		t.Errorf("a session without the extension: %d %s", c, r)
	}
	// the operator (plain admin session) may import a workspace object, and everyone reads it
	if c, r := h.do("adam", "POST", impURL, imp(bun(2, it("ws", "shared")), `,"scope":"tenant"`)); c != 200 {
		t.Fatalf("operator: %d %s", c, r)
	}
	if b := h.export(tb, "?scope=tenant"); len(b.Items) != 1 || b.Items[0].ID != "ws" {
		t.Fatalf("bob sees %+v", b)
	}
	// bob's export holds none of alice's private objects, and his import cannot replace them
	if b := h.export(tb, "?scope=user"); len(b.Items) != 0 {
		t.Fatalf("bob exported alice's objects: %+v", b)
	}
	if c, _ := h.do(tb, "POST", impURL, imp(bun(2, it("q1", "bobs")), `,"replace":true`)); c != 200 {
		t.Fatal("bob's own q1 is his own object")
	}
	if v := h.export(ta, "?scope=user").Items[0].Value; !strings.Contains(string(v), "alices") {
		t.Fatalf("bob's import changed alice's object: %s", v)
	}
	// another extension: no grant, no export; with the grant an export holds what the person may read, and it never imports
	if c, r := h.do(tab, "GET", expURL, ""); c != 403 || !strings.Contains(r, "ext_storage_not_granted") {
		t.Errorf("acme.b without a grant: %d %s", c, r)
	}
	if c, r := h.do(tc, "GET", expURL, ""); c != 200 || !strings.Contains(r, "alices") {
		t.Errorf("acme.c with kv:read:acme.a, for alice: %d %s", c, r)
	}
	if c, r := h.do(tcb, "GET", expURL, ""); c != 200 || strings.Contains(r, "alices") {
		t.Errorf("a grant to the extension is not a grant to the person: %d %s", c, r)
	}
	for _, tok := range []string{tab, tc} {
		if c, r := h.do(tok, "POST", impURL, imp(bun(2, it("x", "n")), "")); c != 403 || !strings.Contains(r, "ext_storage_foreign_write") {
			t.Errorf("a foreign import: %d %s", c, r)
		}
		if c, r := h.do(tok, "POST", impURL+"?dryRun=true", imp(bun(2, it("x", "n")), "")); c != 403 {
			t.Errorf("a foreign dry run: %d %s", c, r)
		}
	}
	// no credentials, and a kind that is not there
	if c, _ := h.do("nobody", "POST", impURL, imp(bun(2, it("x", "n")), "")); c != 401 {
		t.Errorf("no credentials: %d", c)
	}
	if c, _ := h.do(ta, "POST", "/v1/ext-objects/acme.a.nope/import", imp(bun(2, it("x", "n")), "")); c != 404 {
		t.Errorf("no such kind: %d", c)
	}
	if c, _ := h.do(ta, "GET", "/v1/ext-objects/acme.a.nope/export", ""); c != 404 {
		t.Errorf("no such kind: %d", c)
	}
}

func TestImportKeepsTheProvisioningMarkAndIsAudited(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	h.e.kv.SetAudit(h.e.aud)
	adam := person("A", "adam", nil, "admin")
	pctx := tenant.WithProvisioning(ctxOf(adam))
	if _, err := h.e.kv.Put(pctx, adam, acmeA, "tenant", "acme.a.query:prov", obj("prov")); err != nil {
		t.Fatal(err)
	}
	if c, r := h.do("adam", "POST", impURL+"?dryRun=true", imp(bun(2, it("prov", "x")), `,"scope":"tenant","replace":true`)); c != 200 || !strings.Contains(r, `"invalid":1`) || !strings.Contains(r, "managed by provisioning") {
		t.Fatalf("a provisioned object is replaced by an import: %d %s", c, r)
	}
	if c, r := h.do("adam", "POST", impURL, imp(bun(2, it("prov", "x")), `,"scope":"tenant","replace":true`)); c != 422 || !strings.Contains(r, "managed by provisioning") {
		t.Fatalf("%d %s", c, r)
	}
	// audit: the export and the import are recorded with counts and never a value
	h.put(ta, "q1", "SENTINEL-AUDIT")
	h.export(ta, "")
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("n1", "SENTINEL-AUDIT")), "")); c != 200 {
		t.Fatal(c, r)
	}
	var got []string
	for _, e := range h.e.aud.e {
		if strings.HasPrefix(e.Action, "extobjects.") {
			b, _ := json.Marshal(e)
			if strings.Contains(string(b), "SENTINEL-AUDIT") {
				t.Errorf("a value in the audit: %s", b)
			}
			got = append(got, e.Action+"/"+e.Outcome)
		}
	}
	if strings.Join(got, ",") != "extobjects.import/refused,extobjects.export/ok,extobjects.import/ok" {
		t.Fatalf("%v", got)
	}
}

func TestAnExportIsBoundedAndSaysWhenItIsCut(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 600
	adam := person("A", "adam", nil, "admin")
	for i := 0; i < BundleMaxItems+3; i++ {
		if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", fmt.Sprintf("acme.a.query:w%04d", i), obj("w")); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	b := h.export("adam", "")
	if len(b.Items) != BundleMaxItems || !b.Truncated {
		t.Fatalf("%d items, truncated %v", len(b.Items), b.Truncated)
	}
}

// The API layer already refuses a malformed request from the spec; the service is also called directly, so its own checks stand alone.
func TestObjectImportChecksTheBundleItselfWhenCalledDirectly(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A")
	ctx := extCtx(alice, acmeA)
	mk := func(f func(*ImportRequest)) error {
		r := ImportRequest{Bundle: Bundle{Format: BundleFormat, Kind: BundleKind{ID: "acme.a.query", Version: 2}, Items: []BundleObject{{ID: "a", Value: obj("a")}}}}
		f(&r)
		_, err := e.kv.objectImport(ctx, alice, "acme.a.query", r, true)
		return err
	}
	if err := mk(func(r *ImportRequest) {}); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*ImportRequest){
		"format": func(r *ImportRequest) { r.Bundle.Format = "x/1" },
		"scope":  func(r *ImportRequest) { r.Scope = "role" },
		"many": func(r *ImportRequest) {
			for i := 0; i < BundleMaxItems; i++ {
				r.Bundle.Items = append(r.Bundle.Items, BundleObject{ID: fmt.Sprintf("m%d", i), Value: obj("m")})
			}
		},
	} {
		if err := mk(f); ecode(err) != "validation_failed" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnExportStopsAtTheByteBound(t *testing.T) {
	h := newObjHTTP(t)
	old := bundleMaxBytes
	bundleMaxBytes = 120 // two small objects fit, the third does not
	t.Cleanup(func() { bundleMaxBytes = old })
	ta := h.mint("alice", acmeA)
	for _, id := range []string{"a", "b"} {
		h.put(ta, id, id)
	}
	h.e.kv.limits = func() (int, int) { return 262144, 1000 }
	if b := h.export(ta, ""); len(b.Items) != 2 || b.Truncated {
		t.Fatalf("%+v", b)
	}
	bundleMaxBytes = 30
	if b := h.export(ta, ""); len(b.Items) != 1 || !b.Truncated {
		t.Fatalf("%+v", b)
	}
}

// Every object alone fits; together they do not. The room is checked for the whole bundle: the person's share, the kind's room, the reserve and
// the extension's whole share.
func TestImportChecksTheCombinedRoomNotOnlyEachObject(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	h.put(ta, "a", "a")
	// own 1 of a share of 2: one more fits, two do not
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("b", "n"), it("c", "n")), "")); c != 409 || !strings.Contains(r, "too_many_objects") {
		t.Fatalf("share: %d %s", c, r)
	}
}

func TestImportChecksTheKindRoomForTheWholeBundle(t *testing.T) {
	h := newObjHTTP(t)
	// the kind's room (3): the administrator holds 2 workspace objects, two more do not fit although one does
	adam := person("A", "adam", nil, "admin")
	for _, id := range []string{"w1", "w2"} {
		if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:"+id, obj(id)); err != nil {
			t.Fatal(err)
		}
	}
	if c, r := h.do("adam", "POST", impURL, imp(bun(2, it("w3", "n"), it("w4", "n")), `,"scope":"tenant"`)); c != 409 || strings.Contains(r, "import_stopped") {
		t.Fatalf("kind room: %d %s", c, r)
	}
	if n := len(h.export("adam", "?scope=tenant").Items); n != 2 {
		t.Fatalf("a refused import wrote %d of the objects", n-2)
	}
	if c, r := h.do("adam", "POST", impURL, imp(bun(2, it("w3", "n")), `,"scope":"tenant"`)); c != 200 {
		t.Fatalf("one fits: %d %s", c, r)
	}
}

func TestImportLeavesTheReserveAndTheExtensionShareForTheWholeBundle(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 10 // share 2, reserve 2
	people := map[string]string{}
	for _, n := range []string{"alice", "bob"} {
		people[n] = h.mint(n, acmeA)
	}
	for i, tok := range []string{people["alice"], people["alice"], people["bob"], people["bob"]} {
		h.put(tok, fmt.Sprintf("p%d", i), "x")
	}
	adam := person("A", "adam", nil, "admin")
	for i := 0; i < 3; i++ { // 7 held: a person may add one (7+1+2 = 10), not two
		if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", fmt.Sprintf("acme.a.query:w%d", i), obj("w")); err != nil {
			t.Fatal(err)
		}
	}
	ce := person("A", "carol", nil, "read", "write")
	cx := extCtx(ce, acmeA)
	two := ImportRequest{Bundle: Bundle{Format: BundleFormat, Kind: BundleKind{ID: "acme.a.query", Version: 2}, Items: []BundleObject{{ID: "c1", Value: obj("c")}, {ID: "c2", Value: obj("c")}}}}
	if _, err := h.e.kv.objectImport(cx, ce, "acme.a.query", two, true); ecode(err) != "too_many_objects" {
		t.Fatalf("two would eat the reserve: %v", err)
	}
	two.Bundle.Items = two.Bundle.Items[:1]
	if _, err := h.e.kv.objectImport(cx, ce, "acme.a.query", two, true); err != nil {
		t.Fatalf("one fits: %v", err)
	}
	// the extension's whole share: maxKeys 1 allows 10 keys in all
	h2 := newObjHTTP(t)
	h2.e.withKinds("A").kinds[0].MaxObjects = 100
	h2.e.kv.limits = func() (int, int) { return 262144, 1 }
	for i := 0; i < ExtTotalKeysFactor-1; i++ {
		if _, err := h2.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", fmt.Sprintf("acme.a.query:k%d", i), obj("k")); err != nil {
			t.Fatal(err)
		}
	}
	req := ImportRequest{Scope: "tenant", Bundle: Bundle{Format: BundleFormat, Kind: BundleKind{ID: "acme.a.query", Version: 2}, Items: []BundleObject{{ID: "z1", Value: obj("z")}, {ID: "z2", Value: obj("z")}}}}
	if _, err := h2.e.kv.objectImport(ctxOf(adam), adam, "acme.a.query", req, true); ecode(err) != "extension_storage_full" {
		t.Fatalf("two would pass the extension's share: %v", err)
	}
}

// R180-01: the person's objects are counted once for an import, not again for every object of the bundle.
func TestABigImportIsNotSlowedByWhatThePersonAlreadyHolds(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 10000 // a share of 2500 for one person
	h.e.kv.limits = func() (int, int) { return 262144, 100000 }
	ta := h.mint("alice", acmeA)
	bundle := func(from int) string {
		items := make([]string, 500)
		for i := range items {
			items[i] = it(fmt.Sprintf("o%05d", from+i), "n")
		}
		return imp(bun(2, items...), "")
	}
	for from := 0; from < 1500; from += 500 { // 1500 objects held
		if c, r := h.do(ta, "POST", impURL, bundle(from)); c != 200 {
			t.Fatalf("seed %d: %d %s", from, c, r)
		}
	}
	for _, dry := range []bool{true, false} {
		url := impURL
		if dry {
			url += "?dryRun=true"
		}
		start := time.Now()
		c, r := h.do(ta, "POST", url, bundle(1500))
		took := time.Since(start)
		if c != 200 || !strings.Contains(r, `"created":500`) {
			t.Fatalf("dry %v: %d %s", dry, c, r)
		}
		if took > time.Second && !raceDetector { // 2.2 s and 4.8 s before the fix, a few tens of milliseconds after
			t.Errorf("an import of 500 objects with 1500 held took %v (dry run %v)", took, dry)
		}
	}
	// the room still holds for the whole: 2000 are held, 500 more make the share of 2500, one more bundle is past it
	if c, r := h.do(ta, "POST", impURL, bundle(2000)); c != 200 {
		t.Fatalf("up to the share: %d %s", c, cut(r))
	}
	if c, r := h.do(ta, "POST", impURL, bundle(2500)); c != 409 {
		t.Fatalf("past the share: %d %s", c, cut(r))
	}
}

// R180-02: an id that makes the key longer than the storage takes is refused in the rehearsal and the put, so a bundle that passes the dry run is not
// written halfway.
func TestAnIdThatMakesTheKeyTooLongIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	h := newObjHTTP(t)
	ext := "acme." + strings.Repeat("e", 26)
	kindID := ext + "." + strings.Repeat("k", 32) // 64 characters
	ks, err := manifest.ParseObjects(json.RawMessage(`[{"id":"`+kindID+`","version":1,"title":"Long","schema":{"type":"object","properties":{"name":{"type":"string","maxLength":40}}}}]`), ext)
	if err != nil {
		t.Fatal(err)
	}
	h.e.kv.SetKinds(&stubKinds{kinds: ks, tenants: map[string]bool{"A": true}})
	url := "/v1/ext-objects/" + kindID + "/import"
	item := func(id string) string { return `{"id":"` + id + `","value":{"name":"n"}}` }
	bndl := func(ids ...string) string {
		var its []string
		for _, id := range ids {
			its = append(its, item(id))
		}
		return fmt.Sprintf(`{"bundle":{"format":"nebula.objects/1","kind":{"id":"%s","version":1},"items":[%s]},"scope":"tenant"}`, kindID, strings.Join(its, ","))
	}
	ok, edge, over := "fine", strings.Repeat("e", 128-65), strings.Repeat("o", 128-64) // keys of 69, 128 and 129 characters
	for _, scope := range []string{"tenant", "user"} {
		body := strings.Replace(bndl(ok, edge, over), `"scope":"tenant"`, `"scope":"`+scope+`"`, 1)
		tok := "adam" // the operator's session reaches the storage of any extension
		c, r := h.do(tok, "POST", url+"?dryRun=true", body)
		if c != 200 || !strings.Contains(r, `"invalid":1`) || !strings.Contains(r, "longer than 128 characters") || !strings.Contains(r, `"created":2`) {
			t.Fatalf("%s dry run: %d %s", scope, c, r)
		}
		if c, r := h.do(tok, "POST", url, body); c != 422 || strings.Contains(r, "import_stopped") || !strings.Contains(r, "nothing was written") {
			t.Fatalf("%s real: %d %s", scope, c, r)
		}
		if c, r := h.do(tok, "GET", "/v1/ext-objects/"+kindID, ""); c != 200 || strings.Contains(r, `"id":"fine"`) {
			t.Fatalf("%s: the good objects of a refused bundle were written: %s", scope, r)
		}
	}
	// without the long one the bundle imports, the edge key included
	for _, scope := range []string{"tenant", "user"} {
		if c, r := h.do("adam", "POST", url, strings.Replace(bndl(ok, edge), `"scope":"tenant"`, `"scope":"`+scope+`"`, 1)); c != 200 || !strings.Contains(r, `"created":2`) {
			t.Fatalf("%s: %d %s", scope, c, cut(r))
		}
	}
	// a single put and its dry run say the same
	adam := person("A", "adam", nil, "admin")
	if _, err := h.e.kv.Put(ctxOf(adam), adam, ext, "tenant", kindID+":"+over, json.RawMessage(`{"name":"n"}`)); ecode(err) != "validation_failed" {
		t.Errorf("put: %v", err)
	}
}

func cut(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// The import counts the person's keys once and still refuses a bundle that would pass the per-person key limit (R180-01).
func TestAnImportPastThePersonKeyLimitIsRefusedAsAWhole(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 100
	h.e.kv.limits = func() (int, int) { return 262144, 3 }
	ta := h.mint("alice", acmeA)
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("a", "n"), it("b", "n")), "")); c != 200 {
		t.Fatalf("two of three keys: %d %s", c, r)
	}
	for _, url := range []string{impURL + "?dryRun=true", impURL} {
		c, r := h.do(ta, "POST", url, imp(bun(2, it("c", "n"), it("d", "n")), ""))
		if c != 409 || !strings.Contains(r, "too_many_keys") {
			t.Fatalf("%s: a bundle past the key limit: %d %s", url, c, cut(r))
		}
	}
	if c, r := h.do(ta, "POST", impURL, imp(bun(2, it("c", "n")), "")); c != 200 {
		t.Fatalf("the last key: %d %s", c, r)
	}
}

// Two imports of the same kind at the same time never write past the room: the kind is locked for the count and the writes (R180-01).
func TestTwoImportsAtOnceNeverPassTheKindRoom(t *testing.T) {
	for round := 0; round < 12; round++ {
		h := newObjHTTP(t)
		h.e.withKinds("A").kinds[0].MaxObjects = 3 // room for three, two for each person: both cannot have their two
		h.e.kv.limits = func() (int, int) { return 262144, 100000 }
		var wg sync.WaitGroup
		for _, who := range []string{"alice", "bob"} {
			tk := h.mint(who, acmeA)
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.do(tk, "POST", impURL, imp(bun(2, it(who+"1", "n"), it(who+"2", "n")), ""))
			}()
		}
		wg.Wait()
		total := 0
		for _, who := range []string{"alice", "bob"} {
			c, r := h.do(h.mint(who, acmeA), "GET", expURL, "")
			if c != 200 {
				t.Fatalf("export %s: %d", who, c)
			}
			total += strings.Count(r, `"id":"`+who)
		}
		if total > 3 {
			t.Fatalf("round %d: %d objects of a kind with room for 3", round, total)
		}
	}
}
