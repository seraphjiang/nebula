// The Metrics query builder (X24.3): a metric, a function, an aggregation, group-by labels and label filters compile to PromQL, and
// PromQL written in exactly that shape reads back into a builder. Pure: no DOM, no network (tests/ext/metrics.test.mjs).

export type Fn = "rate" | "increase" | "value" | "p50" | "p95" | "p99";
export type Agg = "" | "sum" | "avg" | "max" | "min";
export type Op = "=" | "!=" | "=~" | "!~";
export interface Filter { label: string; op: Op; value: string }
export interface Builder { metric: string; fn: Fn; agg: Agg; by: string[]; filters: Filter[] }

export const FNS: { id: Fn; label: string }[] = [
  { id: "rate", label: "Rate per second" }, { id: "increase", label: "Increase over the window" }, { id: "value", label: "Value as is" },
  { id: "p50", label: "Median (p50)" }, { id: "p95", label: "95th percentile (p95)" }, { id: "p99", label: "99th percentile (p99)" },
];
export const AGGS: { id: Agg; label: string }[] = [{ id: "sum", label: "Sum" }, { id: "avg", label: "Average" }, { id: "max", label: "Maximum" }, { id: "min", label: "Minimum" }, { id: "", label: "None, every series" }];
export const OPS: { id: Op; label: string }[] = [{ id: "=", label: "is" }, { id: "!=", label: "is not" }, { id: "=~", label: "matches" }, { id: "!~", label: "does not match" }];
export const WINDOW = "5m";
export const MAX_BY = 6, MAX_FILTERS = 8;
export const isQuantile = (f: Fn) => f === "p50" || f === "p95" || f === "p99";
const Q: Record<string, Fn> = { "0.5": "p50", "0.95": "p95", "0.99": "p99" };
const QV: Record<string, string> = { p50: "0.5", p95: "0.95", p99: "0.99" };

export const METRIC_RE = /^[A-Za-z_:][A-Za-z0-9_:]*$/;
export const LABEL_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
export const isOp = (v: unknown): v is Op => v === "=" || v === "!=" || v === "=~" || v === "!~";
export const isFn = (v: unknown): v is Fn => FNS.some((f) => f.id === v);
export const isAgg = (v: unknown): v is Agg => AGGS.some((a) => a.id === v);

const esc = (v: string) => v.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\n/g, "\\n");
const unesc = (v: string) => v.replace(/\\(.)/g, (_m, c: string) => (c === "n" ? "\n" : c));
const matchers = (fs: Filter[]) => fs.map((f) => `${f.label}${f.op}"${esc(f.value)}"`).join(",");
const selector = (b: Builder) => b.metric + (b.filters.length ? `{${matchers(b.filters)}}` : "");

/** What a person can build is checked here; the page and the commands both go through it. Returns the cleaned builder or throws a plain message. */
export function checkBuilder(b: Builder): Builder {
  if (!METRIC_RE.test(b.metric)) throw new Error("Choose a metric: a name made of letters, digits, _ and :");
  if (!isFn(b.fn)) throw new Error("Unknown function " + String(b.fn));
  if (!isAgg(b.agg)) throw new Error("Unknown aggregation " + String(b.agg));
  if (isQuantile(b.fn) && !b.metric.endsWith("_bucket")) throw new Error("Percentiles need a histogram metric (a name ending in _bucket)");
  if (b.by.length > MAX_BY) throw new Error(`Group by at most ${MAX_BY} labels`);
  for (const l of b.by) if (!LABEL_RE.test(l)) throw new Error(`"${l}" is not a label name`);
  if (b.filters.length > MAX_FILTERS) throw new Error(`At most ${MAX_FILTERS} label filters`);
  for (const f of b.filters) {
    if (!LABEL_RE.test(f.label)) throw new Error(`"${f.label}" is not a label name`);
    if (!isOp(f.op)) throw new Error(`"${String(f.op)}" is not a comparison`);
    if (typeof f.value !== "string" || f.value.length > 500) throw new Error("A filter value is too long");
  }
  return { ...b, by: [...new Set(b.by)] };
}

/** The PromQL of a builder (empty when the metric is not a valid name). */
export function compileBuilder(b: Builder): string {
  if (!METRIC_RE.test(b.metric)) return "";
  const by = [...new Set(b.by)].filter((l) => LABEL_RE.test(l));
  if (isQuantile(b.fn)) return `histogram_quantile(${QV[b.fn]}, sum by (${["le", ...by].join(", ")}) (rate(${selector(b)}[${WINDOW}])))`;
  const inner = b.fn === "rate" ? `rate(${selector(b)}[${WINDOW}])` : b.fn === "increase" ? `increase(${selector(b)}[${WINDOW}])` : selector(b);
  return b.agg ? `${b.agg}${by.length ? ` by (${by.join(", ")})` : ""} (${inner})` : inner;
}

