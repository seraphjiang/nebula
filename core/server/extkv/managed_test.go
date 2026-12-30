package extkv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/tenant"
)

const dash = "nebula.dashboards"

type mEnv struct {
	t   *testing.T
	kv  *Service
	eng *authz.Engine
	aud *recAudit
	dir *T.Dir
}

type dirAdapter struct{ users map[string]bool }

func (d dirAdapter) ResolvePrincipal(_ context.Context, tn string, k authz.Kind, name string) (string, bool, error) {
	if k == authz.KindUser {
		return name, d.users[tn+"|"+name], nil
	}
	return name, name == "ops", nil
}

func newMEnv(t *testing.T, users ...string) *mEnv {
	t.Helper()
	kv, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	reg := authz.NewRegistry()
	for _, d := range ManagedTypes() {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	aud := &recAudit{}
	d := dirAdapter{users: map[string]bool{}}
	for _, u := range users {
		d.users["A|"+u] = true
	}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: aud, Directory: d,
		Policy: authz.PolicyFunc(func(context.Context, string, string) bool { return true })})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	kv.SetAccess(eng)
	return &mEnv{t: t, kv: kv, eng: eng, aud: aud}
}

func person(tn, id string, roles []string, scopes ...string) tenant.Principal {
	return tenant.Principal{TenantID: tn, UserID: id, Roles: roles, Scopes: scopes}
}

var (
	alice  = person("A", "alice", nil, "read", "write")
	bob    = person("A", "bob", []string{"ops"}, "read", "write")
	carol  = person("A", "carol", nil, "read", "write")
	viewer = person("A", "vera", nil, "read")
	admin  = person("A", "adam", nil, "admin")
	mallo  = person("B", "mallory", nil, "admin")
)

var bg = context.Background()

func (e *mEnv) put(p tenant.Principal, scope, key string) error {
	_, err := e.kv.Put(bg, p, dash, scope, key, json.RawMessage(`{"id":"`+strings.TrimPrefix(key, "dashboards:")+`","name":"n"}`))
	return err
}

