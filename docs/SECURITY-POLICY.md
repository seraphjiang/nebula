# Security policy: severity, fix deadlines, revocation, advisories (X29.5)

Security is the top priority of Nebula (`docs/REQUIREMENTS.md`, "Security first"). This page is the rule set for what happens when a hole is found: in core, in the shell, in an extension, or in a design. The design review template and the first review are in `docs/SECURITY-DESIGN-REVIEW.md`.

**Status**: sections 1 to 4 and 6 are policy that applies now. Sections 5, 7 and 8 describe features that are designed here and not built yet (backlog X30.6 and X29.2 to X29.4); where this page names a command or a file that does not exist yet it says so.

## 1. The rules

1. **Any hole is fixed immediately.** Immediately means: work starts at once, preempts all feature work in that area, and meets the deadlines in section 3.
2. **Architecture changes are acceptable and expected.** If the cause is the design (a boundary that is not a boundary, a permission that is advisory, a default that is unsafe), the design changes. A caveat in the docs, a warning in a dialog or a patch around one symptom is not a fix for a blocker or a major. Backward compatibility, bundle size, convenience and schedules do not outrank a fix; they shape how the change is rolled out (section 6), never whether.
3. **Vulnerable extension versions are revoked and their authors are told to redo** (version bump, rebuild, re-sign), not patched around in core, unless the core change closes the hole for every version at once and the advisory says so.
4. **Fail closed.** When a check cannot run (advisory feed unreachable, key unknown, schema does not compile, integrity list missing for a version that must have one), the action is refused or the extension is blocked, with a message that says what to do.
5. **No silent holes.** Every hole above `nit` gets an advisory (section 7), an audit trail, a regression test, and a line in `CHANGELOG.md`. Security fixes are never described only as "hardening".
6. **No secrets or internal details in the repo**, including in advisories, test fixtures, reports and review files: no real keys, tokens, hostnames, tenant names or customer data. Test keys are generated at test time.

## 2. Severity levels

Decided by the reviewer who finds it, confirmed by the design agent or the coordinator; the higher level wins in a disagreement. Severity is about what an attacker gets under the documented deployment, not about how likely the attacker is.

| Level | Meaning | Examples (from the first review) |
|---|---|---|
| **blocker** | Compromise of an account, a tenant, the server or the trust chain without a person's informed consent, or a way for one tenant to affect another. Also: any hole that makes a documented security property false. Stops shipping. | Same-origin, cross-tenant, unauthenticated execution of extension files (S-001); an extension with no permissions acting as the admin viewing it (S-002) |
| **major** | A control can be bypassed or is missing, with a realistic path to data disclosure, privilege gain or loss of integrity; needs some precondition (an installed extension, a click, a configuration). Also an architectural weakness that makes a class of holes likely. | No server check of storage ownership (S-003); revocation that can be undone by the registry (S-005) |
| **medium** | Defence in depth missing, limited impact or needs several preconditions, or denial of service of one feature. | CSP allows inline script (S-010); OAuth client registration can be exhausted (S-013) |
| **minor** | Hardening, information of low value, hard to reach. | Schema loader can read files (S-015) |
| **nit** | Style, naming, comments about security, documentation errors. | |

Extension vulnerabilities use the same levels. For an extension "tenant" means every tenant that installed it and "account" means the person using it.

## 3. Deadlines (fix SLA)

The clock starts when the finding is written down (a review file, an issue, an advisory request), not when someone gets to it. Times are calendar time.

| Level | Contain | Fix released | Extension authors | Disclosure |
|---|---|---|---|---|
| blocker | **4 hours**: revoke or disable the affected extension versions through the feed, or turn off the feature with a flag and a config default, whichever is faster; every affected tenant is told | **24 hours** (a hotfix release: patch version, tagged, test site redeployed) | Notified at the same time as containment; fixed version due in **3 days** or the extension stays revoked | Advisory published with the fix, or at containment if exploitation is possible without the fix |
| major | **24 hours** containment (as above) | **72 hours** | Fixed version due in **7 days**, else revoked | Advisory with the fix |
| medium | none required | **14 days** | **30 days** | Release notes and advisory |
| minor | none | next minor release | next release | Release notes |
| nit | none | when touching the file | | none |

