package extsrc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func tenantEnv() extsrc.Env {
	e := testEnv()
	e.Scope = extsrc.ScopeTenant
	e.Tenant = "A"
	return e
}

// A tenant's network registry must carry a signed index: the source pins its own key; no key, a wrong key, a stale or
// tampered signature all leave the source unusable, and a tenant cannot switch the check off.
func TestNetworkRegistrySourceNeedsItsIndexKey(t *testing.T) {
	dir := t.TempDir()
	pub := exttest.NewPublisher(t, exttest.DirPut(t, dir))
	sk, _ := exttest.Key(t)
	pub.Release("acme.hello", "1.0.0", []string{"kv"}, &sk)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	idxKey, idxPub, _ := sign.GenerateKey()
	_, otherPub, _ := sign.GenerateKey()
	body, _ := os.ReadFile(filepath.Join(dir, "index.json"))
	sigPath := filepath.Join(dir, "index.json.minisig")
	ctx := context.Background()
	mk := func(extra map[string]any) (extsrc.Source, error) {
		m := map[string]any{"url": srv.URL, "refreshSeconds": 0}
		for k, v := range extra {
			m[k] = v
		}
		return extsrc.NewSource(tenantEnv(), "registry", "net", settings(m))
	}
	list := func(s extsrc.Source) error { _, err := s.List(ctx, extsrc.Query{}); return err }

	s, err := mk(nil) // no key at all
	if err != nil {
		t.Fatal(err)
	}
	if err := list(s); !errors.Is(err, registry.ErrUnsignedIndex) {
		t.Fatalf("keyless network registry usable: %v", err)
	}
	if _, err := mk(map[string]any{"allowUnsignedIndex": true}); !errors.Is(err, extsrc.ErrInvalid) {
		t.Fatalf("a tenant switched off the index check: %v", err)
	}
	if _, err := mk(map[string]any{"indexKey": "not a key"}); !errors.Is(err, extsrc.ErrInvalid) {
		t.Fatalf("garbage indexKey accepted: %v", err)
	}
	s, err = mk(map[string]any{"indexKey": idxPub.File()})
	if err != nil {
		t.Fatal(err)
	}
	if err := list(s); err == nil {
		t.Fatal("unsigned index accepted")
	}
	os.WriteFile(sigPath, []byte(sk.Sign(body, "x").String()), 0o644) // signed by a publisher key, not the index key
	if err := list(s); err == nil {
		t.Fatal("index signed by the wrong key accepted")
	}
	os.WriteFile(sigPath, []byte(idxKey.Sign(append([]byte("x"), body...), "x").String()), 0o644)
	if err := list(s); err == nil {
		t.Fatal("signature over other bytes accepted")
	}
	os.WriteFile(sigPath, []byte(idxKey.Sign(body, "x").String()), 0o644)
	if err := list(s); err != nil {
		t.Fatalf("correctly signed index refused: %v", err)
	}
	// the same registry pinned to a different key is refused
	w, _ := mk(map[string]any{"indexKey": otherPub.File()})
	if err := list(w); err == nil {
		t.Fatal("index accepted under a key it was not signed with")
	}
}

func TestNeedsIndexKey(t *testing.T) {
	cases := []struct {
		typ, s string
		ring   bool
		allow  bool
		want   bool
	}{
		{"registry", `{"url":"https://r.example/x"}`, false, false, true},
		{"registry", `{"url":"https://r.example/x"}`, true, false, false},
		{"registry", `{"url":"https://r.example/x","indexKey":"k"}`, false, false, false},
		{"registry", `{"url":"https://r.example/x"}`, false, true, false},
		{"registry", `{"url":"/srv/registry"}`, false, false, false},
		{"s3", `{"bucket":"b"}`, false, false, true},
		{"localdir", `{"path":"/x"}`, false, false, false},
		{"center", `{"url":"https://c.example"}`, true, true, true},
		{"center", `{"url":"https://c.example","indexKey":"k"}`, false, false, false},
	}
	for i, c := range cases {
		if got := extsrc.NeedsIndexKey(c.typ, []byte(c.s), c.ring, c.allow); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}
