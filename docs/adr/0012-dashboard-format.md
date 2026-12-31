# ADR 0012: dashboard format (own v2, Perses, Grafana JSON)

Status: proposed (backlog G11.1), 2026-12-31. Decision record only; no code changes in this lane. Closes the M7.3 note (the saved-object import question). Related: ADR 0002 (visualizations as extensions, section 5 is where the v2 panel was decided), ADR 0004 (sharing: who may open a dashboard is not part of the document), ADR 0007 (query engine: panels run through `POST /v1/query`), `docs/MIGRATION.md` (importers), `docs/PROVISIONING.md` (G7.1 will write dashboards), `docs/REFERENCES.md` (reference notes on Perses and Grafana).

## 1. Context

The dashboard document is a public contract. Four writers produce it and four readers consume it, and each new tool that builds on it makes a later change more expensive: the Dashboards extension (editor, import and export of a file), the migration importers (Grafana, OpenSearch Dashboards, Splunk), provisioning (G7.1, not built), and agents (nothing writes dashboards for them today, but the agent context already names dashboards). The format needs one recorded decision before G7.1, G11.2 (schema file) and G11.3 (datasource variable, repeat) build on it. The facts below come from the repository as of this date.

1. **What exists (schema version 2).** `extensions/_shared/src/panel-model.ts` is the reference implementation and `extensions/_shared/src/models.ts` holds the v1 model. A dashboard is `{id, name, description?, tags?, timeRange {from,to}, panels[], variables[], requires[], schemaVersion: 2, updatedAt}`. A panel is `{id, title, description?, viz {type, version?, options}, queries[] {ref, datasourceId, language?, query (any JSON), maxRows?}, x, y, w, h, timeRange?}` on a 12 column grid. A variable is `{name, label?, kind: custom|text|query, source? {datasourceId, language, text}, options?, multi?, default}`; `$name` and `${name}` in query text are replaced (the server binds them for panels that run through `/v1/query`). `requires` lists the visualization type ids used, recomputed on every save, so an import can say which packs to install first. The file envelope is `{kind: "nebula.dashboard", schemaVersion, dashboard}` (`EXPORT_KIND`).
2. **Where it lives.** A dashboard is one JSON value under the managed key `dashboards:<id>` of the extension `nebula.dashboards` (`core/server/extkv/managed.go`, type `nebula.dashboards.dashboard`), so access follows the authorization engine (private by default, shareable, ADR 0004). The server stores it as an opaque value of at most 256 KiB (`extstorage.max_value_bytes`); it does not validate the shape. Validation is TypeScript only (`parseV2`, `importDashboardV2`, tests `tests/ext/panel-model.test.mjs`); there is no file in `schema/` and no server or CLI check.
3. **Versioning today.** `schemaVersion` is an integer in the envelope and in the dashboard. A v1 document is mapped to v2 in memory (`upgradeDashboard`) and rewritten only on an explicit save; a file with a higher version than the build understands is refused with "Update Nebula and try again"; `downgradeDashboard` writes v1 only when every panel is one of the three built-in types. There is no written rule for what counts as a change that needs a bump.
4. **Import.** `core/migrate/dashboards` converts Grafana JSON, OpenSearch Dashboards ndjson and Splunk classic XML into the v2 document plus a report (`POST /v1/migrate/dashboards/import`, `docs/MIGRATION.md`). Queries go through the translator seam (to PromQL, PPL, SQL and so on); a panel whose query cannot be translated is not emitted and is listed under `dashboard.migration.skipped`; an unknown visualization becomes a placeholder panel and a `requires` entry. The Go output extends v2 additively: `panel.migration`, `dashboard.migration`, `dashboard.datasources` (placeholders `placeholder:<name>` that must be bound before saving) and legacy keys on variables (`type`, `query`). Two gaps are visible in the code and belong to G11.2: `parseV2` rebuilds the dashboard object and drops `migration` and `datasources` (panel level `migration` survives), and it reads an unknown variable `kind` as `custom` instead of refusing it.
5. **Not in the document, on purpose.** Who may open or edit it (the managed model), the datasources themselves (provisioned separately), alert rules (alerting extension), and the code of a visualization (ADR 0002: a panel stores the type id, its version and an options object, never code).

The question: keep growing our own document, or adopt Perses (a CNCF project with a published dashboard schema) or the Grafana dashboard JSON as the stored and provisioned format.

## 2. Options

