package extkv

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/manifest"
)

// G10.3 (server part): an export comes in pages with a `next` token, in a stable order, each page a new access decision; a bundle too large for one
// request is imported in pages, each checked and applied as its own all-or-nothing import, and a dry run of the later pages carries what the earlier
// ones would add so the room of the kind is checked for all of them.

type pageOut struct {
	Next      string
	Truncated bool
	Items     []struct{ ID string }
}

func (h *objHTTP) page(tok, q string) (int, pageOut, string) {
	h.t.Helper()
	c, b := h.do(tok, "GET", expURL+q, "")
	var out pageOut
	_ = json.Unmarshal([]byte(b), &out)
	return c, out, b
}

// walk follows next from the first page and returns every id in the order given.
func (h *objHTTP) walk(tok, q string, maxPages int) ([]string, int) {
	h.t.Helper()
	var ids []string
	after, pages := "", 0
	for {
		qq := q
		if after != "" {
			qq += "&after=" + after
		}
		c, p, raw := h.page(tok, qq)
		if c != 200 {
			h.t.Fatalf("page %d: %d %s", pages, c, raw)
		}
		pages++
		if pages > maxPages {
			h.t.Fatalf("more than %d pages", maxPages)
		}
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		if p.Next == "" {
			if p.Truncated {
				h.t.Fatal("truncated without next")
			}
			return ids, pages
		}
		if !p.Truncated {
			h.t.Fatal("next without truncated")
		}
		after = p.Next
	}
}

