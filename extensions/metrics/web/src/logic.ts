// Pure logic of the Metrics extension: queries and ids, time and step, series from frames, summaries for the agent, cursor context for completions,
// share links and the saved query model. No DOM and no network (tests/ext/metrics.test.mjs).
import { resolveRange, type Frame } from "@nebula/sdk";

export interface Range { from: string; to: string }
export const DEFAULT_RANGE: Range = { from: "now-1h", to: "now" };
export const MAX_QUERIES = 6;
export const MAX_SERIES_SHOWN = 24;
export type Mode = "range" | "instant";
export type Kind = "line" | "area" | "bars";
export const UNITS: { id: string; label: string }[] = [
  { id: "", label: "Auto" }, { id: "short", label: "Number" }, { id: "percent", label: "Percent (0-100)" }, { id: "percentunit", label: "Percent (0-1)" },
  { id: "s", label: "Seconds" }, { id: "ms", label: "Milliseconds" }, { id: "bytes", label: "Bytes" }, { id: "reqps", label: "Requests per second" },
];
export const UNIT_IDS = UNITS.map((u) => u.id);
export const STEPS = ["", "15s", "30s", "1m", "5m", "15m", "1h"];

export const queryId = (i: number) => String.fromCharCode(65 + i); // A, B, C ...
export const errMessage = (e: unknown): string => (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e));

/** Absolute range in ms, or null when either side is invalid or the range is empty. */
export function rangeMs(r: Range, now = Date.now()): { from: number; to: number } | null {
  try { const a = resolveRange(r, now); const from = Date.parse(a.from), to = Date.parse(a.to); return Number.isFinite(from) && Number.isFinite(to) && to > from ? { from, to } : null; } catch { return null; }
}
const STEP_LIST: [number, string][] = [[1, "1s"], [5, "5s"], [15, "15s"], [30, "30s"], [60, "1m"], [300, "5m"], [900, "15m"], [3600, "1h"], [10800, "3h"], [21600, "6h"]];
/** The resolution the page expects the server to pick for a range (about 240 points), for display only; the server decides. */
export function autoStep(spanMs: number, points = 240): string {
  const want = spanMs / 1000 / points;
  return (STEP_LIST.find(([s]) => s >= want) ?? STEP_LIST[STEP_LIST.length - 1]!)[1];
}
export const stepOk = (s: string) => s === "" || /^\d+(ms|s|m|h|d|w)$/.test(s) || /^\d+(\.\d+)?$/.test(s);
/** A range centred on nothing: the same length ending now (for "last N") or zoomed to a selection from a chart. */
export const isoRange = (from: number, to: number): Range => ({ from: new Date(from).toISOString(), to: new Date(to).toISOString() });

// ---------- series ----------
export interface Pt { t: number; v: number }
export interface Ser { name: string; query: string; points: Pt[]; labels: Record<string, string>; unit?: string }
const toMs = (x: unknown) => (typeof x === "number" ? (Math.abs(x) < 1e11 ? x * 1000 : x) : Date.parse(String(x)));
/** One series per frame (the connector returns one frame per label set). `multi` prefixes the query id so A and B stay apart in one legend. */
export function seriesOf(id: string, frames: Frame[], multi: boolean): Ser[] {
  const out: Ser[] = [];
  for (const f of frames) {
    const ti = f.fields.findIndex((x) => x.type === "time");
    if (ti < 0) continue;
    f.fields.forEach((fld, ci) => {
      if (fld.type !== "number") return;
      const points: Pt[] = [];
      const tc = f.values[ti] ?? [], vc = f.values[ci] ?? [];
      for (let i = 0; i < tc.length; i++) { const t = toMs(tc[i]), v = typeof vc[i] === "number" ? (vc[i] as number) : Number(vc[i]); if (Number.isFinite(t) && Number.isFinite(v) && vc[i] !== null) points.push({ t, v }); }
      const labels = fld.labels ?? {};
      const base = f.name || (Object.keys(labels).length ? `{${Object.entries(labels).map(([k, v]) => `${k}="${v}"`).join(",")}}` : fld.name === "value" ? "value" : fld.name);
      if (points.length) out.push({ name: multi ? `${id}: ${base}` : base, query: id, points, labels, unit: fld.unit });
    });
  }
  return out;
}
/** Names made unique: two series with the same name get ` (2)` so the legend toggles and the data table keep them apart. */
export function uniqueNames(list: Ser[]): Ser[] {
  const seen = new Map<string, number>();
  return list.map((s) => { const n = seen.get(s.name) ?? 0; seen.set(s.name, n + 1); return n ? { ...s, name: `${s.name} (${n + 1})` } : s; });
}
export interface SeriesStat { name: string; query: string; points: number; min: number; max: number; last: number; avg: number }
export function statsOf(list: Ser[], max = MAX_SERIES_SHOWN): SeriesStat[] {
  return list.slice(0, max).map((s) => {
    let min = Infinity, mx = -Infinity, sum = 0;
    for (const p of s.points) { if (p.v < min) min = p.v; if (p.v > mx) mx = p.v; sum += p.v; }
    const r = (n: number) => +n.toPrecision(6);
    return { name: s.name, query: s.query, points: s.points.length, min: r(min), max: r(mx), last: r(s.points[s.points.length - 1]!.v), avg: r(sum / s.points.length) };
  });
}

