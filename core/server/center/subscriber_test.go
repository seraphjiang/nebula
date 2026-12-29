package center

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/sign"
)

// A center and a subscriber in one process (the start of X45.4): the subscriber pins the center's index key and sees only what the center
// approved, only in its granted namespaces.
func TestSubscriberSeesOnlyApprovedGrantedVersions(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	bk := e.verified("bob", "beta")
	publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", ak)
	publishOne(t, e, "bob", "beta", "beta.tool", "1.0.0", bk)
	// a submission that is still waiting for review must not show
	if _, err := e.submit("alice", "acme", "acme.pending", "1.0.0", ak); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.FileServer(http.Dir(e.s.TreeDir("T"))))
	defer ts.Close()
	mk := func(key sign.PublicKey, ns ...string) (extsrc.Source, error) {
		b, _ := json.Marshal(map[string]any{"url": ts.URL, "indexKey": key.File(), "namespaces": ns, "refreshSeconds": 0})
		return extsrc.NewSource(extsrc.Env{HTTP: func() *http.Client { return http.DefaultClient }, Scope: extsrc.ScopePlatform}, "center", "ctr", b)
	}
	ctx := context.Background()
	s, err := mk(e.idx.Public(), "acme.")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.List(ctx, extsrc.Query{})
	if err != nil || len(ms) != 1 || ms[0].ID != "acme.hello" {
		t.Fatalf("subscriber list: %+v %v", ms, err)
	}
	if _, err := s.Fetch(ctx, "beta.tool", ""); !errors.Is(err, extsrc.ErrOutsideNamespaces) {
		t.Fatalf("outside the grant: %v", err)
	}
	p, err := s.Fetch(ctx, "acme.hello", "")
	if err != nil {
		t.Fatal(err)
	}
	if tr, err := s.Verify(ctx, p, sign.NewKeyring(ak.Public())); err != nil || tr.Signer != ak.Public().ID.String() {
		t.Fatalf("verify: %+v %v", tr, err)
	}
	// both namespaces granted: beta shows too
	s2, _ := mk(e.idx.Public(), "acme.", "beta.")
	if ms, _ := s2.List(ctx, extsrc.Query{}); len(ms) != 2 {
		t.Fatalf("two grants: %+v", ms)
	}
	// a yank reaches the subscriber on its next refresh
	if _, err := e.s.Yank(person("rev", true), "acme.hello", "1.0.0", ReasonRequest{Reason: "broken build"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fetch(ctx, "acme.hello", "1.0.0"); !errors.Is(err, extsrc.ErrNotFound) {
		t.Fatalf("yanked version still fetched: %v", err)
	}
	// the wrong pinned key reads nothing
	_, other, _ := sign.GenerateKey()
	s3, _ := mk(other, "acme.")
	if _, err := s3.List(ctx, extsrc.Query{}); err == nil {
		t.Fatal("a subscriber with the wrong index key read the tree")
	}
}