func (h *objHTTP) seedTenant(n int, prefix string) []string {
	h.t.Helper()
	adam := person("A", "adam", nil, "admin")
	var ids []string
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%s%04d", prefix, i)
		if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:"+id, obj("w")); err != nil {
			h.t.Fatalf("%s: %v", id, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestAnExportOfMoreThanOnePageIsWalkedOnceInKeyOrder(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	want := h.seedTenant(620, "w")
	ids, pages := h.walk("adam", "?scope=tenant", 5)
	if pages != 2 || len(ids) != 620 || !sort.StringsAreSorted(ids) || strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("%d pages, %d ids", pages, len(ids))
	}
	// a smaller page size, and a page that ends exactly at the end has no next
	ids, pages = h.walk("adam", "?scope=tenant&limit=100", 8)
	if pages != 7 || len(ids) != 620 {
		t.Fatalf("%d pages, %d ids", pages, len(ids))
	}
	ids, pages = h.walk("adam", "?scope=tenant&limit=310", 3)
	if pages != 2 || len(ids) != 620 {
		t.Fatalf("exact pages: %d pages, %d ids", pages, len(ids))
	}
	if c, _, _ := h.page("adam", "?scope=tenant&limit=620"); c != 422 { // above the largest page: the spec refuses it
		t.Fatalf("limit 620: %d", c)
	}
}

func TestAnExportPageStopsAtTheByteBoundAndResumesExactly(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	want := h.seedTenant(40, "b")
	old := bundleMaxBytes
	bundleMaxBytes = 100 // a value is about 24 bytes: 4 per page
	t.Cleanup(func() { bundleMaxBytes = old })
	ids, pages := h.walk("adam", "?scope=tenant", 20)
	if len(ids) != 40 || strings.Join(ids, ",") != strings.Join(want, ",") || pages < 10 {
		t.Fatalf("%d ids in %d pages", len(ids), pages)
	}
	// one object larger than the bound still makes a page of its own (no endless empty page)
	bundleMaxBytes = 1
	ids, pages = h.walk("adam", "?scope=tenant", 50)
	if len(ids) != 40 || pages != 40 {
		t.Fatalf("%d ids in %d pages", len(ids), pages)
	}
}

func TestAPagedExportOfBothScopesGivesTheOwnFirstThenTheWorkspacesAndNothingTwice(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	ta := h.mint("alice", acmeA)
	h.put(ta, "a1", "a")
	h.put(ta, "a2", "a")
	h.seedTenant(3, "w")
	for _, lim := range []int{1, 2, 3, 4, 5} {
		ids, _ := h.walk(ta, fmt.Sprintf("?limit=%d", lim), 10)
		if strings.Join(ids, ",") != "a1,a2,w0000,w0001,w0002" {
			t.Fatalf("limit %d: %v", lim, ids)
		}
	}
	// only one scope: the token cannot leave it
	ids, _ := h.walk(ta, "?scope=user&limit=1", 5)
	if strings.Join(ids, ",") != "a1,a2" {
		t.Fatalf("%v", ids)
	}
	_, p, _ := h.page(ta, "?limit=2")
	if c, _, _ := h.page(ta, "?scope=user&limit=1&after="+encodeCursor("tenant", "w0000")); c != 422 {
		t.Errorf("a tenant token on a user export: %d", c)
	}
	_ = p
}

func TestAPageTokenIsOnlyAPositionAndEveryPageAsksTheEngineAgain(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	ta, tb := h.mint("alice", acmeA), h.mint("bob", acmeA)
	h.put(ta, "a1", "SECRETALICE")
	h.put(ta, "a2", "SECRETALICE")
	h.put(tb, "b1", "bob")
	h.seedTenant(3, "w")
	// bob uses a token alice was given: he sees his own objects and the workspace's after that position, nothing of alice's
	_, p, _ := h.page(ta, "?limit=1")
	_, raw := h.do(tb, "GET", expURL+"?limit=5&after="+p.Next, "")
	if strings.Contains(raw, "SECRETALICE") || strings.Contains(raw, `"a2"`) {
		t.Fatalf("a token opened alice's objects to bob: %s", raw)
	}
	// deleting before the next page removes it from the page; creating after the position adds it; nothing is repeated
	adam := person("A", "adam", nil, "admin")
	_, p, _ = h.page("adam", "?scope=tenant&limit=1")
	if err := h.e.kv.Delete(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:w0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:w0000a", obj("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.kv.Put(ctxOf(adam), adam, acmeA, "tenant", "acme.a.query:a-before", obj("early")); err != nil {
		t.Fatal(err)
	}
	_, rest, _ := h.page("adam", "?scope=tenant&after="+p.Next)
	var got []string
	for _, it := range rest.Items {
		got = append(got, it.ID)
	}
	if strings.Join(got, ",") != "w0000a,w0002" {
		t.Fatalf("%v", got)
	}
	// a grant taken away between two pages is gone from the next page: alice lends bob an object, he reads the first page, alice takes it back
	h.put(ta, "zs1", "lent")
	alice := person("A", "alice", nil, "read", "write")
	ref := authz.Ref{Tenant: "A", Type: ObjectType, ID: h.e.storedIn(alice, acmeA, "acme.a.query:zs1")}
	if _, err := h.e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	_, p1, _ := h.page(tb, "?scope=tenant&limit=2")
	if len(p1.Items) != 2 || p1.Next == "" {
		t.Fatalf("first page for bob: %+v", p1)
	}
	if _, all, _ := h.page(tb, "?scope=tenant"); !strings.Contains(fmt.Sprint(all.Items), "zs1") {
		t.Fatalf("the lent object is not listed for bob: %+v", all)
	}
	if err := h.e.eng.Revoke(bg, authz.FromTenant(alice), ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, after := range []string{"", "&after=" + p1.Next} {
		if _, p, raw := h.page(tb, "?scope=tenant"+after); strings.Contains(raw, "zs1") {
			t.Fatalf("the taken back object is in the page%s: %+v", after, p)
		}
	}
}

func TestPageTokensAreCheckedAndLimitsClamped(t *testing.T) {
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	h.put(ta, "a1", "a")
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, tok := range map[string]string{"not base64": "!!!", "empty payload": enc(""), "no colon": enc("uabc"), "unknown scope": enc("x:a1"), "empty id": enc("u:"), "long id": enc("u:" + strings.Repeat("a", MaxObjectKey+1))} {
		if c, _, _ := h.page(ta, "?after="+tok); c != 422 && c != 400 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if c, _, _ := h.page(ta, "?after=a%20b"); c != 422 && c != 400 {
		t.Errorf("token with a space: %d", c)
	}
	for _, q := range []string{"?limit=0", "?limit=-1", "?limit=501", "?limit=x"} {
		if c, _, _ := h.page(ta, q); c != 200 && c != 422 && c != 400 {
			t.Errorf("%s: %d", q, c)
		}
	}
	if _, p, _ := h.page(ta, "?limit=1"); len(p.Items) != 1 {
		t.Errorf("limit 1: %d items", len(p.Items))
	}
	// a token for another kind's position is only a position
	if c, _, _ := h.page(ta, "?after="+encodeCursor("user", "zzz")); c != 200 {
		t.Errorf("a valid position past the end: %d", c)
	}
}

func TestAnotherExtensionPagesOnlyWithItsGrantAndSeesOnlyWhatThePersonMay(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	ta, tb, tc, tcb := h.mint("alice", acmeA), h.mint("alice", "acme.b"), h.mint("alice", "acme.c"), h.mint("bob", "acme.c")
	h.seedTenant(6, "w")
	h.put(ta, "a1", "ALICEONLY")
	for _, after := range []string{"", "&after=" + encodeCursor("tenant", "w0001")} {
		if c, b := h.do(tb, "GET", expURL+"?limit=2"+after, ""); c != 403 || !strings.Contains(b, "ext_storage_not_granted") {
			t.Errorf("acme.b without a grant%s: %d %s", after, c, b)
		}
	}
	ids, _ := h.walk(tc, "?limit=3", 6)
	if len(ids) != 7 || ids[0] != "a1" {
		t.Errorf("acme.c with the grant for alice: %v", ids)
	}
	ids, _ = h.walk(tcb, "?limit=3", 6)
	if len(ids) != 6 || strings.Contains(strings.Join(ids, ","), "a1") {
		t.Errorf("acme.c for bob: %v", ids)
	}
}

// A bundle that does not fit one request is imported in pages. Every page is checked and applied on its own; the dry run of the later pages carries
// what the earlier ones would add, so the room is checked for all of them together; a real page never writes past the room.
func TestAPagedImportIsCheckedForAllPagesInTheDryRunAndNeverWritesPastTheRoom(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 10
	pg := func(from, n int) string {
		var items []string
		for i := from; i < from+n; i++ {
			items = append(items, it(fmt.Sprintf("p%02d", i), "n"))
		}
		return bun(2, items...)
	}
	carry := func(o, b int) string { return fmt.Sprintf(`,"scope":"tenant","carry":{"objects":%d,"bytes":%d}`, o, b) }
	var created, bytes int
	for i := 0; i < 3; i++ { // the dry run of three pages of 4: each fits alone, the third does not fit after the two before it
		body := imp(pg(i*4, 4), carry(created, bytes))
		c, r := h.do("adam", "POST", impURL+"?dryRun=true", body)
		if i < 2 {
			var rep struct{ Created, CreatedBytes int }
			if c != 200 || json.Unmarshal([]byte(r), &rep) != nil || rep.Created != 4 || rep.CreatedBytes == 0 {
				t.Fatalf("page %d: %d %s", i, c, r)
			}
			created, bytes = created+rep.Created, bytes+rep.CreatedBytes
			continue
		}
		if c != 409 || !strings.Contains(r, "too_many_objects") {
			t.Fatalf("the third page passes the room of the kind: %d %s", c, r)
		}
	}
	// without the carry the dry run of the third page alone looks fine: the carry is what makes it check the lot
	if c, r := h.do("adam", "POST", impURL+"?dryRun=true", imp(pg(8, 4), `,"scope":"tenant"`)); c != 200 {
		t.Fatalf("%d %s", c, r)
	}
	// the carry is for a dry run only, and bounded
	for name, body := range map[string]string{"real": imp(pg(0, 1), carry(1, 1)), "negative": imp(pg(0, 1), carry(-1, 0)), "huge": imp(pg(0, 1), carry(1, 1<<40))} {
		url := impURL
		if name != "real" {
			url += "?dryRun=true"
		}
		if c, r := h.do("adam", "POST", url, body); c != 422 {
			t.Errorf("carry %s: %d %s", name, c, r)
		}
	}
	// the real import, page by page: two pages are written, the third is refused whole and writes nothing, the first two stay
	for i := 0; i < 2; i++ {
		if c, r := h.do("adam", "POST", impURL, imp(pg(i*4, 4), `,"scope":"tenant"`)); c != 200 {
			t.Fatalf("page %d: %d %s", i, c, r)
		}
	}
	if c, r := h.do("adam", "POST", impURL, imp(pg(8, 4), `,"scope":"tenant"`)); c != 409 {
		t.Fatalf("the third page: %d %s", c, r)
	}
	if n := len(h.export("adam", "?scope=tenant").Items); n != 8 {
		t.Fatalf("%d objects after a refused page, want 8", n)
	}
	// the repeat of a page that was already written skips (or replaces) and is not an error
	if c, r := h.do("adam", "POST", impURL, imp(pg(0, 4), `,"scope":"tenant"`)); c != 200 || !strings.Contains(r, `"skipped":4`) {
		t.Fatalf("%d %s", c, r)
	}
}

// A token resumes after its id in its own scope only; the next scope starts from its first object even when its ids sort before the token's.
func TestAResumedExportStartsTheNextScopeFromItsFirstObject(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	ta := h.mint("alice", acmeA)
	h.put(ta, "zz1", "a")
	h.seedTenant(2, "aa") // aa0000, aa0001 sort before zz1
	ids, _ := h.walk(ta, "?limit=1", 5)
	if strings.Join(ids, ",") != "zz1,aa0000,aa0001" {
		t.Fatalf("%v", ids)
	}
}

// The service is also called directly: its own checks stand without the spec in front of them.
func TestPagedCallsCheckTheirOwnArguments(t *testing.T) {
	e := newMEnv(t, "alice")
	e.withKinds("A").kinds[0].MaxObjects = 1000
	ctx := extCtx(alice, acmeA)
	if _, err := e.kv.objectExport(ctx, alice, "acme.a.query", "role", "", 10); ecode(err) != "validation_failed" {
		t.Errorf("scope: %v", err)
	}
	if _, err := e.kv.objectExport(ctx, alice, "acme.a.query", "", "", -5); err != nil {
		t.Errorf("a limit below 1 is the largest page: %v", err)
	}
	mk := func(o, b int) ImportRequest {
		return ImportRequest{Carry: &ImportCarry{Objects: o, Bytes: b}, Bundle: Bundle{Format: BundleFormat, Kind: BundleKind{ID: "acme.a.query", Version: 2}, Items: []BundleObject{{ID: "a", Value: obj("a")}}}}
	}
	for name, r := range map[string]ImportRequest{"negative objects": mk(-1, 0), "too many objects": mk(20000, 0), "negative bytes": mk(0, -1), "too many bytes": mk(0, ExtTotalBytes+1)} {
		if _, err := e.kv.objectImport(ctx, alice, "acme.a.query", r, true); ecode(err) != "validation_failed" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.kv.objectImport(ctx, alice, "acme.a.query", mk(0, 0), true); err != nil {
		t.Errorf("a zero carry: %v", err)
	}
	// the bytes carried count against the extension's whole share: the page itself is tiny
	if _, err := e.kv.objectImport(ctx, alice, "acme.a.query", mk(0, ExtTotalBytes-10), true); ecode(err) != "extension_storage_full" {
		t.Errorf("carried bytes past the extension's share: %v", err)
	}
	if _, err := e.kv.objectImport(ctx, alice, "acme.a.query", mk(0, 1000), true); err != nil {
		t.Errorf("carried bytes within it: %v", err)
	}
}

// R181-03: the longest id a put accepts is one an export pages over and an import takes back; an id that the bundle rule refuses is refused at the put.
func TestEveryIdThatCanBePutCanBeExportedPagedAndImportedBack(t *testing.T) {
	h := newObjHTTP(t)
	h.e.withKinds("A").kinds[0].MaxObjects = 1000
	ta := h.mint("alice", acmeA)
	long := "m" + strings.Repeat("x", 79) // 80 characters, the longest the rule allows
	h.put(ta, "a1", "a")
	h.put(ta, long, "long")
	h.put(ta, "z9", "z")
	for _, scope := range []string{"", "&scope=user"} {
		ids, _ := h.walk(ta, "?limit=1"+scope, 6)
		if strings.Join(ids, ",") != "a1,"+long+",z9" {
			t.Fatalf("%q: %v", scope, ids)
		}
	}
	c, r := h.do(ta, "GET", expURL, "")
	if c != 200 {
		t.Fatal(c, r)
	}
	var b json.RawMessage = json.RawMessage(r)
	c, r = h.do(ta, "POST", impURL, `{"bundle":`+string(b)+`,"replace":true}`)
	if c != 200 || !strings.Contains(r, `"updated":3`) {
		t.Fatalf("round trip: %d %s", c, cut(r))
	}
	for _, id := range []string{"m" + strings.Repeat("x", 80), "a%3Ab", "bad%20id", ".dot", strings.Repeat("y", 100)} {
		if c, r := h.do(ta, "PUT", sQuery+id, `{"value":{"name":"n","expr":"up"}}`); c != 422 {
			t.Errorf("id %q: %d %s", cut(id), c, cut(r))
		}
	}
}

// An object that an older build stored under an id the rule refuses still lets the export go on after it.
func TestACursorCarriesAnyIdUpToTheKeyLimit(t *testing.T) {
	for _, id := range []string{"a", strings.Repeat("x", 100), strings.Repeat("y", MaxObjectKey-len("acme.a.query:")), "has:colon and space"} {
		tok := encodeCursor("user", id)
		if len(tok) > 200 {
			t.Errorf("a token of %d characters is over the limit of the spec", len(tok))
		}
		ph, got, err := decodeCursor(tok, []string{"user", "tenant"})
		if err != nil || ph != 0 || got != id {
			t.Errorf("%q: %d %q %v", cut(id), ph, cut(got), err)
		}
	}
	h := newObjHTTP(t)
	ta := h.mint("alice", acmeA)
	if c, _, r := h.page(ta, "?after="+encodeCursor("user", strings.Repeat("y", MaxObjectKey-1))); c != 200 { // the longest position over the wire
		t.Errorf("a long position: %d %s", c, cut(r))
	}
	if len(encodeCursor("user", strings.Repeat("y", MaxObjectKey))) > 200 {
		t.Error("the longest position is over the spec limit")
	}
}

// R181-04: two imports at the same time into two kinds of one extension share the extension's total: together they never pass it.
func TestTwoImportsIntoTwoKindsOfOneExtensionShareTheKeyLimit(t *testing.T) {
	ks, err := manifest.ParseObjects(json.RawMessage(`[{"id":"acme.a.one","version":1,"title":"One","schema":{"type":"object","properties":{"n":{"type":"string","maxLength":8}}}},{"id":"acme.a.two","version":1,"title":"Two","schema":{"type":"object","properties":{"n":{"type":"string","maxLength":8}}}}]`), "acme.a")
	if err != nil {
		t.Fatal(err)
	}
	ks[0].MaxObjects, ks[1].MaxObjects = 100, 100
	for round := 0; round < 12; round++ {
		h := newObjHTTP(t)
		h.e.kv.SetKinds(&stubKinds{kinds: ks, tenants: map[string]bool{"A": true}})
		h.e.kv.limits = func() (int, int) { return 262144, 1 } // the extension holds at most 10 keys
		ta := "adam"
		var wg sync.WaitGroup
		for _, kind := range []string{"acme.a.one", "acme.a.two"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				items := `{"id":"a","value":{"n":"v"}},{"id":"b","value":{"n":"v"}},{"id":"c","value":{"n":"v"}},{"id":"d","value":{"n":"v"}},{"id":"e","value":{"n":"v"}},{"id":"f","value":{"n":"v"}}`
				h.do(ta, "POST", "/v1/ext-objects/"+kind+"/import", `{"bundle":{"format":"nebula.objects/1","kind":{"id":"`+kind+`","version":1},"items":[`+items+`]},"scope":"tenant"}`)
			}()
		}
		wg.Wait()
		total := 0
		for _, kind := range []string{"acme.a.one", "acme.a.two"} {
			c, r := h.do(ta, "GET", "/v1/ext-objects/"+kind+"/export?scope=tenant", "")
			if c != 200 {
				t.Fatalf("%d %s", c, cut(r))
			}
			total += strings.Count(r, `"value"`)
		}
		if total > 10 {
			t.Fatalf("round %d: %d objects held with room for 10", round, total)
		}
	}
}