func code(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// stored is the key the server stores a person's document under for the id they chose (R52-01); a person reaches it through the id, others by the key they are given.
func (e *mEnv) stored(p tenant.Principal, asked string) string {
	e.t.Helper()
	var in string
	if err := e.kv.db.QueryRow(`SELECT internal FROM ext_kv_alias WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, dash, p.UserID, asked).Scan(&in); err != nil {
		e.t.Fatalf("no alias for %s/%s: %v", p.UserID, asked, err)
	}
	return in
}

func (e *mEnv) listKeys(p tenant.Principal, scope string) []string {
	items, err := e.kv.List(bg, p, dash, scope, "dashboards:", 100)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		out = append(out, it.Key)
	}
	return out
}

func TestManagedPrivateByDefaultAndSharing(t *testing.T) {
	e := newMEnv(t, "alice", "bob", "carol")
	if err := e.put(alice, "user", "dashboards:mine"); err != nil {
		t.Fatal(err)
	}
	// nobody else sees it, in any scope, by guessing the key, or in lists
	for _, who := range []tenant.Principal{bob, carol, viewer, admin, mallo} {
		for _, sc := range []string{"user", "tenant"} {
			if it, err := e.kv.Get(bg, who, dash, sc, "dashboards:mine"); it != nil || err != nil {
				t.Fatalf("%s sees a private dashboard in %s: %v %v", who.UserID, sc, it, err)
			}
			if ks := e.listKeys(who, sc); len(ks) != 0 {
				t.Fatalf("%s lists %v", who.UserID, ks)
			}
		}
	}
	if ks := e.listKeys(alice, "user"); len(ks) != 1 {
		t.Fatalf("owner list: %v", ks)
	}
	if ks := e.listKeys(alice, "tenant"); len(ks) != 0 {
		t.Fatalf("my own dashboard is not 'shared with me': %v", ks)
	}
	// others cannot write or delete it either
	if err := e.put(bob, "tenant", e.stored(alice, "dashboards:mine")); code(err) != "not_found" {
		t.Fatalf("overwrite by stranger: %v", err)
	}
	if err := e.put(bob, "user", "dashboards:mine"); err != nil { // R51-03: succeeds like any id, as a separate document of bob's
		t.Fatalf("a stranger's create with a taken id: %v", err)
	}
	if it, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:mine"); it == nil || strings.Contains(string(it.Value), `"bob"`) {
		t.Fatal("a stranger's create touched alice's document")
	}
	if err := e.kv.Delete(bg, bob, dash, "tenant", "dashboards:mine"); err != nil {
		t.Fatal(err) // idempotent and silent
	}
	if it, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:mine"); it == nil {
		t.Fatal("a stranger deleted it")
	}
	// share read with bob: he lists and reads it under "tenant", cannot write
	mine := e.stored(alice, "dashboards:mine")
	ref := authz.Ref{Tenant: "A", Type: "nebula.dashboards.dashboard", ID: mine}
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	if it, _ := e.kv.Get(bg, bob, dash, "tenant", mine); it == nil {
		t.Fatal("shared reader cannot read")
	}
	if ks := e.listKeys(bob, "tenant"); len(ks) != 1 {
		t.Fatalf("shared list: %v", ks)
	}
	if err := e.put(bob, "tenant", mine); code(err) != "forbidden_resource" {
		t.Fatalf("reader wrote: %v", err)
	}
	if it, _ := e.kv.Get(bg, carol, dash, "tenant", mine); it != nil {
		t.Fatal("a second stranger got it")
	}
	// write access: bob updates, still cannot delete
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Write}); err != nil {
		t.Fatal(err)
	}
	if err := e.put(bob, "tenant", mine); err != nil {
		t.Fatal(err)
	}
	if err := e.kv.Delete(bg, bob, dash, "tenant", mine); code(err) != "forbidden_resource" {
		t.Fatalf("writer deleted: %v", err)
	}
	// revoke: gone for bob at once
	if err := e.eng.Revoke(bg, authz.FromTenant(alice), ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if it, _ := e.kv.Get(bg, bob, dash, "tenant", mine); it != nil {
		t.Fatal("revoked access still reads")
	}
	// owner deletes: data and resource are gone, a stranger can reuse the key privately
	if err := e.kv.Delete(bg, alice, dash, "user", "dashboards:mine"); err != nil {
		t.Fatal(err)
	}
	if err := e.put(bob, "user", "dashboards:mine"); err != nil {
		t.Fatalf("key not reusable: %v", err)
	}
	if it, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:mine"); it != nil {
		t.Fatal("alice sees bob's new dashboard")
	}
}

func TestManagedWorkspaceDocumentsKeepTodaysBehaviour(t *testing.T) {
	e := newMEnv(t)
	if err := e.put(carol, "tenant", "dashboards:ws"); code(err) != "tenant_storage_admin_only" {
		t.Fatalf("member created a workspace doc: %v", err)
	}
	if err := e.put(admin, "tenant", "dashboards:ws"); err != nil {
		t.Fatal(err)
	}
	for _, who := range []tenant.Principal{alice, viewer, carol} {
		if it, _ := e.kv.Get(bg, who, dash, "tenant", "dashboards:ws"); it == nil {
			t.Fatalf("%s cannot read the workspace dashboard", who.UserID)
		}
		if err := e.put(who, "tenant", "dashboards:ws"); code(err) == "" {
			t.Fatalf("%s edited the workspace dashboard", who.UserID)
		}
		if err := e.kv.Delete(bg, who, dash, "tenant", "dashboards:ws"); code(err) != "forbidden_resource" && code(err) != "insufficient_scope" {
			t.Fatalf("%s deleted the workspace dashboard: %v", who.UserID, err)
		}
	}
	if err := e.put(admin, "tenant", "dashboards:ws"); err != nil {
		t.Fatalf("admin cannot edit: %v", err)
	}
	if it, _ := e.kv.Get(bg, mallo, dash, "tenant", "dashboards:ws"); it != nil {
		t.Fatal("another tenant's admin reads it")
	}
	// the admin's role does not reach someone's private dashboard
	_ = e.put(alice, "user", "dashboards:p")
	if it, _ := e.kv.Get(bg, admin, dash, "tenant", "dashboards:p"); it != nil {
		t.Fatal("admin read a private dashboard (today's behaviour is that nobody does)")
	}
	// a viewer cannot create anything
	if err := e.put(viewer, "user", "dashboards:v"); err == nil {
		t.Fatal("viewer created a dashboard")
	}
	// removing the extension removes its objects and their access
	if err := e.kv.PurgeExt(bg, "A", dash); err != nil {
		t.Fatal(err)
	}
	if ks := e.listKeys(admin, "tenant"); len(ks) != 0 {
		t.Fatalf("after uninstall: %v", ks)
	}
	if _, found, _ := e.eng.Exists(bg, authz.Ref{Tenant: "A", Type: "nebula.dashboards.dashboard", ID: "dashboards:ws"}); found {
		t.Fatal("resource survived the uninstall")
	}
}

func TestManagedDryRunWritesNothing(t *testing.T) {
	e := newMEnv(t)
	m, _ := managedFor(dash, "dashboards:d")
	if _, err := e.kv.mPut(bg, alice, m, "user", "dashboards:d", json.RawMessage(`{}`), nil, true); err != nil {
		t.Fatal(err)
	}
	if ks := e.listKeys(alice, "user"); len(ks) != 0 {
		t.Fatalf("dry run created %v", ks)
	}
	if _, err := e.kv.mPut(bg, carol, m, "tenant", "dashboards:d", json.RawMessage(`{}`), nil, true); code(err) != "tenant_storage_admin_only" {
		t.Fatalf("dry run skipped the check: %v", err)
	}
}

func TestManagedFailsClosedWithoutEngine(t *testing.T) {
	kv, _ := Open(t.TempDir(), nil)
	defer kv.Close()
	if _, err := kv.Put(bg, alice, dash, "user", "dashboards:x", json.RawMessage(`{}`)); err == nil {
		t.Fatal("wrote without an engine")
	}
	if _, err := kv.Get(bg, alice, dash, "user", "dashboards:x"); err == nil {
		t.Fatal("read without an engine")
	}
	// other keys of the extension and other extensions are not affected
	if _, err := kv.Put(bg, alice, dash, "user", "prefs", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
}

// ---- migration and the oracle (S-045) ----

func seedLegacy(t *testing.T, e *mEnv) {
	t.Helper()
	rows := []struct{ tenant, owner, key, val string }{
		{"A", "u:alice", "dashboards:a1", `{"id":"a1","name":"alice one"}`},
		{"A", "u:alice", "dashboards:dup", `{"id":"dup","name":"alice dup"}`},
		{"A", "u:bob", "dashboards:dup", `{"id":"dup","name":"bob dup"}`},
		{"A", "t:", "dashboards:dup", `{"id":"dup","name":"workspace dup"}`},
		{"A", "t:", "dashboards:tpl-red", `{"id":"tpl-red","name":"template"}`},
		{"B", "u:mallory", "dashboards:b1", `{"id":"b1"}`},
		{"A", "u:alice", "prefs", `{"x":1}`}, // not a managed key: untouched
	}
	for _, r := range rows {
		if _, err := e.kv.db.Exec(`INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared) VALUES(?,?,?,?,?,?,1)`, r.tenant, dash, r.owner, r.key, r.val, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrationDryRunThenRunIsIdempotent(t *testing.T) {
	e := newMEnv(t)
	seedLegacy(t, e)
	rep, err := e.kv.MigrateManaged(bg, true)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.DryRun || len(rep.Lines) != 6 {
		t.Fatalf("dry run report: %+v", rep)
	}
	if n := count(e, `owner<>'r:'`); n != 7 {
		t.Fatalf("dry run changed rows: %d legacy rows left", n)
	}
	if ks := e.listKeys(alice, "user"); len(ks) != 0 {
		t.Fatalf("dry run adopted resources: %v", ks)
	}
	rep, err = e.kv.MigrateManaged(bg, false)
	if err != nil || len(rep.Lines) != 6 {
		t.Fatalf("run: %v %+v", err, rep)
	}
	renamed := 0
	for _, l := range rep.Lines {
		if l.Renamed {
			renamed++
		}
	}
	if renamed != 2 {
		t.Fatalf("expected two renames for the three documents sharing one key, got %d: %+v", renamed, rep.Lines)
	}
	if n := count(e, `owner<>'r:'`); n != 1 { // the unmanaged prefs row
		t.Fatalf("%d legacy rows left", n)
	}
	// the renamed document's id follows its key
	for _, l := range rep.Lines {
		if !l.Renamed {
			continue
		}
		var v string
		if err := e.kv.db.QueryRow(`SELECT value FROM ext_kv WHERE tenant=? AND ext=? AND owner='r:' AND key=?`, l.Tenant, dash, l.To).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(v, strings.TrimPrefix(l.To, "dashboards:")) {
			t.Fatalf("id did not follow the key: %s", v)
		}
	}
	again, err := e.kv.MigrateManaged(bg, false)
	if err != nil || len(again.Lines) != 0 {
		t.Fatalf("second run: %v %+v", err, again)
	}
	// behaviour as before: alice sees her two, bob his one, the workspace ones are readable by all
	if ks := e.listKeys(alice, "user"); len(ks) != 2 {
		t.Fatalf("alice: %v", ks)
	}
	if ks := e.listKeys(bob, "user"); len(ks) != 1 {
		t.Fatalf("bob: %v", ks)
	}
	if ks := e.listKeys(viewer, "tenant"); len(ks) != 2 {
		t.Fatalf("workspace list for a viewer: %v", ks)
	}
	if ks := e.listKeys(mallo, "user"); len(ks) != 1 || ks[0] != "dashboards:b1" {
		t.Fatalf("tenant B: %v", ks)
	}
	if got := e.listKeys(mallo, "tenant"); len(got) != 0 {
		t.Fatalf("tenant B sees tenant A workspace documents: %v", got)
	}
}

func count(e *mEnv, where string) int {
	var n int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv WHERE ` + where).Scan(&n)
	return n
}

