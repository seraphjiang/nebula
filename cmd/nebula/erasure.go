package main

import (
	"context"
	"fmt"

	"nebula.dev/nebula/core/server/auth"
)

// Removing a person (R143-02, S-029, docs/PRIVACY.md). Every table, in every module database, that has a column which can hold a person's id or
// name is listed in userDataClaims with what happens to it: `hook:<name>` (an erasure hook registered with claimUserData deletes, empties or hands
// over the rows when the person is removed) or `kept:<reason>` (the row stays, the reason says why that is allowed). TestUserDataIsClaimed
// reads the schemas of a running server and fails for a column that is not listed here, so a new table with a person in it cannot be added
// without a decision. The `kept` reasons are of three kinds only:
//
//   - attribution: the column holds the opaque id (random, `u_...`) of the person who made a change on an object that belongs to the workspace.
//     With the person's row, name, contact, sessions and content gone the id names nobody; it is the pseudonym.
//   - chain: an append-only hash chained log (the platform audit log, the agent audit table): rewriting a row would break the tamper evidence,
//     so the opaque id stays and the rows hold no names, contacts or message text (audit rules, S-018).
//   - ended: the object is ended by a hook (a service identity is revoked, a workflow's stored authority is revoked) and keeps the id so that
//     the record of who owned it survives.
const (
	hook = "hook:"
	kept = "kept:"
)

// erasureHooks are the names claimUserData accepts, with what each one does (docs/PRIVACY.md has the same list).
var erasureHooks = map[string]string{
	"auth":         "DeleteUser: sessions, tokens, OAuth codes, memberships, bindings, sign-in failures and the user row",
	"authz":        "grants given to the person (RemovePrincipalGrants)",
	"extkv":        "personal extension storage (every extension's user scope: saved queries, settings), snapshots, aliases; owned objects handed to the successor or erased when private (dashboards)",
	"journey":      "the person's journeys and their pause flag",
	"workflow":     "the person's stored authority is revoked and their runs end",
	"agent":        "conversations: sessions, messages, approvals",
	"feedback":     "their feedback items, screenshots and comments",
	"integrations": "open authorizations and their id in allowed-users lists",
	"center":       "publisher profile name and contact, invite binding",
	"svcid":        "service identities they owned are revoked",
	"notify":       "the person's id and the addresses known for them leave every channel allowlist (a channel left with no recipient is reported to the administrators); queued messages and rate records holding those addresses are dropped",
	"extsettings":  "the person's own extension settings (user scope values; tenant and datasource values are not theirs)",
	"userprefs":    "extension preferences (nebula.db user_pref)",
}

