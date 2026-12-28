package svcid

import (
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// R87-01: stopping an identity (disable, revoke, end credentials, unbind) needs what a widening needs for someone who is not the owner:
// the actor holds the identity's scopes and data sources. The owner and an unrestricted administrator are unchanged.
func TestRestrictedAdminCannotStopIdentitiesHeDoesNotHold(t *testing.T) {
	e, a, wide := openEnv(t) // alice owns "reports" on data sources p and q
	narrow := e.create(a, "narrow", []string{"read"}, ds("p"))
	frank := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "frank", Roles: []string{"admin"}, Scopes: []string{"read", "write", "query", "admin"}, Datasources: []string{"p"}}
	e.people.set(frank)
	e.w.Person("A", "frank", nil, "read", "write", "admin")
	if _, err := e.svc.Bind(as(a), e.bindReq(wide.ID, "read", "query")); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{ActionDisable, ActionRevoke, ActionRevokeCredentials} {
		if _, err := e.svc.SetState(as(frank), wide.ID, action, false); code(err) != "escalation_refused" {
			t.Errorf("%s of an identity on data sources he cannot reach: %v", action, err)
		}
	}
	if _, err := e.svc.Retire(as(frank), wide.ID, ActionDisable, false); code(err) != "escalation_refused" {
		t.Errorf("retire: %v", err)
	}
	if err := e.svc.Unbind(as(frank), SubjectWorkflow, "nightly"); code(err) != "escalation_refused" {
		t.Errorf("unbind of a wider ceiling: %v", err)
	}
	if got, _ := e.svc.Get(as(a), wide.ID); got.State != StateActive {
		t.Fatalf("a refused stop was applied: %s", got.State)
	}
	// within his hold
	if _, err := e.svc.SetState(as(frank), narrow.ID, ActionDisable, false); err != nil {
		t.Errorf("disable within the hold: %v", err)
	}
	// the owner and an unrestricted administrator are unchanged
	if err := e.svc.Unbind(as(a), SubjectWorkflow, "nightly"); err != nil {
		t.Errorf("owner unbinds: %v", err)
	}
	if _, err := e.svc.SetState(as(a), wide.ID, ActionDisable, false); err != nil {
		t.Errorf("owner disables: %v", err)
	}
	root := admin("A", "root")
	e.people.set(root)
	if _, err := e.svc.SetState(as(root), wide.ID, ActionRevoke, false); err != nil {
		t.Errorf("unrestricted administrator revokes: %v", err)
	}
}