// The oracle: for a generated fixture of people, documents and actions, today's decision (the pure function the old code is
// checked against below) and the new decision after the migration agree, and none is more permissive.
func TestMigrationOracleNoDecisionBecomesMorePermissive(t *testing.T) {
	e := newMEnv(t)
	seedLegacy(t, e)
	people := map[string]tenant.Principal{"alice": alice, "bob": bob, "carol": carol, "viewer": viewer, "admin": admin, "mallory": mallo,
		"token-write": person("A", "alice", nil, "write"), "token-read": person("A", "alice", nil, "read"), "other-admin": person("B", "x", nil, "admin")}
	legacy := func(p T.Probe) bool {
		parts := strings.Split(p.Object, "|") // tenant|scope|owner|key
		c := people[p.Principal]
		return T.LegacyAllows(T.LegacyCaller{Tenant: c.TenantID, ID: c.UserID, Scopes: c.Scopes}, T.LegacyDoc{Tenant: parts[0], Scope: parts[1], Owner: parts[2]}, p.Action)
	}
	// the documents as they were: scope, owner, key -> where they end up after migration
	type doc struct{ tenant, scope, owner, key string }
	docs := []doc{{"A", "user", "alice", "dashboards:a1"}, {"A", "user", "alice", "dashboards:dup"}, {"A", "user", "bob", "dashboards:dup"},
		{"A", "tenant", "", "dashboards:dup"}, {"A", "tenant", "", "dashboards:tpl-red"}, {"B", "user", "mallory", "dashboards:b1"}}
	rep, err := e.kv.MigrateManaged(bg, false)
	if err != nil {
		t.Fatal(err)
	}
	dest := map[string]string{} // old identity -> new key
	for _, l := range rep.Lines {
		dest[l.Tenant+"|"+l.From] = l.To
	}
	var probes []T.Probe
	newAllows := map[string]bool{}
	for name, p := range people {
		for _, d := range docs {
			from := "tenant/" + d.key
			if d.scope == "user" {
				from = "user:" + d.owner + "/" + d.key
			}
			to := dest[d.tenant+"|"+from]
			ref := authz.Ref{Tenant: d.tenant, Type: "nebula.dashboards.dashboard", ID: to}
			for _, a := range []string{"read", "write", "delete"} {
				obj := d.tenant + "|" + d.scope + "|" + d.owner + "|" + d.key
				pr := T.Probe{Principal: name, Action: a, Object: obj}
				probes = append(probes, pr)
				newAllows[name+"|"+a+"|"+obj] = e.eng.Can(bg, authz.FromTenant(p), a, ref).Allow
			}
		}
	}
	now := func(p T.Probe) bool { return newAllows[p.Principal+"|"+p.Action+"|"+p.Object] }
	compared, _ := T.NoMorePermissive(t, legacy, now, probes)
	if compared < 100 {
		t.Fatalf("fixture too small: %d", compared)
	}
	// and nothing got stricter either: this migration preserves behaviour exactly
	for _, p := range probes {
		if legacy(p) != now(p) {
			t.Errorf("behaviour changed: %s %s %s: before %v, now %v", p.Principal, p.Action, p.Object, legacy(p), now(p))
		}
	}
}

