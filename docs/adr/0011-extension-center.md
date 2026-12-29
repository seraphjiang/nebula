# ADR 0011: Extension Center (publish, review, distribute, subscribe)

Status: proposed (backlog X45.1), 2026-12-29. Design only, nothing is built. Details: `docs/EXTENSION-CENTER.md` (flows, data model, API, security review list, slices). Related: `docs/EXTENSION-SOURCES.md` (sources, package format, trust per source), `docs/SECURITY-POLICY.md` (advisories, revocation), `docs/SECURITY-DESIGN-REVIEW.md` S-004 and S-005, ADR 0009 (service identities), ADR 0010 (notifications used for review mail).

## 1. Context

The request (`docs/REQUIREMENTS.md`, 2026-12-29): an extension center like an app store, with publisher signup, review, approve, publish, version control, discovery and distribution. Nebula can run with only this extension and serve other instances. An admin of another instance subscribes to and trusts a center, like an npm registry or the Ubuntu software center, then chooses what to enable. Installing an extension must become simpler. If this exists already, say so and fill the gaps; make the center an extension too.

Four facts shape the design.

1. The consumer side exists and is solid. A subscriber reads a static registry (`index.json` over http, https, a directory or S3), verifies a minisign signature bound to `id@version`, checks sha256 and size, refuses a lower serial, applies revocations, scans the package, shows permissions for approval, keeps every version for rollback. The center must produce exactly what this code consumes, so it adds no second trust path.
2. The producer side does not exist. Nothing registers a publisher, holds a review queue, signs on behalf of an operator, writes `index.json` or yanks a version. Today a human runs `nebula ext pack`, signs with a key, uploads to S3 by hand.
3. Two security items that a center makes urgent are open: signer pinning per extension id (S-004: the signer is not bound to the id; a key that is trusted for anything can sign anything) and revocation authority (S-005, R43-02). Code for the second is mostly present (`extstore.authorizeRevocation`: first party only by the first-party key, advisory key, key pinned for the id, operator granted namespaces) but the backlog item is still open and the first has no code. A center that serves many publishers is the first deployment where both matter in practice.
4. A center is a supply chain hub. Whoever controls its signing key controls every subscriber that trusts it. The design must make a center compromise survivable: pinned keys on the subscriber, publisher keys separate from the center's index key, revocation that does not depend on the center alone.

## 2. Decisions

1. **Build on the registry format, add no new protocol.** A center serves the existing static layout (`index.json`, `index.json.minisig`, `<id>/<version>/...nebulaext[.minisig]`) over HTTPS, with one additive field set (section 6). A subscriber is any instance with the existing `registry` source type; an old subscriber works unchanged and sees only what the old fields describe.
2. **The center is an extension, `nebula.center`** (X45.2), with a server part and a UI part, running on the normal extension runtime with the permissions it declares. It owns its data (publishers, submissions, reviews, versions, audit) in the extension's own storage. Core gains only what an extension cannot do safely: the signing operation (core `sign` service with a vault key, section 4), the public serving of the static tree (one read only route group), and the subscribe flow on the consumer side.
3. **Run only this extension** is a server profile, not a hack: `--profile center` (config `server.profile`) starts the platform, loads exactly the extensions listed in the profile, hides every other surface (no explorer, no agent, no datasource routes), exposes `/healthz`, the center UI, the admin API and the public static tree. Section 8 of the center doc.
4. **Three keys, three jobs.** (a) Publisher keys: sign packages (`id@version`), registered at signup, pinned per extension id. (b) The center index key: signs `index.json` (so a subscriber can tell the center from a mirror) and attests "reviewed and approved by this center" with a second minisign signature over the package digest. (c) The operator advisory key (exists): signs revocations that bind everywhere. A subscriber pins (b) and, optionally, per extension, (a). Compromise of (b) alone cannot publish a package that passes a subscriber that pins (a) for that id.
5. **Review is a gate with a record, never a rubber stamp.** A submission passes the automated gate (pkg.Read limits, manifest validation, the security scan `extscan` in enforce mode, id and namespace rules, dependency resolution, permission diff against the previous version) and then a human reviewer decision. The reviewer sees the same approval data an installing admin sees, plus the diff to the previous version. At `hardened` publishing needs a second approver (four eyes), as for policy changes (`docs/SECURITY-LEVELS.md`).
6. **Versions are immutable; withdrawal is yank or revoke.** A published `id@version` never changes (same bytes or 409). `yank` hides a version from new installs and from "latest" but leaves existing installs running and the file downloadable by digest (npm deprecate plus unpublish for pinned). `revoke` is the security action: it enters the signed `revoked` list and subscribers act on it (blocked, with the existing audit and notices). The publisher may yank and may revoke their own versions; only the center operator or the advisory key may revoke someone else's.
7. **Subscribe is a pin, not a URL.** An admin adds a center by URL and must pin its index key (shown as a fingerprint to compare out of band, with the publisher count and the namespace grants the center asks for). No key, no subscription; there is no trust on first use for an index key. The subscription records the scopes the admin grants: which id prefixes the center may serve, whether its revocations count (namespaced revocations only, R43-02), and whether new extensions need individual enabling (default yes).
8. **The admin chooses what to enable, per extension.** Subscribing makes extensions visible, never installed. Install is one action with a permission review; enable per tenant stays separate (existing model). Auto update is a per extension choice with a default of "ask" (X17.3).
9. **Simpler install means fewer steps, not fewer checks.** One screen: extension, publisher, center, signer fingerprint (pinned or first use), permissions with plain language, scan result, dependencies it will pull, "Install" (or "Install and enable"). Every check stays; the screen runs them and says which failed. A separate "advanced" path keeps upload and raw registries.
10. **Publisher identity is an operator decision with levels.** Signup creates a publisher account in the center (a person of the instance that runs the center, or an external person at `open`). A publisher is `pending`, `verified` (operator confirmed the identity and the namespace claim) or `suspended`. Namespaces (`acme.*`) are claimed by a publisher and verified; `nebula.*` can never be claimed (first-party key only). Verification evidence (domain challenge by a DNS TXT record or a file under `/.well-known/`, or manual by an operator) is stored, not just a checkbox.
11. **Fail closed and say so.** If the center cannot sign (key unavailable), it refuses to publish and shows why; an unreadable review state blocks publishing; a subscriber that cannot verify the index or the attestation refuses the whole fetch and keeps the previous good state.

