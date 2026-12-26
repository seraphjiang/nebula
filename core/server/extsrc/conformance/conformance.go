// Package conformance is the test suite every extsrc.Source and extsrc.PackageStore implementation must pass,
// including the fakes other tests use. An implementation's own test file calls RunSource or RunStore with a factory.
// The suite is also the executable form of the contract in docs/INTERFACES.md.
package conformance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

// Seed is a package the suite asks a factory to make available in the source under test.
type Seed struct {
	ID, Version string
	Perms       []string
	Archive     []byte
	// Signature is a valid signature by the suite's trusted key ("" for an unsigned seed).
	Signature string
}

// Fixture is a source populated with the seeds.
type Fixture struct {
	Source extsrc.Source
	// Keys trusts the key that signed the seeds.
	Keys *sign.Keyring
	// IgnoresSignatures is set by sources whose trust comes from elsewhere (built-in catalog): Verify must then return
	// TrustBuiltin for every package.
	IgnoresSignatures bool
	// Tamper replaces the stored bytes of a seed so the source's integrity checks must catch it. Optional.
	Tamper func(t *testing.T, s Seed)
	// Revoke publishes a revocation. Optional (only registries have them).
	Revoke func(t *testing.T, id, version, reason string)
}

type Factory func(t *testing.T, seeds []Seed, trusted sign.PublicKey) Fixture

const (
	idA = "acme.alpha"
	idB = "acme.beta"
)

func seeds(t *testing.T) ([]Seed, sign.PublicKey, sign.SecretKey) {
	sk, pk := exttest.Key(t)
	mk := func(id, v string, perms []string, signed bool) Seed {
		a := exttest.Package(t, id, v, perms)
		s := Seed{ID: id, Version: v, Perms: perms, Archive: a}
		if signed {
			s.Signature = exttest.Sign(sk, a, id, v)
		}
		return s
	}
	return []Seed{
		mk(idA, "1.0.0", []string{"kv"}, true),
		mk(idA, "1.1.0", []string{"kv", "agent:invoke"}, true),
		mk(idA, "2.0.0-beta.1", nil, true),
		mk(idB, "0.1.0", nil, false),
	}, pk, sk
}

