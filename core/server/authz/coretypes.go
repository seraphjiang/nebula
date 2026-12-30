package authz

// WorkflowType is the resource type of a workflow definition (X41, docs/WORKFLOWS.md 9). It is the first type with the `execute`
// action. Rules, each with a test in authz_test.go:
//   - execute is separate from read and write: no role permission carries it, write does not imply it, and the tenant admin role
//     does not hold it either (an admin who must run a workflow is given execute like anyone else, and the grant is audited);
//   - the owner and an object admin hold it; a grant of it needs the granter to hold it and `share`;
//   - it is never given to everyone (Grant and Create refuse it, the everyone cap drops it);
//   - a token starts a run only with the distinct `run` scope; a signed-in session needs no scope (WORKFLOWS 5, R55-02).
//
// A person with only execute sees that the workflow exists (visible) and starts it; reading the definition needs read.
const WorkflowType = "core.workflow"

// ServiceIdentityType is the resource type of a service identity (X35.3, ADR 0009, docs/SERVICE-IDENTITIES.md 4). It has the `use` action:
// lending the identity's authority to a job or workflow. Rules, each with a test: `use` is never implied by write, admin or a role's "*"
// (so the tenant admin role does not hold it), the owner and an explicit grant hold it, only a holder hands it on, it is never given to
// everyone, and a service principal is denied every decision (Kind service). Administrators read and govern identities of their tenant
// (access:admin), they never use them without a grant.
const ServiceIdentityType = "core.serviceidentity"

// JobType is the resource type of a scheduled job (X35.2a, docs/SCHEDULER.md 2). Same rules as the workflow type: `execute` (run it now,
// by hand) is separate from read and write, never implied by write or by the admin role, never given to everyone. A job is owned by the
// person who created it (the owner is accountable); administrators govern workspace jobs but start none.
const JobType = "core.job"

// ReportType is the resource type of a scheduled report (X35.6a, docs/REPORTING.md 2). A report holds a query and a format, so its result is
// data: it is private to its owner until shared (everyone: none), and an administrator governs only the reports nobody owns.
const ReportType = "core.report"

// Alerting and notification types (X34.2a, ADR 0010, docs/ALERTING.md 9, docs/NOTIFICATIONS.md 9). The names are frozen by the ADR.
//   - rules, groups and silences are owned by their author (the author's live rights cap what a rule reads, ALERTING 3.2); a workspace
//     object is governed by administrators; a person with write creates; sharing may give everyone read;
//   - the routing policy is administration: only the admin scopes create, read or change it, never shared with everyone (a rule author must
//     not learn or change where notifications go);
//   - a channel has the `use` action (never implied by write or admin, never for everyone, the owner and explicit grants hold it, a token
//     needs the admin scope); administrators govern channels and read metadata, secrets are not part of any action (`none`).
//
// Approving or pausing a group is `write` plus step-up (four eyes at hardened), as for core.job: there is no extra action. The scopes
// alerts:read, alerts:write, alerts:silence and alerts:admin are ceilings for tokens on these types (TypeDef.Ceilings).
const (
	AlertRuleType    = "nebula.alerting.rule"
	AlertGroupType   = "nebula.alerting.group"
	AlertSilenceType = "nebula.alerting.silence"
	AlertPolicyType  = "nebula.alerting.policy"
	ChannelType      = "core.channel"
)

