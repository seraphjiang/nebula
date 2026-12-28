package svcid

import (
	"context"
	"strings"
	"testing"
	"time"
)

// X35.3f: the level raise sweeper. What was approved at a weaker level is capped by the lifetime of the current level, bindings of a weaker
// level wait for a new approval, everything is audited, and the sweeper never issues or widens anything.

func TestSweepLevelCapsIdentitiesAndCredentials(t *testing.T) {
	e := newEnv(t, "open")
	e.creds = true
	a := admin("A", "alice")
	x := e.create(a, "reports", []string{"read"}, ds("p"))
	c := e.issue(a, x.ID, false)
	if !c.ExpiresAt.After(e.clock().Add(300 * 24 * time.Hour)) {
		t.Fatalf("open credential should last a year: %v", c.ExpiresAt)
	}
	e.advance(2 * 24 * time.Hour)
	e.level = "hardened" // seven days from the approval
	got, err := e.svc.SweepLevel(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.IdentitiesCapped != 1 || got.CredentialsCapped != 1 || got.IdentitiesExpired != 0 {
		t.Fatalf("%+v", got)
	}
	y, err := e.svc.Get(as(a), x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := x.LastReviewedAt.Add(7 * 24 * time.Hour); !y.ExpiresAt.Equal(want) || y.State != StateActive || y.Version != x.Version+2 {
		t.Fatalf("expiry %v want %v state %s", y.ExpiresAt, want, y.State)
	}
	cs, _ := e.svc.Credentials(as(a), x.ID)
	if len(cs) != 1 || cs[0].ExpiresAt.After(c.ExpiresAt) || cs[0].ExpiresAt.After(cs[0].CreatedAt.Add(7*24*time.Hour)) {
		t.Fatalf("%+v", cs)
	}
	if y.CredentialVersion != x.CredentialVersion+1 { // the one issued above; the sweeper issued nothing more
		t.Fatalf("credential version %d", y.CredentialVersion)
	}
	if e.aud.count("serviceidentity.level_cap") != 1 {
		t.Fatalf("%v", e.aud.actions())
	}
	// idempotent
	if again, _ := e.svc.SweepLevel(context.Background()); again != (LevelSweep{}) {
		t.Fatalf("second sweep did work: %+v", again)
	}
	// past the new lifetime the identity expires and stays so
	e.advance(6 * 24 * time.Hour)
	if got, _ = e.svc.SweepLevel(context.Background()); got.IdentitiesExpired != 1 {
		t.Fatalf("%+v", got)
	}
	if y, _ = e.svc.Get(as(a), x.ID); y.State != StateExpired {
		t.Fatalf("%s", y.State)
	}
}

func TestSweepLevelNeverWidensAndLowersNothing(t *testing.T) {
	e := newEnv(t, "hardened")
	e.stepUp = true
	a := admin("A", "alice")
	e.level = "standard"
	x := e.create(a, "reports", []string{"read"}, ds("p"))
	before, _ := e.svc.Get(as(a), x.ID)
	e.level = "open" // lowering the level does not extend anything already approved
	if got, _ := e.svc.SweepLevel(context.Background()); got != (LevelSweep{}) {
		t.Fatalf("%+v", got)
	}
	after, _ := e.svc.Get(as(a), x.ID)
	if !after.ExpiresAt.Equal(before.ExpiresAt) || after.Version != before.Version {
		t.Fatalf("a lower level changed the identity: %+v %+v", before, after)
	}
}

func TestSweepLevelPendsBindingsOfAWeakerLevel(t *testing.T) {
	e, a, x := openEnv(t)
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	other := BindRequest{SubjectKind: SubjectJob, SubjectID: "j1", Identity: x.ID, Scopes: []string{"read"}, Hash: h1}
	if _, err := e.svc.Bind(as(a), other); err != nil {
		t.Fatal(err)
	}
	e.level = "strict"
	got, err := e.svc.SweepLevel(context.Background())
	if err != nil || got.BindingsPended != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	b, _ := e.svc.GetBinding(as(a), SubjectWorkflow, "nightly")
	if b.State != BindingPendingReview || b.Reason != "level_raised" {
		t.Fatalf("%+v", b)
	}
	if e.aud.count("serviceidentity.binding.pending_review") != 2 {
		t.Fatalf("%v", e.aud.actions())
	}
	if _, err := e.run(x, h1, "read"); err == nil {
		t.Fatal("a pended binding minted")
	}
	// the review at the new strength restores it, and a later sweep leaves it alone
	e.stepUp = true
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); err != nil {
		t.Fatal(err)
	}
	if got, _ = e.svc.SweepLevel(context.Background()); got.BindingsPended != 0 {
		t.Fatalf("%+v", got)
	}
	// a binding that outlived the lifetime of the current level is pended with the reason of the cap
	e.level = "hardened"
	e.advance(10 * 24 * time.Hour)
	e.svc.o.SecondApprover = nil
	if got, _ = e.svc.SweepLevel(context.Background()); got.BindingsPended != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestLevelImpactListsWhatARaiseWouldDo(t *testing.T) {
	e, a, x := openEnv(t)
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	e.advance(10 * 24 * time.Hour)
	imp, err := e.svc.LevelImpact(context.Background(), "A", "hardened")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(imp.Lines, "\n")
	if imp.Identities != 1 || imp.Bindings != 1 || !strings.Contains(joined, "reports") || !strings.Contains(joined, "workflow/nightly") {
		t.Fatalf("%+v\n%s", imp, joined)
	}
	// a report changes nothing and says it
	if _, err := e.svc.Get(as(a), x.ID); err != nil {
		t.Fatal(err)
	}
	if cur, _ := e.svc.GetBinding(as(a), SubjectWorkflow, "nightly"); cur.State != BindingActive {
		t.Fatalf("the report changed the binding: %+v", cur)
	}
	if none, _ := e.svc.LevelImpact(context.Background(), "A", "open"); none.Identities != 0 || none.Bindings != 0 || len(none.Lines) != 0 {
		t.Fatalf("%+v", none)
	}
}
