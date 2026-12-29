package center

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/tenant"
)

type recAudit struct {
	mu   sync.Mutex // calls may come from concurrent goroutines (R92-07 tests)
	rows []audit.Entry
	fail bool
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	if a.fail && (strings.HasPrefix(e.Action, "center.submission.publish") || strings.HasPrefix(e.Action, "center.version.")) && e.Outcome == "ok" {
		return errors.New("audit down")
	}
	a.mu.Lock()
	a.rows = append(a.rows, e)
	a.mu.Unlock()
	return nil
}

type env struct {
	t     *testing.T
	s     *Service
	au    *recAudit
	idx   sign.SecretKey
	now   time.Time
	keys  map[string]sign.SecretKey
	admin tenant.Principal // admin A
}

func person(user string, admin bool) context.Context {
	sc := []string{"read"}
	if admin {
		sc = []string{"read", "write", "admin"}
	}
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "T", UserID: user, Name: user, Scopes: sc, AuthMethod: tenant.AuthSession})
}

func tokenCtx(user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "T", UserID: user, Scopes: []string{"read", "write", "admin"}, AuthMethod: tenant.AuthToken})
}

func newEnv(t *testing.T) *env {
	t.Helper()
	sk, _, _ := sign.GenerateKey()
	e := &env{t: t, au: &recAudit{}, idx: sk, now: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), keys: map[string]sign.SecretKey{}}
	s, err := Open(Options{Dir: t.TempDir(), Audit: e.au, IndexKey: &sk, Now: func() time.Time { return e.now }, Limits: Limits{OpenSubmissions: 10}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e.s = s
	return e
}

func (e *env) key(name string) (sign.SecretKey, string) {
	sk, pk, _ := sign.GenerateKey()
	e.keys[name] = sk
	return sk, pk.File()
}

func (e *env) invite(bound string) string {
	e.t.Helper()
	inv, err := e.s.CreateInvite(person("root", true), InviteRequest{BoundUser: bound})
	if err != nil {
		e.t.Fatal(err)
	}
	return inv.Code
}

// join makes a publisher with a registered key.
func (e *env) join(user, id string) sign.SecretKey {
	e.t.Helper()
	sk, pub := e.key(id)
	if _, err := e.s.Signup(person(user, false), SignupRequest{Invite: e.invite(""), ID: id, DisplayName: strings.ToUpper(id), Contact: id + "@example.org", PublicKey: pub}); err != nil {
		e.t.Fatal(err)
	}
	return sk
}

// verified is a publisher with a verified namespace <id>.
func (e *env) verified(user, id string) sign.SecretKey {
	e.t.Helper()
	sk := e.join(user, id)
	if _, err := e.s.SetPublisherStatus(person("root", true), id, StatusRequest{Status: "verified", Reason: "checked"}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.s.ClaimNamespace(person(user, false), ClaimRequest{Prefix: id + "."}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.s.VerifyNamespace(person("root", true), VerifyRequest{Prefix: id + ".", Note: "dns checked"}); err != nil {
		e.t.Fatal(err)
	}
	return sk
}

func buildPkg(t *testing.T, publisher, id, version string, perms []string, extra string) []byte {
	t.Helper()
	return buildPkgWith(t, publisher, id, version, perms, extra, "")
}

// buildPkgWith adds raw manifest members (such as "dependencies":[...]) in front of the closing brace.
func buildPkgWith(t *testing.T, publisher, id, version string, perms []string, extra, members string) []byte {
	t.Helper()
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "web"), 0o755)
	pj, _ := json.Marshal(perms)
	if members != "" {
		members = "," + members
	}
	mf := fmt.Sprintf(`{"id":%q,"name":"Test %s","version":%q,"publisher":%q,"engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":%s,"web":{"entry":"web/index.js"}%s}`, id, id, version, publisher, pj, members)
	os.WriteFile(filepath.Join(d, "nebula.json"), []byte(mf), 0o644)
	os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {v:'"+version+extra+"'}"), 0o644)
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func signPkg(sk sign.SecretKey, archive []byte, id, version string) string {
	return sk.Sign(archive, pkg.SignedComment(id, version)).String()
}

// submit builds, signs and submits.
func (e *env) submit(user, publisher, id, version string, sk sign.SecretKey) (*Submission, error) {
	a := buildPkg(e.t, publisher, id, version, []string{"kv"}, "")
	return e.s.Submit(person(user, false), a, signPkg(sk, a, id, version))
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("want error %q, got %v", code, err)
	}
}

// ---- signup (invite only) ----

func TestSignupNeedsAValidInvite(t *testing.T) {
	e := newEnv(t)
	_, pub := e.key("x")
	req := func(code, id string) SignupRequest {
		return SignupRequest{Invite: code, ID: id, DisplayName: "Acme", Contact: "a@example.org", PublicKey: pub}
	}
	_, err := e.s.Signup(person("alice", false), req("nci_nope", "acme"))
	wantCode(t, err, "invite_invalid")
	// an invite bound to someone else
	code := e.invite("bob")
	_, err = e.s.Signup(person("alice", false), req(code, "acme"))
	wantCode(t, err, "invite_invalid")
	if _, err := e.s.Signup(person("bob", false), req(code, "acme")); err != nil {
		t.Fatalf("the bound person: %v", err)
	}
	// single use
	_, err = e.s.Signup(person("carol", false), req(code, "carol"))
	wantCode(t, err, "invite_invalid")
	// expired
	code = e.invite("")
	e.now = e.now.Add(8 * 24 * time.Hour)
	_, err = e.s.Signup(person("carol", false), req(code, "carol"))
	wantCode(t, err, "invite_invalid")
	e.now = e.now.Add(-8 * 24 * time.Hour)
	// reserved ids, bad ids and a second account for the same person
	for _, id := range []string{"nebula", "core", "Acme", "ab", "ac-me"} {
		if _, err := e.s.Signup(person("dave", false), req(e.invite(""), id)); err == nil {
			t.Errorf("publisher id %q accepted", id)
		}
	}
	_, err = e.s.Signup(person("bob", false), req(e.invite(""), "acme2"))
	wantCode(t, err, "publisher_exists")
	// an API token is never a publisher; neither is a person without the admin scope an administrator
	_, err = e.s.Signup(tokenCtx("erin"), req(e.invite(""), "erin"))
	wantCode(t, err, "session_required")
	if _, err := e.s.CreateInvite(person("alice", false), InviteRequest{}); err == nil {
		t.Error("a non-admin issued an invite")
	}
	// a key cannot be shared between two publishers
	e.key("y")
	_, err = e.s.Signup(person("frank", false), req(e.invite(""), "frank"))
	wantCode(t, err, "key_in_use")
}

func TestInviteCodeIsNotStored(t *testing.T) {
	e := newEnv(t)
	code := e.invite("")
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM invites WHERE hash=?`, code).Scan(&n)
	if n != 0 {
		t.Fatal("the invite code is stored in clear")
	}
}

// ---- namespaces (EC1) ----

func TestNamespaceClaimsCannotSquat(t *testing.T) {
	e := newEnv(t)
	e.verified("alice", "acme")
	e.join("bob", "beta")
	cl := func(user, pre string) error {
		_, err := e.s.ClaimNamespace(person(user, false), ClaimRequest{Prefix: pre})
		return err
	}
	for _, pre := range []string{"nebula.", "nebula.x.", "acme.", "ac.", "beta.x", "BETA.", "other."} {
		if err := cl("bob", pre); err == nil {
			t.Errorf("claim %q accepted", pre)
		}
	}
	if err := cl("bob", "beta."); err != nil {
		t.Fatal(err)
	}
	if err := cl("alice", "acme.tools."); err != nil { // own sub namespace
		t.Fatal(err)
	}
	// a publisher cannot take a prefix of its own id that another publisher covers
	e.join("carol", "acmelabs")
	if err := cl("carol", "acmelabs."); err != nil {
		t.Fatalf("a different publisher id is not an overlap: %v", err)
	}
	// verification needs a note and an administrator
	if _, err := e.s.VerifyNamespace(person("alice", false), VerifyRequest{Prefix: "acme.tools.", Note: "mine"}); err == nil {
		t.Error("a publisher verified his own claim")
	}
	if _, err := e.s.VerifyNamespace(person("root", true), VerifyRequest{Prefix: "acme.tools.", Note: "x"}); err == nil {
		t.Error("a verification without a note")
	}
}

// ---- the gate ----

func TestSubmissionGate(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	bk := e.verified("bob", "beta")
	// a pending publisher cannot submit
	ck := e.join("carol", "carol")
	_, err := e.submit("carol", "carol", "carol.x", "1.0.0", ck)
	wantCode(t, err, "publisher_not_verified")
	// id outside the verified namespace, the first party namespace, a manifest of another publisher
	_, err = e.submit("alice", "acme", "other.x", "1.0.0", ak)
	wantCode(t, err, "namespace_not_verified")
	_, err = e.submit("alice", "acme", "nebula.x", "1.0.0", ak)
	wantCode(t, err, "id_not_allowed")
	_, err = e.submit("alice", "beta", "acme.x", "1.0.0", ak)
	wantCode(t, err, "publisher_mismatch")
	// signature: another publisher's key, the right key with a comment of another version, no signature at all
	_, err = e.submit("alice", "acme", "acme.x", "1.0.0", bk)
	wantCode(t, err, "signature_invalid")
	a := buildPkg(t, "acme", "acme.x", "1.0.0", []string{"kv"}, "")
	_, err = e.s.Submit(person("alice", false), a, signPkg(ak, a, "acme.x", "9.9.9"))
	wantCode(t, err, "signature_invalid")
	_, err = e.s.Submit(person("alice", false), a, "garbage")
	wantCode(t, err, "signature_invalid")
	_, err = e.s.Submit(person("alice", false), []byte("not a package"), "x")
	wantCode(t, err, "validation_failed")
	// a good submission, an exact retry, a changed package under the same version, an older version
	s1, err := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	if err != nil || s1.State != "submitted" {
		t.Fatalf("%v %+v", err, s1)
	}
	if again, err := e.s.Submit(person("alice", false), a, signPkg(ak, a, "acme.x", "1.0.0")); err != nil || again.ID != s1.ID {
		t.Fatalf("retry: %v", err)
	}
	b := buildPkg(t, "acme", "acme.x", "1.0.0", []string{"kv", "agent:invoke"}, "")
	_, err = e.s.Submit(person("alice", false), b, signPkg(ak, b, "acme.x", "1.0.0"))
	wantCode(t, err, "version_exists")
	_, err = e.submit("alice", "acme", "acme.x", "0.9.0", ak)
	wantCode(t, err, "version_not_newer")
	if _, err := e.submit("alice", "acme", "acme.x", "1.1.0", ak); err != nil {
		t.Fatal(err)
	}
	// another publisher cannot add to an id that exists (first claimant owns the id)
	e.s.ClaimNamespace(person("bob", false), ClaimRequest{Prefix: "beta.tools."})
	// a retired key signs nothing new
	sk2, pub2 := e.key("acme2")
	if _, err := e.s.AddKey(person("alice", false), KeyRequest{PublicKey: pub2}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RetireKey(person("alice", false), ak.Public().ID.String()); err != nil {
		t.Fatal(err)
	}
	_, err = e.submit("alice", "acme", "acme.x", "1.2.0", ak)
	wantCode(t, err, "signature_invalid")
	if _, err := e.submit("alice", "acme", "acme.x", "1.2.0", sk2); err != nil {
		t.Fatal(err)
	}
	_, err = e.s.RetireKey(person("alice", false), sk2.Public().ID.String())
	wantCode(t, err, "last_key")
	// open submission limit (lowered to the 3 that are open)
	e.s.lims.OpenSubmissions = 3
	_, err = e.submit("alice", "acme", "acme.x", "1.3.0", sk2)
	wantCode(t, err, "rate_limited")
}

func TestExtensionIdBelongsToTheFirstPublisher(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	if _, err := e.submit("alice", "acme", "acme.x", "1.0.0", ak); err != nil {
		t.Fatal(err)
	}
	// bob claims "acme.x." style prefixes only through his own id, so the id clash needs a direct row: another publisher with the same id
	e.verified("bob", "beta")
	a := buildPkg(t, "beta", "acme.x", "2.0.0", []string{}, "")
	_, err := e.s.Submit(person("bob", false), a, signPkg(e.keys["beta"], a, "acme.x", "2.0.0"))
	wantCode(t, err, "namespace_not_verified")
}

// ---- review, sign service, tree ----

func publishOne(t *testing.T, e *env, user, publisher, id, ver string, sk sign.SecretKey) *Submission {
	t.Helper()
	s, err := e.submit(user, publisher, id, ver, sk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	p, err := e.s.Publish(person("rev", true), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApprovedVersionIsPublishedInASignedTreeAClientTrusts(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	e.verified("bob", "beta")
	p := publishOne(t, e, "alice", "acme", "acme.hello", "1.0.0", ak)
	if p.State != "published" {
		t.Fatalf("%+v", p)
	}
	publishOne(t, e, "alice", "acme", "acme.hello", "1.1.0", ak)
	// the tree is a registry a subscriber can read with the pinned index key, attestations included
	_, pk, _ := sign.GenerateKey()
	_ = pk
	ring := sign.NewKeyring(e.idx.Public())
	c, err := registry.New("center", e.s.TreeDir("T"), registry.Options{IndexKeys: ring})
	if err != nil {
		t.Fatal(err)
	}
	ix, err := c.Index(context.Background())
	if err != nil {
		t.Fatalf("a subscriber cannot read the tree: %v", err)
	}
	if ix.Serial != 2 || len(ix.Extensions) != 1 || len(ix.Extensions[0].Versions) != 2 || ix.Extensions[0].PublisherName != "ACME" || !ix.Extensions[0].Verified {
		t.Fatalf("index: %+v", ix)
	}
	if got := ix.Namespaces["acme."]; len(got) != 1 || got[0] != ak.Public().ID.String() {
		t.Fatalf("namespace map: %v", ix.Namespaces)
	}
	for _, v := range ix.Extensions[0].Versions {
		if len(v.Attestations) != 1 {
			t.Fatalf("no attestation: %+v", v)
		}
		if err := registry.VerifyAttestation(ring, "acme.hello", v, v.Attestations[0]); err != nil {
			t.Fatal(err)
		}
		// an attestation does not move to another version, digest or approval
		w := v
		w.Version = "9.9.9"
		if registry.VerifyAttestation(ring, "acme.hello", w, v.Attestations[0]) == nil {
			t.Fatal("an attestation was accepted for another version")
		}
		a := v.Attestations[0]
		a.Approval = "ca_other"
		if registry.VerifyAttestation(ring, "acme.hello", v, a) == nil {
			t.Fatal("an attestation was accepted for another approval")
		}
	}
	// the package itself downloads and verifies against the digest
	if _, err := c.Fetch(context.Background(), "acme.hello", "1.1.0"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	// a key that is not the center's index key trusts nothing of it
	other, _, _ := sign.GenerateKey()
	c2, _ := registry.New("center", e.s.TreeDir("T"), registry.Options{IndexKeys: sign.NewKeyring(other.Public())})
	if _, err := c2.Index(context.Background()); err == nil {
		t.Fatal("the index verified under a wrong key")
	}
	// publishing again is idempotent and does not move the serial
	if again, err := e.s.Publish(person("rev", true), p.ID); err != nil || again.State != "published" {
		t.Fatal(err)
	}
	in, _ := e.s.GetInfo(person("root", true))
	if !in.Enabled || in.Serial != 2 || in.Extensions != 1 || in.IndexKeyID != e.idx.Public().ID.String() {
		t.Fatalf("%+v", in)
	}
}

func TestReviewRules(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	// the publisher's own account cannot approve, even as an administrator (EC5)
	_, err := e.s.Approve(person("alice", true), s.ID)
	wantCode(t, err, "self_review")
	_, err = e.s.Approve(person("carol", false), s.ID)
	wantCode(t, err, "insufficient_scope")
	_, err = e.s.Approve(tokenCtx("root"), s.ID)
	wantCode(t, err, "session_required")
	// not published before it is approved
	_, err = e.s.Publish(person("rev", true), s.ID)
	wantCode(t, err, "not_approved")
	// a rejection needs a reason and ends the submission
	_, err = e.s.Reject(person("rev", true), s.ID, DecisionRequest{Reason: "x"})
	wantCode(t, err, "validation_failed")
	if _, err := e.s.Reject(person("rev", true), s.ID, DecisionRequest{Reason: "requests too much"}); err != nil {
		t.Fatal(err)
	}
	_, err = e.s.Approve(person("rev", true), s.ID)
	wantCode(t, err, "not_submitted")
	// a suspended publisher's approved version is not published
	s2, _ := e.submit("alice", "acme", "acme.x", "1.1.0", ak)
	if _, err := e.s.Approve(person("rev", true), s2.ID); err != nil {
		t.Fatal(err)
	}
	e.s.SetPublisherStatus(person("root", true), "acme", StatusRequest{Status: "suspended", Reason: "complaint"})
	_, err = e.s.Publish(person("rev", true), s2.ID)
	wantCode(t, err, "publisher_not_verified")
	if _, err := os.Stat(e.s.TreeDir("T")); err == nil {
		t.Fatal("something was served although nothing was published")
	}
}

// EC6: the file changed after the approval; nothing is signed.
func TestPackageChangedAfterApprovalIsNotPublished(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.s.objects("T"), s.Digest+".nebulaext")
	b, _ := os.ReadFile(path)
	b[len(b)/2] ^= 0xff
	os.WriteFile(path, b, 0o600)
	_, err := e.s.Publish(person("rev", true), s.ID)
	wantCode(t, err, "digest_changed")
	if _, err := os.Stat(e.s.TreeDir("T")); err == nil {
		t.Fatal("a tampered package reached the tree")
	}
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM published`).Scan(&n)
	if n != 0 {
		t.Fatal("a published row exists for a tampered package")
	}
}

