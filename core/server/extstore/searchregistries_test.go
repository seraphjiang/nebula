package extstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/extsrc"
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
	h.svc.dropSearchCache("A") // the registry changed under us: a registry change drops the cached listing
	if got := h.svc.SearchRegistries(adminCtx("A", "alice"), ""); len(got) != 1 || got[0].LatestVersion != "1.9.0" {
		t.Fatalf("latest: %+v", got)
	}
}

// ---- R105-01: parallel under one deadline, cached, capped ----

type fakeLister struct {
	mu    sync.Mutex
	calls map[string]int
	slow  map[string]bool
	dead  map[string]bool
	n     int // how many extensions a fast registry lists
}

func (f *fakeLister) list(ctx context.Context, _, name, q string) ([]extsrc.Meta, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name+"|"+q]++
	slow, dead := f.slow[name], f.dead[name]
	f.mu.Unlock()
	if slow {
		<-ctx.Done() // a registry that never answers
		return nil, ctx.Err()
	}
	if dead {
		return nil, errors.New("connection refused")
	}
	n := f.n
	if n == 0 {
		n = 1
	}
	var out []extsrc.Meta
	for i := n - 1; i >= 0; i-- { // listed in reverse: the cap must keep the lowest ids, not the first listed
		out = append(out, extsrc.Meta{ID: fmt.Sprintf("%s.ext%04d", name, i), Name: name, Publisher: "p", Versions: []extsrc.VersionMeta{{Version: "1.0.0", Permissions: []string{"kv"}}}})
	}
	return out, nil
}

func (f *fakeLister) count(name, q string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name+"|"+q]
}

func TestASlowRegistryDoesNotSlowTheOthers(t *testing.T) {
	h := newHarness(t)
	f := &fakeLister{slow: map[string]bool{"slow1": true, "slow2": true}}
	start := time.Now()
	got := h.svc.searchRegistries(context.Background(), "A", []string{"slow1", "fast", "slow2"}, "", f.list, 400*time.Millisecond)
	el := time.Since(start)
	if el > 2*time.Second { // two stalled registries cost one deadline, not two, and nothing like 5 s each
		t.Fatalf("the search took %v", el)
	}
	if len(got) != 1 || got[0].Registry != "fast" {
		t.Fatalf("the fast registry's offers are kept: %+v", got)
	}
	// the stalled registries are remembered as failed for a short while: a second search does not wait again
	start = time.Now()
	h.svc.searchRegistries(context.Background(), "A", []string{"slow1", "fast", "slow2"}, "", f.list, 400*time.Millisecond)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("the second search waited again: %v", time.Since(start))
	}
}

func TestRegistryListingsAreCachedAndDroppedWhenRegistriesChange(t *testing.T) {
	h := newHarness(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	h.svc.now = func() time.Time { return now }
	f := &fakeLister{dead: map[string]bool{"bad": true}}
	run := func(tn, q string) []extensions.RegistryOffer {
		return h.svc.searchRegistries(context.Background(), tn, []string{"good", "bad"}, q, f.list, time.Second)
	}
	run("A", "")
	run("A", "")
	if f.count("good", "") != 1 || f.count("bad", "") != 1 {
		t.Fatalf("a repeat inside the cache time made calls: good %d bad %d", f.count("good", ""), f.count("bad", ""))
	}
	run("A", "hello") // another text is another question
	if f.count("good", "hello") != 1 {
		t.Fatal("a different text must ask")
	}
	run("B", "") // another workspace never shares an answer
	if f.count("good", "") != 2 {
		t.Fatalf("tenant B reused tenant A's listing: %d", f.count("good", ""))
	}
	now = now.Add(20 * time.Second) // a failure is remembered shorter (15 s) than a good answer (45 s)
	run("A", "")
	if f.count("bad", "") != 3 || f.count("good", "") != 2 { // bad: A, B, and A again once its 15 s are over
		t.Fatalf("after 20 s: good %d bad %d", f.count("good", ""), f.count("bad", ""))
	}
	now = now.Add(30 * time.Second) // 50 s since the good answer
	run("A", "")
	if f.count("good", "") != 3 {
		t.Fatalf("after 50 s the listing is asked again: %d", f.count("good", ""))
	}
	// a change of the workspace's registries drops its cache, and only its own
	run("A", "")
	run("B", "") // both are fresh now
	base := f.count("good", "")
	run("A", "")
	run("B", "")
	if f.count("good", "") != base {
		t.Fatal("fresh answers were asked again")
	}
	h.svc.dropSearchCache("A")
	run("A", "")
	run("B", "")
	if f.count("good", "") != base+1 {
		t.Fatalf("A asked again once, B not at all: %d -> %d", base, f.count("good", ""))
	}
	// the real operations call it: a removal that is refused still counts as an attempt to change them (not a dry run)
	run("A", "")
	before := f.count("good", "")
	if err := h.svc.RemoveRegistry(adminCtx("A", "alice"), "no-such-registry", false); err == nil {
		t.Fatal("removed a registry that is not there")
	}
	run("A", "")
	if f.count("good", "") != before+1 {
		t.Fatal("removeRegistry did not drop the cache")
	}
	run("A", "")
	before = f.count("good", "")
	_ = h.svc.RemoveRegistry(adminCtx("A", "alice"), "no-such-registry", true) // a dry run changes nothing and keeps the cache
	run("A", "")
	if f.count("good", "") != before {
		t.Fatal("a dry run dropped the cache")
	}
}

func TestARegistryOffersAtMostTwoHundredEntries(t *testing.T) {
	h := newHarness(t)
	f := &fakeLister{n: 500}
	got := h.svc.searchRegistries(context.Background(), "A", []string{"big"}, "", f.list, time.Second)
	if len(got) != searchPerRegistry {
		t.Fatalf("%d offers", len(got))
	}
	if got[0].ID != "big.ext0000" || got[len(got)-1].ID != fmt.Sprintf("big.ext%04d", searchPerRegistry-1) {
		t.Fatalf("the cap keeps the lowest ids in order: %s .. %s", got[0].ID, got[len(got)-1].ID)
	}
}

func TestTheRealSearchIsCachedToo(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, nil)
	var mu sync.Mutex
	asked := 0
	h.svc.searchListFn = func(ctx context.Context, tn, name, q string) ([]extsrc.Meta, error) {
		mu.Lock()
		asked++
		mu.Unlock()
		return h.svc.listRegistryMetas(ctx, tn, name, q)
	}
	a := adminCtx("A", "alice")
	if got := h.svc.SearchRegistries(a, ""); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	first := asked
	if got := h.svc.SearchRegistries(a, ""); len(got) != 1 || asked != first {
		t.Fatalf("second search: asked %d -> %d", first, asked)
	}
	reader := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "carol", Scopes: []string{"read"}})
	if got := h.svc.SearchRegistries(reader, ""); len(got) != 0 || asked != first {
		t.Fatal("the admin-only rule must hold with a warm cache")
	}
}
