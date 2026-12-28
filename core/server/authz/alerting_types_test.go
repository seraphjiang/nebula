package authz_test

import (
	"testing"

	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
)

// The resource types of alerting and notifications (X34.2a, ADR 0010, ALERTING 9, NOTIFICATIONS 9).

func coreType(t *testing.T, name string) authz.TypeDef {
	for _, d := range authz.CoreTypes() {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("core type %s is not registered", name)
	return authz.TypeDef{}
}

func TestAlertingTypesAreRegistered(t *testing.T) {
	for _, n := range []string{authz.AlertRuleType, authz.AlertGroupType, authz.AlertSilenceType, authz.AlertPolicyType, authz.ChannelType} {
		coreType(t, n)
	}
	if authz.AlertRuleType != "nebula.alerting.rule" || authz.AlertGroupType != "nebula.alerting.group" || authz.AlertSilenceType != "nebula.alerting.silence" ||
		authz.AlertPolicyType != "nebula.alerting.policy" || authz.ChannelType != "core.channel" {
		t.Fatal("the type names are frozen by ADR 0010")
	}
	if got := coreType(t, authz.ChannelType).Actions; len(got) != 1 || got[0] != authz.Use {
		t.Fatalf("a channel has the use action: %v", got)
	}
	for _, n := range []string{authz.AlertRuleType, authz.AlertGroupType, authz.AlertSilenceType, authz.AlertPolicyType} {
		if a := coreType(t, n).Actions; len(a) != 0 {
			t.Errorf("%s has type specific actions %v; approve and pause are write plus step-up, preview is read", n, a)
		}
	}
}

type alWorld struct {
	w                                       *T.World
	admin, editor, viewer, other            authz.Principal
	tokRead, tokWrite, tokAdmin, tokSilence authz.Principal
	rule, group, silence, policy, chan_     authz.Ref
}

func newAlerts(t *testing.T) *alWorld {
	w := T.NewWorld(t, coreType(t, authz.AlertRuleType), coreType(t, authz.AlertGroupType), coreType(t, authz.AlertSilenceType), coreType(t, authz.AlertPolicyType), coreType(t, authz.ChannelType))
	x := &alWorld{w: w}
	sess := func(p authz.Principal) authz.Principal { p.Session = true; return p }
	x.admin = sess(w.Person("A", "alice", nil, "admin"))
	x.editor = sess(w.Person("A", "eddie", nil, "read", "write"))
	x.viewer = sess(w.Person("A", "vera", nil, "read"))
	x.other = sess(w.Person("B", "mallory", nil, "admin"))
	x.tokRead = w.Person("A", "eddie", nil, "alerts:read")
	x.tokWrite = w.Person("A", "eddie", nil, "alerts:write")
	x.tokSilence = w.Person("A", "eddie", nil, "alerts:silence")
	x.tokAdmin = w.Person("A", "alice", nil, "alerts:admin")
	mk := func(typ, id string, p authz.Principal, workspace bool) authz.Ref {
		r := authz.Ref{Tenant: "A", Type: typ, ID: id}
		if err := w.Eng.Create(ctx, p, r, authz.CreateOpts{Workspace: workspace}); err != nil {
			t.Fatalf("create %s: %v", typ, err)
		}
		return r
	}
	x.rule = mk(authz.AlertRuleType, "r1", x.editor, false)
	x.group = mk(authz.AlertGroupType, "g1", x.editor, false)
	x.silence = mk(authz.AlertSilenceType, "s1", x.editor, false)
	x.policy = mk(authz.AlertPolicyType, "default", x.admin, true)
	x.chan_ = mk(authz.ChannelType, "ch1", x.admin, false)
	return x
}

func TestAlertRulesAreOwnedAndWorkspaceRulesReadable(t *testing.T) {
	x := newAlerts(t)
	ws := authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: "r-ws"}
	if err := x.w.Eng.Create(ctx, x.admin, ws, authz.CreateOpts{Workspace: true, Grants: []authz.GrantSpec{{Kind: authz.KindEveryone, Level: "read"}}}); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("author writes", x.editor, authz.Write, x.rule, T.Allow),
		T.C("author reads", x.editor, authz.Read, x.rule, T.Allow),
		T.C("a private rule is hidden from a viewer", x.viewer, authz.Read, x.rule, T.Hidden),
		T.C("a viewer reads a workspace rule", x.viewer, authz.Read, ws, T.Allow),
		T.C("a viewer cannot write a workspace rule", x.viewer, authz.Write, ws, T.Forbidden),
		T.C("an editor cannot write a rule of the workspace", x.editor, authz.Write, ws, T.Forbidden),
		T.C("another tenant is hidden", x.other, authz.Read, x.rule, T.Hidden),
	})
}

