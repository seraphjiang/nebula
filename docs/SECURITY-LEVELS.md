# Security levels: a one way door (design, X37.1)

Design only. Decision: `docs/adr/0005-security-levels-and-policy-engine.md`. Engine: `docs/POLICY-ENGINE.md`. Tests: `docs/TESTING-SECURITY.md`. The user asked for a site admin choice of how strict the security features are, as a one way door: start with everything allowed for everyone, then raise, never lower. Interpretation (assumption to confirm): `open` keeps today's behaviour and removes nothing; it does not give everybody admin rights.

## 1. Invariants at every level (the floor under `open`)

These are not levels; they hold always and are not configurable: authentication for every operation except `/healthz` and the shell assets, tenant isolation (the tenant comes only from the credential), the hash chained audit store, `/ext/` asset rules (S-001), fail closed when a check cannot run, secrets never in responses, schema loader deny all. A level adds restrictions on top; nothing in this page weakens an invariant.

## 2. The levels

| Level | Name | For | Idea |
|---|---|---|---|
| 0 | `open` | existing sites on upgrade, evaluation, dev | Today's behaviour. New engine runs in shadow (decisions computed and compared, never enforced). Nothing is newly restricted. |
| 1 | `standard` | default of a new production install | Deny by default and owner only, enforced. Sandbox for third party code. Signed or approved extensions. |
| 2 | `strict` | sites with sensitive data or many teams | No workspace wide write, step-up for admin operations, scan gate blocks medium, shorter staleness. |
| 3 | `hardened` | regulated or high risk sites | Pinned signers only, audit failure stops writes, four eyes for policy and level changes, external witness required, minimum exposure of debug surfaces. |

## 3. Controls and floors

A control has a direction; "more restrictive" is larger. The effective value is the more restrictive of the level floor and the configured value. A configured value looser than the floor is refused when set (API: `422 below_security_floor`, config file: ignored and alarmed, section 6). Config keys in `docs/CONFIG.md` regenerate to show floors.

