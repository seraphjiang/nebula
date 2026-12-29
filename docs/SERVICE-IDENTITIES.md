# Service identities (design, X35.1, built in X35.3)

Design only. ADR: `docs/adr/0009-scheduler-and-service-identities.md`. Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7f. Level row: SECURITY-LEVELS C14. Existing pieces this reuses: `core/server/workflow` (creator delegations, `Options.StepUp`, `Options.Principals`, `Options.Identities`, `ServiceIdentities` interface), `core/server/auth` (users, tokens, `KnownScopes`, `mint`, `CurrentPrincipal`), `core/server/authz` (types, grants, `Can`, epoch), `tenant.Principal` and `AuthMethod`.

## 1. What it is, and what it is not

A **service identity** is an account for unattended work (a scheduled report, an alert evaluation, a workflow run, a CI job). It is not a person, has no password, cannot sign in, cannot approve anything and owns nothing. It has a small, explicit set of rights, an accountable human owner, an expiry and a review date. The point is that a job never borrows a person's login (and so never keeps working after that person is gone) and never gets ambient authority.

Not an identity: a user, a group, a role, an API token of a person (those exist, are for people and keep working as today), an extension bound token (X32.2).

## 2. Model

Resource type `core.serviceidentity` (owned, tenant scoped, new `use` action, see 4):

```
ServiceIdentity {
  id "si_" + 26 base32, tenant, name (unique per tenant, reserved prefixes refused), purpose (required text)
  owner         person or group lead, required, accountable for review; must still be an active person
  scopes        subset of the service scope set (below), may be empty
  datasources   explicit ids; "*" only at open and standard, refused at strict and hardened
  resources     optional direct grants through the engine like any principal ("svc:si_..." subject), read only types by default
  state         active | disabled | revoked | expired        (revoked is final; disabled is reversible)
  expiresAt     <= C14 ceiling of the level at creation, renewal is a new approval
  lastReviewedAt, reviewDueAt (= half the lifetime, at most 90 days)
  credentialMode  none | issued        (default none)
  credentialVersion int            (the previous version's validity is `previousValidUntil` on its credential row)
  createdBy, approvedBy (four eyes at hardened), createdAt, version
}
```

