# Privacy: removing a person and retention

What Nebula stores about a person, how long, and what happens when they are removed (S-029, R143-02, R143-03). The code that makes this true is `cmd/nebula/erasure.go`; the test that keeps it true is `TestUserDataIsClaimed` (below).

## Removing a person

`DELETE /v1/auth/users/{id}` (operation `deleteUser`) removes a person and erases what is stored about them. The Access page offers it on a person's panel ("Remove person": successor, own password, a check first). There is no command line path on purpose: removal needs a signed-in administrator session and the administrator's own password again (step-up), and the API token commands (`nebula identity`) never create or widen anything that a person must approve.

Rules, all tested against the real binary (`TestRemovingAPersonErasesWhatIsStoredAboutThem`) and in the package (`TestRemoveUser`):

- Session only (an API token is refused), body `{"password": "<your own current password>", "successor": "<administrator id, optional>"}`. A wrong password counts on the confirmation's own counter (p22-1: `stepup_failures` per signed-in user, never the sign-in counter): the 403 `step_up_required` carries `triesLeft`, five wrong ones lock the confirmation for 5 minutes (429 `locked` with `Retry-After`), attempts while it is locked neither count nor extend it, a right password resets only this counter, and signing in is never affected. An administrator who signs in through an identity provider has no local password and cannot confirm here: a local administrator removes the person.
- Admin scope, and the actor must hold everything the person holds (the rule of every other change to a person, R58-02).
- You cannot remove yourself (409 `cannot_delete_self`); ask another administrator. The last administrator can never be removed (409 `last_admin`).
- A person of another tenant answers 404, the same as a person who does not exist.
- The audit row `access.user.delete` is written before anything is erased; if the audit log is down nothing is removed (503 `audit_unavailable`). Refusals are audited with outcome `denied`. The last administrator guard answers before the `ok` row, so a refused removal leaves one `denied` row and never `ok` then `failed`. The password check counts failures on its own counter (see above): after five wrong ones, dry or real, the step-up answers 429 `locked` with `Retry-After` until its 5 minute lock ends, even with the right password. Dry run (`?dryRun=true`) runs every check of the real call (the password with its lockout counted like a sign-in, yourself, the successor, the hold rules for the person and the successor, the last administrator) and answers the same status and code a refusal would; a valid one answers 200 `{"dryRun":true,"counts":{...}}` and changes and audits nothing as a removal (R150-01). The real call answers the same shape with what it erased or handed over. The counts are numbers only, never a name: `sessions`, `tokens`, `agentConversations`, `feedbackItems`, `personalStorage` (saved queries and settings), `privateDashboards` (erased), `sharedDashboardsHandedOver` (to the successor), `otherObjectsHandedOver`, `serviceIdentitiesRevoked`, `channelRecipientEntries`. Each module reports its own through `OnUserCount` next to its erasure hook.
- The hooks run before the user row is deleted. A failing hook leaves the person in place and the removal can be repeated.

### What each module does

| Hook | Erased or changed |
|---|---|
| `auth` | sessions, API tokens, OAuth codes, group memberships, role bindings, sign-in failures, the user row |
| `authz` | grants given to the person |
| `extkv` | the person's extension storage (every extension's `user` scope: saved queries, personal settings), migration snapshots and aliases. Objects the person owned in the access engine: one nobody else can reach is deleted with its data; one shared with anyone (a shared dashboard) is **handed to the successor**, the administrator who removed them (or the one named in `successor`), never left with a dangling owner. |
| `journey` | journeys and the pause flag |
| `workflow` | stored authority revoked, runs ended |
| `agent` | conversations: sessions, messages, approvals |
| `feedback` | their feedback items with screenshots, and their comments |
| `integrations` | open authorizations, their id in allowed-users lists |
| `center` | publisher profile name and contact (the publisher and its keys stay, because other workspaces verified signatures against them; the profile is suspended) |
| `svcid` | service identities they owned are **revoked**, not handed over: lending the use of an identity is the owner's alone, so nobody inherits it |
| `notify` | the person's id and the addresses the server knows for them (the sign-in name when it is an address) leave the allowlist of every channel of their workspace (users and approved external addresses; another workspace's channels are untouched). An approved channel stays approved (the change only narrows it). A channel that ends with nobody on it gets an audit row (`notify.channel.no_recipients`) and a notice to the administrators (`notify.channel_no_recipients`, channel name and link only). Queued messages addressed to exactly such an address (a whole address, case ignored, never a part of one: spat@corp.example is somebody else) are suppressed; a message with other recipients only loses that recipient and still goes to the rest; a finished one loses the address or its body now; the per address rate records are deleted. The queue row says only how many recipients were removed, never who. Only the recipient list of a message (`to`) is matched: an address that is only mentioned in the text of somebody else's message is not cleared, because the text is not parsed. Each changed channel gets an audit row (`notify.channel.recipient_erased`) with counts, never an address |
| `extsettings` | the person's own extension settings (user scope values) |
| `userprefs` | extension preferences |

