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
