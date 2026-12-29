package extsrc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// centerFixture is a center tree served over http: one publisher key, one index/attestation key.
type centerFixture struct {
	t      *testing.T
	dir    string
	srv    *httptest.Server
	pub    *exttest.Publisher
	idx    sign.SecretKey
	idxPub sign.PublicKey
	pk     sign.SecretKey
	serial int64
}

func newCenter(t *testing.T) *centerFixture {
	dir := t.TempDir()
	f := &centerFixture{t: t, dir: dir, serial: 100}
	f.idx, f.idxPub = exttest.Key(t)
	f.pk, _ = exttest.Key(t)
	f.pub = exttest.NewPublisher(t, exttest.DirPut(t, dir))
	f.srv = httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(f.srv.Close)
	return f
}

// seal rewrites index.json with attestations (attest(id,version) false leaves a version bare), the namespaces map and a fresh signed serial.
func (f *centerFixture) seal(attest func(id, v string) bool, ns map[string][]string, mut func(*registry.Index)) {
	b, err := os.ReadFile(filepath.Join(f.dir, "index.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	var idx registry.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		f.t.Fatal(err)
	}
	f.serial++
	idx.Serial = f.serial
	idx.Namespaces = ns
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		for j := range e.Versions {
			v := &e.Versions[j]
			if attest == nil || attest(e.ID, v.Version) {
				sig := f.idx.Sign(registry.AttestationMessage(e.ID, v.Version, v.SHA256, "ap1"), registry.AttestationComment)
				v.Attestations = []registry.Attestation{{Type: registry.AttestationType, KeyID: f.idxPub.ID.String(), Approval: "ap1", Sig: sig.String()}}
			}
		}
	}
	if mut != nil {
		mut(&idx)
	}
	out, _ := json.Marshal(idx)
	os.WriteFile(filepath.Join(f.dir, "index.json"), out, 0o644)
	os.WriteFile(filepath.Join(f.dir, "index.json.minisig"), []byte(f.idx.Sign(out, "index").String()), 0o644)
}

