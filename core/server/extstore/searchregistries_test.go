package extstore

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// M2.7: searchStore over registries. SearchRegistries is what the store search merges in; it needs the same right as listing registries and
// never fails the search because a registry is down.
func TestSearchRegistriesNeedsTheRightThatListsRegistries(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, nil)
	offers := h.svc.SearchRegistries(adminCtx("A", "alice"), "")
	if len(offers) != 1 {
		t.Fatalf("%+v", offers)
	}
	o := offers[0]
	if o.Registry != "main" || o.ID != ext || o.LatestVersion != "1.0.0" || o.Publisher != "acme" || len(o.Permissions) != 1 || o.Permissions[0] != "kv" {
		t.Fatalf("offer %+v", o)
	}
	// a text filter is the registry's own
	if got := h.svc.SearchRegistries(adminCtx("A", "alice"), "no-such-extension-anywhere"); len(got) != 0 {
		t.Fatalf("filter: %+v", got)
	}
	// someone without the admin scope, and a call without a principal, get nothing (and no error text to read)
	reader := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "carol", Scopes: []string{"read"}})
	if got := h.svc.SearchRegistries(reader, ""); len(got) != 0 {
		t.Fatalf("a reader sees the registries: %+v", got)
	}
	if got := h.svc.SearchRegistries(context.Background(), ""); len(got) != 0 {
		t.Fatalf("no principal: %+v", got)
	}
	// the highest version is the latest one, whatever the order the registry lists them in; a revoked version is never offered as the latest
	h.pub.release("1.10.0", []string{"kv", "journey:emit"}, nil)
	h.pub.release("1.9.0", []string{"kv"}, nil)
	h.pub.revoke("1.10.0", "bad build")
	if got := h.svc.SearchRegistries(adminCtx("A", "alice"), ""); len(got) != 1 || got[0].LatestVersion != "1.9.0" {
		t.Fatalf("latest: %+v", got)
	}
}