func TestScopesOfAlertsAreCeilings(t *testing.T) {
	x := newAlerts(t)
	only := func(scopes ...string) authz.Principal { return x.w.Person("A", "eddie", nil, scopes...) } // the owner of rule r1, a token
	// alerts:read reads the rule it owns but does not write it
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("alerts:read reads", only("alerts:read"), authz.Read, x.rule, T.Allow),
		T.C("alerts:read does not write", only("alerts:read"), authz.Write, x.rule, T.Forbidden),
		T.C("alerts:write writes", only("alerts:write"), authz.Write, x.rule, T.Allow),
		T.C("alerts:write implies reading alerts", only("alerts:write"), authz.Read, x.rule, T.Allow),
		T.C("alerts:silence alone does not read", only("alerts:silence"), authz.Read, x.rule, T.Forbidden),
		T.C("a token with an unrelated scope", only("query"), authz.Read, x.rule, T.Forbidden),
	})
	if d := x.w.Eng.Can(ctx, only("alerts:read"), authz.Write, x.rule); d.Reason != "ceiling" {
		t.Fatalf("the reason is the ceiling: %s", T.Describe(d))
	}
	// the ceiling answer is the same whether or not the object exists
	ghost := authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: "nope"}
	d1, d2 := x.w.Eng.Can(ctx, only("alerts:read"), authz.Write, x.rule), x.w.Eng.Can(ctx, only("alerts:read"), authz.Write, ghost)
	if d1.Allow != d2.Allow || d1.Hidden != d2.Hidden || d1.Reason != d2.Reason {
		t.Fatalf("ceiling answer differs for a missing object: %s vs %s", T.Describe(d1), T.Describe(d2))
	}
	// the same scope is nothing on a type that is not an alerting type
	other := authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: "x"}
	if d := x.w.Eng.Can(ctx, x.tokAdmin, authz.Read, other); d.Allow {
		t.Fatalf("alerts:admin read a service identity: %s", T.Describe(d))
	}
}

func TestPolicyIsAdminOnly(t *testing.T) {
	x := newAlerts(t)
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("admin reads", x.admin, authz.Read, x.policy, T.Allow),
		T.C("admin writes", x.admin, authz.Write, x.policy, T.Allow),
		T.C("editor cannot write", x.editor, authz.Write, x.policy, T.Hidden),
		T.C("viewer cannot read", x.viewer, authz.Read, x.policy, T.Hidden),
		T.C("other tenant hidden", x.other, authz.Read, x.policy, T.Hidden),
	})
	if d := x.w.Eng.Can(ctx, x.tokAdmin, authz.Write, x.policy); !d.Allow {
		t.Fatalf("alerts:admin token writes the policy: %s", T.Describe(d))
	}
	if d := x.w.Eng.Can(ctx, x.tokWrite, authz.Write, x.policy); d.Allow {
		t.Fatalf("alerts:write token writes the policy: %s", T.Describe(d))
	}
}

func TestChannelUseIsSeparateAndNeverForEveryone(t *testing.T) {
	x := newAlerts(t)
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("owner holds use", x.admin, authz.Use, x.chan_, T.Allow),
		T.C("admin reads the metadata", x.admin, authz.Read, x.chan_, T.Allow),
		T.C("editor hidden", x.editor, authz.Use, x.chan_, T.Hidden),
		T.C("other tenant hidden", x.other, authz.Use, x.chan_, T.Hidden),
	})
	// the tenant admin who did not create the channel does not hold use
	admin2 := x.w.Person("A", "erin", nil, "admin")
	admin2.Session = true
	if d := x.w.Eng.Can(ctx, admin2, authz.Use, x.chan_); d.Allow {
		t.Fatalf("an admin without a grant holds use: %s", T.Describe(d))
	}
	if d := x.w.Eng.Can(ctx, admin2, authz.Write, x.chan_); !d.Allow {
		t.Fatalf("an admin governs channels: %s", T.Describe(d))
	}
	if _, err := x.w.Eng.Grant(ctx, x.admin, x.chan_, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Use}); err == nil {
		t.Fatal("use for everyone was accepted")
	}
	// grant use to the editor: the editor can route to it but still cannot read the metadata or write
	if _, err := x.w.Eng.Grant(ctx, x.admin, x.chan_, authz.GrantSpec{Kind: authz.KindUser, ID: "eddie", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("editor with a grant uses", x.editor, authz.Use, x.chan_, T.Allow),
		T.C("editor cannot write the channel", x.editor, authz.Write, x.chan_, T.Forbidden),
	})
}

func TestSilenceNeedsAnOwnerOrRolePermission(t *testing.T) {
	x := newAlerts(t)
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("author edits the silence", x.editor, authz.Write, x.silence, T.Allow),
		T.C("viewer cannot", x.viewer, authz.Write, x.silence, T.Forbidden),
	})
	create := authz.Ref{Tenant: "A", Type: authz.AlertSilenceType}
	if d := x.w.Eng.Can(ctx, x.tokSilence, authz.Create, create); !d.Allow {
		t.Fatalf("a token with alerts:silence creates a silence: %s", T.Describe(d))
	}
	if d := x.w.Eng.Can(ctx, x.tokRead, authz.Create, create); d.Allow {
		t.Fatalf("a token with alerts:read created a silence: %s", T.Describe(d))
	}
	if d := x.w.Eng.Can(ctx, x.viewer, authz.Create, create); d.Allow {
		t.Fatalf("a viewer created a silence: %s", T.Describe(d))
	}
}