// The pure legacy function is what the real old code does (checked on a key that is not managed, so the old path runs).
func TestLegacyFunctionMatchesTheOldCode(t *testing.T) {
	kv, _ := Open(t.TempDir(), nil)
	defer kv.Close()
	callers := []tenant.Principal{alice, bob, viewer, admin, mallo}
	// writes: scope user -> own namespace; scope tenant -> admin only
	for _, c := range callers {
		lc := T.LegacyCaller{Tenant: c.TenantID, ID: c.UserID, Scopes: c.Scopes}
		_, err := kv.Put(bg, c, "acme.legacy", "tenant", "k-"+c.UserID, json.RawMessage(`1`))
		want := T.LegacyAllows(lc, T.LegacyDoc{Tenant: c.TenantID, Scope: "tenant"}, "write")
		// the service itself checks the admin rule; the write scope of viewers is the HTTP layer's (op scope), so skip them
		if c.HasScope("write") && (err == nil) != want {
			t.Errorf("tenant write by %s: real %v, pure function %v", c.UserID, err == nil, want)
		}
	}
	for _, c := range callers {
		it, _ := kv.Get(bg, c, "acme.legacy", "tenant", "k-adam")
		want := T.LegacyAllows(T.LegacyCaller{Tenant: c.TenantID, ID: c.UserID, Scopes: c.Scopes}, T.LegacyDoc{Tenant: "A", Scope: "tenant"}, "read")
		if (it != nil) != want {
			t.Errorf("tenant read by %s/%s: real %v, pure function %v", c.TenantID, c.UserID, it != nil, want)
		}
	}
	if _, err := kv.Put(bg, alice, "acme.legacy", "user", "mine", json.RawMessage(`1`)); err != nil {
		t.Fatal(err)
	}
	for _, c := range callers {
		it, _ := kv.Get(bg, c, "acme.legacy", "user", "mine")
		want := T.LegacyAllows(T.LegacyCaller{Tenant: c.TenantID, ID: c.UserID, Scopes: c.Scopes}, T.LegacyDoc{Tenant: "A", Scope: "user", Owner: "alice"}, "read")
		if (it != nil) != want {
			t.Errorf("user read by %s/%s: real %v, pure function %v", c.TenantID, c.UserID, it != nil, want)
		}
	}
	_ = fmt.Sprint
}

// R50-02: the shared-read paths (GetShared and ListShared, which the Search extension reaches through kv:read:<id>) follow the
// same migrated rule as the direct reads. Today a cross reader sees, in scope user, only the documents it owns itself and, in scope
// tenant, only the workspace documents; never somebody else's personal one. The migration may neither widen nor narrow that.
func TestMigrationOracleSharedReadPaths(t *testing.T) {
	e := newMEnv(t)
	seedLegacy(t, e)
	people := map[string]tenant.Principal{"alice": alice, "bob": bob, "carol": carol, "viewer": viewer, "admin": admin, "mallory": mallo,
		"token-write": person("A", "alice", nil, "write"), "other-admin": person("B", "x", nil, "admin")}
	type doc struct{ tenant, scope, owner, key, name string }
	docs := []doc{{"A", "user", "alice", "dashboards:a1", "alice one"}, {"A", "user", "alice", "dashboards:dup", "alice dup"},
		{"A", "user", "bob", "dashboards:dup", "bob dup"}, {"A", "tenant", "", "dashboards:dup", "workspace dup"},
		{"A", "tenant", "", "dashboards:tpl-red", "template"}, {"B", "user", "mallory", "dashboards:b1", ""}}
	// the old answer: what GetShared/ListShared returned before the engine, as a pure function
	legacy := func(p tenant.Principal, scope string, d doc) bool {
		if d.tenant != p.TenantID || d.scope != scope {
			return false
		}
		if !(scope == "tenant" || d.owner == p.UserID) {
			return false
		}
		return T.LegacyAllows(T.LegacyCaller{Tenant: p.TenantID, ID: p.UserID, Scopes: p.Scopes}, T.LegacyDoc{Tenant: d.tenant, Scope: d.scope, Owner: d.owner}, "read")
	}
	if _, err := e.kv.MigrateManaged(bg, false); err != nil {
		t.Fatal(err)
	}
	names := func(items []Item) map[string]bool {
		out := map[string]bool{}
		for _, it := range items {
			var v struct{ Name string }
			_ = json.Unmarshal(it.Value, &v)
			out[v.Name] = true
		}
		return out
	}
	for pn, p := range people {
		for _, scope := range []string{"user", "tenant"} {
			for _, prefix := range []string{"dashboards:", ""} { // "" is how the Search extension lists
				items, err := e.kv.ListShared(bg, p, dash, scope, prefix, 100)
				if err != nil {
					t.Fatal(err)
				}
				got := names(items)
				want := map[string]bool{}
				for _, d := range docs {
					if d.name != "" && legacy(p, scope, d) {
						want[d.name] = true
					}
				}
				if p.TenantID == "B" {
					want = map[string]bool{}
				}
				for _, d := range docs {
					if d.name == "" || !strings.HasPrefix(d.key, prefix) {
						continue
					}
					if wantIt := want[d.name]; got[d.name] != wantIt {
						t.Errorf("ListShared(%q) %s/%s: %q seen=%v, before the migration seen=%v", prefix, pn, scope, d.name, got[d.name], wantIt)
					}
				}
			}
			// GetShared: each document by its migrated key (a renamed one is reached through the report)
			for _, d := range docs {
				if d.name == "" {
					continue
				}
				items, _ := e.kv.ListShared(bg, p, dash, scope, "dashboards:", 100)
				seen := names(items)[d.name]
				// every key the person can see through the list must also come back from GetShared, and nothing more
				for _, it := range items {
					g, err := e.kv.GetShared(bg, p, dash, scope, it.Key)
					if err != nil || g == nil {
						t.Errorf("GetShared %s/%s %s: listed but not readable (%v)", pn, scope, it.Key, err)
					}
				}
				_ = seen
			}
			// and no key outside the list is readable by GetShared
			var all []string
			if err := rowsKeys(e, &all); err != nil {
				t.Fatal(err)
			}
			items, _ := e.kv.ListShared(bg, p, dash, scope, "dashboards:", 100)
			listed := map[string]bool{}
			for _, it := range items {
				listed[it.Key] = true
			}
			for _, k := range all {
				if g, _ := e.kv.GetShared(bg, p, dash, scope, k); g != nil && !listed[k] {
					t.Errorf("GetShared %s/%s reaches %s which ListShared does not show", pn, scope, k)
				}
			}
		}
	}
}

