# Extension Center

Status: design, 2026-12-29 (backlog X45.1). Nothing here is built. Decision record: `docs/adr/0011-extension-center.md`. Consumer side that exists: `docs/EXTENSION-SOURCES.md`. Policy for holes and revocation: `docs/SECURITY-POLICY.md`. Open threats this design depends on: S-004 and S-005 in `docs/SECURITY-DESIGN-REVIEW.md`.

The center is an extension (`nebula.center`) that publishes to other instances. Another instance subscribes by pinning the center's key, sees what it offers, and its admin chooses what to install and enable. An instance can run as nothing but a center.

## 1. Gap analysis: what exists against the request

Read from the code and the backlog on 2026-12-29.

| Request | What exists | Gap |
|---|---|---|
| Package format and integrity | `core/server/pkg`: `.nebulaext`, `hashes.json`, strict hostile-input reader, `nebula ext pack|verify` (M1b.2) | none |
| Signing | `core/server/sign`: minisign verify, keyring, trusted comment binds `id` and `version`; tenant trusted keys (`/v1/store/trust`) (M1b.3) | no key to id binding (S-004: any trusted key signs any id); no rotation statement; no key revocation; signing is a CLI step only |
| Registry client | `core/server/registry`: `index.json`, ETag, serial replay protection, sha256 and size, revocations with withdrawal; index signature when keys are configured (M1b.1) | an index with no keys is accepted unauthenticated over http(s) (S-005 item 3); no `yanked`, `deprecated`, `attestations`, `namespaces` fields |
| Sources | `core/server/extsrc`: `registry`, `s3`, `localdir`, `builtin`, `uploads`; tenant and platform scope; SSRF guard via netguard; credentials by reference (X16.1 to X16.4) | no "center" source type that pins a key as part of adding it; no per source grant of namespaces to the tenant (operator only: `revokeNamespaces`) |
| Storage | package store `local` and `s3`, content addressed, every version kept, rollback (X16.4) | none |
| Upload | `POST /v1/extensions/upload` with review, quotas, dry run (X16.2) | admin only, single tenant; no publisher concept |
| Scanning | `core/server/extscan`: scan at admission in enforce mode, stored result per version and digest, rescan on rule change (X29.3) | runs at install; a center needs it at submission and again at publish |
| Install flow | `extstore`: install, update staged with permission approval, rollback, audit, dependency resolver (X15), hot load (M1b.6) | the flow is several screens and API calls; X16.5 (Settings UI for sources and upload) is open |
| Revocation | `extstore.authorizeRevocation`: first party only by the first-party key, advisory key, key pinned for the id, operator granted namespaces; withdrawal (R44-03 scope) | R43-02 is still unchecked in the backlog although the code is largely there: close it with tests and docs; S-005 items 1 (ranges), 4 (key removal does not block installed versions), 5 (open pages) remain |
| Build and bootstrap | `nebula ext pack`; X17.1 (`dist:extensions`), X17.2 (bootstrap), X17.3 (update channel), X17.4, X17.5 (release pipeline) are open | the first party catalog is not yet a signed registry; bootstrap not built, so "run only the center" has no hook |
| Tests | X16.6 (malicious packages, S3 fake, version e2e) open | needed before a center relies on these paths |
| Publisher signup | nothing | everything |
| Review, approve, publish | nothing | everything |
| Version control (yank, deprecate, channels) | versions are immutable and kept; rollback and revoke exist | yank, deprecate, channels (stable, beta) |
| Discovery | `Search` over the merged registries; categories, keywords, description | no ranking, no screenshots, no publisher page, no "verified" badge; permission and scan summary not in the index |
| Distribution | static files served by any web server or S3 | no center to write them; no serving route; no mirror story |
| Subscribe and trust | add a registry, add trusted keys (separate steps) | no single pinned subscription; no namespace grants; no per extension enable policy; no key rotation story |
| Run only this extension | none (`extensions.bootstrap` is X17.2) | server profile |
| Simpler install | install API with dry run and approval data | one screen flow (X45.3) |