// userDataClaims: "<database>/<table>.<column>" -> hook:<name> or kept:<reason>.
var userDataClaims = map[string]string{
	"extsettings.db/ext_setting.owner":           hook + "extsettings",
	"extsettings.db/ext_setting.updated_by":      kept + "attribution: who last changed a tenant or datasource setting stays with the value, as for any configuration change (the audit row says the same)",
	"agent.db/approvals.resolved_by":             hook + "agent",
	"agent.db/approvals.user_id":                 hook + "agent",
	"agent.db/audit.user_id":                     kept + "chain: the agent audit table is append-only and hash chained; rows hold ids, kinds and digests, no message text",
	"agent.db/sessions.user_id":                  hook + "agent",
	"alerting.db/al_group.created_by":            kept + "attribution: who created the rule group",
	"alerting.db/al_instance.ack_by":             kept + "attribution: who acknowledged an alert",
	"alerting.db/al_policy.created_by":           kept + "attribution: who created the policy",
	"alerting.db/al_rule.created_by":             kept + "attribution: who created the rule",
	"alerting.db/al_silence.created_by":          kept + "attribution: who created the silence",
	"audit.db/audit_events.actor":                kept + "chain: the platform audit log is append-only and hash chained; the actor is the opaque id and details hold no names",
	"auth.db/bindings.created_by":                kept + "attribution: who bound the role",
	"auth.db/bindings.principal":                 hook + "auth",
	"auth.db/local_group_members.added_by":       kept + "attribution: who added the member",
	"auth.db/local_group_members.user_id":        hook + "auth",
	"auth.db/local_groups.created_by":            kept + "attribution: who created the group",
	"auth.db/login_failures.username":            hook + "auth",
	"auth.db/stepup_failures.user_id":            hook + "auth",
	"auth.db/oauth_codes.user_id":                hook + "auth",
	"auth.db/sessions.user_id":                   hook + "auth",
	"auth.db/tokens.owner_id":                    hook + "auth",
	"auth.db/users.username":                     hook + "auth",
	"authz.db/authz_grants.granted_by":           kept + "attribution: who gave the grant",
	"authz.db/authz_grants.pid":                  hook + "authz",
	"authz.db/authz_resources.owner":             hook + "extkv",
	"center.db/approvals.reviewer":               kept + "attribution: who reviewed a submission",
	"center.db/comments.author":                  kept + "attribution: review comments belong to the submission's record",
	"center.db/invites.bound_user":               hook + "center",
	"center.db/invites.created_by":               kept + "attribution: who made the invite",
	"center.db/invites.used_by":                  kept + "attribution: who used the invite",
	"center.db/namespaces.verified_by":           kept + "attribution: who verified the namespace",
	"center.db/published.revoked_by":             kept + "attribution: who revoked a version",
	"center.db/published.yanked_by":              kept + "attribution: who yanked a version",
	"center.db/publisher_keys.revoked_by":        kept + "attribution: who revoked a key",
	"center.db/publishers.contact":               hook + "center",
	"center.db/publishers.display_name":          hook + "center",
	"center.db/publishers.user_id":               kept + "attribution: the publisher record stays (its keys signed published packages); name and contact are emptied by the center hook",
	"config.db/tenant_override.updated_by":       kept + "attribution: who changed the setting",
	"extkv.db/ext_kv.owner":                      hook + "extkv",
	"extkv.db/ext_kv_alias.owner":                hook + "extkv",
	"extkv.db/ext_kv_snapshot.owner":             hook + "extkv",
	"extstore.db/sources.created_by":             kept + "attribution: who added the source",
	"extstore.db/trust_keys.added_by":            kept + "attribution: who trusted the key",
	"feedback.db/feedback.user_id":               hook + "feedback",
	"feedback.db/feedback.user_name":             hook + "feedback",
	"feedback.db/feedback_comments.author_id":    hook + "feedback",
	"feedback.db/feedback_comments.author_name":  hook + "feedback",
	"correlation.db/correlation.updated_by":      kept + "attribution: who changed the correlation",
	"flags.db/flag.updated_by":                   kept + "attribution: who changed the flag",
	"integrations.db/integrations.allowed_users": hook + "integrations",
	"integrations.db/integrations.updated_by":    kept + "attribution: who changed the integration",
	"integrations.db/oauth_states.user_id":       hook + "integrations",
	"integrations.db/webhooks.updated_by":        kept + "attribution: who changed the webhook",
	"journeys.db/journey_pause.user_id":          hook + "journey",
	"journeys.db/journeys.actor":                 hook + "journey",
	"svcid.db/si_binding.approver":               kept + "attribution: opaque id of the administrator who approved the binding",
	"svcid.db/si_binding.binder":                 kept + "attribution: opaque id of the person who bound the identity to the extension",
	"workflow.db/wf_delegations.approver":        kept + "attribution: opaque id of the person who approved the delegation",
	"auth.db/tokens.replaced_by":                 kept + "attribution: id of the token that replaced this one (a token id, never a person)",
	"journeys.db/journeys.user_id":               hook + "journey",
	"journeys.db/journeys.user_name":             hook + "journey",
	"migrate.db/jobs.actor":                      kept + "attribution: who ran the migration job; the record holds no personal content",
	"nebula.db/user_pref.user":                   hook + "userprefs",
	"notify.db/nt_channel.recipients":            hook + "notify",
	"notify.db/nt_recipient.addr":                hook + "notify",
	"notify.db/nt_delivery.sender":               kept + "attribution: opaque id of who sent the message (a person, or a core feature's name); the delivery row holds hashes and state, never the text",
	"notify.db/nt_channel.created_by":            kept + "attribution: who created the channel",
	"reports.db/rp_approval.address":             kept + "attribution: an external address an administrator typed and approved for one report until it expires; it cannot be tied to a person (docs/PRIVACY.md)",
	"reports.db/rp_approval.approved_by":         kept + "attribution: who approved a recipient",
	"reports.db/rp_report.owner":                 kept + "ended: a report resolves its source as its owner; with the owner gone it fails closed until an administrator makes a new one, so nobody inherits the owner's view of the data",
	"sampledata.db/installs.actor":               kept + "attribution: who installed the sample data",
	"scheduler.db/sch_jobs.owner":                kept + "ended: a job runs under its identity binding, not its owner; the binding of an identity the person owned is revoked by the svcid hook",
	"scheduler.db/sch_runs.started_by":           kept + "attribution: who started the run",
	"svcid.db/si_binding.subject_id":             kept + "attribution: the workflow or job a binding serves",
	"svcid.db/si_identity.approved_by":           kept + "attribution: who approved the identity",
	"svcid.db/si_identity.created_by":            kept + "attribution: who created the identity",
	"svcid.db/si_identity.owner":                 hook + "svcid",
	"workflow.db/wf_definitions.owner":           kept + "ended: the stored authority of the definition is revoked by the workflow hook; the owner approves again, which after removal an administrator does",
	"workflow.db/wf_definitions.updated_by":      kept + "attribution: who changed the definition",
	"workflow.db/wf_delegations.creator":         hook + "workflow",
}

// claimUserData registers an erasure hook under a documented name. An unknown name is a programming error and stops the start.
func claimUserData(id *auth.Service, name string, h func(ctx context.Context, tenantID, userID string) error) {
	if _, ok := erasureHooks[name]; !ok {
		panic(fmt.Sprintf("erasure hook %q is not listed in erasureHooks (cmd/nebula/erasure.go)", name))
	}
	id.OnUserRemoved(func(ctx context.Context, tenantID, userID string) error {
		if err := h(ctx, tenantID, userID); err != nil {
			return fmt.Errorf("erase %s: %w", name, err)
		}
		return nil
	})
}

// countUserData registers the counting twin of a hook: the dry run of a removal sums what each module would erase or hand over, as numbers
// (R150-01). A hook without a twin simply adds nothing to the counts.
func countUserData(id *auth.Service, f func(ctx context.Context, tenantID, userID string) (map[string]int, error)) {
	id.OnUserCount(f)
}