// ---------- cursor context for completions ----------
export type Ctx = { kind: "labelValue"; label: string; metric?: string; prefix: string } | { kind: "other" };
/** What the cursor is in: a label value string (`up{job="de|`), so values of that label can be offered, or anything else. */
export function contextAt(text: string, cursor: number): Ctx {
  const before = text.slice(0, Math.max(0, Math.min(cursor, text.length)));
  const open = before.lastIndexOf("{");
  if (open < 0 || before.indexOf("}", open) >= 0) return { kind: "other" };
  const m = /([A-Za-z_]\w*)\s*(?:=~|!~|!=|=)\s*"([^"]*)$/.exec(before.slice(open + 1));
  if (!m) return { kind: "other" };
  const metric = /([A-Za-z_:][\w:]*)\s*$/.exec(before.slice(0, open))?.[1];
  return { kind: "labelValue", label: m[1]!, metric, prefix: m[2]! };
}
/** Insert a completion in place of the word being typed at the cursor. Returns the new text and cursor. */
export function insertAt(text: string, cursor: number, add: string, inString = false): { text: string; cursor: number } {
  const c = Math.max(0, Math.min(cursor, text.length));
  const word = (inString ? /[^"]*$/ : /[A-Za-z0-9_:]*$/).exec(text.slice(0, c))![0];
  const start = c - word.length;
  const next = text.slice(0, start) + add + text.slice(c);
  return { text: next, cursor: start + add.length };
}
/** Case-insensitive prefix first, then contains; at most `max`. */
export function suggest(all: readonly string[], prefix: string, max = 12): string[] {
  const p = prefix.toLowerCase();
  const a = all.filter((x) => x.toLowerCase().startsWith(p)), b = p ? all.filter((x) => !x.toLowerCase().startsWith(p) && x.toLowerCase().includes(p)) : [];
  return [...a, ...b].slice(0, max);
}

// ---------- saved and shared ----------
export const SAVED_PREFIX = "metrics.q:";
export interface Saved { id: string; name: string; datasourceId: string; queries: string[]; mode: Mode; range: Range; step: string; unit: string; kind: Kind; owner: string; updatedAt: string }
export function newId(name: string, rnd: () => number = Math.random): string {
  const slug = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 24);
  const r = Math.floor(rnd() * 36 ** 6).toString(36).padStart(6, "0");
  return slug ? `${slug}-${r}` : r;
}
export interface Shareable { datasourceId: string; queries: string[]; mode: Mode; range: Range; step: string; unit: string; kind: Kind }
export const MAX_SHARE_TEXT = 2000;
export function toParams(s: Shareable): URLSearchParams {
  const p = new URLSearchParams();
  if (s.datasourceId) p.set("ds", s.datasourceId);
  for (const q of s.queries) p.append("q", q.slice(0, MAX_SHARE_TEXT));
  p.set("mode", s.mode); p.set("from", s.range.from); p.set("to", s.range.to);
  if (s.step) p.set("step", s.step);
  if (s.unit) p.set("unit", s.unit);
  if (s.kind !== "line") p.set("kind", s.kind);
  return p;
}
/** Reads a share link. Anything missing or malformed is left out; every value is bounded and checked. */
export function fromParams(p: URLSearchParams): Partial<Shareable> {
  const out: Partial<Shareable> = {};
  const ds = p.get("ds"), from = p.get("from"), to = p.get("to"), step = p.get("step"), unit = p.get("unit"), mode = p.get("mode"), kind = p.get("kind");
  if (ds && ds.length <= 128) out.datasourceId = ds;
  const qs = p.getAll("q").map((q) => q.slice(0, MAX_SHARE_TEXT)).filter((q) => q.trim()).slice(0, MAX_QUERIES);
  if (qs.length) out.queries = qs;
  if (mode === "range" || mode === "instant") out.mode = mode;
  if (from && to && rangeMs({ from, to })) out.range = { from, to };
  if (step !== null && stepOk(step) && step.length <= 16) out.step = step;
  if (unit && UNIT_IDS.includes(unit)) out.unit = unit;
  if (kind === "line" || kind === "area" || kind === "bars") out.kind = kind;
  return out;
}
export const SHARE_PATH = "/metrics";
export const shareLink = (s: Shareable) => `${SHARE_PATH}?${toParams(s)}`;

// ---------- starters and links ----------
export interface Starter { label: string; text: string }
/** One-click starter queries built from the metric names the datasource reports (counters become rates, histograms a p95), or a harmless default. */
export function startersFor(metrics: string[]): Starter[] {
  const out: Starter[] = [];
  const counter = metrics.find((m) => /_total$/.test(m)), bucket = metrics.find((m) => /_bucket$/.test(m)), gauge = metrics.find((m) => !/_(total|bucket|sum|count|created)$/.test(m) && m !== "up");
  if (counter) out.push({ label: `Rate of ${counter.replace(/_total$/, "")}`, text: `sum by (service) (rate(${counter}[5m]))`.replace("by (service) ", "") });
  if (counter) out.push({ label: `${counter.replace(/_total$/, "")} by service`, text: `sum by (service) (rate(${counter}[5m]))` });
  if (bucket) out.push({ label: `p95 of ${bucket.replace(/_bucket$/, "")}`, text: `histogram_quantile(0.95, sum by (le) (rate(${bucket}[5m])))` });
  if (gauge) out.push({ label: gauge, text: gauge });
  if (metrics.includes("up") || !out.length) out.push({ label: "Targets up", text: "up" });
  return out.slice(0, 5);
}
export { tracesLink } from "../../../_shared/src/links";
/** Distinct service names in the labels of the series, in order of appearance. */
export function servicesOf(list: { labels: Record<string, string> }[], max = 4): string[] {
  const seen = new Set<string>();
  for (const s of list) { const v = s.labels.service ?? s.labels.service_name ?? s.labels.job; if (v && /^[\w.\- /:]{1,128}$/.test(v)) seen.add(v); if (seen.size >= max) break; }
  return [...seen];
}