### A. Own v2, versioned, with a published schema (recommended)

Keep the document as it is, write down a versioning rule (section 3), publish `schema/dashboard.schema.json` (G11.2), and keep importers one way (foreign formats into v2).

- *Migration cost:* none for stored data, the extension, the importers or the tests. The work is the schema file, the contract tests and closing the two gaps in item 4.
- *Fidelity:* exact for what Nebula can draw, since the document is what the editor edits. Foreign formats lose what Nebula has no equivalent for, and the importers already say so in a report.
- *Schema validation (G11.2):* the structure is small and closed (about ten objects), and the only open parts are `viz.options` (owned by the type's options schema, ADR 0002) and `queries[].query` (owned by the datasource type or query language). A JSON Schema with `additionalProperties: false` on the dashboard and panel and open objects for those two covers it, so the schema can be enforced by the same contract test that already runs against the golden importer outputs.
- *Agent friendliness:* a panel is one self contained object with its queries and its position inline. A model can write one panel without reaching into a second place to keep two lists in step. There is no reference syntax.
- *License:* ours. We copy no schema text from another project.
- *Cost of choosing it:* we own the format forever, and a user with Perses or Grafana tooling cannot apply their files directly. That is acceptable because no such flow exists today and the importers cover the one that matters (moving off Grafana, OpenSearch Dashboards or Splunk).

### B. Perses as the stored and provisioned format

Perses (Apache-2.0, CNCF) dashboards are resources `{kind: Dashboard, metadata {name, project}, spec {display, datasources, variables, panels, layouts, duration, refreshInterval}}`. Panels are a map by key, each with a plugin `{kind, spec}` and a list of queries that are themselves plugins; the layout is a separate list of grid items that point to a panel by a `$ref`. Details here are from the reference notes in `docs/REFERENCES.md` and from memory of the project's public documentation; check them against the current Perses release before relying on them.

- *Migration cost:* high. Every stored dashboard, the editor, the import and export code, the sample dashboards, the importers' output, and the UI tests change shape. A reader of old files stays for as long as stored documents exist.
- *Fidelity:* plugin kinds are Perses names (a time series chart, a Prometheus query). Perses has plugins for a subset of backends; Nebula's query languages (PPL, SQL over ClickHouse, OpenSearch DSL) would need plugin kinds that Nebula defines itself, so the schema we would publish would be Perses shaped but not Perses compatible. Visualization type ids (ADR 0002) would map to Perses panel plugin kinds through a table that never covers third party types. Per panel time range, `requires`, `language` and the migration provenance have no home and would be extensions.
- *Schema validation:* the core schema exists, but validating a Nebula dashboard still means our own plugin schemas, so most of the validation work of G11.2 stays.
- *Agent friendliness:* the split between a panel map and a layout list joined by `$ref` is an easy place for a model to write a dangling reference, and a reference syntax is something our other closed schemas deliberately avoid (the settings subset of G9.1 refuses `$ref`).
- *License:* Apache-2.0, no obstacle, and CNCF governance is a plus for a public contract.
- *Upside:* an existing GitOps story (`percli`, Kubernetes resources) and a community that may write dashboards in the format.

### C. Grafana dashboard JSON as the stored and provisioned format

Grafana's classic JSON (`schemaVersion`, `panels[]` with `gridPos` on a 24 column grid, `targets`, `templating.list`, `fieldConfig` and `options` per plugin) is the most widely produced format. Grafana is also moving to a Kubernetes style resource schema (`dashboard.grafana.app`), which `docs/REFERENCES.md` marks as unverified.

- *Migration cost:* the highest. The format is defined by Grafana's panel plugins and data source plugin ids; a dashboard that stores `targets` with a Grafana data source uid and plugin specific query fields is a different model from a panel that carries a Nebula datasource id, a language and a query object the server runs and binds.
- *Fidelity:* we would store what we cannot run. The importer today exists because a faithful copy is impossible: queries must be translated and some are skipped (`dashboard.migration.skipped`). Adopting the format wholesale would move that loss from import time to every read.
- *Schema validation:* the classic format has no single published JSON Schema that matches what Grafana accepts (check this before relying on it); it drifts with Grafana releases and plugins.
- *Agent friendliness:* large documents with many version dependent fields; models write them well from memory and wrongly in detail.
- *License:* Grafana itself is AGPL-3.0 and its Foundation SDK is Apache-2.0 (verify before copying anything). A dashboard file is user data and the importer reads user supplied files without copying Grafana code, so import is not affected; copying Grafana's schema files or code into Nebula would need a license review, which is another reason not to build on them.
- *Upside:* none that import does not already give.

### D. Own v2 now, plus a Perses importer and exporter later (the way option A can grow)

Not an alternative to A but its extension: keep A as the canonical format, and add Perses as a foreign format on the existing `dashboards.importer` and `migration.dashboard-importer` points (an extension, no core change), with the same report. Export to Perses is possible only for the subset Perses can express and would say what was left out. Decide when there is demand (section 6).

## 3. Decisions

1. **The canonical, stored, provisioned and agent written format is the own dashboard document, schema version 2, as option A.** It is the only format the Dashboards extension reads and writes. The envelope stays `{kind: "nebula.dashboard", schemaVersion, dashboard}`. The REFERENCES note that proposed a Perses style `kind/metadata/spec` envelope for dashboards is superseded by this decision for dashboards; correlations and other objects are decided on their own.
2. **Foreign formats are inputs, never storage.** Grafana, OpenSearch Dashboards and Splunk (existing) and Perses (optional, later, option D) are converted into v2 with a report that names what was lost. There is no Grafana export. A Perses export is allowed only as a lossy one with the same kind of report.
3. **Versioning rule.** `schemaVersion` is an integer of the document format, independent of the Nebula release.
   - *No bump (additive):* a new optional field whose absence means the old behavior; a new optional key in `viz.options` or in a query (those belong to their owners and carry their own versions). A reader preserves an unknown key on a round trip; provisioning and an agent write refuse it (strict mode, decision 4).
   - *Bump (N to N+1):* a new required field; a changed meaning of an existing field; a **new value of an existing closed enum that an older reader would misread** (for example a variable `kind`, because today an unknown kind is read as `custom` and would silently lose its meaning); a removed or renamed field.
   - *Readers:* a build reads versions up to its own and upgrades older ones in memory, writing the new version only on an explicit save (as v1 to v2 does now). A document with a higher version is refused with the existing message. Every bump ships the upgrader N-1 to N, a golden file of the old version that must still load, and a downgrade only for documents that do not use anything new (`downgradeDashboard` is the model).
   - *Consequence for G11.3:* a `datasource` variable kind and a repeat setting on a panel are new enum values and new behavior, so they ship as `schemaVersion: 3` with an automatic 2 to 3 upgrade and no downgrade for dashboards that use them. Until then v2 stays as it is.
4. **Strict on write paths, tolerant on stored data.** Provisioning (G7.1), the API write of an agent, and `nebula dashboard validate` (G11.2) refuse unknown keys at the dashboard, panel, variable and query objects (except the documented extension keys `migration` and `datasources`), unknown enum values, a `$ref`, duplicate ids and duplicate variable names. A stored document from an older build is read leniently and shown as it is. The reader must preserve `migration` and `datasources` on a round trip (today `parseV2` drops the dashboard level ones: a G11.2 fix).
5. **What stays out of the document, now and in v3.** Sharing and ownership (managed model), datasource definitions and credentials (a dashboard names a datasource id or a `placeholder:`, never a connection setting), alert rules, code of any kind (no expressions beyond `$name` substitution, no script fields, no HTML except the markdown the text panel already renders), visualization option schemas (type owned), folders (a tag and a name, as today), annotations and library panels (not in v2; add only with a bump and a use case), and any reference mechanism (`$ref`, includes, remote URLs). A field a panel type needs lives in `viz.options`.
6. **Limits become part of the schema (G11.2):** the 256 KiB document value cap, the grid of 12 columns, id patterns (`^[A-Za-z0-9][A-Za-z0-9._-]*$` for panel ids, the existing pattern for dashboard ids), variable names (`^[A-Za-z_][A-Za-z0-9_]{0,30}$`), at most 200 options per custom variable, query text of a query variable at most 4096 characters. A panel count cap and a query count cap per panel are added with the schema so a document cannot be a bomb for the validator or the page.
7. **Who writes it, and how:**
   - *Provisioning (G7.1):* `dashboards:` entries are the `dashboard` object itself (inline) or `file:` pointing at an export. Matching by `id`. Idempotent: a second apply is a no-op, and the comparison is on the canonical JSON with `updatedAt` excluded. Validated against the schema before any request, then written through the public API of the Dashboards extension's storage (the managed key), not a back door. The `provisioned` mark of G7.2 is a property of the storage record, not a field of the document.
   - *Import:* the existing path (`POST /v1/migrate/dashboards/import`), unchanged. Output is validated against the same schema in the importer contract tests (G11.2). The saved copy never contains an unbound `placeholder:`.
   - *Agents:* an agent produces a v2 `dashboard` object and the same validator checks it. The result is shown in the editor's import dialog and a person saves it with their own rights and sharing defaults; an agent never writes with admin rights straight into storage. An MCP tool for this is a G-task of its own and is not built here.
   - *Humans:* the editor and export, unchanged.
8. **Server side validation is a later step through G10.1.** G11.2 puts the schema in `schema/` and enforces it in tests and the CLI. When G10.1 (`contributes.objects`, typed objects with a schema) exists, the dashboard becomes an object kind that uses this schema and the server rejects an invalid write. This ADR does not require G10.1; it requires only that the schema file be written so it can be used as that kind's schema (plain JSON Schema, no references, no features outside the subset the server's validator supports).
9. **M7.3 note closed.** "OSD saved-object import decision (only the Nebula JSON format imports today)" is answered: OpenSearch Dashboards exports (ndjson), Grafana JSON and Splunk classic XML import through `core/migrate/dashboards` (delivered in M9.4, tests `TestGrafana`, `TestOSD`, `TestSplunkClassic`), and the stored format is the own v2 document. No saved-object model is adopted (BACKLOG G10 is not that either).

