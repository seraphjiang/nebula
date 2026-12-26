// Builds the queries the Trace extension sends through POST /v1/query, per datasource type. Nothing is concatenated from raw user text:
// PPL pieces go through the scanner helpers (quoted literals, field references), ClickHouse SQL uses {name:Type} bound parameters.
// Ids that end up inline (the Explorer link for ClickHouse) are validated hex first.
import { fieldRef, stringLiteral } from "../../../_shared/src/ppl";
import { TRACE_ID_RE } from "./model";

export type Backend = "opensearch" | "clickhouse";
export const BACKENDS: Backend[] = ["opensearch", "clickhouse"];
export const LANG_OF: Record<Backend, "ppl" | "sql"> = { opensearch: "ppl", clickhouse: "sql" };
export interface Sources { traces: string; logs: string }
export const DEFAULT_SOURCES: Record<Backend, Sources> = {
  opensearch: { traces: "otel-traces-demo", logs: "otel-logs-demo" },
  clickhouse: { traces: "otel.otel_traces", logs: "otel.otel_logs" },
};
const SOURCE_RE: Record<Backend, RegExp> = { opensearch: /^[A-Za-z0-9_][A-Za-z0-9_.*-]{0,127}$/, clickhouse: /^[A-Za-z_]\w{0,63}(\.[A-Za-z_]\w{0,63})?$/ };
export const validSource = (b: Backend, s: string) => SOURCE_RE[b].test(s);
export const TAG_KEY_RE = /^[A-Za-z0-9_][A-Za-z0-9_.:\/-]{0,127}$/;

export interface Filters { service: string; operation: string; minMs?: number; maxMs?: number; status: "any" | "error" | "ok"; tags: { key: string; value: string }[]; limit: number }
export const EMPTY_FILTERS: Filters = { service: "", operation: "", status: "any", tags: [], limit: 25 };

export type Param = string | number | boolean;
export interface Req {
  language: "ppl" | "sql"; text: string; params?: Record<string, Param>; shape?: "trace"; traceColumns?: Record<string, string>;
  /** PPL needs the time field to apply the range; SQL uses {from} and {to} itself. */
  timeField?: string; maxRows: number;
  /** false: the request has no time range (by trace id). */
  ranged: boolean;
}
const OS_TRACE_COLUMNS = { traceId: "trace_id", spanId: "span_id", parentSpanId: "parent_span_id", serviceName: "service", operation: "name", startTime: "@timestamp", durationMs: "duration_ms", status: "status_code", kind: "kind", attributes: "attributes" };
// the dependency sample does not select the attributes column
const { attributes: _omit, ...OS_SPAN_COLUMNS } = OS_TRACE_COLUMNS;
const TIME_FIELD = "@timestamp";

export function checkSource(b: Backend, s: string, what: string): string {
  if (!validSource(b, s)) throw new Error(`${what} "${s}" is not a valid ${b === "opensearch" ? "index name" : "table name (table or database.table)"}`);
  return s;
}
export function checkFilters(f: Filters): Filters {
  const num = (v: number | undefined, n: string) => { if (v !== undefined && !(Number.isFinite(v) && v >= 0)) throw new Error(`${n} must be a number of milliseconds, 0 or more`); };
  num(f.minMs, "Min duration"); num(f.maxMs, "Max duration");
  if (f.minMs !== undefined && f.maxMs !== undefined && f.minMs > f.maxMs) throw new Error("Min duration is above max duration");
  if (f.tags.length > 8) throw new Error("At most 8 tags");
  for (const t of f.tags) if (!TAG_KEY_RE.test(t.key)) throw new Error(`"${t.key}" is not a valid tag key`);
  if (f.service.length > 256 || f.operation.length > 512) throw new Error("Service or operation name is too long");
  return { ...f, limit: Math.max(1, Math.min(200, Math.floor(f.limit) || 25)) };
}
/** "key=value" lines or commas to tags; entries without "=" are ignored by the caller's validation message. */
export function parseTags(s: string): { key: string; value: string }[] {
  return s.split(/[\n,]+/).map((x) => x.trim()).filter(Boolean).map((x) => { const i = x.indexOf("="); return i > 0 ? { key: x.slice(0, i).trim(), value: x.slice(i + 1).trim() } : { key: x, value: "" }; });
}

function ppl(parts: (string | null)[]): string { return parts.filter(Boolean).join(" | "); }
function must<T>(v: T | null, what: string): T { if (v === null) throw new Error(`${what} cannot be written into a query (control characters or backticks are not allowed)`); return v; }