// RunSource runs the Source contract.
func RunSource(t *testing.T, mk Factory) {
	ss, pk, sk := seeds(t)
	fx := mk(t, ss, pk)
	src, ctx := fx.Source, context.Background()
	by := func(id, v string) Seed {
		for _, s := range ss {
			if s.ID == id && s.Version == v {
				return s
			}
		}
		t.Fatalf("no seed %s@%s", id, v)
		return Seed{}
	}

	t.Run("identity", func(t *testing.T) {
		if src.Name() == "" || src.Type() == "" {
			t.Fatalf("name %q type %q", src.Name(), src.Type())
		}
	})
	t.Run("list sorted with digests", func(t *testing.T) {
		got, err := src.List(ctx, extsrc.Query{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].ID != idA || got[1].ID != idB {
			t.Fatalf("want two extensions sorted by id, got %+v", got)
		}
		var vs []string
		for _, v := range got[0].Versions {
			vs = append(vs, v.Version)
			if v.Digest != extsrc.Digest(by(idA, v.Version).Archive) || v.Size != int64(len(by(idA, v.Version).Archive)) {
				t.Errorf("%s: digest or size does not match the archive: %+v", v.Version, v)
			}
		}
		if fmt.Sprint(vs) != "[1.0.0 1.1.0 2.0.0-beta.1]" {
			t.Fatalf("versions must be ascending, got %v", vs)
		}
		if got[0].Versions[1].Permissions[1] != "agent:invoke" {
			t.Errorf("permissions must be listed before download: %+v", got[0].Versions[1])
		}
	})
	t.Run("list filters", func(t *testing.T) {
		got, err := src.List(ctx, extsrc.Query{ID: idB})
		if err != nil || len(got) != 1 || got[0].ID != idB {
			t.Fatalf("id filter: %v %+v", err, got)
		}
		got, err = src.List(ctx, extsrc.Query{Text: "ALPHA"})
		if err != nil || len(got) != 1 || got[0].ID != idA {
			t.Fatalf("text filter must be case-insensitive: %v %+v", err, got)
		}
		got, err = src.List(ctx, extsrc.Query{ID: "acme.none"})
		if err != nil || len(got) != 0 {
			t.Fatalf("unknown id lists nothing, not an error: %v %+v", err, got)
		}
	})
	t.Run("get latest prefers stable", func(t *testing.T) {
		_, v, err := src.Get(ctx, idA, "")
		if err != nil || v.Version != "1.1.0" {
			t.Fatalf("latest of alpha must be 1.1.0 (a prerelease is not latest): %v %+v", err, v)
		}
		_, v, err = src.Get(ctx, idA, "1.0.0")
		if err != nil || v.Version != "1.0.0" {
			t.Fatalf("explicit version: %v %+v", err, v)
		}
	})
	t.Run("not found and hostile names", func(t *testing.T) {
		for _, c := range [][2]string{{"acme.none", ""}, {idA, "9.9.9"}} {
			if _, _, err := src.Get(ctx, c[0], c[1]); !errors.Is(err, extsrc.ErrNotFound) {
				t.Errorf("Get(%q,%q): want ErrNotFound, got %v", c[0], c[1], err)
			}
			if _, err := src.Fetch(ctx, c[0], c[1]); !errors.Is(err, extsrc.ErrNotFound) {
				t.Errorf("Fetch(%q,%q): want ErrNotFound, got %v", c[0], c[1], err)
			}
		}
		for _, c := range [][2]string{{"../../etc/passwd", ""}, {idA, "../1.0.0"}, {"acme.alpha/../x", "1.0.0"}, {"", ""}} {
			if _, err := src.Fetch(ctx, c[0], c[1]); err == nil {
				t.Errorf("Fetch(%q,%q) must fail", c[0], c[1])
			}
		}
	})
	t.Run("fetch returns exactly the published bytes", func(t *testing.T) {
		for _, s := range ss {
			p, err := src.Fetch(ctx, s.ID, s.Version)
			if err != nil {
				t.Fatalf("%s@%s: %v", s.ID, s.Version, err)
			}
			if !bytes.Equal(p.Archive, s.Archive) || p.ID != s.ID || p.Version != s.Version {
				t.Fatalf("%s@%s: bytes or identity differ", s.ID, s.Version)
			}
			if p.Meta.Digest != extsrc.Digest(p.Archive) {
				t.Fatalf("meta digest %s is not the digest of the bytes", p.Meta.Digest)
			}
			if _, err := pkg.Read(p.Archive, pkg.Limits{}); err != nil {
				t.Fatalf("archive does not parse: %v", err)
			}
		}
		p, err := src.Fetch(ctx, idA, "")
		if err != nil || p.Version != "1.1.0" {
			t.Fatalf("empty version fetches the latest stable: %v %v", err, p)
		}
	})
	t.Run("verify trust", func(t *testing.T) {
		p, _ := src.Fetch(ctx, idA, "1.0.0")
		tr, err := src.Verify(ctx, p, fx.Keys)
		if err != nil {
			t.Fatal(err)
		}
		if fx.IgnoresSignatures {
			if tr.Level != extsrc.TrustBuiltin {
				t.Fatalf("want builtin, got %+v", tr)
			}
			return
		}
		if tr.Level != extsrc.TrustSigned || tr.Signer != pk.ID.String() {
			t.Fatalf("signed package must verify with the signer id: %+v", tr)
		}
		u, _ := src.Fetch(ctx, idB, "0.1.0")
		if tr, err := src.Verify(ctx, u, fx.Keys); err != nil || tr.Level != extsrc.TrustUnsigned {
			t.Fatalf("a missing signature is unsigned, not an error: %+v %v", tr, err)
		}
		var te *extsrc.TrustError
		if _, err := src.Verify(ctx, p, sign.NewKeyring()); !errors.As(err, &te) || te.Code != "untrusted_publisher" {
			t.Fatalf("unknown key must be untrusted_publisher: %v", err)
		}
		// A valid signature for another release must not be accepted (replay across versions).
		other := *p
		other.Signature = exttest.Sign(sk, p.Archive, idA, "1.1.0")
		if _, err := src.Verify(ctx, &other, fx.Keys); !errors.As(err, &te) || te.Code != "bad_signature" {
			t.Fatalf("signature bound to another version must be bad_signature: %v", err)
		}
		// Flipped archive byte.
		flipped := *p
		flipped.Archive = append([]byte(nil), p.Archive...)
		flipped.Archive[len(flipped.Archive)/2] ^= 0xff
		if _, err := src.Verify(ctx, &flipped, fx.Keys); !errors.As(err, &te) || te.Code != "bad_signature" {
			t.Fatalf("modified archive must be bad_signature: %v", err)
		}
		// Garbage signature.
		junk := *p
		junk.Signature = "not a signature"
		if _, err := src.Verify(ctx, &junk, fx.Keys); !errors.As(err, &te) {
			t.Fatalf("garbage signature must be a TrustError: %v", err)
		}
	})
	t.Run("cancelled context", func(t *testing.T) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := src.List(c, extsrc.Query{}); err == nil {
			t.Error("List must honour cancellation")
		}
		if _, err := src.Fetch(c, idA, "1.0.0"); err == nil {
			t.Error("Fetch must honour cancellation")
		}
	})
	t.Run("concurrent reads", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := src.List(ctx, extsrc.Query{}); err != nil {
					t.Error(err)
				}
				if _, err := src.Fetch(ctx, idA, "1.0.0"); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	})
	if fx.Revoke != nil {
		t.Run("revocation", func(t *testing.T) {
			rv, ok := src.(extsrc.Revoker)
			if !ok {
				t.Fatal("a source that can revoke implements extsrc.Revoker")
			}
			fx.Revoke(t, idA, "1.0.0", "bad release")
			got, err := rv.Revocations(ctx)
			if err != nil || len(got) != 1 || got[0].ID != idA || got[0].Version != "1.0.0" || got[0].Reason != "bad release" {
				t.Fatalf("revocations: %v %+v", err, got)
			}
			if _, err := src.Fetch(ctx, idA, "1.0.0"); err == nil {
				t.Fatal("a revoked version must not be fetchable")
			}
			if _, v, err := src.Get(ctx, idA, ""); err != nil || v.Version != "1.1.0" {
				t.Fatalf("latest must skip the revoked version: %v %+v", err, v)
			}
			ms, _ := src.List(ctx, extsrc.Query{ID: idA})
			if len(ms) != 1 || !ms[0].Versions[0].Revoked {
				t.Fatalf("a revoked version stays listed with Revoked set: %+v", ms)
			}
		})
	}
	if fx.Tamper != nil {
		t.Run("tampered storage is never returned", func(t *testing.T) {
			s := by(idA, "1.1.0")
			fx.Tamper(t, s)
			p, err := src.Fetch(ctx, s.ID, s.Version)
			if err == nil && !bytes.Equal(p.Archive, s.Archive) {
				t.Fatal("Fetch returned bytes that differ from the published digest without an error")
			}
			if err == nil {
				t.Fatal("tampering was not detected")
			}
		})
	}
}

