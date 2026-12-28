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

// CoreTypes are the resource types core registers beside those of the first party adopters (extkv.ManagedTypes).
func CoreTypes() []TypeDef {
	return []TypeDef{{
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
	}, {
		Name: JobType, Title: "Scheduled job", Actions: []string{Execute},
		RolePerms: []RolePerm{
			{Scope: "write", Applies: AppliesAll, Actions: []string{Create}},
			{Scope: "admin", Applies: AppliesUnowned, Actions: []string{Visible, Read, Write, Delete, Share}},
			{Scope: "admin", Applies: AppliesAll, Actions: []string{Create, CreateShared}},
		},
		Sharing: Sharing{Everyone: "read", Groups: true, Users: true},
	}}
}