/** PPL conditions for the span filters, joined with `and`. */
function pplConds(f: Filters): string[] {
  const c: string[] = [];
  if (f.service) c.push(`service = ${must(stringLiteral(f.service), "The service name")}`);
  if (f.operation) c.push(`name = ${must(stringLiteral(f.operation), "The operation name")}`);
  if (f.minMs !== undefined) c.push(`duration_ms >= ${f.minMs}`);
  if (f.maxMs !== undefined) c.push(`duration_ms <= ${f.maxMs}`);
  if (f.status === "error") c.push("status_code = 'ERROR'"); else if (f.status === "ok") c.push("status_code != 'ERROR'");
  for (const t of f.tags) c.push(`${must(fieldRef("attributes." + t.key), "The tag key")} = ${must(stringLiteral(t.value), "The tag value")}`);
  return c;
}

/** Traces matching the span filters, one row per trace: traceId, startTime, durationMs, spans, errors, (ClickHouse also services, rootService, rootOperation). */
export function searchReq(b: Backend, src: Sources, filters: Filters): Req {
  const f = checkFilters(filters), t = checkSource(b, src.traces, "Trace source");
  if (b === "opensearch") {
    const c = pplConds(f);
    return { language: "ppl", timeField: TIME_FIELD, ranged: true, maxRows: f.limit, text: ppl([`source=${t}`, c.length ? `where ${c.join(" and ")}` : null,
      "eval err = if(upper(status_code) = 'ERROR', 1, 0)", "stats count() as spans, sum(err) as errors, max(duration_ms) as durationMs, min(@timestamp) as startTime by trace_id",
      "rename trace_id as traceId", "sort - startTime", `head ${f.limit}`]) };
  }
  const conds = ["Timestamp >= {from:DateTime64(3)}", "Timestamp <= {to:DateTime64(3)}"], params: Record<string, Param> = {};
  if (f.service) { conds.push("ServiceName = {service:String}"); params.service = f.service; }
  if (f.operation) { conds.push("SpanName = {operation:String}"); params.operation = f.operation; }
  if (f.minMs !== undefined) { conds.push("Duration >= {minMs:Float64} * 1000000"); params.minMs = f.minMs; }
  if (f.maxMs !== undefined) { conds.push("Duration <= {maxMs:Float64} * 1000000"); params.maxMs = f.maxMs; }
  if (f.status === "error") conds.push("StatusCode = 'ERROR'"); else if (f.status === "ok") conds.push("StatusCode != 'ERROR'");
  f.tags.forEach((tg, i) => { conds.push(`SpanAttributes[{tk${i}:String}] = {tv${i}:String}`); params["tk" + i] = tg.key; params["tv" + i] = tg.value; });
  return { language: "sql", ranged: true, maxRows: f.limit, params, text:
    `SELECT TraceId AS traceId, min(Timestamp) AS startTime, (max(toUnixTimestamp64Nano(Timestamp) + Duration) - min(toUnixTimestamp64Nano(Timestamp))) / 1000000 AS durationMs, ` +
    `count() AS spans, countIf(StatusCode = 'ERROR') AS errors, uniqExact(ServiceName) AS services, argMin(ServiceName, Timestamp) AS rootService, argMin(SpanName, Timestamp) AS rootOperation ` +
    `FROM ${t} WHERE TraceId IN (SELECT TraceId FROM ${t} WHERE ${conds.join(" AND ")}) GROUP BY TraceId ORDER BY startTime DESC LIMIT ${f.limit}` };
}

/** OpenSearch only: the root spans of the listed traces (the PPL aggregate cannot say which span is the root). */
export function rootsReq(b: Backend, src: Sources, ids: string[]): Req | null {
  const good = ids.filter((id) => TRACE_ID_RE.test(id)); // a stray id in a result is skipped, never written into a query
  if (b !== "opensearch" || !good.length) return null;
  const t = checkSource(b, src.traces, "Trace source");
  const lits = good.slice(0, 200).map((id) => `trace_id = '${id}'`);
  return { language: "ppl", timeField: TIME_FIELD, ranged: true, maxRows: good.length, text: ppl([`source=${t}`, `where ${lits.join(" or ")}`, "where parent_span_id = ''", "fields trace_id, service, name, duration_ms"]) };
}

/** All spans of one trace as a trace-shaped frame. No time range: the id is enough. */
export function traceReq(b: Backend, src: Sources, id: string): Req {
  if (!TRACE_ID_RE.test(id)) throw new Error("not a trace id: " + id);
  const t = checkSource(b, src.traces, "Trace source");
  if (b === "opensearch") return { language: "ppl", shape: "trace", traceColumns: OS_TRACE_COLUMNS, ranged: false, maxRows: 5000, text: ppl([`source=${t}`, `where trace_id = '${id}'`, "sort @timestamp", "head 5000"]) };
  return { language: "sql", shape: "trace", ranged: false, maxRows: 5000, params: { traceId: id }, text:
    `SELECT TraceId AS traceId, SpanId AS spanId, ParentSpanId AS parentSpanId, ServiceName AS serviceName, SpanName AS operation, Timestamp AS startTime, Duration / 1000000 AS durationMs, StatusCode AS status, SpanKind AS kind, SpanAttributes AS attributes ` +
    `FROM ${t} WHERE TraceId = {traceId:String} ORDER BY Timestamp LIMIT 5000` };
}

