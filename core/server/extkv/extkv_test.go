package extkv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func pr(tn, user string, admin bool) tenant.Principal {
	sc := []string{"read", "write"}
	if admin {
		sc = []string{"admin"}
	}
	return tenant.Principal{TenantID: tn, UserID: user, Scopes: sc}
}

func TestIsolation(t *testing.T) {
	s, _ := Open("", nil)
	defer s.Close()
	ctx := context.Background()
	a1, a2, b1 := pr("A", "u1", false), pr("A", "u2", false), pr("B", "u1", false)
	if _, err := s.Put(ctx, a1, "x.y", "user", "k", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]tenant.Principal{"other user": a2, "other tenant": b1} {
		if it, _ := s.Get(ctx, p, "x.y", "user", "k"); it != nil {
			t.Errorf("%s read the user's key", name)
		}
	}
	if it, _ := s.Get(ctx, a1, "z.y", "user", "k"); it != nil {
		t.Error("another extension read the key")
	}
	// tenant scope is shared inside the tenant, never across tenants, and writes need admin
	if _, err := s.Put(ctx, a1, "x.y", "tenant", "t", json.RawMessage(`1`)); err == nil {
		t.Fatal("non-admin wrote tenant scope")
	}
	if _, err := s.Put(ctx, pr("A", "adm", true), "x.y", "tenant", "t", json.RawMessage(`1`)); err != nil {
		t.Fatal(err)
	}
	if it, _ := s.Get(ctx, a2, "x.y", "tenant", "t"); it == nil {
		t.Error("tenant scope not shared in tenant")
	}
	if it, _ := s.Get(ctx, b1, "x.y", "tenant", "t"); it != nil {
		t.Error("tenant scope leaked across tenants")
	}
}

