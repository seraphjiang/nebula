// Pure logic of the Explorer: field statistics, histogram buckets, query rewriting, share links, saved query model.
// No DOM and no network, so everything here is unit tested (tests/ext/explorer.test.mjs).
export { splitPipes } from "../../../_shared/src/ppl";
import { histogram as pplHistogram, filter as pplFilter } from "../../../_shared/src/ppl";
import { cellText, frameLength, type Frame } from "@nebula/sdk";

export const LANGS = ["ppl", "sql"] as const;
export type Lang = (typeof LANGS)[number];
export const LANG_LABEL: Record<string, string> = { ppl: "PPL", sql: "SQL", promql: "PromQL" };
export interface Range { from: string; to: string }
export const DEFAULT_RANGE: Range = { from: "now-1h", to: "now" };
export const DEFAULT_TIME_FIELD = "@timestamp";

// ---------- frames ----------
export const shapeOf = (f: Frame): "table" | "timeseries" | "trace" => {
  const s = (f.meta as { shape?: string } | undefined)?.shape;
  return s === "timeseries" || s === "trace" ? s : "table";
};

export interface FieldStat { name: string; type: string; nonNull: number; distinct: number; top: { value: string; count: number; pct: number }[]; samples: boolean }
/** Per field of a frame: how many rows have a value, how many distinct values, and the most frequent ones. Objects are summarised, not counted. */
export function fieldStats(f: Frame, topN = 5): FieldStat[] {
  const n = frameLength(f);
  return f.fields.map((fld, i) => {
    const col = f.values[i] ?? [];
    let nonNull = 0;
    const counts = new Map<string, number>();
    const structured = fld.type === "json";
    for (let r = 0; r < n; r++) {
      const v = col[r];
      if (v === null || v === undefined || v === "") continue;
      nonNull++;
      if (!structured) { const k = cellText(v); counts.set(k, (counts.get(k) ?? 0) + 1); }
    }
    const top = [...counts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, topN).map(([value, count]) => ({ value, count, pct: nonNull ? Math.round((count / nonNull) * 100) : 0 }));
    return { name: fld.name, type: fld.type, nonNull, distinct: counts.size, top, samples: n > 0 && nonNull < n };
  });
}

export const timeFieldOf = (f: Frame | undefined, preferred = DEFAULT_TIME_FIELD): string | undefined => {
  if (!f) return undefined;
  if (f.fields.some((x) => x.name === preferred && x.type === "time")) return preferred;
  return f.fields.find((x) => x.type === "time")?.name;
};

export interface Bucket { t: number; count: number }
/** Rows per time bucket, computed from a result that carries a time field (what the table shows, not the whole index). */
export function bucketRows(f: Frame, timeField: string, from: number, to: number, n = 40): Bucket[] {
  const i = f.fields.findIndex((x) => x.name === timeField);
  if (i < 0 || !(to > from)) return [];
  const width = (to - from) / n;
  const out: Bucket[] = Array.from({ length: n }, (_, k) => ({ t: from + k * width, count: 0 }));
  for (const v of f.values[i] ?? []) {
    const t = typeof v === "number" ? v : Date.parse(String(v));
    if (!Number.isFinite(t) || t < from || t > to) continue;
    out[Math.min(n - 1, Math.floor((t - from) / width))]!.count++;
  }
  return out;
}
/** Buckets from a `stats count() by span(...)` result: one number field and one time field. */
export function bucketsFromStats(f: Frame): Bucket[] {
  const ti = f.fields.findIndex((x) => x.type === "time"), ci = f.fields.findIndex((x) => x.type === "number");
  if (ti < 0 || ci < 0) return [];
  const out: Bucket[] = [];
  const n = frameLength(f);
  for (let r = 0; r < n; r++) {
    const t = Date.parse(String(f.values[ti]![r])), c = Number(f.values[ci]![r]);
    if (Number.isFinite(t) && Number.isFinite(c)) out.push({ t, count: c });
  }
  return out.sort((a, b) => a.t - b.t);
}

