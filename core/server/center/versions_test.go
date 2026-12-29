package center

import (
	"context"
	"encoding/json"
	"testing"

	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func (e *env) index() *registry.Index {
	e.t.Helper()
	c, err := registry.New("c", e.s.TreeDir("T"), registry.Options{IndexKeys: sign.NewKeyring(e.idx.Public())})
	if err != nil {
		e.t.Fatal(err)
	}
	ix, err := c.Index(context.Background())
	if err != nil {
		e.t.Fatalf("the tree does not verify: %v", err)
	}
	return ix
}

func (e *env) client() *registry.Client {
	c, _ := registry.New("c", e.s.TreeDir("T"), registry.Options{IndexKeys: sign.NewKeyring(e.idx.Public())})
	return c
}

func versionsEnv(t *testing.T) (*env, sign.SecretKey, sign.SecretKey) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	bk := e.verified("bob", "beta")
	publishPkg(t, e, "alice", ak, buildPkg(t, "acme", "acme.x", "1.0.0", []string{"kv"}, ""), "acme.x", "1.0.0")
	publishPkg(t, e, "alice", ak, buildPkg(t, "acme", "acme.x", "1.1.0", []string{"kv"}, ""), "acme.x", "1.1.0")
	publishPkg(t, e, "bob", bk, buildPkg(t, "beta", "beta.y", "1.0.0", []string{"kv"}, ""), "beta.y", "1.0.0")
	return e, ak, bk
}