// StoreFixture is a package store plus a way to damage a stored package.
type StoreFixture struct {
	Store extsrc.PackageStore
	// Corrupt flips bytes of a stored archive behind the store's back.
	Corrupt func(t *testing.T, ref extsrc.Ref)
}

// RunStore runs the PackageStore contract.
func RunStore(t *testing.T, mk func(t *testing.T) StoreFixture) {
	fx := mk(t)
	st, ctx := fx.Store, context.Background()
	a1 := exttest.Package(t, idA, "1.0.0", nil)
	a2 := exttest.Package(t, idA, "1.1.0", nil)
	other := exttest.Package(t, idB, "0.1.0", nil)

	t.Run("put get roundtrip with signature", func(t *testing.T) {
		ref, err := st.Put(ctx, idA, "1.0.0", a1, "sig-text")
		if err != nil {
			t.Fatal(err)
		}
		if ref.Digest != extsrc.Digest(a1) || ref.Size != int64(len(a1)) || ref.ID != idA || ref.Version != "1.0.0" {
			t.Fatalf("ref %+v", ref)
		}
		b, sig, err := st.Get(ctx, idA, "1.0.0", ref.Digest)
		if err != nil || !bytes.Equal(b, a1) || sig != "sig-text" {
			t.Fatalf("get: %v sig %q", err, sig)
		}
	})
	t.Run("put is idempotent", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			if _, err := st.Put(ctx, idA, "1.0.0", a1, "sig-text"); err != nil {
				t.Fatal(err)
			}
		}
		refs, _ := st.List(ctx, idA)
		if len(refs) != 1 {
			t.Fatalf("same content must not duplicate: %+v", refs)
		}
	})
	t.Run("every version is kept and different content of one version coexists", func(t *testing.T) {
		if _, err := st.Put(ctx, idA, "1.1.0", a2, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Put(ctx, idB, "0.1.0", other, ""); err != nil {
			t.Fatal(err)
		}
		alt := exttest.Package(t, idA, "1.0.0", []string{"agent:invoke"}) // same version, different bytes
		altRef, err := st.Put(ctx, idA, "1.0.0", alt, "")
		if err != nil {
			t.Fatal(err)
		}
		refs, err := st.List(ctx, idA)
		if err != nil || len(refs) != 3 {
			t.Fatalf("want 3 refs of alpha: %v %+v", err, refs)
		}
		if refs[0].Version != "1.0.0" || refs[2].Version != "1.1.0" {
			t.Fatalf("sorted by version: %+v", refs)
		}
		all, _ := st.List(ctx, "")
		if len(all) != 4 {
			t.Fatalf("list all: %+v", all)
		}
		b, _, _ := st.Get(ctx, idA, "1.0.0", altRef.Digest)
		if !bytes.Equal(b, alt) {
			t.Fatal("the old digest must still address the old bytes and the new one the new")
		}
	})
	t.Run("get needs the right digest", func(t *testing.T) {
		if _, _, err := st.Get(ctx, idA, "1.0.0", extsrc.Digest([]byte("nope"))); !errors.Is(err, extsrc.ErrNotFound) {
			t.Fatalf("unknown digest: %v", err)
		}
		if _, _, err := st.Get(ctx, idA, "7.7.7", extsrc.Digest(a1)); !errors.Is(err, extsrc.ErrNotFound) {
			t.Fatalf("unknown version: %v", err)
		}
	})
	t.Run("hostile names are refused", func(t *testing.T) {
		d := extsrc.Digest(a1)
		for _, c := range [][3]string{{"../x", "1.0.0", d}, {idA, "../../x", d}, {idA, "1.0.0", "../../etc"}, {"a/b.c", "1", d}, {"", "1", d}, {idA, "", d}} {
			if _, err := st.Put(ctx, c[0], c[1], a1, ""); err == nil && c[2] == d {
				t.Errorf("Put(%q,%q) must fail", c[0], c[1])
			}
			if _, _, err := st.Get(ctx, c[0], c[1], c[2]); err == nil {
				t.Errorf("Get(%q,%q,%q) must fail", c[0], c[1], c[2])
			}
			if err := st.Delete(ctx, c[0], c[1], c[2]); err == nil {
				t.Errorf("Delete(%q,%q,%q) must fail", c[0], c[1], c[2])
			}
		}
		if _, err := st.List(ctx, "../x"); err == nil {
			t.Error("List with a hostile id must fail")
		}
	})
	t.Run("large package", func(t *testing.T) {
		big := bytes.Repeat([]byte("0123456789abcdef"), 400<<10) // 6.4 MB
		ref, err := st.Put(ctx, idB, "9.0.0", big, "")
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := st.Get(ctx, idB, "9.0.0", ref.Digest)
		if err != nil || !bytes.Equal(b, big) {
			t.Fatalf("large roundtrip: %v", err)
		}
		_ = st.Delete(ctx, idB, "9.0.0", ref.Digest)
	})
	t.Run("concurrent puts", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := st.Put(ctx, idB, "0.2.0", other, ""); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		refs, _ := st.List(ctx, idB)
		n := 0
		for _, r := range refs {
			if r.Version == "0.2.0" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("identical concurrent puts must converge on one object, got %d", n)
		}
	})
	t.Run("delete", func(t *testing.T) {
		d := extsrc.Digest(a2)
		if err := st.Delete(ctx, idA, "1.1.0", d); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Get(ctx, idA, "1.1.0", d); !errors.Is(err, extsrc.ErrNotFound) {
			t.Fatalf("deleted package must be gone: %v", err)
		}
		if err := st.Delete(ctx, idA, "1.1.0", d); err != nil {
			t.Fatalf("deleting an absent package is not an error: %v", err)
		}
	})
	t.Run("namespaces are isolated", func(t *testing.T) {
		ns, ok := st.(extsrc.Namespacer)
		if !ok {
			t.Skip("store has no namespaces")
		}
		x, err := ns.Namespace("ns-one")
		if err != nil {
			t.Fatal(err)
		}
		y, _ := ns.Namespace("ns-two")
		ref, err := x.Put(ctx, idA, "5.0.0", exttest.Package(t, idA, "5.0.0", nil), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := y.Get(ctx, idA, "5.0.0", ref.Digest); !errors.Is(err, extsrc.ErrNotFound) {
			t.Fatalf("another namespace must not see it: %v", err)
		}
		if r, _ := y.List(ctx, ""); len(r) != 0 {
			t.Fatalf("other namespace lists %+v", r)
		}
		for _, r := range mustList(t, st) {
			if r.Version == "5.0.0" {
				t.Fatalf("the parent store must not list a namespace's packages: %+v", r)
			}
		}
		if _, err := ns.Namespace("../x"); err == nil {
			t.Fatal("hostile namespace name accepted")
		}
	})
	if fx.Corrupt != nil {
		t.Run("integrity is checked on every read", func(t *testing.T) {
			ref, err := st.Put(ctx, idB, "3.0.0", exttest.Package(t, idB, "3.0.0", nil), "")
			if err != nil {
				t.Fatal(err)
			}
			fx.Corrupt(t, ref)
			b, _, err := st.Get(ctx, idB, "3.0.0", ref.Digest)
			if !errors.Is(err, extsrc.ErrIntegrity) || b != nil {
				t.Fatalf("a modified object must give ErrIntegrity and no bytes, got %v (%d bytes)", err, len(b))
			}
		})
	}
	t.Run("cancelled context", func(t *testing.T) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := st.Put(c, idB, "4.0.0", other, ""); err == nil {
			t.Error("Put must honour cancellation")
		}
	})
}

func mustList(t *testing.T, st extsrc.PackageStore) []extsrc.Ref {
	r, err := st.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}