**Service scope set** (a new list beside `KnownScopes`): `read`, `query`, `write` (refused unless the identity's purpose kind is listed as needing it), `run`. Never: `admin`, `agent`, `approve:auto`, `access:admin`, `alerts:read`, `alerts:write`, `alerts:silence`, `alerts:admin`, `notify:send`, `mcp:call`, and no role named `admin`. It may not hold `use` or write on `core.serviceidentity`, `core.access`, `core.job` approval, tokens, sessions or delegations (no chain of delegation: an identity cannot create, widen or bind identities). A doc test lists the forbidden set from the spec so a new scope has to be classified.

**"No data sources" is an explicit empty set (R72-08, S-098).** `tenant.Principal.Datasources` means unrestricted when `nil` and everything when `["*"]`; an empty intersection that comes back as a nil slice would turn "no data sources" into "every data source". Rules: the run principal **never carries a nil `Datasources`**; the intersection function returns a non nil empty slice (`[]string{}`) for an empty result, and the minting code asserts `Datasources != nil` and refuses to mint otherwise; the identity record stores the list as an explicit array (null is rejected at the API and in the migration); the code path that builds the principal for a service uses a typed set (`DatasourceSet`) that cannot be nil and converts to the slice only at the one place that builds the `Principal`. Tests (SID-1): a property test over the intersection with empty, nil and `*` inputs (the result is never nil and never wider than any input); an identity with no data sources cannot query any datasource through the API, a workflow step or a report; the same for the credential path (section 3).

**Narrow principal.** The principal minted for a run: `AuthMethod: service` (new constant `tenant.AuthService`, treated as automated like `AuthExtBound`: step-up and approval rules count it as non person), `UserID: "svc:<id>"`, `Roles: []`, `Groups: []`, `Scopes` and `Datasources` as computed in section 5, `TokenID` the run id. `Principal.Groups` stays empty (a token acts on its own scopes, not an owner's groups, as the existing comment says). Anything that asks "is this a person" uses `AuthMethod`, never `Roles`.

## 3. Credentials: encoded permissions, checked live

Most identities need no credential: the control plane mints a per run principal (`ServiceIdentities.Principal(ctx, tenant, id, scopes)`), valid for the run's timeout plus grace, bound to the run id and never usable elsewhere. `credentialMode: issued` is for external callers (a CI job calling the API) and is the exception that needs more approval.

Issued credential (shown once, `x-nebula-secret-response`, never through MCP or the agent, never in an idempotency cache or log). **One scheme (R72-09, S-099): a random secret with a stored hash**, so a credential is revocable on its own and a leaked vault or database yields hashes, not the means to forge credentials:

```
nbsi_<kid>.<claims>.<secret>
kid     = "sc_" + 12 base32 random (names the credential row; not the identity)
claims  = base64url(JSON{ v, tid, sid, ver, scp[], ds[], iat, exp })     informative and narrowing only
secret  = 256 bit random, base64url
stored  = SHA-256("nbsi" | kid | claims | secret)  + the claims, never the secret
```

There is no MAC key in this scheme; the claims are bound to the secret through the stored hash, so editing the claims (to widen them) fails the hash check. The claims are for the person and the proxy reading a log line; they are not secret, and **nothing about a failed attempt is charged to the identity named in them** (section 8).
- The claims carry the permissions so a reviewer, a log line (the claims are not secret, the whole string is) and a proxy can see what it is for. The **record decides**: on every use the server loads the credential row by `kid` (an unknown `kid` costs one indexed read and is answered like a bad secret), compares the stored hash in constant time, loads the identity record, requires `state=active`, `ver` equal to the current or the previous version inside `previousValidUntil`, not expired, and uses `scp ∩ record.scopes`, `ds ∩ record.datasources`. Claims can only narrow. A widened record does not widen an old credential; a narrowed record narrows it at once; revoke is effective on the next request (and bumps the authz epoch so cached decisions drop).
- Stored: the hash and the claims in the credential row (encrypted at rest in the vault envelope of the tenant); the secret itself never again.
- Bound to the tenant: **the tenant comes from the credential row found by `kid`** (R73-05), so the `kid` index is global and `kid` is unique across tenants (`sc_` plus 12 random base32 characters, a unique constraint, re-drawn on collision); `tid` in the claims is only a consistency check (a mismatch with the row is refused and counted as a failure), never the source of the tenant, accepted only on API routes whose spec flag allows service credentials (`x-nebula-service: true`, default false: new operations are closed to services until someone opens them). Refused on: all `/auth/*` and session only operations, token and delegation creation, access and identity administration, the agent panel, the extension bridge and the sandbox (`ExtID` must be empty and a service credential presented to the bridge is an incident row), the SSE shell channel, and `/mcp` write tools.
- **Lifetime ceilings (C14)**: open 1 year, standard 90 days, strict 30 days, hardened 7 days (credential version lifetime, and the identity `expiresAt` follows the same ceiling; a doc test reads the C14 row, as for delegations R55-01). The level can only shorten: a level raise caps existing `expiresAt` and credential expiry to the new ceiling at once (the sweeper), listed in the impact report.
- **Rotation**: create version n+1 (step-up, audited); n stays valid until `previousValidUntil` (a field of the **credential row of version n**, set when n+1 is created, not of the identity; the identity keeps only `credentialVersion`; default 24 h, at most 24 h; zero at `hardened` unless the operator chooses overlap with four eyes); the new secret is shown once; `rotate` is also the emergency path: `rotate --now` sets previous validity to zero. Rotation never changes scopes (a scope change is an edit with its own approval).
- **Use tracking**: `lastUsedAt`, `lastUsedFrom` (ip bucket, user agent class) and a 30 day count per version, shown in the UI; an unused issued credential for 30 days raises a review prompt.
- **Allowed source (optional)**: CIDR list on the identity; refused requests are audited; default empty at open, recommended at strict.

## 4. Authorization: who may do what with an identity

New engine action `use` on type `core.serviceidentity` (added to the X36.3a action set beside `execute`; not implied by `write` or `admin`: the same R55-02 rule as for `run`). Matrix of rights:

| Operation | Needs | Extra at standard / strict | Extra at hardened |
|---|---|---|---|
| list, get (metadata) | `read` on the identity (owner, admins with `access:admin`, holders of `use`) | | |
| create | `access:admin` | step-up | step-up plus four eyes |
| edit scopes or datasources, widen anything | `write` on the identity and the `access:admin` permission, and every new scope must be one the editor holds themselves | step-up | four eyes |
| narrow, disable | `write` on the identity | none (safe direction, also by an agent with approval) | none |
| rotate, issue credential | `write` | step-up | four eyes |
| revoke | `write` | none | none |
| grant or revoke `use` to a person, group or role | `admin` on the identity (owner or `access:admin`) | step-up | four eyes |
| bind to a job or workflow, rebind, widen the binding | holds `use` on the identity (live) and `write` on the job or workflow | step-up at standard and strict | four eyes (a second `access:admin` who is not the binder) |

Why step-up at `standard` too although C14 says "`use` grant required" there: a binding is the moment a person lends authority to unattended code, and the workflow decision 5 (WORKFLOWS 15, user answered by default) already says step-up at `standard` and `strict`, four eyes at `hardened`. The C14 row should be amended to match (a decision, section 12 of the ADR); the stricter value is the default of this design.

Until step-up exists (X32.3, `Options.StepUp`), operations marked "step-up" are refused at `standard` and above (fail closed, as creator delegations today), and work at `open` with the password dialog. Four eyes before X37.4: `hardened` refuses with 501, as delegations do.

## 5. Effective scope of a run (the confused deputy rule)

```
effective = identity.scopes  ∩  kind.needs.scopes  ∩  job.ceiling  ∩  (the author's live rights: every kind, contentCap = author by default; SCHEDULER 6, R72-05)
datasources = the same intersection on the datasource lists
resources   = engine decisions as svc:<id> (direct grants only) AND the binder's ceiling AND the kind's declared resource needs
```

- `job.ceiling` is recorded at approval: the intersection of what the binder may delegate (the binder's own rights at that moment, `Principals.Resolve`) with the kind's needs and the identity's scope. Later growth of the identity or the binder does not widen the job; shrinkage of the identity narrows it at once (it is live). **The binder is re-resolved live at every trigger and the ceiling must be a subset of the binder's current rights** (R72-11, S-101; section 6 wins over any older reading): a binder who is demoted, loses a datasource or loses the `use` grant makes the next run `denied` and the job `pending_review`; the ceiling still never grows by itself. Test SCH-S3: the binder loses `query` on datasource X, the next run is denied.
- A viewer cannot schedule an admin scoped query: the binder's rights cap the ceiling, so an identity with `query` on a datasource the binder cannot query gives a ceiling without it (the bind form shows what was cut and why).
- A run can never mint or widen a credential, bind another identity, or call `workflow.call` into a workflow whose binding it does not hold (WORKFLOWS 4.2 item 4).
- Every call a run makes is authorized live by the engine as the run principal. The long lived credential never reaches a worker (WORKFLOWS 4.2).

## 6. Binding and re-authorization

The approval record (shared shape with the workflow creator delegation; the code should share one implementation, `core/server/delegation`, extracted in X35.3 so the two cannot drift): tenant, subject (job id or workflow id), identity id, binder, approver (four eyes), ceiling, hash, `approvedAt`, `expiresAt`, `lastReviewedAt`.

- **Hash** covers kind, parameters, schedules, identity, recipients and delivery settings, **the content hash of the data source the job executes** (for a report: the saved query version or every panel query of a dashboard, REPORTING 2; for `workflow.run`: the workflow definition hash and pinned children) and for workflows all steps and pinned children (WORKFLOWS 4.2a). A source that is only named as "latest" is not allowed to run unapproved: it resolves to the current content hash and the job goes to `pending_review` until a person re-approves that hash (R72-06, S-096). Name, description and owner notes are outside it. Any change to a covered field sets `pending_review` until re-approved; the stored versions each carry their hash and a run uses the hash of the exact version it runs (R64-01).
- **Review**: `lastReviewedAt` must be within half the lifetime (at most 90 days); an overdue review pauses new runs with a plain message and a one click "Review" for the owner (a review is an approval: step-up, four eyes at hardened). Approvals expire with the identity.
- **Pause pending review** (checked live at every trigger, not by a sweeper only, R72-11) when: creator or binder removed, disabled, demoted so that the ceiling is no longer a subset of their current rights, lost `use`; credentials reset or sessions revoked for the binder (the delegation rule); identity disabled, revoked or expired; hash mismatch; kind missing; owner gone (jobs with a gone owner go to the admin queue "orphaned jobs", like orphaned resources X36.5b).
- Revocation cancels running runs within the heartbeat interval and bumps the epoch.

## 7. Never a human session

Enforced in code and tests, each as a negative test that fails if removed:
1. No password, no OIDC mapping, no `/auth/login` for `svc:` subjects; usernames starting `svc:` or equal to an identity name are reserved at user creation (the reserved names check of R58).
2. A service credential cannot create or refresh a session, an OAuth grant or a personal token; cannot reach the shell, the cookie routes, the agent panel or SSE.
3. No impersonation either way: no "login as the identity", no "run as the person" through an identity; a person starting a service bound job does not become the identity and the identity's runs show `startedBy`.
4. A service principal is refused as approver, as step-up satisfier, as `four eyes` second party and as owner of a resource.
5. The admin UI never displays an identity as a user and the access matrix lists it in its own section.

## 8. Limits

Per tenant: identities (default 50, level ceilings), issued credentials per identity (2 live versions), runs per hour per identity (default 600, of which half is reserved for scheduled runs so manual runs cannot exhaust it, R73-02), concurrent runs per identity (5). **Failed credential attempts (R72-09, S-099)** are limited **by source address and by `kid`, never by the identity named in the claims** (the claims are visible in logs and are not proof of anything): a source address with 20 failures in 10 minutes is refused for 10 minutes (the same pre authentication limit, address resolution and IPv6 /64 grouping as the trigger endpoint, SCHEDULER 5: the address comes from the trusted proxy resolution, never a raw forwarded header, and valid requests are never counted), and a `kid` with 100 failures in 10 minutes from many addresses raises an alarm and adds a delay **to the failing requests only, never to a request whose secret verifies** (otherwise an anonymous flood with the real `kid` would slow the real CI, the starvation of S-093 one level down), and it is never locked by anonymous input. A credential is `locked` only by an admin, by the allowed source rule, or after a **correct secret** is refused by the record check (disabled, revoked, expired, wrong source: that is the case the live check exists for, and it is audited). Test SID-2: 20 bad secret requests with the real `kid` and claims do not lock the identity or slow its valid use from another address; run principals never depend on the credential secret. Per identity budgets feed the X41.8 budgets. Disabling by quota is never silent: Home shows it.

## 9. Audit

Rows: `serviceidentity.create|update|disable|enable|revoke|expire|review`, `serviceidentity.use.grant|revoke`, `serviceidentity.credential.issue|rotate|revoke|locked`, `serviceidentity.bind|binding.review|unbind|binding.pending_review|bind.denied`, `serviceidentity.auth.fail` (rate limited, no secret, only the kid), `serviceidentity.auth.refused_route`. Each carries actor, approver, before and after (scopes, datasources, expiry), the level at the time and the correlation id. A run row names identity, binder, approver and trigger source, never the credential. The audit store is the existing insert only hash chain; at `strict` and above audit failure fails the operation (C9).

## 10. Admin UI (extension `nebula.access`, tab "Service identities", X35.3e)

- **List**: name, purpose, owner, state chip, scopes (plain words: "reads dashboards and runs queries on 2 data sources"), expires in, last review, bound jobs count, last used. Filters: expiring soon, unused, review due, no owner. Empty state explains in one sentence and offers "Create service identity".
- **Create (stepper, 4 steps)**: purpose and owner; what it may do (presets: "Run reports", "Evaluate alerts", "Run workflows", "Custom" with the narrow scope picker; datasources picked by name, never "all" unless the level allows and a warning shows); expiry (default the level ceiling, shown as a date); review and confirm (step-up dialog). Plain language warnings beside fields (no jargon: "This account can read data on Prometheus (prod). It cannot sign in.").
- **Detail**: what it can do now (simulator, X36.4c), who may use it (`use` holders with add and remove), what is bound (jobs, workflows, reports with state), credentials (versions, issue, rotate, revoke, last used, "shown once" dialog with copy and a warning that it is not retrievable), history (audit tab), danger zone (disable, revoke).
- **Matrix integration**: the "who can do what" matrix shows identities in a separate section; the bind dialog in Jobs and Workflows shows "will run with: reads X, queries Y; cut because you cannot delegate Z".
- A11y and size budgets as the other Access tabs; the first run checklist adds "Create your first service identity" only when jobs exist.

## 11. Agent tools

Read tools (`list_service_identities`, `get_service_identity`: metadata only, no credential fields, no hashes). Write tools (`disable_service_identity`, `revoke_service_identity`; and two that **only propose** (R72-15, S-104): `create_service_identity` (with `credentialMode: none` only) and `bind_job`, which leave the identity `pending_approval` or the job `pending_review` until a person approves in the session with step-up (four eyes at `hardened`); an agent can never approve a binding, as section 4 says): write class, approval prompt every time, R43-03 taint rule, never available in a tainted run without provenance approval; **not offered to agents at all**: issue or rotate credential, widen scopes, grant `use`, approve a binding, change trigger keys (these return secrets or widen authority: session only, with step-up). The MCP surface and the spec flag `x-nebula-mcp` encode this; a contract test fails when a secret returning or widening operation is MCP exposed (the same CI check as S-031/X36.2b).

## 12. Interfaces for the workflow engine

Keep `ServiceIdentities.Principal(ctx, tenant, id, scopes)` and add: `State(ctx, tenant, id) (State, error)` (active, disabled, revoked, expired, with `credentialVersion`), so the workflow service can pause before minting. `Principal` itself performs the live checks of section 5 and returns `ErrDenied{reason}` that maps to the run state `denied`. The `Options.StepUp` and `Level` hooks are the same ones the delegations use; wiring them (X32.3, X37.2) lights up both.

## 13. Test plan (SID-*)

- SID-1 effective scope table (and the empty set rules of section 2: the intersection is never nil, the empty identity queries nothing): identity, kind, ceiling, author intersections; property: effective is a subset of each input; a viewer binder never yields `query` on a datasource it cannot query.
- SID-2 credential (scheme of section 3): secret tamper, claim widening (edit the claims, keep the secret: the hash check fails), 20 bad secret requests with the real `kid` do not lock the identity, a valid request interleaved with a flood on the same `kid` is neither slowed nor refused, IPv6 rotation inside a /64 does not evade the address limit, `kid` is unique across tenants and a `tid` mismatch is refused, claims wider than record (narrowed to record), old version after grace, revoked, expired, locked, wrong tenant key, replay across tenants, secret never in any response except the creation one, not in idempotency cache, not in audit, not in logs (canary sweep).
- SID-3 refusals: every session only route, the bridge, MCP write tools, `/auth/*`, token minting, identity admin, with a service credential and with a run principal; table driven from the spec (`x-nebula-service` absent means refused; a new operation without the flag is closed).
- SID-4 binding: without `use`, with `use` but no step-up (standard, strict), without four eyes (hardened, same person is not a second party, an identity is not a second party), widening after bind, hash change, older version, binder demoted, binder removed, identity revoked mid run.
- SID-5 lifetimes: ceilings by level from the C14 row (doc test), level raise caps existing, expiry sweeper, review overdue.
- SID-6 never a human: the seven negatives of section 7; reserved names.
- SID-7 permission matrix additions (X38): operations by role and scope, other tenant, and service credential.
- SID-8 chaos: key rotation during a long run (run principal unaffected, next mint uses the new version), vault unavailable (mint refused, nothing falls back), clock skew at expiry (grace of 60 s never extends beyond expiry), epoch bump storm.

## 14. Migration and compatibility

Nothing exists today; no migration. `KnownScopes` gains no member visible to roles; the service scope set is separate so a role editor cannot hand `run` plus `admin` to a service. Existing personal API tokens are untouched and remain for people (and are still the way a person's CI works until they move it to an identity; the docs recommend identity, the UI offers "convert this token's use" later).

## 15. Built in X35.3a and X35.3b: decisions the code took

Package `core/server/svcid`; wiring `cmd/nebula/wire_svcid.go`; tests `core/server/svcid`, `core/server/spec/service_test.go`, `core/server/httpapi/service_route_test.go`, `cmd/nebula/svcid_e2e_test.go`.

- **`use`** is the second type specific engine action beside `execute`, with the same rules (separate level `use`, never implied, never for everyone, none on workspace objects). Its credential ceiling: a signed-in session, or a token with the admin scope. Tenant administrators read and govern identities but hold no `use` (they cannot hand it on either: the engine requires the granter to hold it).
- **Service principals in the engine.** `authz.FromTenant` maps `AuthService` to `KindService`, which `valid()` refuses: a service principal gets no object decision at all (fail closed) until direct `svc:` grants are designed. A service credential can therefore only do what a scope check alone decides, on the operations marked `x-nebula-service`.
- **Purpose kinds** (`report`, `alert`, `workflow`, `ci`, `other`) decide who may hold `write`: only `workflow` and `ci`.
- **Names** are lower case, 3 to 40 characters, no reserved prefix (`svc`, `system`, `nebula`, `admin`, ...), and not the name of a person (hook). Usernames starting with `svc:` are refused at user creation.
- **Create** checks that the creator holds every scope and data source they give (the confused deputy rule, applied at the first step). Enabling a disabled identity and dropping the allowed source list count as widening.
- **Levels.** `serviceidentity.level` is an interim key (default `standard`, ratcheted stricter only) until X37.2; the scheduler reads it too (dev and test servers are `open`), so a job approval agrees with the group approval and the identity (X25.p16-1). Step-up and four eyes fail closed above `open`, so on a default install nothing can be created yet; this is the design's fail closed rule, not a bug.
- **Credential claims** are stored in the clear in the credential row (they are in every presented string anyway); the vault envelope named in section 3 is not used yet because the row holds no secret (only the hash).
- **Source address** resolution is `svcid.SourceResolver` (config `serviceidentity.trusted_proxies`); the trigger endpoint (X35.2b) should reuse it.
- **Locked** is set only by the allowed source rule after a correct secret; an admin lock action and unlock (rotate is the way out today) come with X35.3d.
- **Not built here:** binding and the shared delegation record (X35.3c), MCP and CLI (X35.3d), UI (X35.3e), the level raise cap sweeper (X35.3f), per identity run budgets.

**Pass 75 (R75-01 to R75-04).** (1) The SDK host (`packages/sdk/src/host.ts`, `isAccessAdminWrite`) refuses every write to `/v1/service-identities` and the credential list `GET /v1/service-identities/{id}/credentials`, and every write to `/v1/scheduler/trigger-keys`, unless the extension holds `access:admin`; `packages/sdk/test/host.test.mjs` derives the set from `x-nebula-session-only` and `x-nebula-secret-response` in the spec, so a new operation cannot be missed. (2) One shared username check (`auth.usernameAllowed`) serves `CreateUser`, OIDC and proxy just in time users: not `svc:...` and not the name of a service identity (`svcid.NameTaken`, revoked ones included, hooked with `SetReservedUsername`); the JIT paths fall back to the hashed name. (3) A source address blocked by the failure limit refuses a valid credential too (a shared egress address is the cost of a cheap pre authentication limit); the exception is an identity with an allowed source list that contains the address: a correct secret from inside the list is served during the block. A blocked address is no longer counted or delayed. (4) Use tracking writes at most once a minute per credential (the count is carried in memory and flushed on close), and at most 64 failing requests wait in the flood delay at once.

## 16. Built in X35.3c: binding and the workflow wiring

Code `core/server/svcid/binding.go` (tests `binding_test.go`, SID-1, SID-4, SID-5), `core/server/workflow` (`IdentityRequest`, `identityPrincipal`), `cmd/nebula/wire_svcid.go` (`svcidWorkflows`, `SubjectWrite`). There is no HTTP, MCP or CLI surface yet: that is X35.3d, so nothing but code binds today.

- **Record.** One binding per subject (`workflow` or `job`, table `si_binding`, key tenant, kind, id): identity, binder, approver (the second person at hardened), ceiling (scopes and a typed data source set), the subject owner's content hash, state (`active`, `pending_review`, `revoked`), the level, `approvedAt`, `expiresAt` (level lifetime, never past the identity's own expiry) and `lastReviewedAt`. The hash is computed by the subject's owner (the workflow service passes `BindingHash` of the exact version with pinned children) and only compared here.
- **Bind** needs a person in a session, `use` on the identity (live engine decision), `write` on the subject (`Options.SubjectWrite`; nil refuses with 503) and the approval of the level: nothing at `open`, step-up at `standard` and `strict` (`Options.StepUp`; nil refuses: fail closed until X32.3), four eyes at `hardened` (`Options.SecondApprover`, nil answers 501 until X37.4; the second person must be another administrator, not an identity, and is resolved live). The ceiling is identity scopes, intersected with what the kind needs, intersected with what the binder holds now, and data sources the same way; the cut scopes are returned so the form can show what was cut. A rebind is the only way to widen. Review re-approves an unchanged hash and recomputes the ceiling with the reviewer's rights, never wider. Unbind only removes authority (no step-up).
- **Mint (`Service.Principal`)** is a control plane call with no credential. At every mint, not only at start, it checks: binding exists and is `active` for this identity; the hash equals the hash of what runs now; not expired; not past the review date (half the level lifetime, at most 90 days); the binder and the approver still exist (`Principals.Resolve`); the ceiling is still a subset of the binder's rights; the binder still holds `use`; then `Mint` checks the identity record (disabled, revoked, expired). A failure that proves the authority gone moves the binding to `pending_review` once (audited as the system); every later mint answers `binding_pending_review` until a person reviews or binds again. Missing hooks (`Principals`, engine) deny with `unavailable` and change nothing.
- **Workflow.** `workflow.Options.Identities` is now `Principal(ctx, IdentityRequest)` (tenant, workflow, identity, run id, scopes, binding hash). The service asks at the start and before every step, so a run is denied at the next step when the binder is demoted or the identity revoked. `Options.Principals` was already wired. `cmd/nebula` sets `Identities` from `currentSvcid`.
- **Not built here:** scheduled jobs asking the same `Principal` (the scheduler keeps its own approval record and still answers 501 for kinds that need an identity: a hook in `ApproveJob` and `admit` belongs with the scheduler owner and X35.3d), the HTTP, MCP and CLI surface, agent tools that propose a binding, level change sweeps.

## 17. Built in X35.3d: routes, MCP, CLI, scheduler hook, and the pass 80 fixes

- **Routes** (`api/openapi.yaml`, handlers in `core/server/svcid/api.go`): `GET|PUT|DELETE /v1/service-identity-bindings/{kind}/{subject}` and `POST .../review` (kind is `workflow` or `job`); `POST /v1/service-identities/{id}/disable` and `/revoke`. Bind, review and unbind are session only and admin-closed to services (the prefix is in `spec.serviceClosedPrefixes`). The server computes the content hash of the subject through `Options.SubjectHash` (workflow: `CurrentBindingHash`; job: `scheduler.BindingHash`); `expectHash` is required to bind (400 `hash_required` without it, like the delegation routes: the person must have seen what they bind; a `dryRun` preview returns it as `hash`), is only an expectation, and a different value is a 409 (R81-01). Without `SubjectHash` the routes answer 503. `dryRun` on bind returns the ceiling and the cut scopes and stores nothing.
- **MCP** (spec flags, contract check "X35.3"): read tools `listServiceIdentities`, `getServiceIdentity`, `getServiceIdentityBinding`; write tools `disableServiceIdentity` and `revokeServiceIdentity`, both `requiresApproval`. They are done by a person's session or a token with `write` (`Service.Retire`), never a service principal; enabling again needs a session. Creating, widening, binding, reviewing, issuing and rotating are not tools. The propose-only agent tools of section 11 (`create_service_identity`, `bind_job`) need a `pending_approval` state that does not exist yet and are not built.
- **SDK guard**: `isAccessAdminWrite` also covers every write under `/v1/service-identity-bindings`; the spec derived tests in `packages/sdk/test/host.test.mjs` cover the session only operations.
- **CLI** `nebula identity list|show|binding|disable|revoke --yes` (`cmd/nebula/identity.go`) uses `NEBULA_TOKEN` and can only look and stop; everything that needs step-up is the Access page.
- **Scheduler**: `scheduler.Options.Identities` (`JobIdentities`). A job of an identity kind (report, alert, export) is approved only when `Bound` shows an active binding for this identity and exactly this version of the job (409 `binding_required` otherwise; the ceiling is the binding's), and every run mints the principal from the binding before the executor sees it; a refusal denies the run and moves the job to `pending_review` (`unavailable` does not). Without the module such jobs still answer 501 at approval.
- **R80-01**: a binding approved at a weaker level than the current one is `pending_review` with reason `level_raised` at the next mint; validity is also capped by `ApprovedAt + LevelLifetime[current]` and the review period of the current level. The identity's own expiry gets the same cap (from its last review) in `effectiveState` until the level raise sweeper X35.3f exists. Review at the new level records it and cannot revive a binding older than the new lifetime (bind again).
- **R80-02**: `Review` takes the subject's current hash from its owner; a reviewer-supplied hash that differs is a 409, so the audit row says what was reviewed.

## 18. Built in X35.3f and X35.3e

- **Level raise sweeper (X35.3f)** (`core/server/svcid/raise.go`, tests `raise_test.go`): `SweepLevel` runs at start and every minute with the expiry sweep. For every workspace it applies the current level to what was approved under a weaker one: identities (active and disabled) get `LastReviewedAt + LevelLifetime[level]` as the latest end (audit `serviceidentity.level_cap`, and `serviceidentity.expire` when that date has passed); live credentials are shortened to `created + lifetime` (`serviceidentity.credential.level_cap`); active bindings approved at a weaker level, past the lifetime or past the review period go to `pending_review` with the reason (`level_raised`, `expired`, `review_overdue`; audit `serviceidentity.binding.pending_review`). `bindingStop` is the one rule, used by mints and by the sweeper. The sweeper only shortens or stops: it issues no credential, widens nothing and lengthens no date, so lowering the level changes nothing. `LevelImpact(ctx, tenant, level)` lists what a raise would do without changing anything (for the impact report of the level change screen, X37). The C14 lifetime row is still read by the doc test in `scopes_test.go`.
- **Admin UI (X35.3e)** (`extensions/access/web/src/identities.tsx`, `model.ts`, `store.ts`): a fourth tab "Service identities" at `/access/identities` with the list, a three step form (name, purpose and reason; scopes by purpose and data sources; review), a side panel (what it can do, data sources, where it is used through a binding lookup, disable, enable, revoke for good, credential issue or rotate with a secret dialog that shows it once and keeps it nowhere), plain language for the refusals of this part (`svcPlainError`), a Help section and keywords. Writes are a dry run first. A server without service identities leaves the other tabs working. Binding stays on the workflow or job page. Not built: the guided tour (it needs the recorder and a video entry, X30) and a browser test of the new tab (`tests/ui/access.spec.mjs` was not extended or run).
- **R81-01**: see section 17; `TestBindRequiresTheHashTheOwnerShowed` and the end to end test cover it.