const SEL = String.raw`([A-Za-z_:][A-Za-z0-9_:]*)(?:\{(.*)\})?`;
const RE_Q = new RegExp(String.raw`^histogram_quantile\((0\.5|0\.95|0\.99), sum by \(le(?:, ([A-Za-z0-9_, ]+))?\) \(rate\(${SEL}\[${WINDOW}\]\)\)\)$`);
const RE_AGG = /^(sum|avg|max|min)(?: by \(([A-Za-z0-9_, ]+)\))? \((.+)\)$/;
const RE_RATE = new RegExp(String.raw`^(rate|increase)\(${SEL}\[${WINDOW}\]\)$`);
const RE_SEL = new RegExp(`^${SEL}$`);
const RE_M = /\s*([A-Za-z_][A-Za-z0-9_]*)(=~|!~|!=|=)"((?:[^"\\]|\\.)*)"\s*(?:,|$)/y;
function parseFilters(src: string | undefined): Filter[] | null {
  if (!src || !src.trim()) return [];
  const out: Filter[] = [];
  RE_M.lastIndex = 0;
  while (RE_M.lastIndex < src.length) {
    const m = RE_M.exec(src);
    if (!m) return null;
    out.push({ label: m[1]!, op: m[2] as Op, value: unesc(m[3]!) });
    if (out.length > MAX_FILTERS) return null;
  }
  return out;
}
const labels = (s: string | undefined) => (s ? s.split(",").map((x) => x.trim()).filter(Boolean) : []);

/** The builder for PromQL that has exactly the shape compileBuilder writes, else null (the text stays PromQL). */
export function parseBuilder(text: string): Builder | null {
  const t = text.trim();
  if (!t) return null;
  const done = (b: Builder) => { try { return checkBuilder(b) && compileBuilder(b) === t ? checkBuilder(b) : null; } catch { return null; } };
  let m = RE_Q.exec(t);
  if (m) { const f = parseFilters(m[4]); return f && done({ metric: m[3]!, fn: Q[m[1]!]!, agg: "sum", by: labels(m[2]), filters: f }); }
  m = RE_AGG.exec(t);
  const agg = (m?.[1] ?? "") as Agg, by = labels(m?.[2]), inner = m ? m[3]! : t;
  const r = RE_RATE.exec(inner);
  if (r) { const f = parseFilters(r[3]); return f && done({ metric: r[2]!, fn: r[1] as Fn, agg, by, filters: f }); }
  const s = RE_SEL.exec(inner);
  if (s) { const f = parseFilters(s[2]); return f && done({ metric: s[1]!, fn: "value", agg, by, filters: f }); }
  return null;
}

export const emptyBuilder = (metric = "up"): Builder => ({ metric, fn: "value", agg: "", by: [], filters: [] });
const GROUPS = ["service", "service_name", "job"];
/** The label to group by when a datasource offers one that names a service. */
export const groupLabel = (labelNames: string[]): string[] => { const g = GROUPS.find((x) => labelNames.includes(x)); return g ? [g] : []; };

export interface Template { id: string; label: string; builder: Builder }
/** One-click starting points built from the metric names the datasource reports: request rate, latency p95, memory, CPU, or just the targets that are up. */
export function templatesFor(metrics: string[], labelNames: string[]): Template[] {
  const out: Template[] = [], by = groupLabel(labelNames), has = (n: string) => metrics.includes(n);
  const counters = metrics.filter((m) => /_total$/.test(m));
  const req = counters.find((m) => /(http|request|req|rpc)/i.test(m)) ?? counters[0];
  if (req) out.push({ id: "request-rate", label: "Request rate", builder: { metric: req, fn: "rate", agg: "sum", by, filters: [] } });
  const bucket = metrics.find((m) => /(duration|latency).*_bucket$/i.test(m)) ?? metrics.find((m) => /_bucket$/.test(m));
  if (bucket) out.push({ id: "latency-p95", label: "Latency p95", builder: { metric: bucket, fn: "p95", agg: "sum", by, filters: [] } });
  const gauge = (re: RegExp) => metrics.find((m) => re.test(m) && !/_(total|bucket|sum|count|created)$/.test(m));
  const cpu = gauge(/cpu/i), mem = gauge(/(memory|resident)/i);
  if (cpu) out.push({ id: "cpu", label: "CPU", builder: { metric: cpu, fn: "value", agg: "avg", by, filters: [] } });
  if (mem) out.push({ id: "memory", label: "Memory", builder: { metric: mem, fn: "value", agg: "avg", by, filters: [] } });
  if (has("up") || !out.length) out.push({ id: "targets-up", label: "Targets up", builder: emptyBuilder("up") });
  return out.slice(0, 5);
}
/** What opens with zero input: the first template, else the targets that are up (which every Prometheus has). */
export const defaultBuilder = (metrics: string[], labelNames: string[]): Builder => (templatesFor(metrics, labelNames)[0] ?? { builder: emptyBuilder() }).builder;

/** One plain sentence for what a builder shows (the chart name, the first-run banner, the agent). */
export function describeBuilder(b: Builder): string {
  const what = isQuantile(b.fn) ? `${{ p50: "median", p95: "95th percentile", p99: "99th percentile" }[b.fn]} of ${b.metric.replace(/_bucket$/, "")}` : b.fn === "rate" ? `rate of ${b.metric}` : b.fn === "increase" ? `increase of ${b.metric}` : b.metric;
  const agg = isQuantile(b.fn) ? "" : ({ sum: "summed", avg: "averaged", max: "maximum", min: "minimum", "": "" } as const)[b.agg];
  const by = b.by.length ? ` by ${b.by.join(", ")}` : isQuantile(b.fn) || b.agg ? " across all series" : "";
  const f = b.filters.length ? `, where ${b.filters.map((x) => `${x.label} ${OPS.find((o) => o.id === x.op)!.label} ${x.value}`).join(" and ")}` : "";
  return `${what}${agg ? ", " + agg : ""}${isQuantile(b.fn) || agg ? by : ""}${f}`;
}
export const sameBuilder = (a: Builder, b: Builder) => compileBuilder(a) === compileBuilder(b);
