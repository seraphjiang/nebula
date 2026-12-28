# Sharing: owner only by default, per resource access (design, X36.1)

Design only. Model and engine: `docs/AUTHORIZATION.md`, decision: `docs/adr/0004-authorization-and-sharing.md`. This page is what a person (not only an admin) sees and may do. Words on screen follow the plain language rule: no ids, status codes or API paths.

## 1. The promise

What you create is yours alone. Nobody else sees it, not even by guessing its address. You decide who else may look at it or change it, and you can take that back at any time. Administrators can see and manage things for the whole workspace, and when they open something private of yours it is written to the audit.

## 2. Levels

| Level (screen word) | Atoms | Lets a person |
|---|---|---|
| Can find | `visible` | see that it exists (name only) |
| Can view | `read` | open it and its data (the data they may query still follows their own data source access) |
| Can edit | `write` | change it |
| Can manage | `write`, `delete`, `share` | also delete it and change who has access |
| Owner | `admin` | all of it; transfer ownership |

A viewer of a dashboard still only sees panel data from data sources they themselves may query: sharing a dashboard never grants data source access (stated in the dialog: "People also need access to the data sources used by the panels", with a list of panels they will see empty). This is deliberate: the grant on the dashboard and the grant on the data are separate decisions. An owner who wants the dashboard to show data to people without data source access must ask an admin to attach a service identity to it (a later phase; X36.7).

## 3. The Share dialog (shell, `ctx.access.openShareDialog`)

Opened from every shareable object (dashboard, saved query, data source for admins, alert rule, report, space), by anyone with Can manage. Drawn by the shell, not by extension code.

- Top: "Who has access" list: you (Owner), then people, groups and "Everyone in this workspace", each with a level selector and a remove button. Inherited access (from a space or a role) is shown greyed with where it comes from; it can only be changed there.
- Add: one search box for people and groups (only names the sharer is allowed to see: members of their groups, or anyone if the workspace policy lets people find people); choose Can view or Can edit (Manage under "More").
- Quick choices at the top: "Only me" (default), "Everyone in this workspace can view", "Everyone can edit" (the owner's own choice; shown unless the admin policy forbids it, which the `strict` and `hardened` security levels do by default, with the reason stated).
- A warning in words when the share widens access to something that references data sources the recipient cannot query.
- Save writes the whole change at once (one audit event) with an undo toast.

Until the shell draws this dialog (X36.3c) it lives in the Dashboards extension and calls the grant operations through `ctx.api`; the SDK refuses those calls for an extension that does not hold the permission `access:share` (R51-06). That is a guard rail: the grant operations are session only (not available to API tokens or MCP), but an extension that runs in the shell realm holds the person's session and could call `fetch` directly. Third-party extensions with a nav item or any non-visualization contribution run there until X32.2; approve such an extension only if you would trust it with your own session.

## 4. Where the controls are

My dashboards and My saved queries lists show a share state chip (Private, Shared with 3, Everyone can view). The command palette has "Share ...". Dashboards created from a template or by an admin for the workspace start as "Everyone can view". Bulk: select several, Share.

## 5. Rules (the engine enforces these, not the dialog)

1. A person can add, change or remove grants only on a resource where they have `share` (the owner by default).
2. A grant cannot exceed the level the grantor holds (a person with Can manage cannot make someone Owner).
3. Principals are users and groups of the same tenant that exist; unknown ids are refused with one answer (`unknown_principal`, "that person or group cannot be added"). Name lookups are limited to 60 a minute per person (429) and every lookup, a dry run included, writes an `access.lookup` audit row (R50-05). Service identities appear only for admins.
4. "Everyone in this workspace" is a switch per type in tenant policy (`sharing.everyone_write`): view default on, edit allowed by owner choice (user answer 2026-12-27; an admin policy or the site security level can forbid it, see `docs/SECURITY-LEVELS.md` control C3). Changing it later does not remove grants already made, but the admin can list and bulk revoke them.
5. A grant never survives its principal: deleting a user or group removes their grants (audited); disabling a user hides nothing from them that was theirs but stops all access at the next request.
6. Only an admin transfers ownership (for a leaver, or a hand over); the owner of a resource cannot give it away without an admin (avoids pushing a problem object on someone).
7. A resource moved into a space inherits the space's grants in addition to its own; moving out removes the inheritance. Grants made on a child stay on the child.
8. Re-sharing: Can manage may share onward up to their own level; Can edit may not.
9. No link or anonymous sharing in v1, no sharing outside the tenant. Exporting a dashboard file is a read action and is audited like a read of the resource when the type has `auditReads`.
10. Every change writes an audit row with before and after and shows in the admin History tab and in the resource's own "Activity" list for managers.
11. The person who owns a resource always sees its Access list; a person with only Can view sees "Shared with N people" without names unless policy says otherwise.
12. Changing access is a signed-in session action (R50-04): `setResourceGrant` and `removeResourceGrant` are `x-nebula-session-only` and not MCP tools. An API token or OAuth grant, whatever its scopes, gets 403 `session_required` (audited), so a leaked write token cannot share documents with everyone. Reading the access (`getResourceAccess`) stays on scope `read`.

## 6. What happens to existing content

See ADR 0004 section 10: personal documents stay private, workspace documents stay readable by everyone and editable by admins, and the first time a person opens the Share dialog on a workspace document they see exactly that ("Everyone can view; admins can edit") and can change it if they manage it. Nothing becomes more visible by the upgrade. The move runs once; documents that reappear in the old layout afterwards (a restored backup, an older binary) stay invisible until an operator runs `nebula access migrate`. The copy kept before the move is deleted after `extensions.migration_snapshot_retention` (30 days) or with `nebula access snapshot purge`.

## 7. Examples

| Story | Result |
|---|---|
| "My dashboard stays mine." | Create: owner Me, ACL empty. Nobody else lists it. |
| "Let the Ops group see it." | Add group Ops, Can view. Members open it, panels run with their own data source rights. |
| "Let Alice edit." | Add Alice, Can edit. She cannot delete or share it. |
| "Everyone should see this board on the TV." | Quick choice Everyone can view (needs the policy to allow it, default yes). |
| "Alice left." | Admin sees her private resources under Access > Orphaned, reassigns them (audited) or deletes them. |
| "Why can Bob see this?" | Admin simulator: "Bob is in Ops, which was granted Can view by Alice on 3 March". |

## 8. Document ids are opaque (R51-03, R52-01)

A personal document is always stored under a key the server picks: the id the person chose, a dash and six random characters, whether the id was free or not. The id the person chose is kept only as that person's alias (table `ext_kv_alias`); their reads, updates, deletes and the Share dialog (the access API resolves the alias for the caller) work with the id they know. The create response, the person's own list and the stored key shape are the same for a taken and a free id, and the work done is the same (one resource, one data row, one alias row, one audit row), so a create tells nothing about other people's ids and there is no rate limit to bypass. The operator sees one audit row per new document, `extstorage.id_alias` (outcome ok, actor, requested id, stored key, and whether the id was taken).

What other people see is the stored key: a document shared with someone is listed and opened under its stored key and its own `id` field is set to match, so it is never mistaken for one of theirs. Extensions must not assume that a document's key equals its `id` field. Documents that exist from before (their own key, no alias) keep their keys and URLs and keep resolving as they are. Workspace (tenant scope) documents keep the key they were created under. An admin's workspace create on a key held by someone's private document is refused as for any document they cannot reach, and audited (`extstorage.tenant_create_denied`, R52-02).
