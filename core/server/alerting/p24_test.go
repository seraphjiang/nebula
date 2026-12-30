package alerting

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// useWorld makes the identity `si_alert` usable only by the people in use; names says who may see its name.
func useWorld(e *env, use map[string]bool, sees map[string]bool) {
	e.svc.o.IdentityOK = func(_ context.Context, p tenant.Principal, _ string) error {
		if use[p.UserID] {
			return nil
		}
		n := ""
		if sees[p.UserID] {
			n = "alert-runner"
		}
		return &IdentityUseError{Name: n, Cause: apierr.Forbidden("forbidden_resource", "you do not have access to do that", "")}
	}
	e.svc.o.IdentityStanding = func(_ context.Context, p tenant.Principal, _ string) (bool, string) {
		if use[p.UserID] {
			return true, "alert-runner"
		}
		if sees[p.UserID] {
			return false, "alert-runner"
		}
		return false, ""
	}
}

// X25.p18-1: a person who may write the group and read its rules, but may not use the service identity it runs as, cannot approve it by any path (dry run
// included); the refusal says which right is missing, names the identity only to someone who can see it, and tells nothing of the rules; the group view says so
// beforehand.
func TestApprovalNeedsUseOfTheIdentityAndSaysSo(t *testing.T) {
	e := newEnv(t)
	alice, ann, dan := adminP("A", "alice"), adminP("A", "ann"), adminP("A", "dan")
	useWorld(e, map[string]bool{"alice": true}, map[string]bool{"ann": true})
	g := e.group(alice, "api group")
	r := e.rule(alice, g, "Secret rule name", "prom")
	for _, who := range []string{"ann", "dan"} {
		for _, ref := range []authz.Ref{{Tenant: "A", Type: authz.AlertGroupType, ID: g.ID}, {Tenant: "A", Type: authz.AlertRuleType, ID: r.ID}} {
			if err := e.w.Share(authz.FromTenant(alice), ref, authz.KindUser, who, authz.Write); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		p    tenant.Principal
		name string
	}{{ann, "alert-runner"}, {dan, ""}} {
		v, err := e.svc.GetGroup(as(c.p), g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if v.Approve == nil || v.Approve.Can || v.Approve.Reason != "identity_use_missing" || v.Approve.IdentityName != c.name {
			t.Errorf("%s: the view says approving is not possible and why: %+v", c.p.UserID, v.Approve)
		}
		for _, dry := range []bool{true, false} {
			_, err := e.svc.ApproveGroup(as(c.p), g.ID, v.Hash, dry)
			var ae *apierr.Error
			if !errors.As(err, &ae) || ae.Code != "forbidden_resource" || ae.Status != 403 {
				t.Fatalf("%s dry=%v: %v", c.p.UserID, dry, err)
			}
			want := 1
			if c.name != "" {
				want = 2
			}
			if len(ae.Details) != want || ae.Details[0].Path != "serviceIdentity" || ae.Details[0].Issue != "use" || (want == 2 && ae.Details[1].Issue != c.name) {
				t.Errorf("%s: the refusal names the missing right (and the identity only if visible): %+v", c.p.UserID, ae.Details)
			}
			if all := ae.Message + ae.Hint; strings.Contains(all, "Secret") || strings.Contains(all, "prom") || strings.Contains(all, r.ID) {
				t.Errorf("the refusal leaks rule text: %q", all)
			}
		}
		if after, _ := e.svc.GetGroup(as(alice), g.ID); after.State == "active" {
			t.Errorf("%s approved a group without use of its identity", c.p.UserID)
		}
	}
	// the owner of the identity grants use: the view and the approval follow
	useWorld(e, map[string]bool{"alice": true, "ann": true}, nil)
	v, _ := e.svc.GetGroup(as(ann), g.ID)
	if v.Approve == nil || !v.Approve.Can {
		t.Errorf("use was granted: %+v", v.Approve)
	}
	if _, err := e.svc.ApproveGroup(as(ann), g.ID, v.Hash, true); err != nil {
		t.Errorf("approving with use: %v", err)
	}
}

// Approve in the view follows the order of the checks of ApproveGroup: a reader is read_only, then the identity, then the rules.
func TestGroupViewApproveReasons(t *testing.T) {
	e := newEnv(t)
	alice, ann := adminP("A", "alice"), adminP("A", "ann")
	useWorld(e, map[string]bool{"alice": true, "ann": true}, nil)
	g := e.group(alice, "api group")
	r := e.rule(alice, g, "One", "prom")
	grp := authz.Ref{Tenant: "A", Type: authz.AlertGroupType, ID: g.ID}
	share := func(ref authz.Ref, lvl string) {
		t.Helper()
		if err := e.w.Share(authz.FromTenant(alice), ref, authz.KindUser, "ann", lvl); err != nil {
			t.Fatal(err)
		}
	}
	reason := func() string {
		v, err := e.svc.GetGroup(as(ann), g.ID)
		if err != nil || v.Approve == nil {
			t.Fatalf("%v %+v", err, v)
		}
		if v.Approve.Can {
			return "ok"
		}
		return v.Approve.Reason
	}
	share(grp, authz.Read)
	if got := reason(); got != "read_only" {
		t.Errorf("a reader: %s", got)
	}
	share(grp, authz.Write)
	if got := reason(); got != "rules_not_readable" {
		t.Errorf("a hidden rule: %s", got)
	}
	share(authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: r.ID}, authz.Read)
	if got := reason(); got != "ok" {
		t.Errorf("everything held: %s", got)
	}
	e.svc.o.IdentityStanding = nil // fail closed
	if got := reason(); got == "ok" {
		t.Error("no standing check wired must not say ok")
	}
}