| # | Control (config key) | open | standard | strict | hardened |
|---|---|---|---|---|---|
| C1 | Authorization mode (`authz.mode`) | `shadow`: legacy decides, engine compares and logs diffs | `enforce`: engine decides, deny by default, legacy paths removed | enforce, plus every read of audited types is logged | enforce, plus all allows are logged (sampled 1 in 1 for admin actions) |
| C2 | Default access of a new resource | per type as today (workspace readable where it is today) | owner only | owner only | owner only |
| C3 | Sharing with `everyone` as write (`sharing.everyone_write`, owner choice stays when allowed) | allowed | allowed (owner choice, user answer 2026-12-27) | forbidden unless the admin enables it per type | forbidden, not enableable per type |
| C4 | Third party extension runtime (`extensions.runtime`) | legacy compatibility mode allowed (X32.2 deadline) | sandbox frame required; legacy off | sandbox + bridge permission map + capability tokens only | same, and no `ui` shell realm contributions from third party |
| C5 | Extension provenance (`extensions.provenance`) | unsigned allowed with operator opt in | signed or admin approved with a visible banner | signed, signer pinned (X32.5) | signed, pinned, scan clean, conformance report in the signed manifest |
| C6 | Scan gate (`extensions.scan_gate`) | warn | block high | block high and medium, rescan on rule update | same, installed extensions disabled when a rescan finds high |
| C7 | Step-up (`security.step_up`) | none beyond today's password dialogs | the sensitive list of X32.3 | every admin write | every admin write and every grant change, bound to the operation digest |
| C8 | Public API description (`api.public_docs`) | may be on (default off in production) | forced off (credential required) | off | off, and `/llms.txt` removed |
| C9 | Audit failure (`audit.on_failure`) | warn | sensitive operations fail | all writes fail | all writes fail, and the external witness must be configured |
| C10 | Four eyes (`security.four_eyes`) | off | off, except a raise whose target is `strict` or `hardened` (keyed on the target level, R48-08) | for level raise and for `core.access` policy reset | for level raise, role and binding changes of admin roles, service identity binding |
| C11 | Decision cache staleness bound, multi node (`authz.cache_ttl` max) | 30 s | 10 s | 5 s | 2 s (single node is always exact) |
| C12 | Journeys (`telemetry.journey.mode` ceiling) | as ADR 0003 (off in production, local in dev) | off in production, tenant may only tighten | off unless the tenant admin and the privacy statement are set | off |
| C13 | AI model use (`ai.*`) | as ADR 0003, confirm once per session | same, plus payload class ceilings enforced | no third party provider without an egress statement per tenant | local or statement-covered providers only, confirm on every call |
| C14 | Service identities (amended 2026-12-28 by ADR 0009, owner decision; R73-03) | allowed, credential lifetime up to 1 year, `use` grant required | lifetime up to 90 days, `use` grant required, step-up on bind | up to 30 days, step-up on bind | up to 7 days, four eyes on bind |
| C15 | Access search and simulator (`access.search`) | admin and access-admin | same | exports need step-up | exports need four eyes, results capped |
| C16 | Test and debug surfaces (`NEBULA_TEST_MODE`, `ui.devtools`) | refused off loopback, and refused on any start unless the operator sets `server.dev_local_only` as positive proof (R49-03b, R54-07, R56-01; `nebula dev` and the harness set it), which logs a SECURITY alarm; dev tokens and the test login also refuse forwarded-header, non-loopback or foreign-Host requests (the `nebula dev` supervisor answers 403 to them) | removed from production builds' routes | removed | removed, and `window.nebula.diagnostics` off |
| C17 | API token lifetime ceiling | 1 year | 180 days | 90 days | 30 days |
| C18 | Policy decision log | denies only | denies and sampled allows (1 percent) | denies and 10 percent | denies and all admin allows |
| C19 | Scheduler minimum interval (`scheduler.min_interval_sec`; X35, SCHEDULER 11) | 30 s | 60 s | 300 s | 900 s |
| C20 | Jobs per tenant (`scheduler.max_jobs`) | 500 | 200 | 100 | 50 |
| C21 | Scheduler catch up (`scheduler.catch_up_window`, max runs) | 24 h, 10 | 1 h, 3 | 15 min, 1 | none (`skip` or `run_latest`) |
| C22 | Job pause time limit (`until`) | 30 d | 30 d | 7 d | 24 h |
| C23 | Silence and alert group pause time limit (`alerting.silence.max_hours`; X34, ALERTING 6) | 168 h | 168 h | 24 h | 4 h |
| C24 | Notification limits (`notify.rate.tenant_per_min`, third party channels, external recipients; X34, NOTIFICATIONS 11) | 240 per minute, third party with a host statement, external recipients approved for up to 90 d | 120 per minute, third party with a host statement, external recipients approved for up to 30 d | 60 per minute, third party only on operator allowlisted hosts, external recipients approved for up to 7 d | 30 per minute, third party only on operator allowlisted hosts, external recipients refused |
| C25 | Alert history retention (`alerting.history_days`; X34, ALERTING 5) | 90 d | 90 d | 30 d | 14 d |

Rules for adding a control: it needs a direction, a floor per level, a shadow evaluation (what would break), an entry in the impact report, and a test row (`docs/TESTING-SECURITY.md` section 4). A control cannot be added to a level retroactively in a way that breaks a running site: new controls appear first at the next major version with the floor at the lowest level where the site already conforms, and the release notes say so.

## 4. Per tenant levels (S-059)

The site level is the floor for every tenant. A tenant admin (with step-up) may raise the tenant's own level above the site floor and never below; the tenant level is stored and protected exactly like the site level (section 5, per tenant record). Controls that are about the host (C16, C4 runtime, C5 provenance of installed code, C9 audit storage) are site wide and cannot differ per tenant; the others can. The effective level of a request is `max(site, tenant)`.

## 5. The one way door: how it is enforced

### 5.1 Storage (three places, highest wins)