func alertingTypes() []TypeDef {
	adminPerms := func(scope string) []RolePerm {
		return []RolePerm{
			{Scope: scope, Applies: AppliesUnowned, Actions: []string{Visible, Read, Write, Delete, Share}},
			{Scope: scope, Applies: AppliesAll, Actions: []string{Create, CreateShared}},
		}
	}
	authored := func(title, name, createScope string, ceil map[string]string) TypeDef {
		rp := []RolePerm{{Scope: createScope, Applies: AppliesAll, Actions: []string{Create}}}
		rp = append(rp, adminPerms("admin")...)
		rp = append(rp, adminPerms("alerts:admin")...)
		return TypeDef{Name: name, Title: title, RolePerms: rp, Sharing: Sharing{Everyone: "read", Groups: true, Users: true}, Ceilings: ceil}
	}
	rule := authored("Alert rule", AlertRuleType, "write", map[string]string{"read": "alerts:read", "write": "alerts:write", "admin": "alerts:admin"})
	rule.RolePerms = append(rule.RolePerms, RolePerm{Scope: "alerts:write", Applies: AppliesAll, Actions: []string{Create}})
	group := authored("Alert rule group", AlertGroupType, "write", map[string]string{"read": "alerts:read", "write": "alerts:write", "admin": "alerts:admin"})
	group.RolePerms = append(group.RolePerms, RolePerm{Scope: "alerts:write", Applies: AppliesAll, Actions: []string{Create}})
	silence := authored("Alert silence", AlertSilenceType, "write", map[string]string{"read": "alerts:read", "write": "alerts:silence", "admin": "alerts:admin"})
	silence.RolePerms = append(silence.RolePerms, RolePerm{Scope: "alerts:silence", Applies: AppliesAll, Actions: []string{Create}})
	policy := TypeDef{Name: AlertPolicyType, Title: "Alert routing policy", Sharing: Sharing{Everyone: "none", Groups: true, Users: true},
		Ceilings: map[string]string{"read": "alerts:admin", "write": "alerts:admin", "admin": "alerts:admin"}}
	for _, sc := range []string{"admin", "alerts:admin"} {
		policy.RolePerms = append(policy.RolePerms, RolePerm{Scope: sc, Applies: AppliesAll, Actions: []string{Create, CreateShared, Visible, Read, Write, Delete, Share}})
	}
	channel := TypeDef{Name: ChannelType, Title: "Notification channel", Actions: []string{Use},
		RolePerms: []RolePerm{{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, Visible, Read, Write, Delete, Share}}},
		Sharing:   Sharing{Everyone: "none", Groups: true, Users: true},
		// a token that holds notify:send may `use` a channel it was given (the grant still decides); `use` otherwise needs the admin scope of a token
		Ceilings: map[string]string{"admin": "notify:send"}}
	return []TypeDef{rule, group, silence, policy, channel}
}

// CoreTypes are the resource types core registers beside those of the first party adopters (extkv.ManagedTypes).
func CoreTypes() []TypeDef {
	out := []TypeDef{{
		Name: WorkflowType, Title: "Workflow", Actions: []string{Execute},
		RolePerms: []RolePerm{
			{Scope: "write", Applies: AppliesAll, Actions: []string{Create}},
			// like dashboards: administrators govern workspace workflows (nobody owns them), never a person's private one, and start none:
			// no execute, no "*"
			{Scope: "admin", Applies: AppliesUnowned, Actions: []string{Visible, Read, Write, Delete, Share}},
			{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, CreateShared}},
		},
		Sharing: Sharing{Everyone: "read", Groups: true, Users: true},
	}, {
		Name: ServiceIdentityType, Title: "Service identity", Actions: []string{Use},
		RolePerms: []RolePerm{
			// creating needs the admin scope (access:admin in the design); the admin reads and governs every identity of the tenant but holds no `use`
			{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, Visible, Read, Write, Delete, Share}},
		},
		Sharing: Sharing{Everyone: "none", Groups: true, Users: true},
		// the owner decides who may act as the identity: a person who was lent `use` cannot lend it on, directly or through a group (R129-02, X25.p27a)
		OwnerOnly: []string{Use},
	}, {
		Name: JobType, Title: "Scheduled job", Actions: []string{Execute},
		RolePerms: []RolePerm{
			{Scope: "write", Applies: AppliesAll, Actions: []string{Create}},
			{Scope: "admin", Applies: AppliesUnowned, Actions: []string{Visible, Read, Write, Delete, Share}},
			{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, CreateShared}},
		},
		Sharing: Sharing{Everyone: "read", Groups: true, Users: true},
	}, {
		Name: ReportType, Title: "Report",
		RolePerms: []RolePerm{
			{Scope: "write", Applies: AppliesAll, Actions: []string{Create}},
			{Scope: "admin", Applies: AppliesUnowned, Actions: []string{Visible, Read, Write, Delete, Share}},
			{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, CreateShared}},
		},
		Sharing: Sharing{Everyone: "none", Groups: true, Users: true},
	}}
	return append(out, alertingTypes()...)
}