Summary: about 70 percent of the consumer side exists; the producer side is absent; two security prerequisites (signer pinning, revocation closure) and four open slices (X16.5, X16.6, X17.1, X17.2) must come first or alongside.

## 2. Parts

```
 publishers            nebula.center extension                    core                       subscribers
 ----------   submit   +---------------------------------+       +------------------+       +-----------------------+
 web UI / CLI -------->| publishers, submissions, reviews|       | sign service     |       | registry source       |
 (signed pkg)          | versions, yank, audit           |------>| (vault key,      |       | type "center"         |
                       | automated gate (pkg, scan, deps)|  sign | audited, rate    |       | pinned index key      |
 reviewers  ---------->| review queue, four eyes         |  digest| limited)        |       | namespace grants      |
                       +----------------+----------------+       +--------+---------+       | per extension enable  |
                                        | writes tree                     |                 +-----------+-----------+
                                        v                                 v                             ^
                       static tree: index.json (+ .minisig), <id>/<ver>/*.nebulaext (+ .minisig, + .attest)
                                        | served read only by core (public route group), or copied to S3 / a CDN
                                        +------------------------------------------------------------>---+
```

- **Center extension** (server and UI): all workflow state in its own storage; no secret.
- **Core sign service** (new, small): `sign(digestKind, digest, context)` for the index and for attestations, behind an internal call only the center extension can make, after a core side check that an approval record for exactly that digest exists. Keys are read from the vault (`vault:center/index-key`) or an operator held file; never returned.
- **Static tree**: the existing registry layout plus additive fields (section 6). Written atomically (new directory, then a pointer swap), served by a read only route `GET /center/v1/...` under its own prefix with strong caching and ETag, or mirrored to S3.
- **Subscriber**: the existing `registry` source, extended with a `center` source type (X45.3).

## 3. People and roles

| Role | Who | May |
|---|---|---|
| Publisher | a person with a publisher account | create extensions in claimed namespaces, submit versions, yank and revoke own versions, see review comments |
| Reviewer (`center:review`) | an instance person with the role | read submissions with the full approval data, comment, reject, approve (not their own submission) |
| Approver (hardened) | a second distinct reviewer | confirm an approval before it publishes |
| Center admin (`center:admin`) | instance administrator | verify or suspend publishers, grant namespaces, revoke any version, rotate keys, change policy |
| Subscriber admin | admin of another instance | subscribe, pin, choose what to install and enable |

The center never gives a publisher any right on the instance that runs it beyond the center's own API.

## 4. Publisher signup and identity

1. **Signup.** Default is invite only: a center admin issues an invite (single use, expires, bound to an email or an instance user). Open signup is a config choice (`center.signup`: `invite` (default), `open`). The signup form takes a display name, contact address, and the publisher's public minisign key (generated by `nebula ext keygen`, secret never leaves the publisher).
2. **Key registration.** The key is stored with its fingerprint. A publisher may register more than one key (backup, rotation); each version records which key signed it. Removing or replacing a key is a step up action and is audited; the old key keeps verifying versions it already signed unless the key is reported compromised (then it is revoked, section 8).
3. **Namespace claim.** A publisher claims a namespace such as `acme.*`. `nebula.*` cannot be claimed. Verification is one of: a DNS TXT record on a domain the namespace names (`acme.example` for `example.acme`), a file at `/.well-known/nebula-center.txt` on that domain, or a manual operator confirmation with a recorded note. A claim is `pending` until verified. Ids already in the center belong to the first claimant.
4. **Status.** `pending` (may submit private drafts, nothing publishes), `verified` (may publish after review), `suspended` (nothing new, existing versions stay, a center admin decides on revocation). Every state change is audited with actor and reason.
5. **Limits.** Per publisher: submissions per day, total storage, extensions count, concurrent open submissions (`center.limits.*`), to bound abuse.
6. **Privacy.** The public index shows publisher id, display name, verified flag and namespace; contact addresses are never in the public tree.

## 5. Submission, automated gate, review, publish

### 5.1 Submit
The publisher uploads a `.nebulaext` plus its `.minisig` (web UI, `nebula ext publish --center URL`, or API with a publisher token). Resumable and size capped like uploads (X16.2). A submission is `(id, version, digest)`, immutable once stored; a new digest needs a new version.