// ---------- time ----------
const UNIT_MS: Record<string, number> = { s: 1e3, m: 6e4, h: 36e5, d: 864e5, w: 6048e5 };
/** Absolute ms for "now", "now-15m" or an RFC 3339 time; NaN when it is none of them. */
export function parseTime(s: string, now = Date.now()): number {
  const t = s.trim();
  if (t === "now") return now;
  const m = /^now([+-])(\d+)([smhdw])$/.exec(t);
  if (m) return now + (m[1] === "-" ? -1 : 1) * Number(m[2]) * UNIT_MS[m[3]!]!;
  return /^\d{4}-\d\d-\d\d/.test(t) ? Date.parse(t) : NaN;
}
export function resolve(r: Range, now = Date.now()): { from: number; to: number } | null {
  const from = parseTime(r.from, now), to = parseTime(r.to, now);
  return Number.isFinite(from) && Number.isFinite(to) && to > from ? { from, to } : null;
}
/** A PPL span interval giving about 60 buckets for the range. */
export function intervalFor(ms: number, target = 60): string {
  const steps: [number, string][] = [[1e3, "1s"], [5e3, "5s"], [1.5e4, "15s"], [3e4, "30s"], [6e4, "1m"], [3e5, "5m"], [9e5, "15m"], [18e5, "30m"], [36e5, "1h"], [108e5, "3h"], [216e5, "6h"], [432e5, "12h"], [864e5, "1d"]];
  const want = ms / target;
  return (steps.find(([w]) => w >= want) ?? steps[steps.length - 1]!)[1];
}

/** Milliseconds of a span interval such as "5m" or "1h"; 0 when it is not one. */
export const intervalMs = (i: string): number => { const m = /^(\d+)([smhdw])$/.exec(i); return m ? Number(m[1]) * UNIT_MS[m[2]!]! : 0; };
/** Fill the empty buckets of a `stats ... by span()` result, so the histogram covers the whole range instead of stretching a few bars. */
export function densify(b: Bucket[], from: number, to: number, width: number, cap = 400): Bucket[] {
  if (!(width > 0) || (to - from) / width > cap) return b;
  const by = new Map(b.map((x) => [Math.floor(x.t / width) * width, x.count]));
  const out: Bucket[] = [];
  for (let t = Math.floor(from / width) * width; t <= to; t += width) out.push({ t, count: by.get(t) ?? 0 });
  return out;
}

// ---------- query rewriting ----------
// Done by the scanner in ppl.ts (quotes, brackets, comments understood), never by regex on the user's text.
/** The count-by-time query for a PPL search, or null when the text is not a plain search (it already aggregates or cuts rows, has comments, ...). */
export function histogramQuery(lang: string, text: string, timeField: string, interval: string): string | null {
  return lang === "ppl" ? pplHistogram(text, timeField, interval) : null;
}
/** Add `field = 'value'` (or !=) to a PPL search. Other languages, and text or values that cannot be quoted safely, return null: the filter is typed by hand. */
export function addFilter(lang: string, text: string, field: string, value: string, negate = false): string | null {
  return lang === "ppl" ? pplFilter(text, field, value, negate) : null;
}

// ---------- rows ----------
const TRACE_KEYS = ["trace_id", "traceId", "TraceId", "traceid", "trace.id"];
export function traceIdOf(row: Record<string, unknown>): string | undefined {
  for (const k of TRACE_KEYS) { const v = row[k]; if (typeof v === "string" && /^[0-9a-fA-F-]{8,64}$/.test(v)) return v; }
  return undefined;
}
export const TRACE_ROUTE = "/traces";
export const traceLink = (id: string, ds?: string) => `${TRACE_ROUTE}/${encodeURIComponent(id)}${ds ? "?ds=" + encodeURIComponent(ds) : ""}`;

/** Field names that carry a service name in OpenTelemetry-shaped logs and spans. */
const SERVICE_KEYS = ["service", "service.name", "service_name", "ServiceName", "serviceName"];
export function serviceOf(row: Record<string, unknown>): string | undefined {
  for (const k of SERVICE_KEYS) { const v = row[k]; if (typeof v === "string" && /^[\w.\- /:]{1,128}$/.test(v)) return v; }
  return undefined;
}
/** The Metrics page with a request-rate query for one service over the Explorer's time range (a PromQL label value is escaped, never concatenated raw). */
export function metricsLink(service: string, range: Range): string {
  const lit = service.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  const p = new URLSearchParams({ q: `sum by (service) (rate(http_requests_total{service="${lit}"}[5m]))`, from: range.from, to: range.to });
  return `/metrics?${p}`;
}
export interface Starter { label: string; text: string; lang: "ppl" | "sql" }
/** One-click starter queries for a datasource type, built from the same source name as the example query. */
export function startersFor(lang: string, example: string): Starter[] {
  if (lang === "sql") {
    const m = /FROM\s+([\w.\-]+)/i.exec(example);
    if (!m) return [];
    const t = m[1]!;
    return [
      { label: "Latest events", text: `SELECT * FROM ${t} LIMIT 100`, lang: "sql" },
      { label: "Count by service", text: `SELECT service, count(*) AS events FROM ${t} GROUP BY service ORDER BY events DESC LIMIT 20`, lang: "sql" },
    ];
  }
  const m = /source\s*=\s*([\w.*\-]+)/i.exec(example);
  if (!m) return [];
  const src = m[1]!;
  return [
    { label: "Latest events", text: `source=${src} | head 100`, lang: "ppl" },
    { label: "Errors only", text: `source=${src} | where severity_text = 'ERROR' | head 100`, lang: "ppl" },
    { label: "Count by service", text: `source=${src} | stats count() by service`, lang: "ppl" },
    { label: "Errors by service", text: `source=${src} | where severity_text = 'ERROR' | stats count() by service`, lang: "ppl" },
  ];
}