Rules for the clock:

- A blocker or major stops other work of the person or agent who owns the area until contained. A fix that needs a design decision starts with the design change in the ADR (amendment plus threat model) the same day.
- A deadline may only be extended by the coordinator, in writing in the finding, with the containment that stays in place and a new date. Silence is not an extension.
- Containment is the default action for extensions: revoke the version (section 5) first, argue about it second. Revocation can be lifted by a newer advisory (`withdrawn`); a compromise that was not contained cannot be undone.
- **Quality gates stay on.** A security fix still has a regression test written first (it fails on the old code), and the full `npm test` runs once before release. The deadline is met by narrowing the change, not by skipping the tests: a hotfix that only closes the hole is preferred to a refactor.

## 4. Roles

| Role | Duty |
|---|---|
| Finder (any agent or person) | Writes the finding: where, how, impact, reproduction or reasoning, proposed fix. Marks "confirmed by running" or "reasoned". Does not publish details beyond the repo's review files before containment. |
| Reviewer | Every pass includes a design security review of new designs and both scans (`AGENTS.md` section 11); assigns the first severity; checks that a fix has its regression test and that the advisory exists. |
| Design agent | Writes and updates the threat model of every ADR; changes the architecture when the cause is the design; lists who must redo what. |
| Coordinator | Owns `docs/BACKLOG.md`; opens the backlog item at the severity level, sets the owner and the clock, grants any extension of a deadline, approves the release. |
| Operator | Holds the advisory keys and the revocation list for the deployment (the registry operator for a public registry); configures index keys; acts within the containment time. |
| Extension author | Receives the advisory, ships a fixed version (bump, rebuild, re-sign) by the deadline, confirms in the advisory thread. |

## 5. Revocation

Revocation is how a vulnerable or hostile extension version is stopped on every tenant without the author's help. Today (`core/server/extstore/revoke.go`): a registry index lists `revoked: [{id, version, reason}]` (version may be `*`); only operator (platform) registries can revoke fleet-wide; a revoked version is not served (`/ext` asset check), not loaded (`Gate.Revoked`), and cannot be installed, updated to or rolled back to. The gaps are findings S-005 and S-001..S-004 of the review; the target model is:

### 5.1 What can be revoked

| Target | Written as | Effect |
|---|---|---|
| One version | `{id, versions: "1.4.2"}` | That version is blocked everywhere |
| A range | `{id, versions: ">=1.2.0 <1.4.2"}` (semver) | Every matching version, including ones published later that match |
| Every version | `{id, versions: "*"}` | The extension is blocked |
| A publisher key | `{keyId, reason}` in `revokedKeys` | Every version signed by that key becomes `blocked` until re-signed by a trusted key; no new install or update signed by it |
| A minimum safe version | `{id, minSafeVersion: "1.4.2"}` | Versions below are blocked, including rollback and reinstall of old ones |
| A permission combination or manifest feature | `{match: {permission: "datasource:*", kind: "viz"}, ...}` (rare) | Blocks versions that use a feature found unsafe |

### 5.2 Properties (all required)

- **Signed**: revocations arrive only in a signed advisory feed (section 8) or a signed registry index. The signing keys are **operator keys** (offline, separate from publisher keys). A registry without index keys cannot revoke and is refused unless `file:` (local development).
- **Sticky**: once seen, a revocation stays in local state until a newer signed advisory marks it `withdrawn`. Absence from a later index or feed never lifts a revocation (today it does: S-005 gap 2).
- **Replay safe**: a monotonic serial and a signed `issued` timestamp; an index older than the last seen is refused; a feed not refreshed for `advisories.max_age` (default 7 days) raises an admin banner and, for blockers already seen, keeps them in force.
- **Immediate**: the server stops serving the version and removes it from `/v1/boot` on the next request; `revocation.changed` is sent on the event stream and every open shell unloads the extension (dispose, remove its roots and commands, show "stopped by security policy: <id> <version>") within seconds without a reload. Frames of the sandbox runtime are destroyed.
- **Effect on state**: the tenant record keeps the extension, its settings and its storage (no data is deleted), status `revoked`, with the advisory id, severity and the fix version when known. Dashboards that used its visualization types show the `blocked` fallback panel (ADR 0002 section 7), which still shows the data as a table.
- **Unrevoking** is only a signed `withdrawn`, or a new version that is not in range.
- **Tenant extras**: a tenant admin may block more (extension policy `blocked`) but can never lift a fleet revocation.

