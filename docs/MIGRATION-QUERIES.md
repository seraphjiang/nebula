# Migrating queries and dashboards

Part of the migration feature (`docs/MIGRATION.md` covers the data engine). This document covers M9.3 (query translation) and M9.4 (dashboard import).

- Translators: `core/migrate/translate/{spl,dsl,promql,clickhouse}`; shared types, registry, quoting and the engine adapter in `core/migrate/translate`; `core/migrate/translate/all` registers everything.
- Dashboard importers: `core/migrate/dashboards/{grafana,osd,splunk}`; shared model, session and layout in `core/migrate/dashboards`; `core/migrate/dashboards/all` registers them.
- Both register into `migrate.Default` (owner `builtin`) through `RegisterTranslator` and `RegisterImporter`. Each translator or importer is its own package with a small descriptor, so it can later be contributed by a separate extension (ADR 0001).

## Command line

```
nebula migrate queries translate --from spl --to ppl --file q.spl [--hint index=otel-logs] [--json]
nebula migrate dashboards import --from grafana --file dash.json --out dashboards.json [--hint table.logs=otel.otel_logs]
```

`--from` for queries: `spl`, `lucene`, `kql`, `dsl` (OpenSearch query DSL JSON), `promql`, `clickhouse`. `--to`: `ppl`, `sql`, `promql`, `clickhouse` (see the matrix). Query text comes from `--file` (or `-`/stdin) or `--query`. The translated text goes to stdout; warnings, unsupported constructs (with line:column) and the confidence go to stderr (or all of it as JSON with `--json`). Exit codes: 0 complete, 3 partial (something was not translated, review required), 1 failure, 2 usage.

`--from` for dashboards: `grafana`, `opensearch-dashboards` (alias `osd`, `kibana`), `splunk` (classic XML or Dashboard Studio JSON, detected from the content). The output file is a JSON array of Nebula dashboard export envelopes. The report lists each dashboard as `converted`, `converted-with-warnings` or `skipped`, followed by every non-exact item with its path (`dashboard:<name>/panel:<title>`) and reason.

## Rules for every translation