export interface SpanRow { traceId: string; spanId: string; parentSpanId: string; service: string; operation: string; startMs: number; durationMs: number; status: string; depth: number }
/** Spans of a trace frame ordered as a tree (parents before children, by start time) with depth, for a simple waterfall. */
export function spanRows(f: Frame, limit = 500): SpanRow[] {
  const idx = (n: string) => f.fields.findIndex((x) => x.name === n);
  const [ti, si, pi, sv, op, st, du, ss] = ["traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs", "status"].map(idx);
  const n = Math.min(frameLength(f), limit);
  const spans: SpanRow[] = [];
  for (let r = 0; r < n; r++) {
    const g = (i: number | undefined) => (i !== undefined && i >= 0 ? f.values[i]?.[r] : undefined);
    spans.push({ traceId: String(g(ti) ?? ""), spanId: String(g(si) ?? ""), parentSpanId: String(g(pi) ?? ""), service: String(g(sv) ?? ""), operation: String(g(op) ?? ""),
      startMs: Date.parse(String(g(st))) || 0, durationMs: Number(g(du)) || 0, status: String(g(ss) ?? ""), depth: 0 });
  }
  const byId = new Map(spans.map((s) => [s.spanId, s]));
  const kids = new Map<string, SpanRow[]>();
  const roots: SpanRow[] = [];
  for (const s of spans) { if (s.parentSpanId && byId.has(s.parentSpanId) && s.parentSpanId !== s.spanId) (kids.get(s.parentSpanId) ?? kids.set(s.parentSpanId, []).get(s.parentSpanId)!).push(s); else roots.push(s); }
  const out: SpanRow[] = [], seen = new Set<string>();
  const walk = (s: SpanRow, d: number) => { if (seen.has(s.spanId)) return; seen.add(s.spanId); out.push({ ...s, depth: d }); for (const c of (kids.get(s.spanId) ?? []).sort((a, b) => a.startMs - b.startMs)) walk(c, d + 1); };
  for (const r of roots.sort((a, b) => a.startMs - b.startMs)) walk(r, 0);
  return out;
}

// ---------- saved and shared queries ----------
export const SAVED_PREFIX = "explorer.q:";
export interface Saved { id: string; name: string; datasourceId: string; language: string; text: string; range: Range; timeField?: string; updatedAt: string; createdBy?: string }
/** A saved query as listed: where it lives decides who may change it. */
export interface SavedItem extends Saved { scope: "user" | "tenant" }
/** Private queries belong to their user. A workspace query may be changed or deleted by its owner or an administrator (the server also requires admin to write the tenant scope). */
export const canModify = (q: SavedItem, user: { id: string; roles: readonly string[] }): boolean =>
  q.scope === "user" || user.roles.includes("admin") || (!!q.createdBy && q.createdBy === user.id);
export function newId(name: string, rnd: () => number = Math.random): string {
  const slug = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 24);
  const r = Math.floor(rnd() * 36 ** 6).toString(36).padStart(6, "0");
  return slug ? `${slug}-${r}` : r;
}
export interface Shareable { datasourceId: string; language: string; text: string; range: Range; timeField?: string }
export const MAX_SHARE_TEXT = 4000;
export function toParams(s: Shareable): URLSearchParams {
  const p = new URLSearchParams();
  if (s.datasourceId) p.set("ds", s.datasourceId);
  p.set("lang", s.language);
  p.set("q", s.text.slice(0, MAX_SHARE_TEXT));
  p.set("from", s.range.from); p.set("to", s.range.to);
  if (s.timeField && s.timeField !== DEFAULT_TIME_FIELD) p.set("tf", s.timeField);
  return p;
}
/** Reads a share link. Anything missing or malformed is left out; values are bounded. */
export function fromParams(p: URLSearchParams): Partial<Shareable> {
  const out: Partial<Shareable> = {};
  const ds = p.get("ds"), lang = p.get("lang"), q = p.get("q"), from = p.get("from"), to = p.get("to"), tf = p.get("tf");
  if (ds && ds.length <= 128) out.datasourceId = ds;
  if (lang && /^[a-z]{2,12}$/.test(lang)) out.language = lang;
  if (q) out.text = q.slice(0, MAX_SHARE_TEXT);
  if (from && to && resolve({ from, to })) out.range = { from, to };
  if (tf && tf.length <= 128) out.timeField = tf;
  return out;
}

export const errMessage = (e: unknown): string => (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e));
