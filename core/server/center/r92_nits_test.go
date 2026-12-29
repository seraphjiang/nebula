package center

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func activeKeys(t *testing.T, e *env, publisher string) int {
	t.Helper()
	var n int
	if err := e.s.db.QueryRow(`SELECT COUNT(*) FROM publisher_keys WHERE tenant='T' AND publisher_id=? AND state='active'`, publisher).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R92-07: two concurrent retirements must not retire the last two active keys.
func TestConcurrentRetireNeverLeavesNoActiveKey(t *testing.T) {
	for round := 0; round < 10; round++ {
		e := newEnv(t)
		k1 := e.verified("alice", "acme")
		k2, pk2, _ := sign.GenerateKey()
		if _, err := e.s.AddKey(person("alice", false), KeyRequest{PublicKey: pk2.File()}); err != nil {
			t.Fatal(err)
		}
		_ = k2
		id1 := k1.Public().ID.String()
		id2 := pk2.ID.String()
		var wg sync.WaitGroup
		for _, id := range []string{id1, id2} {
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = e.s.RetireKey(person("alice", false), id) }()
		}
		wg.Wait()
		if n := activeKeys(t, e, "acme"); n < 1 {
			t.Fatalf("round %d: %d active keys left", round, n)
		}
	}
}

// R92-07: the statement that retires the old key refuses a key that is no longer active (a revoke that committed in between).
func TestRotateRefusesAKeyThatIsNoLongerActive(t *testing.T) {
	e := newEnv(t)
	k1 := e.verified("alice", "acme")
	publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", k1)
	old := k1.Public().ID.String()
	if _, err := e.s.db.Exec(`UPDATE publisher_keys SET state='retired' WHERE tenant='T' AND key_id=?`, old); err != nil {
		t.Fatal(err)
	}
	_, pk2, _ := sign.GenerateKey()
	_, err := e.s.RotateKey(person("alice", false), old, RotateRequest{PublicKey: pk2.File(), Statements: nil})
	if err == nil {
		t.Fatal("rotating a retired key was accepted")
	}
}

// R92-09: a required dependency that was revoked after the submission was approved stops the publication.
func TestPublishChecksTheDependenciesAgain(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	publishPkg(t, e, "alice", ak, buildPkg(t, "acme", "acme.lib", "1.0.0", []string{}, ""), "acme.lib", "1.0.0")
	b, _ := json.Marshal([]map[string]any{{"id": "acme.lib", "range": "^1.0.0"}})
	a := buildPkgWith(t, "acme", "acme.app", "1.0.0", []string{}, "", `"dependencies":`+string(b))
	sub, err := e.submitPkg("alice", ak, a, "acme.app", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Approve(person("rev", true), sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Revoke(person("alice", false), "acme.lib", "1.0.0", ReasonRequest{Reason: "leaked token in the bundle"}); err != nil {
		t.Fatal(err)
	}
	_, err = e.s.Publish(person("rev", true), sub.ID)
	wantCode(t, err, "dependency_unresolved")
}

// R92-08: the signer also checks the namespace map, the key texts and the attestations, not only digests and flags.
func TestSignerChecksNamespacesKeysAndAttestations(t *testing.T) {
	e, _, _ := versionsEnv(t)
	ctx := context.Background()
	base := e.index()
	n := int64(200)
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
	_, other, _ := sign.GenerateKey()
	// a key nobody registered, offered under a verified namespace
	wantCode(t, sign1(func(ix *registry.Index) {
		ix.Namespaces["acme."] = append(ix.Namespaces["acme."], other.ID.String())
		ix.Keys[other.ID.String()] = other.File()
	}), "not_approved")
	// a namespace nobody verified
	wantCode(t, sign1(func(ix *registry.Index) { ix.Namespaces["evil."] = ix.Namespaces["acme."] }), "not_approved")
	// a key text that is not the registered key
	wantCode(t, sign1(func(ix *registry.Index) {
		for k := range ix.Keys {
			ix.Keys[k] = other.File()
			break
		}
	}), "not_approved")
	// an attestation whose signature or approval does not hold
	wantCode(t, sign1(func(ix *registry.Index) { ix.Extensions[0].Versions[0].Attestations[0].Approval = "ap_forged" }), "not_approved")
	wantCode(t, sign1(func(ix *registry.Index) {
		ix.Extensions[0].Versions[0].Attestations[0].Sig = ix.Extensions[0].Versions[1].Attestations[0].Sig
	}), "not_approved")
	if err := sign1(func(ix *registry.Index) {}); err != nil {
		t.Fatalf("the honest index: %v", err)
	}
}