### 5.3 What the extension author must redo

Every advisory names the action. The standard sequence for a vulnerable extension:

1. **Fix** the source (or remove the feature).
2. **Bump** the version (patch for a fix, minor or major if the fix changes behaviour or permissions). The vulnerable range is never reused.
3. **Rebuild** with the current `nebula ext build` (a new SDK or runtime may be required by the advisory, for example `engines.runtime`). The build generates `web.integrity` and runs the static scan.
4. **Re-sign** the archive. Same key if the key is not suspected; a **new key** when the advisory says the key may be compromised (`revokedKeys`), with a `rotatesTo` statement signed by the old key when it still exists, otherwise tenants re-pin the signer in an admin step (`docs/SECURITY-DESIGN-REVIEW.md` S-004).
5. **Publish** to the registry; the registry's next index carries it.
6. **Confirm**: reply on the advisory (or `nebula ext advisories --ack <id>` run by the operator on behalf of the author) with the fixed version. The advisory is closed when the fixed version is installable and the vulnerable range is revoked.

The author is told by: the advisory (`credits`/`authors` contact in the registry index), a message in the registry's publisher channel, and a banner in the admin screen of every tenant that has the extension installed. If the author does not respond by the deadline in section 3, the vulnerable range stays revoked and the extension is marked `abandoned` after 30 further days (a tenant can still keep it blocked or replace it).

### 5.4 Installed copies

- A revoked version is **blocked, not auto-updated**: automatic update to a fixed version happens only when the tenant's policy already allowed updates for that extension and the update does not request new permissions. Otherwise the admin sees "update available, required for security" with the permission diff.
- Rollback to a revoked or below-`minSafeVersion` version is refused.
- Package store copies of revoked versions are kept for audit (not served) and purged after `extensions.revoked_retention` (default 90 days).

## 6. Rolling out a breaking security change

When a fix needs extensions to change (new runtime, new manifest field, new restriction), core ships it so authors can follow without a flag day, but never so that the hole stays open:

1. **Announce**: an advisory of the right severity plus a changelog entry that says what changes, who must act, and the date.
2. **Compatibility window**: old versions run in the most restricted compatible mode (for example in a legacy frame with read-only API access, or with the new check turned on for first-party code only) with a visible label, for the deadline in section 3 for authors (3 to 30 days by severity). **A blocker never gets a window that leaves the hole open to code that was not already trusted**: the window applies to versions already installed, never to new installs.
3. **Enforcement date**: after the deadline the old versions are revoked by the feed. The enforcement date is in the advisory.
4. **Contract versions**: a breaking change in what extensions may do bumps the contract (`engines.ui`, `engines.viz`, `engines.runtime`). The old contract is supported only through the window.

## 7. Advisory file format

One JSON file per advisory, `advisories/NEBULA-SA-<year>-<number>.json` in the repository (for core) or in the registry (for extensions), also embedded in the feed (section 8). The numbering is per issuer. Extensions' advisories are issued by the registry operator, core's by the project. All fields are UTF-8, no secrets, no exploit code.