## 4. Consequences

- G11.2 has a clear target: describe the v2 document as it is, with the two gaps fixed (round trip of `migration` and `datasources`; unknown variable `kind` refused instead of read as `custom`), and run it against every golden dashboard and every importer output. Importer variables carry legacy keys (`type`, `query`); the schema either lists them as optional documented keys or the importer stops emitting them, decided in G11.2 with the golden files.
- G7.1 can start after G11.2 as the backlog already says, with the file shape of decision 7.
- G11.3 is `schemaVersion: 3`, not an addition to 2, and needs the first real upgrader under the new rule; that is a feature, since it exercises the rule before anyone depends on it.
- We carry the cost of a format of our own: documentation (`docs/INTERFACES.md` gets a section when the schema lands), the contract tests, and answering "why not Perses" with this ADR.
- Nothing about stored dashboards changes today. No migration, no new config keys, no API.

## 5. What would change the recommendation

- **Demand for GitOps with existing Perses tooling** (named operators who run `percli` or the Perses operator and want to apply the same files to Nebula): add the Perses importer (option D) first. Move to option B only if Nebula's datasource types gain Perses plugin kinds that the Perses project accepts, so that a file could apply to both; that would also need a layout and panel mapping that keeps `requires` and per panel time range.
- **Perses or Grafana publish a stable, versioned, vendor neutral dashboard schema that expresses datasource specific queries as opaque payloads** (a field `query` the plugin owns, with the datasource named by id) and several other products adopt it: re-open, because then the cost of being different is a real interoperability loss and not only a naming difference. Grafana's `dashboard.grafana.app` resource schema is the one to watch; `docs/REFERENCES.md` still marks it as unverified.
- **A license finding** on copying any schema text (we copy none now) does not change the choice, but a license problem with reading Grafana files at import would; there is none known.
- **Agents writing dashboards in volume with poor results** from the inline panel form: add a compact authoring form (a builder in the SDK, the REFERENCES idea) that compiles to the same v2 document, rather than a second stored format.
- **The saved-object model** (OpenSearch Dashboards style references between saved searches, visualizations and dashboards) being requested by users: that is a G10 question (typed objects) and would not change the dashboard document, which inlines its panels and queries on purpose.

## 6. Tasks

| Task | Size | What | Needs |
|---|---|---|---|
| G11.2 | M | `schema/dashboard.schema.json` embedded like the manifest schema; contract tests (golden dashboards, importer outputs, the two gaps of section 1); `nebula dashboard validate` | this ADR |
| G7.1 | M | `dashboards:` in the provisioning file (decision 7) | G11.2 |
| G11.3 | M | datasource variable kind and repeat panel as `schemaVersion: 3` with the 2 to 3 upgrader | G11.2 |
| G10.1 | M | typed objects; the dashboard becomes a kind with this schema (decision 8) | G11.2 |
| (later) | S | Perses importer as an extension on the existing points (option D) | demand |