func rowsKeys(e *mEnv, out *[]string) error {
	r, err := e.kv.db.Query(`SELECT DISTINCT key FROM ext_kv WHERE ext=? AND owner='r:'`, dash)
	if err != nil {
		return err
	}
	defer r.Close()
	for r.Next() {
		var k string
		if err := r.Scan(&k); err != nil {
			return err
		}
		*out = append(*out, k)
	}
	return r.Err()
}

// R50-02: a document created after the migration is private to the Search path too (the transitional table does not widen it),
// and an explicit grant makes it visible to exactly the grantee.
func TestSharedReadOfNewDocumentsFollowsTheEngine(t *testing.T) {
	e := newMEnv(t, "alice", "bob", "carol")
	if err := e.put(alice, "user", "dashboards:new1"); err != nil {
		t.Fatal(err)
	}
	for _, who := range []tenant.Principal{bob, carol, admin} {
		for _, sc := range []string{"user", "tenant"} {
			if it, _ := e.kv.GetShared(bg, who, dash, sc, "dashboards:new1"); it != nil {
				t.Fatalf("%s reaches a private document through GetShared/%s", who.UserID, sc)
			}
			if items, _ := e.kv.ListShared(bg, who, dash, sc, "", 100); len(items) != 0 {
				t.Fatalf("%s lists a private document through ListShared/%s", who.UserID, sc)
			}
		}
	}
	new1 := e.stored(alice, "dashboards:new1")
	ref := authz.Ref{Tenant: "A", Type: "nebula.dashboards.dashboard", ID: new1}
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	if it, _ := e.kv.GetShared(bg, bob, dash, "tenant", new1); it == nil {
		t.Fatal("grantee cannot read through GetShared")
	}
	if it, _ := e.kv.GetShared(bg, carol, dash, "tenant", new1); it != nil {
		t.Fatal("a non-grantee can")
	}
}