### 5.2 Automated gate (blocking, no human)
In order, each failure ends in `rejected` with the reason and the finding list:
1. `pkg.Read` limits (zip slip, links, bombs, counts), manifest schema, `hashes.json` integrity.
2. id and version rules: id inside a namespace the publisher has verified; version greater than every published version of this id (no re-use, no downgrade) unless a lower prerelease line is allowed by the channel; manifest `publisher` equals the publisher id.
3. Signature: minisign signature by a key registered to this publisher, trusted comment equal to `nebula id=<id> version=<version>`.
4. Revocation check against the center's own list and the advisory feed.
5. Dependencies resolve (X15 resolver) against the center's published set plus first party, no cycles, ranges satisfiable.
6. Static scan (`extscan`, enforce): high or critical findings reject; medium are attached for the reviewer.
7. Permission diff against the previous published version: new permissions, new `allowedHosts`, new server entry, new `provides` points are listed prominently.
8. Reproducibility hint: if the publisher gave a source URL and commit, the center records it (no build is run).

### 5.3 Review
A reviewer sees: manifest, permissions with plain language, the diff to the previous version (files, permissions, hosts), the scan result, the publisher's standing, the dependency list, a file browser limited to text, and the publisher's notes. Decisions: `approve`, `request changes` (back to the publisher with comments), `reject` (final for this digest, with reason). A reviewer cannot decide on a submission whose publisher they are or share an instance account with. Decisions need a reason text of at least 3 characters when not approve.