- Never silently change meaning. Anything that is approximated adds a warning with a position; anything with no equivalent is reported as unsupported and the text holds only the supported prefix (`Partial=true`).
- Confidence: 1.0 exact; lower with warnings; at most 0.3 when anything is unsupported (0.1 when more than two constructs are).
- Reports are capped at 100 entries per translation. Input is limited to 64 KiB; parser depth and term counts are capped (SPL depth 100, 500 search terms; Lucene 100 deep and 500 clauses; DSL 64; PromQL 200). Over the limit is an error, never a hang.
- String literals are quoted per target dialect (`translate.QuoteString`): PPL and OpenSearch SQL use double quotes and refuse a backslash directly before a quote and all control characters (the lexer's handling is ambiguous there); ClickHouse escapes `\`, `'`, newline, CR and tab and refuses other control characters. A refused literal makes the construct unsupported rather than emitting something injectable. Identifiers drop backticks and backslashes; numbers are validated.

## Hints

Passed as `--hint key=value` or as engine options. Plain: `index` (default PPL source), `table`, `timeField`, `bodyField`, `dialect` (`clickhouse` for SPL to ClickHouse SQL), `defaultOtel` (default true: built-in Splunk/Elastic names to OTel field names, `_time` to the time field, `_raw` to the body field), `pplParens` (use grouped conditions for PPL 3.x), `fieldMap` (JSON object). Prefixed maps: `field.<src>=<otel>`, `index.<src>`, `sourcetype.<src>` (becomes an index or a filter), `table.<src>`, `metric.<src>`.

## PPL target (measured against OpenSearch 2.17)

Conditions in `where` cannot use parentheses and `or` binds tighter than `and`, so boolean trees are rendered as a conjunction of disjunction groups (verified against the live count and by `TestRenderFlatMatchesTree`). With `pplParens` the standard grouped form is emitted. Not available in PPL 2.x and reported accordingly: `earliest`/`latest`/`first`/`last`/`values`/`list` aggregates, `case()`, `regexp()`, `tail`, `reverse`, `eventstats`, `fillnull`. `rare` takes no count (a given count becomes a warning). `top N field` works.

## Coverage matrix

| Source | Target | Supported | Reported unsupported or approximated |
|---|---|---|---|
| SPL | PPL (default), OpenSearch SQL, ClickHouse SQL (`dialect=clickhouse`) | search terms, `field=value`, wildcards, AND/OR/NOT, `index=`, `sourcetype=` (hints), `earliest`/`latest` (relative and absolute), `where`, `eval` (arithmetic, comparison, `if`, `len`, `lower`, `upper`, `substr`, `round`, `tonumber`, `tostring`, `coalesce`, `isnull`, `like`, `match`), `stats` (`count sum avg min max dc stdev var median perc<N>`) with `by`, `timechart span=`, `top`, `rare`, `sort`, `head`, `table`, `fields`, `rename`, `dedup`, `bin`/`bucket` span, `rex` (best effort) | `lookup`, `join`, `append`, `tail` (PPL 2.x), subsearches, `transaction`, `tstats`, `eventstats`, `fillnull`, `chart` options, `values`/`list`/`first`/`last` where the target lacks them; snap-to time (`@d`) is approximated with a warning |
| Lucene, KQL | PPL | terms, phrases, fields, ranges, wildcards, `exists`, AND/OR/NOT, grouping, KQL `field:value`, `field > n`, nested braces | regex, fuzzy, proximity, boosts, `_exists_` on objects, nested queries |
| OpenSearch DSL | PPL | `bool` (must, filter, should, must_not), `match`, `match_phrase`, `term`, `terms`, `range`, `exists`, `wildcard`, `prefix`, `query_string`, `multi_match`, `sort`, `_source`, `size`, aggregations `terms`, `date_histogram`, `histogram` with metric sub-aggregations | nested, regexp, fuzzy, script, geo, percolate, other aggregation types |
| PromQL | PromQL | validation, label-name rewrite through hints (e.g. `job` to `service.name`, in matchers, `by`, `without`, `on`, `ignoring`, `group_left/right`, `label_replace`, `label_join`, `count_values`), metric rename via `metric.<src>`, UTF-8 quoted names (warning for Prometheus 3 syntax) | unknown functions are unsupported, experimental functions warn |
| ClickHouse SQL | ClickHouse SQL | read-only validation (`SELECT`/`WITH`), table and column rewrite via `table.<src>` and `field.<src>`, `FORMAT` clause removed with a warning | `INSERT`, DDL, `INTO OUTFILE`, `SYSTEM`, and other non-read statements |

The fixtures under `core/migrate/translate/testdata` (golden outputs, regenerated with `go test ./core/migrate/translate/all -run TestFixtures -update`) are the authoritative per-construct list; the same corpus feeds `TestRobustness` (fuzz with a time bound).

## Dashboard import

Every importer maps to the Nebula dashboards format (`extensions/_shared/src/models.ts`, export envelope `nebula.dashboard`, schema version 1): 12 column grid, panel `viz` of `timeseries`, `table` or `stat`, and a query shaped for the connector kind (`{type:"range"|"instant", expr}` for Prometheus, `{type:"ppl", query}` for OpenSearch, `{sql}` for ClickHouse with `{from:DateTime64(3)}` and `{to:DateTime64(3)}` placeholders bound by Nebula).

| Source | Panels | Notes |
|---|---|---|
| Grafana JSON | timeseries, stat, table, bargauge, barchart, logs, heatmap (others skipped with a reason); rows (also collapsed and legacy) are flattened | Prometheus, ClickHouse and OpenSearch targets; macros (`$__rate_interval`, `$__interval`, `$__range`, `$__timeFilter` and friends) are expanded with documented fixed values and a warning; `__inputs` and datasource variables become datasource placeholders; extra targets go to `migration.extraQueries` (first target is used) |
| OpenSearch Dashboards ndjson | line, area, bar, metric, table, pie, markdown, saved searches | `panelsJSON`/`gridData` (48 columns) scaled to 12; index patterns resolved through references; filters and queries (Lucene/KQL) translated; markdown appended to the description |
| Splunk classic XML | chart, single, table, event, html | base searches resolved; form inputs become variables |
| Splunk Dashboard Studio JSON | ds.search, ds.chain, saved search data sources | absolute layout scaled to the grid; markdown appended to the description |

Datasource references are named placeholders (`placeholder:<name>`) listed under `datasources` in the dashboard so the operator binds them to real Nebula datasources after import.

### Additive fields (for the owner of `extensions/dashboards`)

Existing fields are unchanged; consumers that ignore the fields below keep working.

- Panel: `vizHint` (original type when it has no Nebula equivalent), `description`, `options`, `migration {source, originalType, language, original, status, notes, extraQueries}`.
- Dashboard: `variables` (carried as data only, not interpolated), `datasources [{name, kind, source, placeholder}]`, `migration {source, sourceId, skipped [{title, type, reason, query}]}`.

## Tests

- `go test ./core/migrate/...` runs unit, golden, injection, limit and fuzz tests offline.
- `NEBULA_DEVDATA=1 go test ./core/migrate/translate/all ./core/migrate/dashboards/all -run Live` validates against the dev stack read-only (`docs/DEVDATA.md`): translated PPL, SQL, PromQL and ClickHouse queries are executed and counts compared with `_count`; every converted dashboard panel is run. The ClickHouse password is read from `NEBULA_DEV_CH_PASSWORD` or the local dev env file and is never printed.
- `go test ./cmd/nebula -run 'MigrateQueries|MigrateDashboards'` covers the CLI.
