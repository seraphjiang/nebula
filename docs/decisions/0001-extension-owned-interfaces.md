# ADR 0001: interfaces owned by extensions, with declared dependencies

Status: accepted by the coordinator on 2026-12-26 (user raised the question; the user may overrule).

## Question
Should the migration interfaces (source, sink, translator, dashboard importer) live in core, or be an interface owned by the
migration extension that other extensions build on?

## Decision
- Core keeps only seams every deployment needs and that other core parts consume: datasource types, query languages,
  agent extension points, commands, themes, views.
- Everything that is a feature domain defines its own extension points. Migration is one: the `nebula.migrate` extension
  owns `migration.source`, `migration.sink`, `migration.translator` and `migration.dashboard-importer` and publishes them
  as versioned interfaces. Sources and translators (Splunk, ClickHouse, Prometheus, OpenSearch, ...) are separate
  extensions that depend on `nebula.migrate` and contribute to those points.
- Core therefore needs two generic mechanisms, not migration-specific code:
  1. **Extension points**: an extension can declare `provides.points[]` (id, version, JSON schema of a contribution) and
     other extensions contribute with `contributes.points.<pointId>[]`. Core validates contributions against the schema
     and exposes them to the owner (frontend registry and server-side resolver).
  2. **Dependencies**: `dependencies[]` (extension id plus a semver range, `optional` flag) and `provides.apiVersion`.

## Install-time rules (enforced by core, also by the API and the store UI)
- Install and enable resolve dependencies first. Missing required dependency: refuse with a list of what to install
  (the UI offers to install the set together). Version out of range: refuse and name the range.
- Cycles are rejected. Optional dependencies only enable the extra contributions when present.
- Enabling an extension enables its required dependencies (policy cannot be weaker than its dependents: a `default-on`
  extension cannot depend on a `blocked` one). Disabling or uninstalling an extension that others depend on is refused,
  or offers a cascade that lists the dependents; destructive and audited.
- Permissions are computed over the set: an extension never gains a dependency's permissions; contributions run with the
  contributor's own grants.
- Updates re-check the whole graph (a dependency update that breaks a dependent's range is refused or staged).
- The lock state is per tenant. The catalog shows dependencies, dependents and the points an extension provides.

## Consequences
- Core stays small and the migration domain can evolve on its own release cycle, like VS Code `extensionDependencies`
  and Grafana app-plugin includes.
- First-party extensions may be built into the binary but must register through the same mechanisms.
- The migration agents' interface package moves under the migrate extension (`extensions/migrate` plus its server side in
  `core/migrate` registered as a first-party extension); the engine remains Go code hosted by the server.

## Threat model (X29.1, added 2026-12-27; template in `docs/SECURITY-DESIGN-REVIEW.md`)

**Assets**: the integrity of the interfaces an owner publishes (a contribution reaches the owner's code), the dependency graph (a hostile update must not break or redirect a dependent), each extension's own grants, tenant data reachable through an owner.

**Trust boundaries**: contributor to owner (a contribution is untrusted data produced by another party); extension to extension (the shell realm today, frames after docs/adr/0002 section 15); publisher to tenant (signature, signer pinning, revocation).

**Attackers and abuse cases**:
1. A hostile contributor sends a contribution that is valid against the schema but harmful to the owner's code (markup in a title, a huge array, `__proto__` keys, a URL the owner will fetch). *Control*: schema validation on the server and in the shell, size and depth caps, handlers receive frozen copies; owners treat contributions as untrusted data (no `innerHTML`, no fetch of contributed URLs without their own allowlist). *Gap*: schemas compile with a loader that can read local files (S-015); no caps are stated in this ADR (add: contribution at most 64 KB, depth 16, 1000 per point per extension).
2. A hostile extension declares `provides.points` for an id owned by someone else (point id squatting). *Control*: the shell and the server check `provides` ownership. *Gap*: ownership is first come first served; with S-004 it follows the pinned signer and namespace (first-party prefixes only for first-party keys).
3. A dependency update removes or changes a point so dependents misbehave, or a hostile update of a dependency is installed because dependents allow a wide range. *Control*: the graph is re-checked on update and rollback. *Gap*: the check does not consider the signer of the new version (S-004) or revocation of the dependency in range (S-005): add both to `CheckInstall`.
4. "Permissions are computed over the set; an extension never gains a dependency's permissions" is true for the permission list but not for web code, which holds the viewer's session (S-002). The statement is accurate only after the sandboxed runtime; until then a contributor's code can act through the owner's data.
5. Optional dependencies enable contributions silently: *Control*: the admin dialog lists which optional contributions are active; this must show the contributor's signer.

**STRIDE summary**: spoofing (id and point ownership, S-004), tampering (contribution data, integrity list S-007), repudiation (audit of cascade and dependent changes exists), information disclosure (an owner receiving contributions it did not expect: schema declared by the owner only), denial of service (contribution volume caps), elevation (S-002, S-004).

**Amendments required by the review**: (a) one `CheckInstall` function for every install path, including dependency resolution, signer and revocation checks (X30.10, X30.5, X30.6); (b) contribution size and depth caps declared here and enforced in `manifest.CompilePointSchema` users; (c) deny-all schema loader (X30.15); (d) points registry in the shell is internal to the shell and handed to extensions only as frozen copies (already true), and after S-002 contributions cross the bridge as data.

**Response plan**: a vulnerable owner or contributor version is revoked by range; dependents that cannot work without it are marked `blocked` with the advisory id; authors **bump, rebuild, re-sign** (`docs/SECURITY-POLICY.md` section 5).