Review policy (`center.review.mode`): `manual` (default, every version), `auto-low-risk` (a verified publisher's update with identical permissions, identical hosts, clean scan, and a previous approved version auto approves but is audited and listed for post review within 7 days). First versions of any extension and any version that adds a permission always need a human.

### 5.4 Approve and publish
Approval creates an **approval record** `(id, version, digest, reviewer, at, policy, scanHash)`. Publishing, which is what signs and writes the tree, is a separate step that requires:
- the approval record exists and the package digest still equals it;
- at `hardened`: a second approver, a different person from the reviewer and the publisher, confirmed within 24 h (`center.review.four_eyes`, default on at `hardened`, off elsewhere, settable up);
- step-up of the acting person at `standard` and above (as other admin writes);
- the sign service accepts the digest because the record exists (core side check).

Publishing: copy package and signature into the tree, produce the center **attestation** (section 6), update `index.json` with `serial + 1` and a new `generatedAt`, sign it with the index key, swap the tree pointer, write the audit entry. If any step fails the previous tree stays in force; a failed publish is retryable and idempotent by digest. The publisher is notified (ADR 0010 notify, template `center.published`).

The review diff (5.3) lists added and removed permissions, notification egress hosts (a changed host counts as removed plus added), datasource types, query languages, detectors, visualizations, points into other extensions and raised server limits. Any of these needs a human.

## 6. Index format: additive fields

The current format (`docs/EXTENSION-SOURCES.md` section 3) stays valid. A center adds, all optional for old clients:

```
extensions[].publisher        publisher id (exists)
extensions[].publisherName    display name
extensions[].verified         true when the namespace claim is verified
extensions[].namespace        "acme."
extensions[].homepage, repository, license, screenshots[] (relative urls), summary (<= 200 chars)
extensions[].channels         { "stable": "1.4.2", "beta": "1.5.0-beta.1" }   (pointers, informational; the client still picks by range)
versions[].yanked             { "at": "...", "reason": "..." }     hidden from new installs and latest
versions[].deprecated         "use acme.foo2"
versions[].permissions        (exists)  + versions[].hosts[]  (allowedHosts summary)
versions[].scan               { "rules": "<version>", "high": 0, "medium": 1 }   informational, subscribers rescan anyway
versions[].attestations[]     [{ "type": "center-approval", "keyId": "...", "sig": "<minisign sig over digest|id|version|approvalId>" }]
namespaces                    { "acme.": ["<publisher key id>", ...] }   which keys may sign which prefix at this center
keys                          { "index": ["<key id>"], "rotatesTo": "<key id or null>", "rotation": "<statement signed by the old key>" }
revoked[]                     (exists) + "severity", "fixedIn", "advisory" (X29.5 fields)
```
The index is signed as a whole (existing `index.json.minisig`), so every field is covered. Unknown fields are ignored by old clients. A client that supports attestations requires `center-approval` for a center source and refuses a version without it.

## 7. Versions, yank, revoke, deprecate

| Action | Who | Effect on a subscriber | Reversible |
|---|---|---|---|
| Publish | publisher (after review) | visible, installable | no (immutable) |
| Deprecate | publisher, center admin | shown with message, still installable | yes |
| Yank | publisher, center admin | hidden from new installs and "latest"; existing installs run; digest download still works for rollback | yes (unyank is a new serial) |
| Revoke | publisher for own versions; center admin; advisory key anywhere | installed versions become `blocked` after the next refresh (existing behaviour), audit and notice, tenant admin sees why | only by a signed withdrawal |
| Key revoke | center admin, publisher for own key, advisory key | all versions signed by that key `blocked` until re-signed by another registered key and re-approved | by re-approval |

Version rules: semver; one `latest` per channel; prerelease only on channel `beta`; downgrade of the index serial refused by clients (exists); a version number is never reused even after revoke. The index keeps `revoked` entries forever (sticky, S-005 item 2 closed by withdrawal only). Revoke is first-class security: it follows the deadlines in `docs/SECURITY-POLICY.md` and creates an advisory.

## 8. Discovery

- Subscriber side (Store): search over name, id, keywords, summary, category, publisher, `verified`; sort by name, recently updated, publisher verified first; filters by permission (for example "needs no host access"), by center, by installed or updatable. No ratings in the first release.
- Center side (public browse page, read only, optional): the same data as a static, server rendered page set, with CSP and no scripts from publishers; screenshots are served as images only after type sniffing (PNG, WebP, JPEG up to a size), never SVG.
- Facts shown beside every entry: publisher and verified flag, signer fingerprint, permissions and hosts in words, scan summary, version history with yank and deprecation, advisories, dependencies, size, license.
- No telemetry of installs to the center by default. Optional anonymous install counts per extension are a later, opt in feature (open question 9).

## 9. Distribution and the run-only profile

- **Serving**: `GET /center/v1/index.json` and the package paths, public and unauthenticated for a public center (config `center.public`, default true when the profile is `center`, otherwise false). A private center requires a bearer token for a subscriber (`credentialsRef`, existing). Strong ETag, `Cache-Control`, range requests, size limits, rate limit per address. Read only, no listing beyond the index.
- **Mirror and offline**: the tree is plain files; an operator can `rsync` it to S3 or a web server, or ship it on disk to an air gapped site (X17.4). Signatures make a mirror trustworthy without trusting the mirror.
- **Run only the center**: `nebula serve --profile center` (config `server.profile: center`). The profile means: required extensions `nebula.center` plus its dependencies only (X17.2 bootstrap with a fixed list), every other extension and optional platform surface disabled (no agent, no datasources UI, no explorer), the shell shows only the center UI, `/healthz` and `/v1/boot` report `profile: center`, the public tree is served, and a startup check refuses to run the profile if the index key is missing or if signup is open without a verified operator email. It still uses the normal auth, audit, storage and level controls.
- **Center and normal instance together**: also allowed (the center is just an extension); the profile is the hardened, minimal deployment.

## 10. Subscribe, trust and pinning (consumer side)

New source type `center` (extends `registry`):
```
{ "type": "center", "url": "https://center.example/center/v1/", "indexKey": "<minisign public key>", "namespaces": ["acme."], "revocations": "namespaced", "enable": "ask", "refreshSeconds": 3600 }
```
Add-center flow (Store, admin, step-up at strict and above):
1. Enter the URL. The client fetches the index over an SSRF guarded connection (existing netguard rules; loopback only when the operator allowed it; no redirects, no proxies) and shows what it found: center name, serial, number of extensions, number of publishers, the index key id and fingerprint, the namespaces the center claims to serve.
2. The admin **pins the index key** by entering or pasting the key they got out of band (QR or a fingerprint compare). The flow does not accept the key from the same fetch as the only check; the operator can supply it through config (`extensions.sources`) for fleets. If the pasted key does not verify the index, adding fails.
3. The admin grants: namespaces (default: only those the center declares and the admin accepts; `nebula.` never), revocation mode (`namespaced`: the center may revoke ids inside its granted namespaces; `none`), and enable mode (`ask` default, `auto-minor`, `auto-all` for extensions the admin already installed).
4. The source is saved per tenant (or platform for operators), the first refresh runs, results are audited as `extension.center.subscribe`.

Pinning rules:
- **Index key pin**: the index must verify against the pinned key or a rotation statement signed by the pinned key naming the next key (`keys.rotatesTo`, valid for a bounded window). A different key is refused with `index_key_changed` and needs an admin step-up and the new key pasted again.
- **Per extension signer pin (S-004)**: first install records `(id, publisher key id)`; updates must be signed by the same key or a successor named in a rotation statement signed by the old key; otherwise `signer_changed`, resolved only by admin step-up. A key confirmed from a center is limited to the namespaces the center lists for it, and the trusted key list shows that scope in words (`scope`, `namespaces`); keys confirmed before scopes existed were limited by migration to the ids installed with them, or to no id when they signed nothing (confirm again from the center to widen to its namespace); keys an administrator adds by hand stay unrestricted. A center's `namespaces` map is checked: a key outside the map for that prefix is refused even if the center signed the index.
- **Attestation**: for a `center` source the client requires the `center-approval` attestation verified with the pinned index key (or a separate pinned attestation key). A compromised publisher key cannot bypass center review; a compromised center index key alone cannot bypass the publisher signature, since the client also needs the pinned publisher key for extensions the admin pinned.
- **First party** (`nebula.*`) always requires the first-party key, whichever source serves it.
- **Revocation scope (R43-02)**: a center's own revocations count only inside the namespaces granted to it; an advisory key signed entry counts everywhere; an entry signed by the pinned publisher key counts for that publisher's versions (existing `authorizeRevocationScope`). A center cannot revoke another namespace or any `nebula.*` id. Subscriptions revoke for their own tenant (R145-01): the refresh also reads the tenant's own sources (`center` and `registry`) and stores what they revoke per tenant (`tenant_revocations`). Such a revocation binds only that tenant: a center source revokes ids inside the namespaces granted to it (never `nebula.*` or `core.*`), a plain registry source only ids the tenant installed from that source; anything else is ignored and audited once as `store.revocation.rejected`. The installed copy stops loading at once (state `revoked`), the audit row `extension.revoked` names the version and the reason, the tenant's administrators get the notice `store.version_blocked` (extension, version and a link to the store, never the reason; the reason is in `GET /v1/store/revocations`, which lists the tenant's own entries too), and the block survives a restart. It is sticky until a withdrawal from the same source. Fairness (R148-01): each tenant source read is cut off after 10 s and a tenant gets 20 s over all its sources; tenants are read by a pool of four starting at a rotating offset; an error or timeout never stops the loop or removes stored rows; a source failing three refreshes in a row is reported once to its own tenant (audit `store.source.unreachable`, notice `store.source_unreachable`) until it answers again. An administrator's refresh request reads the platform sources and the administrator's own tenant only. A key revoke is published by the center as one revocation per version the key signed, so it blocks every installed copy the same way. Not covered: the same bytes under another version string are not matched by digest for tenant revocations (the platform table does that).
- **Removal**: removing a subscription leaves installed versions running but marks the source `gone`; removing a pinned key blocks versions it signed after a confirmation (closes S-005 item 4).

## 11. Admin chooses; simpler install

- Subscribing shows the catalog; nothing installs. The Store has one list across sources with a source badge. Each row: Install, or Install and enable.
- **Install screen** (one dialog): extension and version, publisher (verified), center, signer fingerprint (pinned, or first use with a clear label), permissions in words, hosts, scan summary, dependencies to be installed with their permissions, unsigned warning (never offered for a center), size. Primary button "Install". Secondary: "Review details". The dry run (existing) runs first and any failure is shown with the reason and what to do.
- **Per extension enable** per tenant after install (exists). Update policy per extension: `ask` (default), `auto-patch` (same permissions only), `pin` (stay on this version). Updates that add permissions always ask.
- **Required extensions** for an instance come from `extensions.bootstrap` (X17.2), not from the center UI.
- CLI: `nebula ext subscribe URL --key KEY`, `nebula ext install ID`, `nebula ext publish`. Provisioning files can list sources and pinned keys for fleets.

## 12. Security review list (to be run before X45.2 ships; each becomes a test in X45.4)

Threats, with the control and the test.

| # | Threat | Control | Test |
|---|---|---|---|
| EC1 | Publisher impersonation or namespace squatting | verified claims, `nebula.` reserved, namespace to key map in the index, signature key must be the publisher's registered key | squat `nebula.x`, unverified namespace, other publisher's key |
| EC2 | Malicious package passes review | automated gate plus scan plus permission diff plus human, four eyes at hardened, post review of auto approvals | zip slip, bombs, hidden files, minified secrets, new host in a patch version |
| EC3 | Center signing key compromise | key in vault, sign service only after an approval record, index key pinned by subscribers, per extension signer pins, rotation statements, advisory key revocation, serial replay protection | forged index, replayed older serial, unsigned attestation, rotated key without statement |
| EC4 | Publisher key compromise | per extension pin on subscribers, key revoke blocks versions, new version needs re-approval | stolen key signs new version: center review and attestation catch or revoke |
| EC5 | Reviewer collusion or self approval | cannot review own submission or own publisher's; four eyes at hardened; audit of every decision | self approval, same person second approval |
| EC6 | Race between approve and publish (TOCTOU) | approval record bound to digest; publish recomputes and compares; tree swap atomic | change file after approval |
| EC7 | SSRF through the subscribe URL, redirects, DNS rebinding | netguard client, no redirects, no proxies, resolved address pinned for the connection, loopback and private ranges only by operator allowance | URL to metadata IP, rebinding fixture |
| EC8 | Subscriber trusts a mirror that drops revocations | signed index, sticky revocations, withdrawal only by signed entry, serial monotonic | index without a revocation, same serial different bytes |
| EC9 | Yank used to hide a vulnerable version | yank is not revoke; revoke only by authority; both audited and visible on the center page | publisher yanks instead of revoking, advisory flow still revokes |
| EC10 | Dependency confusion (a center extension depends on `acme.x` and another source offers a higher version) | dependencies of an extension from a center are offered only by that center (and the first-party local registry), however the trust levels compare (`extdeps.Universe.chooseDep`, R92-03); another source is used only when the plan names it in `sources`, which is the administrator's explicit decision; namespace map checked per source | cross source higher version |
| EC11 | Resource exhaustion (uploads, many submissions, huge tree) | limits per publisher, size caps, rate limits, quotas, streaming, concurrent slots | quota and rate refusals |
| EC12 | Cross site content in the center UI (publisher text, screenshots) | all publisher text rendered as text; images type sniffed; no HTML, no SVG; CSP | script in description, SVG screenshot |
| EC13 | Info leak (contact addresses, drafts, rejected packages) | public tree has only approved data; contacts private; draft and rejected objects private to publisher and reviewers | anonymous read of a draft |
| EC14 | Approval fatigue at subscribers | permission diff and plain language, "auto" modes never auto accept new permissions | update that adds a permission under `auto-patch` |
| EC15 | Run-only profile exposes other surfaces | profile disables everything not required; surface list test | route list in profile center |
| EC16 | Center DoS makes subscribers unsafe | clients keep last good state, fail closed for installs, revocation poll interval, advisory feed has a second path (operator key) | center down during install and during revoke |
| EC17 | Token and credential handling for publishers | publisher tokens scoped to submit, hashed at rest, expire, per publisher; `credentialsRef` for private centers | token reuse across publishers |
| EC18 | Time and ordering (serial, clock skew) | serial not time; `generatedAt` informational | clock skew |

The security reviewer runs this table against the code before each slice merges (standing rule R47 style).

## 13. API sketch (center extension, under `/v1/x/nebula.center/`; the static tree is outside `/v1`)

Publishers: `POST /publishers` (signup), `GET/PUT /publishers/me`, `POST /publishers/me/keys`, `DELETE /publishers/me/keys/{keyId}`, `POST /publishers/me/namespaces` (claim), `POST /publishers/me/namespaces/{ns}/verify`.
Submissions: `POST /submissions` (multipart), `GET /submissions`, `GET /submissions/{id}` (review data), `POST /submissions/{id}/comment`, `/request-changes`, `/reject`, `/approve`, `/confirm` (second approver), `/publish`.
Versions: `GET /extensions`, `GET /extensions/{id}`, `POST /extensions/{id}/versions/{v}/yank|unyank|deprecate|revoke`.
Center admin: `GET/PUT /policy`, `POST /publishers/{id}/verify|suspend`, `POST /keys/rotate`, `GET /audit`.
Every operation declares `x-nebula-authz` and scope in the extension's manifest, goes through the authorization engine (publisher owns own objects; reviewers see the queue; admin governs), is covered by the permission matrix test, and is audited.

Config keys (`center.*`): `signup`, `public`, `review.mode`, `review.four_eyes`, `limits.*`, `namespaces.verify`, `index.key_ref`. Security level controls (new, proposed C26 to C28): review four eyes (off, off, off, on), signup mode allowed (all, all, invite, invite), auto approval allowed (yes, yes, yes, no).

## 14. Where it lives

- `extensions/center` (new): server (publishers, submissions, review, versions, tree writer, serving route), UI (publisher portal, review queue, center admin, public browse page).
- Core: sign service, `center` source type in `extsrc`, attestation check, signer pin and rotation (S-004), index key rotation, namespace grants for tenants, yank and deprecation fields in `registry`, `--profile`.
- Shell/Store UI: subscribe flow, one screen install, update policy per extension (X45.3, extension `nebula.store` when X19 style move happens, until then the shell store view).

## 15. Slices, owners, sizes

Status (2026-12-29): X45.3a (the `center` source type) and X45.2f (`--profile center`, a run-only instance that builds only the center and its sign-in and refuses to start without an index key) are built. X45.2c (gate, review, serving route, domain verification) and X45.2d (yank, deprecate, revoke) are built too; subscribers must grant a center source `revokeNamespaces` for its unsigned revocations to take effect (EXTENSION-SOURCES section 9). X45.0a to c done, X45.2a built as the core module `core/server/center` (publishers, namespaces, submissions, approval records, signer, tree writer; see BACKLOG X45.2a for what is not in it). The API of section 13 is served under `/v1/center/...` by this module for now; the extension shell (`extensions/center`) and its UI come with X45.2e. Differences from the sketch above: the center is a Go module with its own database (`center.db`), publishers act only with a signed-in session (no publisher tokens yet), the center administrator is the instance `admin` scope, and a pending publisher cannot submit even drafts. X45.2e (the center UI as the extension `nebula.center`) is built. X45.3b UI (add a center, one-dialog install) and X45.6 key screens are built.

Sizes: S under a day, M one to three days, L three to seven. Owners are roles of the agent team.

| Slice | Content | Owner | Size | Needs |
|---|---|---|---|---|
| X45.0a | Close R43-02 (tests and docs for authority scoping, backlog), S-005 items 1 and 4 (ranges, key removal blocks) | core, security reviewer | M | none |
| X45.0b | Signer pin per extension id with rotation statements, `signer_changed` (S-004), namespaces map | core | L | none |
| X45.0c | Index key mandatory for non `file:` registries, loud override (S-005 item 3) | core | S | none |
| X16.5, X16.6 | Open items: Settings UI and the malicious package tests | UI, test | M, M | none |
| X17.1, X17.2 | `dist:extensions` and bootstrap (needed for the profile and for the first party catalog) | build, core | L, L | none |
| X45.2a | Core sign service, attestation format, `center` source type, index additive fields, yank and deprecation in `registry` and `extstore` | core | L | X45.0b |
| X45.2b | Center extension server: publishers, keys, namespaces, signup and limits, audit | extension | L | X45.2a |
| X45.2c | Submission, automated gate (reuse pkg, extscan, extdeps), review queue, approve, four eyes, publish, tree writer, serving route | extension | L | X45.2b |
| X45.2d | Versions: yank, deprecate, revoke, key revoke, advisory link, notifications (ADR 0010 templates) | extension | M | X45.2c |
| X45.2e | Center UI: publisher portal, review screens with diffs, admin, public browse page | UI | L | X45.2c |
| X45.2f | `--profile center` and its surface test | core | M | X17.2 |
| X45.3a | Subscribe flow in the Store (add center, pin key, grants, rotation), per extension update policy | UI, core | L | X45.2a |
| X45.3b | One screen install with permission review, `nebula ext subscribe|publish` CLI, provisioning of sources | UI, CLI | M | X45.3a |
| X45.4 | Tests EC1 to EC18, permission matrix for the center API, malicious publisher and package corpus, trust pin changes, two instance e2e (center plus subscriber, with revoke and key rotation), performance of a 5,000 extension index | test, security reviewer | L | X45.2, X45.3 |

Critical path: X45.0b then X45.2a then X45.2c then X45.3a then X45.4. X45.0a, 0c and X16.6 can start at once.

## 16. Open questions: decided defaults (2026-12-29)

All thirteen were decided as the recommended defaults below. They are the baseline for X45.2 and later; changing one needs a new ADR entry.

1. Signup: invite only or open? **Default invite only**; open signup is allowed from `open` and `standard` levels only and still needs verification before publishing.
2. Does the center sign packages for publishers? **Default no**: publishers sign, the center attests. A hosted build and sign service is a later option with its own review.
3. Review mode default? **Default manual**; `auto-low-risk` is opt in and off at `hardened`.
4. Which trust model for the center index key: separate attestation key from the index key? **Default one key** for the first release, two keys (index and attestation) supported by the format; switching is a key rotation.
5. First party catalog served by the center? **Default yes**, as the first deployment, published only by the release pipeline (X17.5) with the first-party key.
6. Private extensions (not public, per subscriber tokens)? **Default supported** by access tokens per subscriber (private center) but no per extension ACL in the first release.
7. Ratings, comments, paid listings? **Default no**; the review and verified flag is the quality signal.
8. Data retention for rejected submissions? **Default 90 days**, then deleted with an audit row; approved and published versions are kept forever (immutable).
9. Install telemetry to the center? **Default none**; revisit as opt in counts.
10. Channels (stable, beta) in the first release? **Default stable only plus prerelease versions hidden from latest**; beta channel pointer later.
11. Rate of index refresh by subscribers? **Default 1 hour**, revocations also polled at 5 minutes when an advisory source is configured (X29.5).
12. Where does the center store its state? **Default the extension's own storage** (tenant scoped) so the center works with the platform storage backends; large package objects use the package store (local or S3) with content addressing.
13. Should a subscriber ever auto install? **Default never auto install new extensions**; only updates of installed ones, only without new permissions.

## 16a. Notices (X34.4d)

The center tells people through the notification core and holds no channel, address or secret. After a change is committed and audited it queues one notice: submission waiting (to administrators), approved, rejected, version yanked, version revoked and publisher key revoked (to the publisher). The text names the extension and version and links to `/center`; a reason, a publisher name or a key id is never in it. Notices go to the system receivers (`notify.system.receivers`). A channel without recipients (a chat room) gets every notice; an address channel gets administrator notices at its own allowlisted addresses, and a publisher notice only at the publisher's contact when that exact address is already on the channel's allowlist. A refused change or a failed audit sends nothing, and a failing notifier never undoes a change.

## 17. Out of scope for the first release

Ratings and reviews by users, paid extensions, automatic builds from source, WASM or container sandboxing of the review, transparency log, threshold signing (TUF roles), federation between centers (a center subscribing to another and re-serving), in app messaging from publishers to subscribers.