// EC9: a yank hides a version from new installs and from latest, and is not a revocation.
func TestYankIsNotARevocation(t *testing.T) {
	e, _, _ := versionsEnv(t)
	serial := e.index().Serial
	got, err := e.s.Yank(person("alice", false), "acme.x", "1.1.0", ReasonRequest{Reason: "broken on Safari"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Versions[1].Yanked || got.Versions[1].YankedBy != "publisher" {
		t.Fatalf("%+v", got)
	}
	ix := e.index()
	if ix.Serial != serial+1 {
		t.Fatalf("serial %d, want %d", ix.Serial, serial+1)
	}
	if len(ix.Revoked) != 0 {
		t.Fatalf("a yank produced a revocation: %+v", ix.Revoked)
	}
	var ext registry.Extension
	for _, x := range ix.Extensions {
		if x.ID == "acme.x" {
			ext = x
		}
	}
	if l, _ := ext.Latest(); l.Version != "1.0.0" {
		t.Fatalf("latest is %s", l.Version)
	}
	c := e.client()
	if d, err := c.Fetch(context.Background(), "acme.x", ""); err != nil || d.Version.Version != "1.0.0" {
		t.Fatalf("fetch latest: %v", err)
	}
	if _, err := c.Fetch(context.Background(), "acme.x", "1.1.0"); err != nil {
		t.Fatalf("an install pinned to the yanked version: %v", err)
	}
	if hits, _ := c.Search(context.Background(), "acme", ""); len(hits) != 1 || hits[0].Latest.Version != "1.0.0" {
		t.Fatalf("search: %+v", hits)
	}
	if _, err := e.s.Yank(person("alice", false), "acme.x", "1.1.0", ReasonRequest{Reason: "again"}); err == nil {
		t.Fatal("yanked twice")
	}
	if _, err := e.s.Unyank(person("alice", false), "acme.x", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	ext = e.index().Extensions[0]
	if l, _ := ext.Latest(); l.Version != "1.1.0" {
		t.Fatalf("after unyank latest is %s", l.Version)
	}
}

func TestOnlyThePublisherOrAnAdministratorChangesAVersion(t *testing.T) {
	e, _, _ := versionsEnv(t)
	// bob cannot touch alice's extension, and learns nothing about it
	for name, f := range map[string]func() error{
		"yank": func() error {
			_, err := e.s.Yank(person("bob", false), "acme.x", "1.0.0", ReasonRequest{Reason: "mine now"})
			return err
		},
		"revoke": func() error {
			_, err := e.s.Revoke(person("bob", false), "acme.x", "1.0.0", ReasonRequest{Reason: "sabotage"})
			return err
		},
		"deprecate": func() error {
			_, err := e.s.Deprecate(person("bob", false), "acme.x", "1.0.0", DeprecateRequest{Message: "use beta.y"})
			return err
		},
		"stranger": func() error {
			_, err := e.s.Yank(person("nobody", false), "acme.x", "1.0.0", ReasonRequest{Reason: "just because"})
			return err
		},
		"token": func() error {
			_, err := e.s.Revoke(tokenCtx("alice"), "acme.x", "1.0.0", ReasonRequest{Reason: "by token"})
			return err
		},
		"unknown": func() error {
			_, err := e.s.Yank(person("alice", false), "acme.x", "9.9.9", ReasonRequest{Reason: "no such"})
			return err
		},
	} {
		if err := f(); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	wantCode(t, func() error {
		_, err := e.s.Revoke(person("bob", false), "acme.x", "1.0.0", ReasonRequest{Reason: "sabotage"})
		return err
	}(), "not_found")
	if ix := e.index(); len(ix.Revoked) != 0 {
		t.Fatalf("a refused revocation reached the index: %+v", ix.Revoked)
	}
	// reasons are required
	_, err := e.s.Yank(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "x"})
	wantCode(t, err, "validation_failed")
	// an administrator can act on any version
	if _, err := e.s.Yank(person("rev", true), "beta.y", "1.0.0", ReasonRequest{Reason: "security report"}); err != nil {
		t.Fatal(err)
	}
	// what a reviewer yanked, the publisher cannot bring back
	_, err = e.s.Unyank(person("bob", false), "beta.y", "1.0.0")
	wantCode(t, err, "yanked_by_reviewer")
	if _, err := e.s.Unyank(person("rev", true), "beta.y", "1.0.0"); err != nil {
		t.Fatal(err)
	}
}

func TestRevocationIsListedSignedAndStays(t *testing.T) {
	e, _, _ := versionsEnv(t)
	if _, err := e.s.Revoke(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "leaked token in the bundle"}); err != nil {
		t.Fatal(err)
	}
	ix := e.index() // verifies under the index key
	if len(ix.Revoked) != 1 || ix.Revoked[0].ID != "acme.x" || ix.Revoked[0].Version != "1.0.0" || ix.Revoked[0].Reason != "leaked token in the bundle" {
		t.Fatalf("%+v", ix.Revoked)
	}
	if _, rev := ix.IsRevoked("acme.x", "1.0.0"); !rev {
		t.Fatal("not revoked for a client")
	}
	if _, err := e.client().Fetch(context.Background(), "acme.x", "1.0.0"); err == nil {
		t.Fatal("a revoked version downloads")
	}
	if d, err := e.client().Fetch(context.Background(), "acme.x", ""); err != nil || d.Version.Version != "1.1.0" {
		t.Fatalf("latest after a revocation: %v", err)
	}
	// there is no way back: not by a second revoke, not by unyank, and not for the administrator either
	_, err := e.s.Revoke(person("rev", true), "acme.x", "1.0.0", ReasonRequest{Reason: "again please"})
	wantCode(t, err, "already_revoked")
	e.s.Yank(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "and yank"})
	_, err = e.s.Unyank(person("rev", true), "acme.x", "1.0.0")
	wantCode(t, err, "revoked")
	list, _ := e.s.ListExtensions(person("alice", false))
	if len(list) != 1 || !list[0].Versions[0].Revoked || list[0].Versions[0].RevokedBy != "publisher" {
		t.Fatalf("%+v", list)
	}
	if other, _ := e.s.ListExtensions(person("bob", false)); len(other) != 1 || other[0].ID != "beta.y" {
		t.Fatalf("bob sees %+v", other)
	}
	if all, _ := e.s.ListExtensions(person("rev", true)); len(all) != 2 {
		t.Fatalf("admin sees %d", len(all))
	}
	// a suspended publisher can still pull his own version back from the world, but not bring one in
	e.s.SetPublisherStatus(person("root", true), "acme", StatusRequest{Status: "suspended", Reason: "complaint"})
	if _, err := e.s.Revoke(person("alice", false), "acme.x", "1.1.0", ReasonRequest{Reason: "pull everything"}); err != nil {
		t.Fatalf("a suspended publisher could not revoke his own version: %v", err)
	}
}

func TestDeprecation(t *testing.T) {
	e, _, _ := versionsEnv(t)
	if _, err := e.s.Deprecate(person("alice", false), "acme.x", "1.0.0", DeprecateRequest{Message: "use acme.x 1.1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Deprecate(person("alice", false), "acme.x", "1.0.0", DeprecateRequest{Message: "two\nlines"}); err == nil {
		t.Fatal("a multi line message")
	}
	if v := e.index().Extensions[0].Versions[0]; v.Deprecated != "use acme.x 1.1" {
		t.Fatalf("%+v", v)
	}
	e.s.Deprecate(person("alice", false), "acme.x", "1.0.0", DeprecateRequest{Message: ""})
	if v := e.index().Extensions[0].Versions[0]; v.Deprecated != "" {
		t.Fatalf("not cleared: %+v", v)
	}
}

// EC3 for the new flags: the signer signs an index only when yanks, deprecations and revocations match the recorded state.
func TestSignerRefusesAnIndexThatDisagreesWithTheRecordedFlags(t *testing.T) {
	e, _, _ := versionsEnv(t)
	ctx := context.Background()
	base := e.index()
	n := int64(100)
	sign1 := func(mut func(ix *registry.Index)) error {
		var ix registry.Index
		b, _ := json.Marshal(base)
		json.Unmarshal(b, &ix)
		n++
		ix.Serial = n
		mut(&ix)
		body, _ := json.Marshal(ix)
		_, err := e.s.sgn.signIndex(ctx, e.s.db, "T", body)
		return err
	}
	wantCode(t, sign1(func(ix *registry.Index) {
		ix.Revoked = append(ix.Revoked, registry.Revocation{ID: "beta.y", Version: "1.0.0", Reason: "forged"})
	}), "not_approved")
	wantCode(t, sign1(func(ix *registry.Index) {
		ix.Extensions[0].Versions[0].Yanked = &registry.Yank{At: "2026-01-01T00:00:00Z", Reason: "forged"}
	}), "not_approved")
	wantCode(t, sign1(func(ix *registry.Index) { ix.Extensions[0].Versions[0].Deprecated = "forged" }), "not_approved")
	// a recorded revocation cannot be left out of an index, nor withdrawn by one
	if _, err := e.s.Revoke(person("rev", true), "beta.y", "1.0.0", ReasonRequest{Reason: "real revocation"}); err != nil {
		t.Fatal(err)
	}
	base = e.index()
	wantCode(t, sign1(func(ix *registry.Index) { ix.Revoked = nil }), "not_approved")
	wantCode(t, sign1(func(ix *registry.Index) { ix.Revoked[0].Withdrawn = true }), "not_approved")
	if err := sign1(func(ix *registry.Index) {}); err != nil {
		t.Fatalf("the honest index: %v", err)
	}
}

func TestVersionChangeNeedsTheAuditLogAndKeepsTheOldTree(t *testing.T) {
	e, _, _ := versionsEnv(t)
	serial := e.index().Serial
	e.au.fail = true
	if _, err := e.s.Revoke(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "audit is down"}); err == nil {
		t.Fatal("revoked without an audit row")
	}
	e.au.fail = false
	ix := e.index()
	if ix.Serial != serial || len(ix.Revoked) != 0 {
		t.Fatalf("the tree changed: %+v", ix)
	}
	// and the state did not change either, so the retry works
	if _, err := e.s.Revoke(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "audit is back"}); err != nil {
		t.Fatal(err)
	}
}