func (f *centerFixture) source(t *testing.T, env extsrc.Env, extra map[string]any) (extsrc.Source, error) {
	m := map[string]any{"url": f.srv.URL, "indexKey": f.idxPub.File(), "namespaces": []string{"acme."}, "refreshSeconds": 0}
	for k, v := range extra {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return extsrc.NewSource(env, "center", "ctr", settings(m))
}

func TestCenterSourceSettings(t *testing.T) {
	f := newCenter(t)
	for name, extra := range map[string]map[string]any{
		"no index key":       {"indexKey": nil},
		"garbage index key":  {"indexKey": "nope"},
		"no namespaces":      {"namespaces": nil},
		"empty namespaces":   {"namespaces": []string{}},
		"nebula namespace":   {"namespaces": []string{"nebula."}},
		"one bad namespace":  {"namespaces": []string{"acme.", "nebula."}},
		"unsigned allowed":   {"allowUnsignedIndex": true},
		"file url":           {"url": "/srv/registry"},
		"revoke by a tenant": {"revokeNamespaces": []string{"acme."}},
	} {
		if _, err := f.source(t, tenantEnv(), extra); !errors.Is(err, extsrc.ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
	if _, err := f.source(t, tenantEnv(), nil); !errors.Is(err, extsrc.ErrInvalid) { // http for a tenant
		t.Errorf("tenant http accepted: %v", err)
	}
	if _, err := f.source(t, testEnv(), nil); err != nil {
		t.Errorf("platform http refused: %v", err)
	}
}

func TestCenterSourceFailsClosed(t *testing.T) {
	f := newCenter(t)
	ctx := context.Background()
	f.pub.Release("acme.good", "1.0.0", []string{"kv"}, &f.pk)
	f.pub.Release("acme.bare", "1.0.0", []string{"kv"}, &f.pk)
	f.pub.Release("evil.other", "1.0.0", []string{"kv"}, &f.pk)
	_, ppub := exttest.Key(t)
	_ = ppub
	f.seal(func(id, v string) bool { return id != "acme.bare" }, map[string][]string{"acme.": {}, "evil.": {}}, nil)
	// signer listing is filled in below once we know the key id
	pkPub := publicOf(t, f.pk)
	f.seal(func(id, v string) bool { return id != "acme.bare" }, map[string][]string{"acme.": {pkPub.ID.String()}, "evil.": {pkPub.ID.String()}}, nil)
	s, err := f.source(t, testEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.List(ctx, extsrc.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].ID != "acme.good" {
		t.Fatalf("expected only the attested granted extension, got %+v", ms)
	}
	if _, _, err := s.Get(ctx, "evil.other", ""); !errors.Is(err, extsrc.ErrOutsideNamespaces) {
		t.Errorf("id outside grants: %v", err)
	}
	if _, err := s.Fetch(ctx, "evil.other", ""); !errors.Is(err, extsrc.ErrOutsideNamespaces) {
		t.Errorf("fetch outside grants: %v", err)
	}
	if _, err := s.Fetch(ctx, "acme.bare", "1.0.0"); !errors.Is(err, extsrc.ErrNotFound) {
		t.Errorf("version without attestation fetched: %v", err)
	}
	p, err := s.Fetch(ctx, "acme.good", "")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := s.Verify(ctx, p, ring(pkPub))
	if err != nil || tr.Level != extsrc.TrustSigned {
		t.Fatalf("verify: %+v %v", tr, err)
	}
	// a signer the center did not list for the namespace is refused even when the installer trusts the key
	other, otherPub := exttest.Key(t)
	archive, sig := f.pub.Release("acme.late", "1.0.0", []string{"kv"}, &other)
	_ = archive
	_ = sig
	f.seal(nil, map[string][]string{"acme.": {pkPub.ID.String()}}, nil)
	lp, err := s.Fetch(ctx, "acme.late", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, lp, ring(otherPub)); err == nil {
		t.Error("signer not listed by the center accepted")
	}
	// yanked versions are not offered
	f.seal(nil, map[string][]string{"acme.": {pkPub.ID.String()}}, func(i *registry.Index) {
		for k := range i.Extensions {
			if i.Extensions[k].ID == "acme.good" {
				i.Extensions[k].Versions[0].Yanked = &registry.Yank{At: "2026-01-01T00:00:00Z", Reason: "bad"}
			}
		}
	})
	if _, _, err := s.Get(ctx, "acme.good", "1.0.0"); !errors.Is(err, extsrc.ErrNotFound) {
		t.Errorf("yanked version offered: %v", err)
	}
}

func publicOf(t *testing.T, sk sign.SecretKey) sign.PublicKey {
	t.Helper()
	return sk.Public()
}

func TestCenterSourceIndexKeyAndReplay(t *testing.T) {
	f := newCenter(t)
	ctx := context.Background()
	f.pub.Release("acme.good", "1.0.0", []string{"kv"}, &f.pk)
	ns := map[string][]string{"acme.": {publicOf(t, f.pk).ID.String()}}
	f.seal(nil, ns, nil)
	s, _ := f.source(t, testEnv(), nil)
	if _, err := s.List(ctx, extsrc.Query{}); err != nil {
		t.Fatal(err)
	}
	// attestation by a different key than the pinned one is hidden
	rogue, _ := exttest.Key(t)
	good := f.idx
	f.idx = rogue
	f.serial += 5
	f.seal(nil, ns, nil) // index signed by the rogue key too
	if _, err := s.List(ctx, extsrc.Query{}); err == nil {
		t.Error("index signed with another key accepted")
	}
	// index still signed by the pinned key but attestations made by a rogue key
	f.idx = good
	b, _ := os.ReadFile(filepath.Join(f.dir, "index.json"))
	var idx registry.Index
	json.Unmarshal(b, &idx)
	idx.Serial = f.serial + 1
	for i := range idx.Extensions {
		for j := range idx.Extensions[i].Versions {
			v := &idx.Extensions[i].Versions[j]
			sig := rogue.Sign(registry.AttestationMessage(idx.Extensions[i].ID, v.Version, v.SHA256, "ap1"), registry.AttestationComment)
			v.Attestations = []registry.Attestation{{Type: registry.AttestationType, KeyID: "0000000000000000", Approval: "ap1", Sig: sig.String()}}
		}
	}
	out, _ := json.Marshal(idx)
	os.WriteFile(filepath.Join(f.dir, "index.json"), out, 0o644)
	os.WriteFile(filepath.Join(f.dir, "index.json.minisig"), []byte(good.Sign(out, "index").String()), 0o644)
	ms, err := s.List(ctx, extsrc.Query{})
	if err != nil || len(ms) != 0 {
		t.Fatalf("attestations by an unpinned key must hide everything: %v %v", ms, err)
	}
	// serial downgrade: restore an older serial
	idx.Serial = 3
	out, _ = json.Marshal(idx)
	os.WriteFile(filepath.Join(f.dir, "index.json"), out, 0o644)
	os.WriteFile(filepath.Join(f.dir, "index.json.minisig"), []byte(good.Sign(out, "index").String()), 0o644)
	if _, err := s.List(ctx, extsrc.Query{}); err == nil {
		t.Error("serial downgrade accepted")
	}
}

func TestCenterReviewPayload(t *testing.T) {
	f := newCenter(t)
	f.pub.Release("acme.good", "1.0.0", []string{"kv", "http:api.acme.com"}, &f.pk)
	pkPub := publicOf(t, f.pk)
	f.seal(nil, map[string][]string{"acme.": {pkPub.ID.String()}}, nil)
	s, _ := f.source(t, testEnv(), nil)
	r, err := s.(*extsrc.CenterSource).Review(context.Background(), "acme.good", "", ring(pkPub), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Attested || r.SignerFingerprint != pkPub.ID.String() || len(r.PermissionWords) != 2 || r.Dependencies == nil {
		t.Fatalf("review: %+v", r)
	}
	if _, err := s.(*extsrc.CenterSource).Review(context.Background(), "acme.good", "", ring(pkPub), nil); err != nil {
		t.Fatal(err)
	}
}

// R116-04: the review lists the actions the manifest says may run without a click, so the person who approves can see them.
func TestCenterReviewListsNoClickActions(t *testing.T) {
	f := newCenter(t)
	perms := []string{"kv", "agent:contribute"}
	dir := exttest.Dir(t, "acme.acts", "1.0.0", perms)
	man := `{"id":"acme.acts","name":"Acts","version":"1.0.0","publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv","agent:contribute"],"web":{"entry":"web/index.js"},"contributes":{"agent":{"safeActions":["peek","list-things"]}}}`
	if err := os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	archive, err := pkg.Pack(dir, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	f.pub.Publish("acme.acts", "1.0.0", perms, archive, &f.pk)
	f.pub.Release("acme.plain", "1.0.0", []string{"kv"}, &f.pk)
	pkPub := publicOf(t, f.pk)
	f.seal(nil, map[string][]string{"acme.": {pkPub.ID.String()}}, nil)
	s, _ := f.source(t, testEnv(), nil)
	r, err := s.(*extsrc.CenterSource).Review(context.Background(), "acme.acts", "", ring(pkPub), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.SafeActions) != 2 || r.SafeActions[0] != "peek" || r.SafeActions[1] != "list-things" {
		t.Errorf("safe actions: %+v", r.SafeActions)
	}
	if !strings.Contains(strings.Join(r.PermissionWords, " "), "read only actions it lists without asking you") {
		t.Errorf("the permission text does not say that actions run without a click: %v", r.PermissionWords)
	}
	plain, err := s.(*extsrc.CenterSource).Review(context.Background(), "acme.plain", "", ring(pkPub), nil)
	if err != nil || plain.SafeActions == nil || len(plain.SafeActions) != 0 {
		t.Errorf("an extension without them: %+v %v", plain, err)
	}
}