func TestLimitsAndList(t *testing.T) {
	s, _ := Open("", func() (int, int) { return 20, 2 })
	defer s.Close()
	ctx, p := context.Background(), pr("A", "u", false)
	for _, k := range []string{"dash:b", "dash:a", "q:1"} {
		_, err := s.Put(ctx, p, "x.y", "user", k, json.RawMessage(`1`))
		if k == "q:1" {
			if !errors.Is(err, errFull) {
				t.Fatalf("third key: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(ctx, p, "x.y", "user", "dash:a", json.RawMessage(`2`)); err != nil {
		t.Fatalf("overwrite at the cap must work: %v", err)
	}
	if _, err := s.Put(ctx, p, "x.y", "user", "dash:a", json.RawMessage(`"`+strings.Repeat("x", 30)+`"`)); !errors.Is(err, errTooBig) {
		t.Fatalf("big value: %v", err)
	}
	items, _ := s.List(ctx, p, "x.y", "user", "dash:", 10)
	if len(items) != 2 || items[0].Key != "dash:a" || string(items[0].Value) != "2" {
		t.Fatalf("list: %+v", items)
	}
	if items, _ := s.List(ctx, p, "x.y", "user", "q:", 10); len(items) != 0 {
		t.Fatal("prefix filter")
	}
	_ = s.Delete(ctx, p, "x.y", "user", "dash:a")
	if it, _ := s.Get(ctx, p, "x.y", "user", "dash:a"); it != nil {
		t.Fatal("delete")
	}
}

// R167-03: one extension's whole share of a workspace is bounded across people (ten times the per person key limit, 64 MiB), not only per person.
func TestAnExtensionHasAWorkspaceTotal(t *testing.T) {
	s, _ := Open("", func() (int, int) { return 1 << 20, 2 }) // 2 keys per person: 20 keys in all
	defer s.Close()
	ctx := context.Background()
	n := 0
	for u := 0; u < 20; u++ {
		for _, k := range []string{"a", "b"} {
			_, err := s.Put(ctx, pr("A", "u"+strconv.Itoa(u), false), "x.y", "user", k, json.RawMessage(`1`))
			if err == nil {
				n++
			} else if !errors.Is(err, errTotal) {
				t.Fatal(err)
			}
		}
	}
	if n != 20 {
		t.Fatalf("keys stored across people: %d, want 20", n)
	}
	if _, err := s.Put(ctx, pr("A", "newcomer", false), "x.y", "user", "a", json.RawMessage(`1`)); !errors.Is(err, errTotal) {
		t.Fatalf("a 21st key: %v", err)
	}
	if _, err := s.Put(ctx, pr("A", "u0", false), "x.y", "user", "a", json.RawMessage(`2`)); err != nil {
		t.Fatalf("an overwrite at the total must work: %v", err)
	}
	if _, err := s.Put(ctx, pr("B", "u0", false), "x.y", "user", "a", json.RawMessage(`1`)); err != nil {
		t.Fatalf("another workspace has its own total: %v", err)
	}
	if _, err := s.Put(ctx, pr("A", "u0", false), "z.y", "user", "a", json.RawMessage(`1`)); err != nil {
		t.Fatalf("another extension has its own total: %v", err)
	}
	// bytes: 64 MiB per extension per workspace; an overwrite counts the difference
	big := json.RawMessage(`"` + strings.Repeat("x", 1<<20) + `"`)
	s2, _ := Open("", func() (int, int) { return 2 << 20, 1000 })
	defer s2.Close()
	stored := 0
	for u := 0; u < 80; u++ {
		if _, err := s2.Put(ctx, pr("A", "u"+strconv.Itoa(u), false), "x.y", "user", "k", big); err == nil {
			stored++
		} else if !errors.Is(err, errTotal) {
			t.Fatal(err)
		}
	}
	if stored < 60 || stored > 63 {
		t.Fatalf("1 MiB values stored before the 64 MiB total: %d", stored)
	}
}

// R168-02: the total counts bytes, not characters: 4 byte characters (three times for CJK) must hit 64 MiB of bytes.
func TestTheWorkspaceTotalCountsBytesNotCharacters(t *testing.T) {
	s, _ := Open("", func() (int, int) { return 300000, 100000 })
	defer s.Close()
	ctx := context.Background()
	v4 := json.RawMessage(`"` + strings.Repeat("\U0001F600", 65000) + `"`) // 260,002 bytes, 65,001 characters
	if len(v4) != 260002 {
		t.Fatalf("fixture: %d", len(v4))
	}
	stored := 0
	for u := 0; u < 400; u++ {
		_, err := s.Put(ctx, pr("A", "u"+strconv.Itoa(u), false), "x.y", "user", "k", v4)
		if err == nil {
			stored++
		} else if !errors.Is(err, errTotal) {
			t.Fatal(err)
		}
	}
	if want := ExtTotalBytes / len(v4); stored != want {
		t.Fatalf("stored %d values of 260,002 bytes, want %d (64 MiB)", stored, want)
	}
	// an overwrite at the cap counts the bytes it replaces, not the characters: the same size again must work
	if _, err := s.Put(ctx, pr("A", "u0", false), "x.y", "user", "k", v4); err != nil {
		t.Fatalf("overwriting a 4 byte character value with one of the same size at the cap: %v", err)
	}
	var tb int
	_ = s.db.QueryRow(`SELECT SUM(LENGTH(CAST(value AS BLOB))) FROM ext_kv`).Scan(&tb)
	if tb > ExtTotalBytes {
		t.Fatalf("%d bytes stored, over %d", tb, ExtTotalBytes)
	}
	// a NUL in the text does not end the count early (LENGTH of a TEXT value stops there)
	s2, _ := Open("", func() (int, int) { return 300000, 100000 })
	defer s2.Close()
	nul := json.RawMessage(`"` + strings.Repeat("\\u0000a", 40000) + `"`)
	n := 0
	for u := 0; u < 400; u++ {
		if _, err := s2.Put(ctx, pr("A", "u"+strconv.Itoa(u), false), "x.y", "user", "k", nul); err == nil {
			n++
		}
	}
	if n > ExtTotalBytes/len(nul) {
		t.Fatalf("stored %d values with NULs, at most %d fit", n, ExtTotalBytes/len(nul))
	}
}

func TestHTTP(t *testing.T) {
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{})
	kv, _ := Open("", nil)
	defer kv.Close()
	auth := httpapi.TokenAuth{"u": {TenantID: "A", UserID: "u", Scopes: []string{"read", "write"}}, "ro": {TenantID: "A", UserID: "u", Scopes: []string{"read"}}}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{kv.Module()}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	do := func(tok, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const base = "/v1/ext-storage/nebula.explore/user/"
	if c, b := do("u", "PUT", base+"queries:one", `{"value":{"name":"q"}}`); c != 200 {
		t.Fatalf("put %d %s", c, b)
	}
	if c, b := do("u", "GET", base+"queries:one", ""); c != 200 || !strings.Contains(b, `"name":"q"`) {
		t.Fatalf("get %d %s", c, b)
	}
	if c, b := do("u", "GET", "/v1/ext-storage/nebula.explore/user?prefix=queries:", ""); c != 200 || !strings.Contains(b, "queries:one") {
		t.Fatalf("list %d %s", c, b)
	}
	if c, _ := do("ro", "PUT", base+"k", `{"value":1}`); c != http.StatusForbidden {
		t.Fatalf("read-only token wrote: %d", c)
	}
	if c, _ := do("u", "PUT", base+"bad%20key", `{"value":1}`); c != 422 {
		t.Fatalf("bad key accepted: %d", c)
	}
	if c, _ := do("u", "PUT", base+"k", `{"nope":1}`); c != 422 {
		t.Fatalf("missing value accepted: %d", c)
	}
	if c, b := do("u", "PUT", "/v1/ext-storage/nebula.explore/tenant/k", `{"value":1}`); c != 403 || !strings.Contains(b, "tenant_storage_admin_only") {
		t.Fatalf("tenant write by non-admin: %d %s", c, b)
	}
	if c, _ := do("u", "PUT", base+"dry?dryRun=true", `{"value":1}`); c != 200 {
		t.Fatal("dryRun")
	}
	if c, _ := do("u", "GET", base+"dry", ""); c != 404 {
		t.Fatalf("dryRun stored something: %d", c)
	}
	if c, _ := do("u", "DELETE", base+"queries:one", ""); c != 204 {
		t.Fatal("delete")
	}
	if c, _ := do("u", "GET", base+"queries:one", ""); c != 404 {
		t.Fatal("deleted key still there")
	}

}

func TestPurgeExtDeletesOnlyThatExtensionInThatTenant(t *testing.T) {
	s, _ := Open("", nil)
	defer s.Close()
	ctx := context.Background()
	a, adm, b := pr("A", "u1", false), pr("A", "adm", true), pr("B", "u1", false)
	put := func(p tenant.Principal, ext, scope string) {
		if _, err := s.Put(ctx, p, ext, scope, "k", json.RawMessage(`1`)); err != nil {
			t.Fatal(err)
		}
	}
	put(a, "x.y", "user")
	put(adm, "x.y", "tenant")
	put(a, "z.y", "user") // another extension, same tenant
	put(b, "x.y", "user") // same extension, another tenant
	if err := s.PurgeExt(ctx, "A", "x.y"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p          tenant.Principal
		ext, scope string
		want       bool
	}{{a, "x.y", "user", false}, {a, "x.y", "tenant", false}, {a, "z.y", "user", true}, {b, "x.y", "user", true}} {
		it, _ := s.Get(ctx, c.p, c.ext, c.scope, "k")
		if (it != nil) != c.want {
			t.Errorf("%s %s/%s: present=%v want %v", c.p.TenantID, c.ext, c.scope, it != nil, c.want)
		}
	}
}
