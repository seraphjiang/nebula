// Shared helpers of the basic pack: frames to series and categories, tone colours, selections.
import type { Frame, VizSelection } from "@nebula/sdk";
import { frameRows, frameSeries, toEpoch, type SeriesLike } from "./kit";

export const color = (i: number) => `var(--nb-series-${(i % 8) + 1})`;
export type Tone = "success" | "warning" | "danger";
export interface Threshold { value: number; tone: Tone }
export const toneColor = (t: Tone) => `var(--nb-${t})`;
/** The highest threshold at or below the value wins. */
export const toneOf = (v: number, th: readonly Threshold[]): Tone | undefined => Number.isFinite(v) ? [...th].sort((a, b) => b.value - a.value).find((t) => v >= t.value)?.tone : undefined;

const num = (x: unknown): number => typeof x === "number" ? x : x === null || x === undefined || x === "" ? NaN : Number(x);

/** Series of every frame: wide frames give one per number field; long frames (time, string, number) one per distinct string. */
export function seriesOf(frames: readonly Frame[]): SeriesLike[] {
  const out: SeriesLike[] = [];
  for (const f of frames) {
    if (!f?.fields) continue;
    const ti = f.fields.findIndex((x) => x.type === "time"), si = f.fields.findIndex((x) => x.type === "string");
    const nums = f.fields.filter((x) => x.type === "number").length;
    if (ti >= 0 && si >= 0 && nums === 1) {
      const vi = f.fields.findIndex((x) => x.type === "number"), by = new Map<string, SeriesLike>();
      for (let i = 0; i < frameRows(f); i++) {
        const t = toEpoch(f.values[ti]?.[i]), v = num(f.values[vi]?.[i]), k = String(f.values[si]?.[i] ?? "");
        if (!Number.isFinite(t) || !Number.isFinite(v)) continue;
        let s = by.get(k); if (!s) by.set(k, s = { name: k, unit: f.fields[vi]!.unit, labels: { [f.fields[si]!.name]: k }, points: [] });
        s.points.push({ t, v });
      }
      for (const s of by.values()) { s.points.sort((a, b) => a.t - b.t); out.push(s); }
    } else out.push(...frameSeries(f));
  }
  return out;
}

/** A range query (Prometheus and alike) is one frame per series: a time field and number fields with labels, no string column. */
export const isRange = (frames: readonly Frame[]): boolean => frames.some((f) => f?.fields?.some((x) => x.type === "time") && f.fields.some((x) => x.type === "number")) && frames.every((f) => !f?.fields || !f.fields.some((x) => x.type === "string"));

/** What names a series: the value of the label `by` when it has one, else the label values that tell the series apart ("checkout", "GET, 200"; a label every series shares, like job, is left out), else its name. */
export function seriesNamer(all: readonly SeriesLike[], by?: string): (s: SeriesLike) => string {
  const lab = (s: SeriesLike) => (s.labels ?? {}) as Record<string, string>;
  const shared = new Set(all.length > 1 ? Object.keys(lab(all[0]!)).filter((k) => all.every((s) => lab(s)[k] === lab(all[0]!)[k])) : []);
  return (s) => {
    const l = lab(s);
    if (by && l[by] !== undefined) return l[by]!;
    const vals = Object.entries(l).filter(([k]) => k !== "__name__" && !shared.has(k)).map(([, v]) => v);
    return vals.length ? vals.join(", ") : Object.keys(l).length ? l.__name__ ?? s.name : s.name;
  };
}

/** One number per series of a range query, for charts that share a whole (pie): the series reduced over time, named by its labels. */
export function rangeItems(frames: readonly Frame[], r: Reducer, by?: string): { name: string; value: number; unit?: string; field: string }[] {
  const field = by || Object.keys(seriesOf(frames).find((s) => s.labels && Object.keys(s.labels).length)?.labels ?? {}).find((k) => k !== "__name__") || "series";
  const out: { name: string; value: number; unit?: string; field: string }[] = [];
  const ser = seriesOf(frames), name = seriesNamer(ser, by);
  for (const s of ser) { const value = reduce(s.points.map((p) => p.v), r); if (Number.isFinite(value)) out.push({ name: name(s), value, unit: s.unit, field }); }
  return out;
}

export interface Categories { timeX?: boolean; cats: string[]; series: { name: string; unit?: string; values: number[] }[]; unit?: string; catField: string }
/**
 * One string (or time) column as categories and every number column as a series. With `seriesField` (a string column) the
 * number column is split by it: a long frame becomes grouped or stacked bars.
 */
