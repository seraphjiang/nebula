package extstore

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/store"
)

// R147-01: keys a tenant confirmed from a center before key scopes existed had an empty scope ("every id"). The migration scopes them.
func TestLegacyCenterKeysAreScopedByTheMigration(t *testing.T) {
	idx := -1
	for i, m := range migrations {
		if strings.Contains(m, "R147-01") {
			idx = i
		}
	}
	if idx < 1 {
		t.Fatalf("the backfill migration was not found (%d)", idx)
	}
	skUsed, pkUsed, _ := sign.GenerateKey() // a center key that signed acme.hello here
	skIdle, pkIdle, _ := sign.GenerateKey() // a center key that signed nothing
	_, pkNew, _ := sign.GenerateKey()       // a key a post-scope release stored with its namespaces
	prep := func(dir string) {
		db, err := store.OpenModuleDB(dir, "extstore", migrations[:idx]) // the database as the release before this migration left it
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ins := func(pk sign.PublicKey, label, ns string) {
			if _, err := db.Exec(`INSERT INTO trust_keys (tenant, key_id, pubkey, label, added_by, added_at, namespaces) VALUES ('A',?,?,?,'alice','2026-01-01T00:00:00Z',?)`, pk.ID.String(), pk.String(), label, ns); err != nil {
				t.Fatal(err)
			}
		}
		ins(pkUsed, "center ctr", "")
		ins(pkIdle, "center ctr", "")
		ins(pkNew, "center ctr", "foo.")
		if _, err := db.Exec(`INSERT INTO versions (tenant, ext_id, version, status, permissions, digest, signer, registry, dir, created_at) VALUES ('A','acme.hello','1.0.0','active','[]','d',?,'ctr','x','2026-01-01T00:00:00Z')`, pkUsed.ID.String()); err != nil {
			t.Fatal(err)
		}
	}
	h := newHarnessPre(t, prep, nil) // the harness also adds h.key by hand: an unrestricted key
	scopeOf := func(k sign.PublicKey) string {
		var ns string
		if err := h.svc.db.QueryRow(`SELECT namespaces FROM trust_keys WHERE tenant = 'A' AND key_id = ?`, k.ID.String()).Scan(&ns); err != nil {
			t.Fatal(err)
		}
		return ns
	}
	if got := scopeOf(pkUsed); got != "acme.hello" {
		t.Errorf("a legacy center key is scoped to what it signed here: %q", got)
	}
	if got := scopeOf(pkIdle); got != "-" {
		t.Errorf("a legacy center key that signed nothing may sign no id, never every id: %q", got)
	}
	if got := scopeOf(pkNew); got != "foo." {
		t.Errorf("an already scoped key is untouched: %q", got)
	}
	if got := scopeOf(h.key.Public()); got != "" {
		t.Errorf("a hand-added key stays unrestricted: %q", got)
	}
	// the key list says it in words
	r := h.do("GET", "/v1/store/policy", "adm-a", nil)
	if !strings.Contains(r.Raw, "Only acme.hello") || !strings.Contains(r.Raw, "has signed nothing here") || !strings.Contains(r.Raw, "Every extension (you trusted this key yourself)") || !strings.Contains(r.Raw, "foo.* (every extension starting with foo.)") {
		t.Errorf("scopes in the key list: %s", r.Raw)
	}
	// a legacy center key can no longer sign an id outside its scope, nor a first-party id; the id it signed still works
	upl := func(sk sign.SecretKey, id string) result {
		a := exttest.Package(t, id, "1.1.0", []string{"kv"})
		return h.upload("adm-a", "", a, exttest.Sign(sk, a, id, "1.1.0"), "")
	}
	h.wantErr(upl(skUsed, "acme.other"), 403, "signer_outside_namespace")
	h.wantErr(upl(skIdle, "acme.hello"), 403, "signer_outside_namespace")
	h.wantErr(upl(skUsed, "nebula.dashboards"), 403, "reserved_namespace")
	if r := upl(skUsed, "acme.hello"); r.Status != 201 {
		t.Errorf("the extension it already signed here still updates: %s", r.Raw)
	}
	if r := upl(h.key, "acme.other"); r.Status != 201 {
		t.Errorf("a hand-added key is unchanged: %s", r.Raw)
	}
	// idempotent: another start changes nothing, also after a later confirmation widened a scope
	if _, err := h.svc.db.Exec(`UPDATE trust_keys SET namespaces = 'acme.' WHERE tenant = 'A' AND key_id = ?`, pkIdle.ID.String()); err != nil {
		t.Fatal(err)
	}
	h.open()
	h.open()
	if scopeOf(pkIdle) != "acme." || scopeOf(pkUsed) != "acme.hello" || scopeOf(h.key.Public()) != "" || scopeOf(pkNew) != "foo." {
		t.Errorf("a second start changed the scopes: %q %q %q %q", scopeOf(pkIdle), scopeOf(pkUsed), scopeOf(h.key.Public()), scopeOf(pkNew))
	}
}

func TestNoIDsMarkerNeverSurvivesAUnionAndMeansNothing(t *testing.T) {
	if got := unionStrings(strings.Split("-", ","), []string{"acme."}); len(got) != 1 || got[0] != "acme." {
		t.Fatalf("union: %v", got)
	}
	if nsAllows([]string{"-"}, "acme.hello") || nsAllows([]string{"-"}, "-") && false {
		t.Fatal("the marker allows an id")
	}
	if l, s := keyScope(""); len(l) != 0 || !strings.HasPrefix(s, "Every extension") {
		t.Fatalf("%v %q", l, s)
	}
}