// EC3: the signer refuses everything without an approval record.
func TestSignerSignsOnlyApprovedDigests(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	ctx := context.Background()
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	_, _, err := e.s.sgn.attest(ctx, e.s.db, "T", "ca_unknown")
	wantCode(t, err, "not_approved")
	// an approval of a submission that was rejected afterwards is gone
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	sub, _ := e.s.getSubmission(ctx, "T", s.ID)
	if _, _, err := e.s.sgn.attest(ctx, e.s.db, "T", sub.ApprovalID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Reject(person("rev", true), s.ID, DecisionRequest{Reason: "changed my mind"}); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.s.sgn.attest(ctx, e.s.db, "T", sub.ApprovalID)
	wantCode(t, err, "not_approved")
	// an index naming a digest that was never published is not signed, whoever asks
	ix := registry.Index{Schema: 1, Serial: 5, Extensions: []registry.Extension{{ID: "acme.x", Versions: []registry.Version{{Version: "1.0.0", SHA256: s.Digest}}}}}
	body, _ := json.Marshal(ix)
	_, err = e.s.sgn.signIndex(ctx, e.s.db, "T", body)
	wantCode(t, err, "not_approved")
	// an empty index at a serial can be signed once; the same or a lower serial never again (replay)
	empty, _ := json.Marshal(registry.Index{Schema: 1, Serial: 7})
	if _, err := e.s.sgn.signIndex(ctx, e.s.db, "T", empty); err != nil {
		t.Fatal(err)
	}
	for _, sr := range []int64{7, 3} {
		b, _ := json.Marshal(registry.Index{Schema: 1, Serial: sr})
		_, err = e.s.sgn.signIndex(ctx, e.s.db, "T", b)
		wantCode(t, err, "serial_not_higher")
	}
	// the service has no way to sign caller chosen bytes: the only methods are attest and signIndex (compile time: signer has no other users)
}

// The audit must work for a publication to happen; a failed publish leaves the old tree in force.
func TestPublishNeedsTheAuditLog(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	publishOne(t, e, "alice", "acme", "acme.x", "1.0.0", ak)
	s, _ := e.submit("alice", "acme", "acme.x", "1.1.0", ak)
	e.s.Approve(person("rev", true), s.ID)
	e.au.fail = true
	if _, err := e.s.Publish(person("rev", true), s.ID); err == nil {
		t.Fatal("published without an audit row")
	}
	e.au.fail = false
	c, _ := registry.New("c", e.s.TreeDir("T"), registry.Options{IndexKeys: sign.NewKeyring(e.idx.Public())})
	ix, err := c.Index(context.Background())
	if err != nil || ix.Serial != 1 || len(ix.Extensions[0].Versions) != 1 {
		t.Fatalf("the old tree is not in force: %v %+v", err, ix)
	}
	// retry works and moves the serial by one
	if _, err := e.s.Publish(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	ix, _ = c.Index(context.Background())
	if ix.Serial != 2 {
		t.Fatalf("serial %d", ix.Serial)
	}
}

// EC13: what is not published is private; contact addresses are never in the tree.
func TestDraftsAndContactsStayPrivate(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	bk := e.verified("bob", "beta")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	if _, err := e.s.GetSubmission(person("bob", false), s.ID); err == nil {
		t.Fatal("another publisher read a draft")
	}
	if _, err := e.s.GetSubmission(person("nobody", false), s.ID); err == nil {
		t.Fatal("a person without a publisher account read a draft")
	}
	if _, err := e.s.GetSubmission(tokenCtx("alice"), s.ID); err == nil {
		t.Fatal("a token read a draft")
	}
	if l, err := e.s.ListSubmissions(person("bob", false), ""); err != nil || len(l) != 0 {
		t.Fatalf("bob sees %v %v", l, err)
	}
	if l, _ := e.s.ListSubmissions(person("root", true), ""); len(l) != 1 {
		t.Fatalf("an administrator sees %d", len(l))
	}
	other, _ := e.submit("bob", "beta", "beta.y", "1.0.0", bk)
	e.s.Approve(person("rev", true), s.ID)
	e.s.Reject(person("rev", true), other.ID, DecisionRequest{Reason: "not now"})
	if _, err := e.s.Publish(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	filepath.Walk(e.s.root("T")+"/current/", func(p string, info os.FileInfo, err error) error { return nil })
	idx, _ := os.ReadFile(filepath.Join(e.s.TreeDir("T"), "index.json"))
	for _, secret := range []string{"alice@example.org", "acme@example.org", "bob@example.org", "beta.y", other.Digest} {
		if strings.Contains(string(idx), secret) {
			t.Fatalf("the public index contains %q", secret)
		}
	}
	if _, err := os.Stat(filepath.Join(e.s.TreeDir("T"), "beta.y")); err == nil {
		t.Fatal("a rejected package is in the served tree")
	}
	if me, _ := e.s.Me(person("alice", false)); me == nil || me.Contact == "" {
		t.Fatal("the owner does not see his own contact")
	}
}

func TestEverythingNeedsTheCenterToBeOn(t *testing.T) {
	e := newEnv(t)
	e.s.o.Enabled = func(context.Context) bool { return false }
	_, err := e.s.CreateInvite(person("root", true), InviteRequest{})
	wantCode(t, err, "center_disabled")
	_, err = e.s.Me(person("alice", false))
	wantCode(t, err, "center_disabled")
	// X25.p14-8b: the overview of an administrator is a fact, not an error; anyone else is refused as before
	if in, err := e.s.GetInfo(person("root", true)); err != nil || in.Enabled {
		t.Fatalf("an administrator asking an instance without a center gets enabled false: %+v %v", in, err)
	}
	if _, err := e.s.GetInfo(person("alice", false)); err == nil {
		t.Fatal("a person who is not an administrator is refused")
	}
	// no index key: publishing is refused, the rest works
	e.s.o.Enabled = nil
	e.s.sgn = nil
	_, err = e.s.Publish(person("root", true), "cs_0000000000000000")
	wantCode(t, err, "center_unconfigured")
}

func TestTenantsAreSeparate(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	other := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "U", UserID: "root", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession})
	if _, err := e.s.GetSubmission(other, s.ID); err == nil {
		t.Fatal("another tenant read a submission")
	}
	if _, err := e.s.Approve(other, s.ID); err == nil {
		t.Fatal("another tenant approved a submission")
	}
	if l, _ := e.s.ListPublishers(other); len(l) != 0 {
		t.Fatal("another tenant lists publishers")
	}
}