export function categoriesOf(f: Frame | undefined, o: { xField?: string; seriesField?: string; valueField?: string } = {}): Categories {
  const none: Categories = { cats: [], series: [], catField: "" };
  if (!f?.fields) return none;
  const by = (n?: string) => n ? f.fields.findIndex((x) => x.name === n) : -1;
  let xi = by(o.xField); if (xi < 0) xi = f.fields.findIndex((x) => x.type === "string"); if (xi < 0) xi = f.fields.findIndex((x) => x.type === "time");
  const isTime = f.fields[xi]?.type === "time";
  const label = (v: unknown) => {
    if (!isTime) return String(v ?? "");
    if (typeof v === "string") return v.replace("T", " ").replace(/\.\d+Z$/, "Z");
    const iso = new Date(toEpoch(v)).toISOString(); // fixed width: cheaper than two regex passes over 200k rows
    return iso.slice(0, 10) + " " + iso.slice(11, 19) + "Z";
  };
  const rows = frameRows(f);
  const si = by(o.seriesField), vi = by(o.valueField) >= 0 ? by(o.valueField) : f.fields.findIndex((x, i) => x.type === "number" && i !== xi);
  const cats: string[] = [], at = new Map<string, number>();
  const idx = (c: string) => { let k = at.get(c); if (k === undefined) { k = cats.length; at.set(c, k); cats.push(c); } return k; };
  if (si >= 0 && vi >= 0 && xi >= 0) {
    const m = new Map<string, Map<number, number>>();
    for (let r = 0; r < rows; r++) { const v = num(f.values[vi]?.[r]); if (!Number.isFinite(v)) continue; const k = idx(label(f.values[xi]?.[r])), n = String(f.values[si]?.[r] ?? ""); (m.get(n) ?? m.set(n, new Map()).get(n)!).set(k, (m.get(n)!.get(k) ?? 0) + v); }
    return { timeX: f.fields[xi]!.type === "time", cats, catField: f.fields[xi]!.name, unit: f.fields[vi]!.unit, series: [...m].map(([name, mm]) => ({ name, unit: f.fields[vi]!.unit, values: cats.map((_, k) => mm.get(k) ?? 0) })) };
  }
  const cols = f.fields.map((x, i) => ({ x, i })).filter(({ x, i }) => x.type === "number" && i !== xi && (vi < 0 || o.valueField === undefined || o.valueField === "" || i === vi));
  if (!cols.length) return none;
  const rowCat: number[] = new Array(rows); // one label and one map lookup per row
  for (let r = 0; r < rows; r++) rowCat[r] = idx(xi >= 0 ? label(f.values[xi]?.[r]) : String(r + 1));
  const series = cols.map(({ x, i }) => { const values = cats.map(() => 0); for (let r = 0; r < rows; r++) { const v = num(f.values[i]?.[r]); if (Number.isFinite(v)) values[rowCat[r]!]! += v; } return { name: x.name, unit: x.unit, values }; });
  return { timeX: xi >= 0 && f.fields[xi]!.type === "time", cats, series, unit: cols[0]!.x.unit, catField: xi >= 0 ? f.fields[xi]!.name : "" };
}

export const selection = (frame: number, fields: Record<string, unknown>, row?: number, timeRange?: { from: number; to: number }): VizSelection => ({ frame, row, fields, timeRange });
/** min and max of a long list (Math.min(...list) overflows the stack on a few hundred thousand values). */
export const minOf = (a: readonly number[]) => { let m = Infinity; for (const v of a) if (v < m) m = v; return m; };
export const maxOf = (a: readonly number[]) => { let m = -Infinity; for (const v of a) if (v > m) m = v; return m; };
export const sum = (a: readonly number[]) => a.reduce((x, y) => x + y, 0);
export const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));

/** One number out of a list. */
export type Reducer = "last" | "first" | "mean" | "min" | "max" | "sum" | "count";
export function reduce(vs: readonly number[], r: Reducer): number {
  if (!vs.length) return NaN;
  switch (r) {
    case "first": return vs[0]!;
    case "mean": return sum(vs) / vs.length;
    case "min": return minOf(vs);
    case "max": return maxOf(vs);
    case "sum": return sum(vs);
    case "count": return vs.length;
    default: return vs[vs.length - 1]!;
  }
}
/** Single numbers from frames, one per number field (name includes labels), reduced over rows. */
export function singles(frames: readonly Frame[], r: Reducer): { name: string; value: number; unit?: string; spark?: { t: number; v: number }[] }[] {
  const out: { name: string; value: number; unit?: string; spark?: { t: number; v: number }[] }[] = [];
  if (isRange(frames)) { // a range query: one tile per series, named by what tells the series apart (not value{__name__="up",job="x",...})
    const ser = seriesOf(frames), name = seriesNamer(ser);
    return ser.map((s) => ({ name: name(s), unit: s.unit, value: reduce(s.points.map((p) => p.v), r), spark: s.points.length > 1 ? s.points : undefined }));
  }
  for (const f of frames) {
    if (!f?.fields) continue;
    const ser = frameSeries(f);
    if (ser.length) { for (const s of ser) out.push({ name: s.name, unit: s.unit, value: reduce(s.points.map((p) => p.v), r), spark: s.points.length > 1 ? s.points : undefined }); continue; }
    f.fields.forEach((fl, i) => { if (fl.type !== "number") return; const vs = (f.values[i] ?? []).map(num).filter(Number.isFinite); if (vs.length) out.push({ name: fl.name, unit: fl.unit, value: reduce(vs, r) }); });
  }
  return out;
}

/** X25.48 (P5-03): how high the legend of `names` is at this width, so the plot gives up exactly that much and every series stays listed.
 * A legend row is 22 px (40 px for touch); more than `maxRows` rows scroll inside their own box instead of being cut by the panel. */
export function legendBox(names: readonly string[], width: number, maxRows = 3): { height: number; rows: number } {
  const touch = width <= 640, rowH = touch ? 40 : 22, avail = Math.max(80, width - 8);
  let rows = 1, used = 0;
  for (const n of names) {
    const w = Math.min(320, 34 + n.length * 6.4) + 8; // swatch, padding, name at 11 px, gap
    if (used && used + w > avail) { rows++; used = 0; }
    used += w;
  }
  const shown = Math.min(rows, maxRows);
  return { height: shown * rowH + 6, rows };
}