## 3. Alternatives considered

- **A new registry protocol with an API (like npm's)**: richer (search, ratings) but a second trust path and a second client to harden. Rejected: static, signed files plus a thin read API for discovery that is not part of trust.
- **Center built into core**: simpler key handling, but it ships publisher signup, review UI and moderation in every binary, and `nebula` stays one product with a large attack surface. Rejected by the request itself (extension) and by the security rule to keep core small.
- **Reuse S3 plus human process only (status quo)**: works for one team, fails for signup, review and discovery. Kept as a supported way to distribute (the center can also publish to S3, section 7 of the center doc).
- **Sigstore or TUF now**: better supply chain story (transparency log, threshold roles). Large; minisign with pinned keys, serial and signed index covers the near term. The design leaves room: the attestation field is a list of typed signatures, so a TUF style root and targets role can be added later without a format break.
- **Trust on first use for the center key**: convenient, but it is the exact weakness that makes npm style registries attractive targets. Rejected; a key pin is required, with a way to rotate (decision 7, center doc 9).

## 4. Consequences

- The center extension holds no signing secret. The index key and optional center signing of packages live in the vault or an operator held key (a file with mode 0600 or a KMS plugin point later); the extension asks core to sign a given digest through a narrow, audited, rate limited internal operation, only after a recorded approval. Compromising the extension code alone cannot sign arbitrary bytes without a fresh approval record in core.
- A reviewer is a role (`center:review`), an approver at hardened is a second distinct person. Publisher accounts never get tenant admin rights anywhere.
- Subscribers need new, small core work: key pinned subscription object, `namespaces` grants (exists in part: `revokeNamespaces`), per extension signer pin and rotation statements (S-004), an attestation check, yank handling. These are consumer side slices and benefit every registry, not only centers.
- Review is not free: a queue and people. The design provides auto approval policies for low risk updates (same permissions, scan clean, verified publisher, previous version approved) so a busy center is not a bottleneck; the default is manual.

## 5. Decisions (decided 2026-12-29: all recommended defaults taken; also those of section 16 of the center doc)

Each was decided as the recommended default; the center doc lists them as open questions with the reasoning.

1. Who may sign up: operator invited only (default), or open signup with manual verification.
2. Does the center sign packages for publishers (convenience, central key risk) or only attest (default: publishers sign, center attests).
3. Default review mode: manual for every version (default) or auto approve low risk updates of verified publishers.
4. Paid or private extensions, ratings and reviews: out of scope for the first release (default).
5. Whether the first party catalog is served by the center (default: yes, as the first deployment, `nebula.*` signed by the first-party key and published only by the release pipeline X17.5).

## 6. Tasks, sizes and order

See `docs/EXTENSION-CENTER.md` section 12. Order: security prerequisites on the consumer (signer pin S-004, R43-02 closure, X16.6 tests), then the center core and API, publisher flow, review flow, publishing and static tree, subscribe flow in the Store, run-only profile, hardening tests (X45.4).