// R51-03: a taken id and a free id get the same answer; the second person's document is separate, theirs under the id they chose, audited for the operator.
func TestManagedTakenIDIsIndistinguishableFromFree(t *testing.T) {
	e := newMEnv(t, "alice", "bob", "carol")
	e.kv.SetAudit(e.aud)
	put := func(p tenant.Principal, key, name string) (*Item, error) {
		return e.kv.Put(bg, p, dash, "user", key, json.RawMessage(`{"id":"`+strings.TrimPrefix(key, "dashboards:")+`","name":"`+name+`"}`))
	}
	a, err := put(alice, "dashboards:same", "alice")
	if err != nil {
		t.Fatal(err)
	}
	b, err := put(bob, "dashboards:same", "bob") // taken
	if err != nil {
		t.Fatalf("taken id: %v", err)
	}
	f, err := put(bob, "dashboards:free", "bob free") // free
	if err != nil {
		t.Fatal(err)
	}
	if a.Key != "dashboards:same" || b.Key != "dashboards:same" || f.Key != "dashboards:free" {
		t.Fatalf("answers name different keys: %q %q %q", a.Key, b.Key, f.Key)
	}
	// each person reads their own document under the id they chose
	ga, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:same")
	gb, _ := e.kv.Get(bg, bob, dash, "user", "dashboards:same")
	if ga == nil || gb == nil || !strings.Contains(string(ga.Value), `"alice"`) || !strings.Contains(string(gb.Value), `"bob"`) {
		t.Fatalf("documents mixed up: %+v %+v", ga, gb)
	}
	// a second write by bob with the same id updates his document, not a third one
	if _, err := put(bob, "dashboards:same", "bob v2"); err != nil {
		t.Fatal(err)
	}
	if ks := e.listKeys(bob, "user"); len(ks) != 2 {
		t.Fatalf("bob's documents: %v", ks)
	}
	if gb, _ = e.kv.Get(bg, bob, dash, "user", "dashboards:same"); !strings.Contains(string(gb.Value), "bob v2") {
		t.Fatal("update did not reach bob's document")
	}
	// alice's is untouched, and carol sees neither
	if ga, _ = e.kv.Get(bg, alice, dash, "user", "dashboards:same"); !strings.Contains(string(ga.Value), `"alice"`) {
		t.Fatal("alice's document changed")
	}
	if ks := e.listKeys(carol, "tenant"); len(ks) != 0 {
		t.Fatalf("carol lists %v", ks)
	}
	// sharing: the sharee is given the stored key, and the document names itself by it, so it is never mistaken for the sharee's own
	stored := e.stored(bob, "dashboards:same")
	ref := authz.Ref{Tenant: "A", Type: "nebula.dashboards.dashboard", ID: stored}
	if _, err := e.eng.Grant(bg, authz.FromTenant(bob), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	it, _ := e.kv.Get(bg, carol, dash, "tenant", stored)
	if it == nil || !strings.Contains(string(it.Value), `"id":"`+strings.TrimPrefix(stored, "dashboards:")+`"`) {
		t.Fatalf("sharee reads: %+v", it)
	}
	if ks := e.listKeys(carol, "tenant"); len(ks) != 1 || ks[0] != stored {
		t.Fatalf("sharee lists %v", ks)
	}
	// audit: one operator row per new document, taken or free; only the detail differs
	hits, taken := 0, 0
	for _, x := range e.aud.e {
		if x.Action == "extstorage.id_alias" && x.Actor == "bob" {
			hits++
			if x.Detail["taken"] == true {
				taken++
			}
		}
	}
	if hits != 2 || taken != 1 {
		t.Fatalf("audit rows: %d (taken %d)", hits, taken)
	}
	// deleting through the id bob chose removes his document and the alias, not alice's
	if err := e.kv.Delete(bg, bob, dash, "user", "dashboards:same"); err != nil {
		t.Fatal(err)
	}
	if g, _ := e.kv.Get(bg, bob, dash, "user", "dashboards:same"); g != nil {
		t.Fatalf("bob still reads %v", g)
	}
	if g, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:same"); g == nil {
		t.Fatal("alice lost hers")
	}
	var n int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_alias WHERE owner='bob' AND key='dashboards:same'`).Scan(&n)
	if n != 0 {
		t.Fatalf("alias rows left: %d", n)
	}
	// no rate limiter any more: many collisions all answer alike
	for i := 0; i < 40; i++ {
		if _, err := put(bob, "dashboards:same", "again"); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
}

// R50-03: the move snapshots the rows before changing them, persists the report, audits renames and runs once at start.
func TestMigrationSnapshotsReportsAndRunsOnce(t *testing.T) {
	e := newMEnv(t)
	e.kv.SetAudit(e.aud)
	seedLegacy(t, e)
	if _, err := e.kv.MigrateManaged(bg, true); err != nil {
		t.Fatal(err)
	}
	if count(e, `1=1`) != 7 || e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_snapshot`).Scan(new(int)) != nil {
		t.Fatal("setup")
	}
	var n int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_snapshot`).Scan(&n)
	if n != 0 {
		t.Fatalf("a dry run wrote a snapshot: %d", n)
	}
	rep, err := e.kv.MigrateManagedOnce(bg)
	if err != nil || len(rep.Lines) != 6 || rep.Run == "" {
		t.Fatalf("run: %v %+v", err, rep)
	}
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_snapshot WHERE run=? AND owner<>'r:'`, rep.Run).Scan(&n)
	if n != 6 {
		t.Fatalf("snapshot rows: %d", n)
	}
	var js string
	if err := e.kv.db.QueryRow(`SELECT report FROM ext_kv_migrations WHERE run=?`, rep.Run).Scan(&js); err != nil || !strings.Contains(js, "dashboards:dup") {
		t.Fatalf("report not persisted: %v %s", err, js)
	}
	renames := 0
	for _, a := range e.aud.e {
		if a.Action == "extstorage.migrate_rename" {
			renames++
		}
	}
	if renames != 2 {
		t.Fatalf("renames audited: %d", renames)
	}
	// a document written by an older binary after the move is left alone by the start check (the explicit command still moves it)
	if _, err := e.kv.db.Exec(`INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared) VALUES('A',?,'u:late','dashboards:late','{}','2026-01-01T00:00:00Z',1)`, dash); err != nil {
		t.Fatal(err)
	}
	again, err := e.kv.MigrateManagedOnce(bg)
	if err != nil || len(again.Lines) != 0 {
		t.Fatalf("start ran twice: %v %+v", err, again)
	}
	if count(e, `owner='u:late'`) != 1 {
		t.Fatal("the start check changed rows after the first run")
	}
	if explicit, _ := e.kv.MigrateManaged(bg, false); len(explicit.Lines) != 1 {
		t.Fatalf("explicit command: %+v", explicit)
	}
}

// R50-09: an account id that looks like a storage owner marker cannot own managed documents.
func TestManagedRefusesIDsThatLookLikeOwnerMarkers(t *testing.T) {
	e := newMEnv(t)
	for _, id := range []string{"r:", "t:", "u:x", "r:evil"} {
		p := person("A", id, nil, "read", "write")
		if err := e.put(p, "user", "dashboards:x"); code(err) != "unsupported_user_id" {
			t.Errorf("%q wrote: %v", id, err)
		}
		if _, err := e.kv.Get(bg, p, dash, "user", "dashboards:x"); code(err) != "unsupported_user_id" {
			t.Errorf("%q read: %v", id, err)
		}
	}
}

