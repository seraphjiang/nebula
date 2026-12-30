package svcid

import (
	"context"
	"testing"
)

// R143-02: removing the owner revokes the identities they owned, and only those; the audit row names ids, not people.
func TestOwnerRemovedRevokesTheirIdentities(t *testing.T) {
	e := newEnv(t, "open")
	pat, quinn := admin("A", "pat"), admin("A", "quinn")
	mine := e.create(pat, "pats-job", []string{"read"}, ds("*"))
	other := e.create(quinn, "quinns-job", []string{"read"}, ds("*"))
	elsewhere := e.create(admin("B", "pat"), "pats-job", []string{"read"}, ds("*"))
	if err := e.svc.OwnerRemoved(context.Background(), "A", "pat"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{mine.ID: StateRevoked, other.ID: StateActive} {
		x, err := e.svc.Get(as(quinn), id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if x.State != want {
			t.Errorf("%s is %s, want %s", id, x.State, want)
		}
	}
	if x, err := e.svc.Get(as(admin("B", "pat")), elsewhere.ID); err != nil || x.State != StateActive {
		t.Errorf("another tenant's identity of the same person id: %v %v", x, err)
	}
	// repeating is harmless
	if err := e.svc.OwnerRemoved(context.Background(), "A", "pat"); err != nil {
		t.Fatal(err)
	}
}