/** Log lines of a trace (and optionally one span). `inline` writes the (validated hex) ids into the text, for a link to the Explorer, which has no parameters. */
export function logsReq(b: Backend, src: Sources, id: string, spanId?: string, inline = false): Req {
  if (!TRACE_ID_RE.test(id) || (spanId && !TRACE_ID_RE.test(spanId))) throw new Error("not a trace or span id");
  const t = checkSource(b, src.logs, "Log source");
  if (b === "opensearch") return { language: "ppl", ranged: false, maxRows: 200, text: ppl([`source=${t}`, `where trace_id = '${id}'${spanId ? ` and span_id = '${spanId}'` : ""}`, "sort @timestamp", "head 200"]) };
  const where = inline ? `TraceId = '${id}'${spanId ? ` AND SpanId = '${spanId}'` : ""}` : `TraceId = {traceId:String}${spanId ? " AND SpanId = {spanId:String}" : ""}`;
  return { language: "sql", ranged: false, maxRows: 200, ...(inline ? {} : { params: { traceId: id, ...(spanId ? { spanId } : {}) } }), text:
    `SELECT Timestamp, ServiceName AS service, SeverityText AS severity, Body AS body, SpanId AS span_id FROM ${t} WHERE ${where} ORDER BY Timestamp LIMIT 200` };
}

/** Per service over the range: requests (server spans), errors, avg and percentiles of the duration in ms. */
export function redReq(b: Backend, src: Sources): Req {
  const t = checkSource(b, src.traces, "Trace source");
  if (b === "opensearch") return { language: "ppl", timeField: TIME_FIELD, ranged: true, maxRows: 100, text: ppl([`source=${t}`, "where kind = 'SERVER'", "eval err = if(upper(status_code) = 'ERROR', 1, 0)",
    "stats count() as requests, sum(err) as errors, avg(duration_ms) as avgMs, percentile(duration_ms, 50) as p50, percentile(duration_ms, 95) as p95, percentile(duration_ms, 99) as p99 by service", "sort - requests"]) };
  return { language: "sql", ranged: true, maxRows: 100, text:
    `SELECT ServiceName AS service, count() AS requests, countIf(StatusCode = 'ERROR') AS errors, avg(Duration) / 1000000 AS avgMs, quantile(0.5)(Duration) / 1000000 AS p50, quantile(0.95)(Duration) / 1000000 AS p95, quantile(0.99)(Duration) / 1000000 AS p99 ` +
    `FROM ${t} WHERE SpanKind = 'SERVER' AND Timestamp >= {from:DateTime64(3)} AND Timestamp <= {to:DateTime64(3)} GROUP BY ServiceName ORDER BY requests DESC LIMIT 100` };
}

/** The latest spans in the range, enough columns to see which service called which. */
export function spansReq(b: Backend, src: Sources, limit = 5000): Req {
  const t = checkSource(b, src.traces, "Trace source"), n = Math.max(1, Math.min(10000, Math.floor(limit)));
  if (b === "opensearch") return { language: "ppl", shape: "trace", traceColumns: OS_SPAN_COLUMNS, timeField: TIME_FIELD, ranged: true, maxRows: n, text: ppl([`source=${t}`, "sort - @timestamp", `head ${n}`, "fields trace_id, span_id, parent_span_id, service, name, @timestamp, duration_ms, status_code, kind"]) };
  return { language: "sql", shape: "trace", ranged: true, maxRows: n, text:
    `SELECT TraceId AS traceId, SpanId AS spanId, ParentSpanId AS parentSpanId, ServiceName AS serviceName, SpanName AS operation, Timestamp AS startTime, Duration / 1000000 AS durationMs, StatusCode AS status, SpanKind AS kind ` +
    `FROM ${t} WHERE Timestamp >= {from:DateTime64(3)} AND Timestamp <= {to:DateTime64(3)} ORDER BY Timestamp DESC LIMIT ${n}` };
}

/** A link into the Explorer with the same logs query (it opens the query, it does not run it). */
export function explorerLink(datasourceId: string, b: Backend, src: Sources, id: string, spanId?: string): string {
  const r = logsReq(b, src, id, spanId, true);
  const p = new URLSearchParams({ ds: datasourceId, lang: r.language, q: r.text, from: "now-24h", to: "now" });
  return "/explorer?" + p;
}