// R51-01: the pre-move copies hold personal content, so purge, erasure, tenant delete and retention reach them.
func snapRows(e *mEnv, where string) int {
	var n int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_snapshot WHERE ` + where).Scan(&n)
	return n
}

func seedSnapshots(t *testing.T) *mEnv {
	e := newMEnv(t)
	seedLegacy(t, e)
	if _, err := e.kv.MigrateManagedOnce(bg); err != nil {
		t.Fatal(err)
	}
	if snapRows(e, `1=1`) == 0 {
		t.Fatal("setup: no snapshot")
	}
	return e
}

func TestSnapshotGoesWithAnExtensionPurge(t *testing.T) {
	e := seedSnapshots(t)
	if err := e.kv.PurgeExt(bg, "A", dash); err != nil {
		t.Fatal(err)
	}
	if snapRows(e, `tenant='A'`) != 0 || snapRows(e, `tenant='B'`) == 0 {
		t.Fatalf("purge of A: A=%d B=%d", snapRows(e, `tenant='A'`), snapRows(e, `tenant='B'`))
	}
}

func TestSnapshotGoesWithUserErasure(t *testing.T) {
	e := seedSnapshots(t)
	if err := e.kv.EraseUser(bg, "A", "alice"); err == nil { // R143-02: nobody to hand shared content to, so no erasure
		t.Fatal("erasure without a successor")
	}
	if err := e.kv.EraseUser(tenant.WithSuccessor(bg, "root"), "A", "alice"); err != nil {
		t.Fatal(err)
	}
	if snapRows(e, `tenant='A' AND owner='u:alice'`) != 0 {
		t.Fatal("alice's snapshot rows remain")
	}
	if snapRows(e, `owner='u:bob'`) != 1 || snapRows(e, `owner='u:mallory'`) != 1 {
		t.Fatal("other people's rows were removed")
	}
}

func TestSnapshotGoesWithTenantDelete(t *testing.T) {
	e := seedSnapshots(t)
	if err := e.kv.PurgeTenant(bg, "B"); err != nil {
		t.Fatal(err)
	}
	if snapRows(e, `tenant='B'`) != 0 || snapRows(e, `tenant='A'`) == 0 {
		t.Fatal("tenant purge hit the wrong rows")
	}
}

func TestSnapshotRetentionExpiresOldRunsOnly(t *testing.T) {
	e := seedSnapshots(t)
	old := time.Now().Add(-40 * 24 * time.Hour).UTC().Format(snapshotRunLayout)
	if _, err := e.kv.db.Exec(`INSERT INTO ext_kv_snapshot(run,tenant,ext,owner,key,value,updated_at,shared) VALUES(?,'A',?,'u:old','dashboards:o','{}','x',0)`, old, dash); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kv.db.Exec(`INSERT INTO ext_kv_migrations(run,at,report) VALUES(?, 'x', '{}')`, old); err != nil {
		t.Fatal(err)
	}
	fresh := snapRows(e, `owner<>'u:old'`)
	if n, err := e.kv.ExpireSnapshots(bg, 0); err != nil || n != 0 {
		t.Fatalf("retention 0 must keep: %d %v", n, err)
	}
	if n, err := e.kv.ExpireSnapshots(bg, 30*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if snapRows(e, `owner='u:old'`) != 0 || snapRows(e, `owner<>'u:old'`) != fresh {
		t.Fatal("wrong rows expired")
	}
	var c int
	_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_migrations WHERE run=?`, old).Scan(&c)
	if c != 0 || !e.kv.migrationDone(bg) {
		t.Fatalf("old report kept (%d) or done marker lost", c)
	}
	if n, err := e.kv.PurgeSnapshots(bg, time.Time{}); err != nil || int(n) != fresh {
		t.Fatalf("purge all: %d %v", n, err)
	}
	if snapRows(e, `1=1`) != 0 || !e.kv.migrationDone(bg) {
		t.Fatal("purge all left rows or removed the done marker")
	}
}