```json
{
  "schema": "nebula.advisory/1",
  "id": "NEBULA-SA-2026-0001",
  "issuer": "nebula-core",
  "published": "2026-12-27T12:00:00Z",
  "modified": "2026-12-27T12:00:00Z",
  "status": "active",
  "severity": "blocker",
  "title": "Extension files are served as same-origin documents",
  "summary": "One or two plain sentences saying what an attacker can do and under what conditions.",
  "cwe": ["CWE-79", "CWE-346"],
  "affected": [
    { "kind": "core",      "versions": "<0.9.3" },
    { "kind": "extension", "id": "acme.dashboards", "versions": ">=1.0.0 <1.4.2", "signedBy": ["a1b2c3d4e5f60718"] }
  ],
  "fixed": [
    { "kind": "core", "version": "0.9.3" },
    { "kind": "extension", "id": "acme.dashboards", "version": "1.4.2" }
  ],
  "action": {
    "revoke": [ { "id": "acme.dashboards", "versions": ">=1.0.0 <1.4.2" } ],
    "revokeKeys": [],
    "minSafeVersion": [ { "id": "acme.dashboards", "version": "1.4.2" } ],
    "authorsMustRedo": ["bump", "rebuild", "re-sign"],
    "rebuildWith": { "cli": ">=0.9.3", "engines": { "runtime": ">=2" } },
    "deadline": "2027-01-03T12:00:00Z",
    "operatorSteps": ["Update core to 0.9.3 or later", "Set advisories.max_age if the feed was paused"],
    "workaround": "Optional, for the window before the fix: disable the extension."
  },
  "detection": "How an operator can tell whether it was used (audit actions, log patterns). No secrets.",
  "references": ["docs/SECURITY-DESIGN-REVIEW.md#s-001"],
  "credits": [{ "name": "reviewer pass 42", "role": "finder" }],
  "contacts": [{ "extension": "acme.dashboards", "channel": "registry" }]
}
```

Field rules:

- `severity` is one of the levels in section 2; `status` is `active`, `fixed` (all fixes released, revocation still in force) or `withdrawn` (lifts the revocations it carried; used for a mistake or a bad range).
- `affected[].versions` and `action.revoke[].versions` are semver ranges (`core/server/semver`). `signedBy` narrows to versions signed by the listed key ids.
- `authorsMustRedo` uses the verbs `bump`, `rebuild`, `re-sign`, `new-key`, `remove-feature`, `rename`.
- An advisory that revokes must carry `action.revoke`, `revokeKeys` or `minSafeVersion`; a medium or lower may carry only `action.workaround`.
- Validation: a JSON Schema in `schema/` (to be added with the feed); the repository's advisory directory is checked by a unit test (ids unique, ranges parse, severity valid, `fixed` newer than the end of the affected range, no strings that look like keys or tokens).

## 8. Signed advisory feed, admin screen and CLI (design, not built)

### 8.1 Feed