### What stays, and why

Every column that can hold a person is listed in `cmd/nebula/erasure.go` as `hook:` or `kept:` with a reason. A kept column is one of:

- **attribution**: the opaque id (`u_` and 16 random hex digits, not derived from a name) of whoever made a change on an object that belongs to the workspace (who created a rule, who approved an identity). With the user row, name, contact, sessions and content gone the id names nobody. This is the pseudonym.
- **chain**: the platform audit log and the agent audit table are append-only and hash chained; rewriting a row would break the tamper evidence. They hold ids, kinds, digests and counts, never message text, names or contacts (audit rules, S-018). The audit log keeps the actor id of the removed person's past actions and the row of the removal.
- **ended**: the object is ended by a hook and keeps the id as the record of who owned it (a report whose source resolves as its owner fails closed; a scheduler job runs under its identity binding, which the svcid hook revoked).

Kept columns found by the wider name match (R149-01): `svcid.si_binding.approver` and `.binder`, `workflow.wf_delegations.approver` and `notify.nt_delivery.sender` are opaque ids of who acted (attribution, like `created_by`). `auth.tokens.replaced_by` is the id of the token that replaced this one after a rotation: a token id, not a person. `reports.rp_approval.address` is an external address an administrator typed and approved for one report until it expires.

Typed addresses cannot always be attributed: an external address somebody typed on a channel allowlist or a report approval is erased only when it equals an address the server holds for the removed person. A different private address of the same person that an administrator typed cannot be recognised; it stays until its expiry (at most the limit the channel allows) and administrators should remove it by hand. The same holds for addresses inside an audit row's object labels.

Limit worth knowing: audit rows can hold the label of an object as typed by the person who made it (a token label, a datasource name). Those are object names, not the person's data, but nobody should name objects after a person.

### Keeping it true

`TestUserDataIsClaimed` starts a real server, opens every module database and fails when a column that can hold a person (names such as `user_id`, `owner`, `actor`, `*_by`, `approver`, `binder`, `sender`, `recipients`, `replaced_by`, `address`, `username`, `contact`) is not listed in `userDataClaims`. A new table is therefore not mergeable until someone decided what removal does to it. `claimUserData` is the only way to register a hook, and refuses a name that is not in `erasureHooks`. Modules built before the identity module (the agent) register in `cmd/nebula/wire_zerasure.go`.

## Retention

| Data | Default | Setting |
|---|---|---|
| Journeys | 7 days (max 30) | `telemetry.journey.retention` |
| Assistant conversations (messages, approvals) | 30 days after the last activity | `agent.session_retention` (0 keeps them) |
| Alert history | 90 days (30 strict, 14 hardened) | alerting level controls |
| Extension migration snapshots | 30 days | `extensions.migration_snapshot_retention` |
| Audit log | not swept (append-only chain) | |

Conversations hold prompts and tool results (query rows, schema), so they are also deleted by their owner or a tenant administrator: `DELETE /v1/agent/sessions/{id}` (404 for anyone else). An hourly sweep deletes conversations whose newest message is older than the retention, with their approvals; a run that is in progress is never swept. The audit rows of a deleted conversation stay (they hold the session id, kinds and digests, no message text).