1. **The audit store** (`core/server/audit`, hash chained, insert only): every raise writes `security.level.raised` with the previous level, the new level, the actor, the approving second admin (if C10), the impact report hash and the observed-by-shadow summary.
2. **A sealed record** in the core database, table `security_level(scope, level, seq, audit_hash, mac)`: `scope` is `site` or a tenant id; `mac` is an HMAC over (scope, level, seq, audit_hash) with a site key that lives in the vault master key material. Triggers abort every `UPDATE` that lowers `level` or `seq` and every `DELETE` (the same technique as the audit table). A database edit that bypasses triggers breaks the MAC and the audit hash and is detected at start.
3. **An anchor file** `state/security-level.anchor` (also written by the same code, MAC'd), which is **not included in `nebula backup` or in any export**. It exists so that restoring a database from a backup does not restore an old level: on start the server compares and adopts the highest valid value.
4. **Optional external witness** (`security.witness`: a file path, a URL fetched through the guarded dialer, or an OTLP/log sink the operator trusts): the latest signed level statement is published at every change and the server reads it at start. Required at `hardened` (C9). It is the only protection against a whole disk rollback.

On start, `seclevel.Load()` reads all of them, verifies MACs and the audit chain tail, and sets `effective = max(valid values)`. If a value is invalid (bad MAC), it is ignored with an alarm and the others win; if none is valid the server **refuses to start** (a missing record for a site that ever had a level above `open` cannot be told from tampering). A site that never raised has no record and is `open`. A new install at `standard` writes at first start (R48-09): the audit event `security.level.initial` into the hash chain, the sealed record with a `site_born_at_level` field, and the anchor file. A data directory that has the first start audit event (or any `security.level.*` event) but no sealed record **refuses to start**, so deleting the record and the anchor of a fresh install does not turn it into an "old open site". Only a directory with no level audit events at all and an existing pre-X37 database is treated as an upgraded `open` site. Test: delete the record and anchor on a new `standard` install, start, expect refusal.

### 5.2 Every path to a lower level

| Path | Result |
|---|---|
| UI, `PUT /v1/security/level`, MCP, CLI `nebula security level` with a lower target | refused: `409 level_is_one_way`, audited as a denied attempt (actor, target), alarm event |
| Config file or `--security-level` flag lower than stored | **ignored**, critical alarm; the public `/healthz` says only `degraded` (R48-10: an anonymous probe must not learn that a lower level was attempted or what the real level is); the reason `security_level_config_ignored` appears only on the authenticated admin status endpoint and in the admin banner. The server does not refuse to start, because refusing makes a typo an outage and invites operators to remove the guard; the effective level stays at the stored one. A config value higher than stored is a raise request, handled as a raise (section 7) at start, needing the acknowledgement flag `--accept-impact <report-hash>` or it is ignored with a note |
| Environment variable (`NEBULA_SECURITY_LEVEL`) | same as config |
| `patchConfig` / config API of a single control below its floor | refused `422 below_security_floor` |
| Restore from a backup with a lower level | the restore tool restores data tables only; the level tables are never overwritten; effective level is the max of the running site and the backup. A backup restored into a new, empty state directory may adopt the backup's stamp **only** through the restore CLI on the host (`nebula restore`, run by an operator); no API, UI or MCP path adopts a stamp (R48-06) |
| Import or migration bundle | the stamp is **advisory data** (R48-06): a bundle is attacker controllable, so its stamp never changes the stored level. An import stamped above the site level is refused (`409 raise_site_first`, "raise the site first") or the importer proposes the raise through the normal raise flow of section 7 (impact report, step-up, four eyes, second admin as the target level needs); an import stamped at or below the site level proceeds. Imported settings below the floor are dropped with a report line. Test: an import with a higher stamp leaves the level tables unchanged, and no import path writes them |
| Direct database edit | trigger refuses; if triggers are bypassed the MAC and audit chain fail at start; anchor and witness still hold the higher level |
| Extension, job, agent or service identity | `core.security` actions are not grantable to them: `can` refuses any action on type `core.security` for a principal that is not a human site admin session with step-up; the agent tool surface has no tool for it |
| Deleting the anchor file | recreated from the database record; if the database record is lower than the audit chain says, adopt the audit chain |
| Rollback of the whole host (VM snapshot) | not detectable locally; the external witness detects it; documented residual risk |

### 5.3 Break glass: decision, none

There is **no in product way to lower the level**, no offline key, no flag. Justification: a downgrade procedure is the weakest link (it will be the path of the phished admin, the stressed on-call and the "temporary" exception), and the real emergency that tempts people, "the raise locked us out", does not need a downgrade, it needs a way in that obeys the level: a **recovery token** minted by the operator on the host (`nebula security recovery-token`), valid for one hour, which opens one admin session limited to `core.access` and `core.security` read and to repairing what the level blocked (re-enabling a conforming extension, fixing a binding). It is itself audited, requires host access, and does not touch the level. Rules (R48-07), because the token is a transferable bearer value (printed in a terminal, pasted in a ticket): it is **single use**; it is **bound to the minting operator's name** and to the source address that redeems it; only its hash appears in logs; minting and every action in the session are audit events and go to the external witness when one is configured. A recovery session **cannot create or elevate an admin** at `strict` or `hardened` unless it presents **two tokens minted by two different operators** and passes the step-up and four eyes that the level requires for the same action (C7, C10); at `open` and `standard` adding an admin is allowed with one token. Test: a recovery session with one token refuses admin creation at `hardened`.

There is no path to a lower level for a site that has reached a higher one, and no path to import data stamped with a higher level into a lower site: the bundle stamp is advisory (section 5.2), but an import stamped above the importing site is refused, so a rebuild at a lower level cannot take the old data with it (R49-06). If the product decision was wrong, the data must be recreated by hand or the new site raised to the old level first. Nothing here weakens the one way door; the old site's chain proves the history. That is the honest limit: the one way door protects against accidents, restores, API and tenant level attackers and compromised admin sessions; it cannot protect against someone who owns the host (nothing local can).

## 6. Config handling at start (precise)

`security.level` in config or env is read as a **minimum request**, never as the truth. Outcomes at start: equal to stored (nothing), greater (a raise request, section 7), lower (ignored, alarm `security.level.config_lower`, health degraded, shown as a red banner with the exact key and file), absent (nothing). The alarm is an audit event, an OTLP log, a metric (`nebula_security_level_config_ignored_total`) and an admin notification (X34 when it exists; the banner until then).

## 7. Raising a level

1. **Dry run** (`GET /v1/security/level/impact?to=strict`, `nebula security level impact --to strict`, also in the UI as a report): per control, the old and new floor and: (a) people and service identities who lose an operation (from replaying the last N days of audited requests through the next level's rules, in shadow data collected at the current level, plus a static analysis of roles), (b) extensions that would be blocked (`engines.securityLevel` lower than the target, runtime legacy, unsigned, scan result), (c) grants and sharing that would be refused later (everyone write), (d) clients that would fail (tokens with long lifetime, unauthenticated docs readers), (e) jobs and service identities that would be paused, (f) lockout check: at least two active admins exist who can pass the target's step-up and four eyes; the recovery token path is verified. The report is stored, hashed and shown with a plain language summary. The report is read only and makes no change.
2. **Shadow (observe) mode** (optional, recommended): `security.shadow_level = strict` evaluates the target level's rules for every request in log only mode for a chosen period; the report section (a) then comes from real traffic. Shadow mode never enforces and can be switched off (that is not a downgrade, nothing was raised).
3. **Raise**: `POST /v1/security/level/raise {to, report_hash, at?}`: needs admin step-up, the report hash must be current (the report expires after 24 hours or any policy change), four eyes keyed on the **target** level (R48-08: a raise to `strict` or `hardened` needs a second distinct site admin with step-up whatever the current level, so one admin session cannot jump `open` to `hardened`), a reason string. A raise moves **one step at a time** (`open` to `standard` to `strict` to `hardened`); a request that skips a level is refused `422 one_step_at_a_time`. The impact report lists the admins who can still sign in at the target level (name, auth method, step-up ready) and the lockout check fails when fewer than two can pass the target's step-up and four eyes. Test: a single admin raising `open` to `hardened` is refused, and so is `open` to `strict` without a second admin. It may be scheduled (`at`); a scheduled raise can be cancelled before it takes effect (that is not a downgrade). It bumps the site epoch (flushing every decision cache), writes the three records, disables the blocked extensions (`blocked:level`, data kept, owners and admins notified), pauses the affected jobs, and records the audit event. It is atomic: all of it or none.
4. **After the raise**: the level cannot go down. Things the raise blocked can be repaired (a new extension version that conforms, a changed binding), which re-enables them.
5. **Property** (tested, `docs/TESTING-SECURITY.md`): for any store state and any request, the decision at level L+1 is never more permissive than at L. The raise only removes.

## 8. The upgrade path "everything open, then restrict"

| Step | Level | What the admin does | What the platform does |
|---|---|---|---|
| 0 | `open` after upgrade | nothing; the Home card says "Security level: open. See what raising it would change" | shadow engine on, diffs to the decision log (a diff is a decision that the engine would take differently), migration of data into resources with the oracle test (`docs/AUTHORIZATION.md` section 14) |
| 1 | still `open` | reads the impact report for `standard`, fixes warnings (extensions needing updates, unsigned ones), may run shadow `standard` for a week | report and shadow summary |
| 2 | `standard` | raises with step-up | engine enforces, legacy paths off, extensions that cannot conform are blocked, docs need a credential |
| 3 | `strict` | same procedure | step-up everywhere, scan gate tighter, `everyone` write forbidden |
| 4 | `hardened` | same, plus two admins and the external witness | pinned signers, audit fail stops writes |

New production install: starts at `standard`; `--security-level open` is accepted only with `--i-understand-open-is-insecure` and puts a permanent banner; dev and test builds run `open`.

## 9. Extensions and levels

- Manifest: `engines.securityLevel: "open" | "standard" | "strict" | "hardened"` is the highest level the extension was built and tested to (it conforms to every lower one). Missing means `open`. It requires `contributes.resources` for any stored data (from `standard`), declared permissions, `engines.runtime` of the sandbox generation (from `standard`), and passing `conformAccess` (`docs/POLICY-ENGINE.md` section 9).
- Platform: `site level > extension level` makes the extension `blocked:level` (not loaded, not installable, data retained, visible in the extensions admin and in the impact report with the reason "built for open; this site is strict. Ask the publisher for a version that supports strict"). Installing or updating checks the same. First party extensions must declare `hardened` by the end of X37 phase P3 or they are blocked on sites at that level; this is the re-implementation list.
- The claim is a filter, not trust (S-053): enforcement (sandbox, permission map, resource checks, floors) is done by core for all extensions at the site level, so a lying manifest cannot exceed what core allows. At `hardened`, the signed manifest must carry the conformance report hash produced by the kit run in admission (`nebula ext scan` plus `conformAccess`), checked again when installed.

## 10. API, CLI, UI (design)

`GET /v1/security/level` (any admin: level, controls with floors and effective values, pending scheduled raise, alarms), `GET /v1/security/level/impact?to=`, `POST /v1/security/level/raise`, `POST /v1/security/level/raise/{id}/approve` (four eyes), `DELETE /v1/security/level/raise/{id}` (cancel a scheduled one), `GET /v1/security/level/history`. No write operation lowers anything; the spec has no such operation and a contract test asserts it. CLI: `nebula security level [show|impact|raise|history]`, `nebula security recovery-token`. UI: a "Security" page in the admin (a card per level, the control table with current floor, the impact report as a plain language list, the raise dialog with the hash check, the history, banners). All are `core.security` operations (`adminAccess: audited`, never delegable to agents or services).

## 11. Cost and honesty

Complexity 3 of 5, value 4 of 5 (`docs/EVALUATION-X33-X36.md`). The cost is mostly discipline: every control needs a floor, a shadow check and a test. Residual risks: host root and whole disk rollback (witness mitigates), the level being too coarse for a particular site (they can set controls above the floor), and operators who stay at `open` forever (the Home card and a quarterly audit event nag; the platform does not force a raise).