- A registry or the project publishes `advisories/index.json` plus `advisories/index.json.minisig` next to the registry index. The index lists advisories with `serial`, `issued`, `expires`, and the revocation state they produce. The feed is signed with an **operator advisory key**, which is distinct from the keys that sign extensions and from the registry index key (compromise of a publisher key must not let anyone forge or withdraw an advisory). The public key is configured with `advisories.keys` (also in the signed build for the project's own feed) and can be rotated by an advisory signed by the old key.
- The server fetches the feed every `advisories.refresh` (default 1 hour; blockers can trigger an immediate fetch through a push `revocation.changed` hint that is only a hint: the fetch and signature check still happen). It sends `If-None-Match`, accepts only a higher serial (or equal serial with equal bytes), and refuses a feed past `expires` as the source of new `withdrawn` actions (stale data may add revocations, never remove them).
- It merges advisories into local sticky state (`advisories` table: id, serial, status, severity, ranges, seen at, acknowledged by). The existing revocation table is generated from it. For air-gapped installs `nebula ext advisories --import <file>` loads a signed feed file.
- Every state change is an audit entry (`advisory.seen`, `advisory.applied`, `advisory.ack`, `extension.blocked.by_advisory`).

### 8.2 Admin screen

Admin, "Security", "Advisories" (a shell view of core, not an extension). Contents: a banner on every page for admins when an active blocker or major matches something installed ("2 security advisories need action"); a table of advisories (id, severity, title, affected installed items, status of each, deadline, action) filterable by "affects me"; a detail pane with the summary, the exact installed versions and the steps ("update to 1.4.2", "this extension is stopped; the author has until <date>"); buttons that use the existing operations (update, disable, rollback is disabled when blocked), and "Acknowledge" for items the admin has handled (audited). Feed health at the top: last fetch, serial, signature state, age against `advisories.max_age`. Nothing in the screen is rendered from advisory text as HTML (text nodes only).

### 8.3 CLI and API

```
nebula ext advisories                  # list advisories that affect what is installed (default), newest first
nebula ext advisories --all            # every advisory in the feed
nebula ext advisories --show <id>      # detail, installed matches, what to do
nebula ext advisories --refresh        # fetch now, verify, merge; prints serial and count
nebula ext advisories --import <file>  # air-gapped: verify and load a signed feed file
nebula ext advisories --ack <id>       # record that an admin handled it (audited)
nebula ext advisories --json           # machine readable (same schema as section 7)
nebula ext advisories --fail-on blocker|major   # exit code 3 when an unresolved advisory of that level or higher affects the install (for CI and deploy gates)
```

API (spec first, `x-nebula-scope`): `GET /v1/advisories` (read), `GET /v1/advisories/{id}` (read), `POST /v1/advisories/refresh` (admin, supports `dryRun`), `POST /v1/advisories/{id}/ack` (admin). MCP tools follow from the spec (`list_advisories`). The CLI is a client of this API like the other `nebula ext` commands.

### 8.4 Where this fits in X29

X29.2 (scanner) and X29.3 (gates) consume the feed: install, update and admission refuse versions in a revoked range; the re-scan of installed extensions on rule updates produces local findings that an operator can turn into an advisory. X29.4 (AI scan) findings that are blockers or majors become advisories by the process in section 3. The backlog items that build this feed, the sticky state, key revocation and the kill switch are X30.6 in `docs/SECURITY-DESIGN-REVIEW.md` section 9.

## 9. Reporting and handling in this repository

- Findings from reviews go into the review files (`nebula-review/feedback/...`) and a backlog item at the right level; the reviewer does not wait for the next pass to raise a blocker or major: the reviewer messages the coordinator the same hour.
- A hole fix is a normal commit with its regression test, tagged `security:` in the subject. The commit message says what was wrong, not how to exploit it.
- `CHANGELOG.md` gets a "Security" entry per fix with the advisory id.
- The test site is redeployed with a security fix at once (not on the usual cadence).
- A person outside the project who finds a hole reports it privately to the operator contact in `SECURITY.md` (to be added with X29.2) and gets an answer within 2 working days.

## 10. Advisories issued

| Id | Hole | Severity | Extensions that must redo | Verbs | Deadline |
|---|---|---|---|---|---|
| NEBULA-SA-2026-0001 (`advisories/NEBULA-SA-2026-0001.json`) | S-001 extension files served as same-origin documents | blocker | `nebula.viz-basic`, `nebula.viz-text`, `nebula.viz-controls` (each ships `web/src/<type>/preview.svg`, and the manifest `preview` points at it), the scaffold of `nebula ext new --kind viz` and `templates/viz-pack` (they copy `preview.svg` into `web/`); any third-party package with `.html`, `.htm`, `.xhtml`, `.svg`, `.xml` or `.pdf` under `web/` | remove-feature (move the markup into the JavaScript bundle; thumbnails as png or webp), rebuild, bump, re-sign | 2027-01-03 |
| NEBULA-SA-2026-0002 (`advisories/NEBULA-SA-2026-0002.json`) | S-008 / R44-01 third-party visualization packs ran in the shell realm with the full session | major | none (third-party packs wait for the frame runtime, X32.9) | none | n/a |
| NEBULA-SA-2026-0004 (`advisories/NEBULA-SA-2026-0004.json`) | S-031 idempotent replay not bound to the caller, skipped authorization | major | none (clients should use unguessable keys) | none | n/a |
| NEBULA-SA-2026-0005 (`advisories/NEBULA-SA-2026-0005.json`) | S-049 security settings could be loosened silently by file, environment, reload, restore or tenant override | major | none | none | n/a |

Done for the first-party packs: `nebula.viz-basic`, `nebula.viz-text` and `nebula.viz-controls` 0.1.1 ship `web/src/<type>/preview.png`, `contributes.visualizations[].preview` points at it, and the scaffold and `templates/viz-pack` produce png previews. Third-party packs still have to do the same (png or webp; `/ext/` will not serve svg).
