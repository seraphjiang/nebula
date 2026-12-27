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
  for (const f of frames) {
    if (!f?.fields) continue;
    const ser = frameSeries(f);
    if (ser.length) { for (const s of ser) out.push({ name: s.name, unit: s.unit, value: reduce(s.points.map((p) => p.v), r), spark: s.points.length > 1 ? s.points : undefined }); continue; }
    f.fields.forEach((fl, i) => { if (fl.type !== "number") return; const vs = (f.values[i] ?? []).map(num).filter(Number.isFinite); if (vs.length) out.push({ name: fl.name, unit: fl.unit, value: reduce(vs, r) }); });
  }
  return out;
}