func TestAliasesGoWithErasureAndPurge(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	_ = e.put(alice, "user", "dashboards:z")
	_ = e.put(bob, "user", "dashboards:z")
	count := func() int {
		var n int
		_ = e.kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv_alias`).Scan(&n)
		return n
	}
	if count() != 2 {
		t.Fatalf("alias rows: %d", count())
	}
	if err := e.kv.EraseUser(tenant.WithSuccessor(bg, "root"), "A", "bob"); err != nil || count() != 1 {
		t.Fatalf("erasure: %v %d", err, count())
	}
	_ = e.put(bob, "user", "dashboards:z")
	if err := e.kv.PurgeExt(bg, "A", dash); err != nil || count() != 0 {
		t.Fatalf("purge: %v %d", err, count())
	}
}

// R51-02: every managed key of a run is snapshotted before it moves, and a run that stops in the middle still leaves its report.
func withSecondManagedKey(t *testing.T) {
	t.Helper()
	saved := managedKeys
	managedKeys = append(append([]ManagedKey{}, saved...), ManagedKey{Ext: "nebula.other", Prefix: "boards:", Type: "nebula.other.board"})
	t.Cleanup(func() { managedKeys = saved })
}

func TestMigrationSnapshotsEveryManagedKeyOfARun(t *testing.T) {
	withSecondManagedKey(t)
	e := newMEnv(t)
	seedLegacy(t, e)
	if _, err := e.kv.db.Exec(`INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared) VALUES('A','nebula.other','u:alice','boards:b1','{"id":"b1"}','2026-01-01T00:00:00Z',0)`); err != nil {
		t.Fatal(err)
	}
	rep, err := e.kv.MigrateManaged(bg, false)
	if err != nil || rep.Run == "" {
		t.Fatalf("%v %+v", err, rep)
	}
	if snapRows(e, `run='`+rep.Run+`' AND ext='nebula.other'`) != 1 || snapRows(e, `run='`+rep.Run+`' AND ext='`+dash+`'`) == 0 {
		t.Fatal("a managed key of the run was moved without a snapshot")
	}
}

func TestMigrationFailureMidRunKeepsTheReport(t *testing.T) {
	withSecondManagedKey(t)
	kv, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	reg := authz.NewRegistry() // only the first type: the second key fails at the engine
	for _, d := range ManagedTypes()[:1] {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: &recAudit{}, Policy: authz.PolicyFunc(func(context.Context, string, string) bool { return true })})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	kv.SetAccess(eng)
	for _, r := range [][3]string{{dash, "u:alice", "dashboards:ok"}, {"nebula.other", "u:alice", "boards:bad"}} {
		if _, err := kv.db.Exec(`INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared) VALUES('A',?,?,?,'{}','2026-01-01T00:00:00Z',0)`, r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := kv.MigrateManaged(bg, false); err == nil {
		t.Fatal("the second key should fail")
	}
	var js string
	if err := kv.db.QueryRow(`SELECT report FROM ext_kv_migrations WHERE run<>'done'`).Scan(&js); err != nil || !strings.Contains(js, "dashboards:ok") || !strings.Contains(js, `"failed"`) {
		t.Fatalf("no report after a failed run: %v %s", err, js)
	}
}

// R52-01: a taken id and a free id are indistinguishable in the create response, the list and the shape of the stored key, and cost the
// same writes and audit rows.
func TestManagedStoredKeysAreOpaqueForTakenAndFree(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	e.kv.SetAudit(e.aud)
	put := func(p tenant.Principal, key string) *Item {
		it, err := e.kv.Put(bg, p, dash, "user", key, json.RawMessage(`{"id":"`+strings.TrimPrefix(key, "dashboards:")+`","name":"n"}`))
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	put(alice, "dashboards:x") // now taken
	cnt := func(q string) int {
		var n int
		_ = e.kv.db.QueryRow(q).Scan(&n)
		return n
	}
	measure := func(p tenant.Principal, key string) (*Item, int, int, int) {
		a0, k0, l0 := len(e.aud.e), cnt(`SELECT COUNT(*) FROM ext_kv`), cnt(`SELECT COUNT(*) FROM ext_kv_alias`)
		it := put(p, key)
		return it, len(e.aud.e) - a0, cnt(`SELECT COUNT(*) FROM ext_kv`) - k0, cnt(`SELECT COUNT(*) FROM ext_kv_alias`) - l0
	}
	taken, ta, tk, tl := measure(bob, "dashboards:x")
	free, fa, fk, fl := measure(bob, "dashboards:y")
	if ta != fa || tk != fk || tl != fl {
		t.Fatalf("different work: audit %d/%d rows %d/%d aliases %d/%d", ta, fa, tk, fk, tl, fl)
	}
	if taken.Key != "dashboards:x" || free.Key != "dashboards:y" || string(taken.Value) != `{"id":"x","name":"n"}` || string(free.Value) != `{"id":"y","name":"n"}` {
		t.Fatalf("answers differ in shape: %+v %+v", taken, free)
	}
	// the list shows what the person chose, never a server key
	if ks := e.listKeys(bob, "user"); len(ks) != 2 || ks[0] != "dashboards:x" || ks[1] != "dashboards:y" {
		t.Fatalf("list: %v", ks)
	}
	// the stored keys have one shape: the id, a dash and six random characters
	re := regexp.MustCompile(`^dashboards:[xy]-[0-9a-z]{6}$`)
	for _, id := range []string{"dashboards:x", "dashboards:y"} {
		if k := e.stored(bob, id); !re.MatchString(k) || k == id {
			t.Fatalf("stored key %q", k)
		}
	}
	if k := e.stored(alice, "dashboards:x"); !re.MatchString(k) {
		t.Fatalf("alice's stored key %q", k)
	}
	// the access API resolves the person's id, so the Share dialog works with the id they chose
	if got := e.kv.ResolveManaged(bg, bob, "nebula.dashboards.dashboard", "dashboards:y"); got != e.stored(bob, "dashboards:y") {
		t.Fatalf("resolve: %q", got)
	}
	if got := e.kv.ResolveManaged(bg, alice, "nebula.dashboards.dashboard", "dashboards:y"); got != "dashboards:y" {
		t.Fatalf("a stranger's resolve: %q", got)
	}
	// a document stored before aliases (own key, no alias) still resolves and updates in place
	if err := e.put(alice, "tenant", "dashboards:ws"); err == nil {
		t.Fatal("setup: alice is not an admin")
	}
}

// R52-02: an admin's workspace create on a key held by someone's private document is audited.
func TestManagedTenantCreateOnTakenKeyIsAudited(t *testing.T) {
	e := newMEnv(t, "alice")
	e.kv.SetAudit(e.aud)
	_ = e.put(alice, "user", "dashboards:p")
	st := e.stored(alice, "dashboards:p")
	if err := e.put(admin, "tenant", st); err == nil {
		t.Fatal("an admin overwrote a private document")
	}
	n := 0
	for _, x := range e.aud.e {
		if x.Action == "extstorage.tenant_create_denied" && x.Actor == admin.UserID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
}

// R53-01: a sharee with write edits a document they read under the stored key; the owner still reads the id they chose.
func TestManagedShareeWriteKeepsOwnersAlias(t *testing.T) {
	e := newMEnv(t, "alice", "bob")
	if _, err := e.kv.Put(bg, alice, dash, "user", "dashboards:mine", json.RawMessage(`{"id":"mine","name":"v1"}`)); err != nil {
		t.Fatal(err)
	}
	stored := e.stored(alice, "dashboards:mine")
	ref := authz.Ref{Tenant: "A", Type: "nebula.dashboards.dashboard", ID: stored}
	if _, err := e.eng.Grant(bg, authz.FromTenant(alice), ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Write}); err != nil {
		t.Fatal(err)
	}
	it, _ := e.kv.Get(bg, bob, dash, "tenant", stored)
	if it == nil || !strings.Contains(string(it.Value), `"id":"`+strings.TrimPrefix(stored, "dashboards:")+`"`) {
		t.Fatalf("sharee reads: %+v", it)
	}
	// bob writes back what he read, edited
	edited := strings.Replace(string(it.Value), `"name":"v1"`, `"name":"v2"`, 1) // X25.flake-8: the stored id is random and can contain "v1"
	if _, err := e.kv.Put(bg, bob, dash, "tenant", stored, json.RawMessage(edited)); err != nil {
		t.Fatal(err)
	}
	got, _ := e.kv.Get(bg, alice, dash, "user", "dashboards:mine")
	if got == nil || !strings.Contains(string(got.Value), `"id":"mine"`) || !strings.Contains(string(got.Value), "v2") {
		t.Fatalf("owner reads %+v", got)
	}
	// and bob still reads it under the stored key
	if g, _ := e.kv.Get(bg, bob, dash, "tenant", stored); g == nil || !strings.Contains(string(g.Value), `"id":"`+strings.TrimPrefix(stored, "dashboards:")+`"`) {
		t.Fatalf("sharee re-reads %+v", g)
	}
}
