package center

import (
	"testing"
	"time"

	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func rotStmt(old, nw sign.SecretKey, ext string, exp time.Time) RotationStatement {
	e := exp.UTC().Format(time.RFC3339)
	return RotationStatement{Extension: ext, Expires: e,
		Signature: old.Sign(registry.KeyRotationMessage(ext, old.Public().ID.String(), nw.Public().ID.String(), e), "key-rotation").String()}
}

func TestKeyRotationIsPublishedAndCheckedAgainstTheOldKey(t *testing.T) {
	e := newEnv(t)
	k1 := e.verified("alice", "acme")
	e.verified("bob", "beta")
	publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", k1)
	publishOne(t, e, "bob", "beta", "beta.tool", "1.0.0", e.keys["beta"])
	k2, _, _ := sign.GenerateKey()
	exp := e.now.Add(90 * 24 * time.Hour)
	good := rotStmt(k1, k2, "acme.hello", exp)
	ctx := person("alice", false)
	r := func(req RotateRequest) error { _, err := e.s.RotateKey(ctx, k1.Public().ID.String(), req); return err }
	k2pub := k2.Public().File()
	// refused: no statement, wrong signer, wrong new key, an extension of somebody else, expired, too far ahead, wrong comment, a key that is not yours
	other, _, _ := sign.GenerateKey()
	wrongTo := rotStmt(k1, other, "acme.hello", exp)
	for name, req := range map[string]RotateRequest{
		"no statements":       {PublicKey: k2pub},
		"signed by a thief":   {PublicKey: k2pub, Statements: []RotationStatement{rotStmt(other, k2, "acme.hello", exp)}},
		"for another new key": {PublicKey: k2pub, Statements: []RotationStatement{wrongTo}},
		"foreign extension":   {PublicKey: k2pub, Statements: []RotationStatement{rotStmt(k1, k2, "beta.tool", exp)}},
		"expired":             {PublicKey: k2pub, Statements: []RotationStatement{rotStmt(k1, k2, "acme.hello", e.now.Add(-time.Hour))}},
		"too far ahead":       {PublicKey: k2pub, Statements: []RotationStatement{rotStmt(k1, k2, "acme.hello", e.now.Add(400*24*time.Hour))}},
		"twice":               {PublicKey: k2pub, Statements: []RotationStatement{good, good}},
		"same key":            {PublicKey: k1.Public().File(), Statements: []RotationStatement{rotStmt(k1, k1, "acme.hello", exp)}},
	} {
		if err := r(req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// a statement with the wrong trusted comment
	bad := good
	bad.Signature = k1.Sign(registry.KeyRotationMessage("acme.hello", k1.Public().ID.String(), k2.Public().ID.String(), good.Expires), "something-else").String()
	if err := r(RotateRequest{PublicKey: k2pub, Statements: []RotationStatement{bad}}); err == nil {
		t.Error("a statement with another trusted comment was accepted")
	}
	if _, err := e.s.RotateKey(person("bob", false), k1.Public().ID.String(), RotateRequest{PublicKey: k2pub, Statements: []RotationStatement{good}}); err == nil {
		t.Error("bob rotated alice's key")
	}
	if ix := e.index(); len(ix.Extensions[0].Rotations) != 0 {
		t.Fatal("a refused rotation left statements behind")
	}
	if err := r(RotateRequest{PublicKey: k2pub, Statements: []RotationStatement{good}}); err != nil {
		t.Fatal(err)
	}
	ix := e.index()
	var hello registry.Extension
	for _, x := range ix.Extensions {
		if x.ID == "acme.hello" {
			hello = x
		}
	}
	if len(hello.Rotations) != 1 || hello.Rotations[0].From != k1.Public().ID.String() || hello.Rotations[0].To != k2.Public().ID.String() {
		t.Fatalf("rotations in the index: %+v", hello.Rotations)
	}
	// both keys stay listed for the namespace (the old one keeps verifying 1.0.0), the new key's text is published
	if got := ix.Namespaces["acme."]; len(got) != 2 || ix.Keys[k2.Public().ID.String()] == "" {
		t.Fatalf("namespaces %v keys %v", ix.Namespaces, ix.Keys)
	}
	// the new key signs, the retired one no longer does
	if _, err := e.submit("alice", "acme", "acme.hello", "1.1.0", k2); err != nil {
		t.Fatalf("new key: %v", err)
	}
	if _, err := e.submit("alice", "acme", "acme.hello", "1.2.0", k1); err == nil {
		t.Fatal("the retired key signed a submission")
	}
	// the old key cannot rotate again (it is retired)
	k3, _, _ := sign.GenerateKey()
	if _, err := e.s.RotateKey(ctx, k1.Public().ID.String(), RotateRequest{PublicKey: k3.Public().File(), Statements: []RotationStatement{rotStmt(k1, k3, "acme.hello", exp)}}); err == nil {
		t.Error("a retired key rotated")
	}
}

func TestRevokingAKeyTakesEverythingItSignedOutOfUse(t *testing.T) {
	e := newEnv(t)
	k1 := e.verified("alice", "acme")
	publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", k1)
	publishOne(t, e, "alice", "acme", "acme.hello", "1.1.0", k1)
	k2, _, _ := sign.GenerateKey()
	if _, err := e.s.AddKey(person("alice", false), KeyRequest{PublicKey: k2.Public().File()}); err != nil {
		t.Fatal(err)
	}
	publishOne(t, e, "alice", "acme", "acme.hello", "2.0.0", k2) // signed by the key that stays good
	pending, err := e.submit("alice", "acme", "acme.hello", "3.0.0", k1)
	if err != nil {
		t.Fatal(err)
	}
	k1id := k1.Public().ID.String()
	e.verified("bob", "beta")
	if _, err := e.s.RevokeKey(person("bob", false), k1id, ReasonRequest{Reason: "not mine"}); err == nil {
		t.Fatal("a stranger revoked a key")
	} else {
		wantCode(t, err, "not_found")
	}
	if _, err := e.s.RevokeKey(person("alice", false), k1id, ReasonRequest{Reason: "x"}); err == nil {
		t.Fatal("a reason of one character was accepted")
	}
	pub, err := e.s.RevokeKey(person("alice", false), k1id, ReasonRequest{Reason: "laptop stolen"})
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, k := range pub.Keys {
		states[k.KeyID] = k.State
	}
	if states[k1id] != "revoked" || states[k2.Public().ID.String()] != "active" {
		t.Fatalf("key states %v", states)
	}
	ix := e.index()
	revoked := map[string]bool{}
	for _, r := range ix.Revoked {
		revoked[r.ID+"@"+r.Version] = true
	}
	if !revoked["acme.hello@1.0.0"] || !revoked["acme.hello@1.1.0"] || revoked["acme.hello@2.0.0"] {
		t.Fatalf("revoked list %v", ix.Revoked)
	}
	for _, r := range ix.Revoked {
		if r.Reason == "" {
			t.Error("a revocation without a reason")
		}
	}
	if got := ix.Namespaces["acme."]; len(got) != 1 || got[0] != k2.Public().ID.String() || ix.Keys[k1id] != "" {
		t.Fatalf("the revoked key is still listed: %v %v", ix.Namespaces, ix.Keys)
	}
	if s, _ := e.s.getSubmission(person("root", true), "T", pending.ID); s == nil || s.State != "rejected" {
		t.Fatalf("the waiting submission of the revoked key: %+v", s)
	}
	if _, err := e.submit("alice", "acme", "acme.hello", "4.0.0", k1); err == nil {
		t.Fatal("a revoked key signed a submission")
	}
	if _, err := e.s.RevokeKey(person("alice", false), k1id, ReasonRequest{Reason: "again"}); err == nil {
		t.Fatal("a second revoke was accepted")
	} else {
		wantCode(t, err, "already_revoked")
	}
	if _, err := e.s.RotateKey(person("alice", false), k1id, RotateRequest{PublicKey: k2.Public().File(), Statements: []RotationStatement{rotStmt(k1, k2, "acme.hello", e.now.Add(time.Hour))}}); err == nil {
		t.Fatal("a revoked key handed over to another key")
	}
	// an administrator can revoke any key; here the last good key
	if _, err := e.s.RevokeKey(person("root", true), k2.Public().ID.String(), ReasonRequest{Reason: "reviewer decision"}); err != nil {
		t.Fatal(err)
	}
	if got := e.index().Namespaces["acme."]; len(got) != 0 {
		t.Fatalf("namespace still lists keys: %v", got)
	}
}

// A statement made by a key that is revoked later must disappear: the thief of a key could otherwise have signed a hand over in advance.
func TestRevokingTheOldKeyDropsItsRotationStatements(t *testing.T) {
	e := newEnv(t)
	k1 := e.verified("alice", "acme")
	publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", k1)
	k2, _, _ := sign.GenerateKey()
	if _, err := e.s.RotateKey(person("alice", false), k1.Public().ID.String(), RotateRequest{PublicKey: k2.Public().File(), Statements: []RotationStatement{rotStmt(k1, k2, "acme.hello", e.now.Add(48*time.Hour))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RevokeKey(person("root", true), k1.Public().ID.String(), ReasonRequest{Reason: "it leaked"}); err != nil {
		t.Fatal(err)
	}
	for _, x := range e.index().Extensions {
		if len(x.Rotations) != 0 {
			t.Fatalf("statements of a revoked key survive: %+v", x.Rotations)
		}
	}
}
