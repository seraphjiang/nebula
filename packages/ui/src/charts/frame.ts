// Frames to chart inputs, and the choice of visualization. Structural types: any `Frame` of @nebula/sdk fits, and this module needs no import of it.
import type { Pt } from "./math.js";

export interface FieldLike { name: string; type: string; unit?: string; labels?: Record<string, string> }
export interface FrameLike { name?: string; fields: FieldLike[]; values: unknown[][]; meta?: { shape?: string; truncated?: boolean; [k: string]: unknown } }
export interface SeriesLike { name: string; points: Pt[]; unit?: string; labels?: Record<string, string> }
export type Shape = "table" | "timeseries" | "trace";
export type VizKind = "timeseries" | "bar" | "stat" | "table" | "heatmap";

export const frameRows = (f: FrameLike): number => f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);
export const shapeOf = (f: FrameLike): Shape => {
  const s = f.meta?.shape;
  return s === "timeseries" || s === "trace" || s === "table" ? s : f.fields.some((x) => x.type === "time") && f.fields.some((x) => x.type === "number") && !f.fields.some((x) => x.type === "string") ? "timeseries" : "table";
};
const epoch = (x: unknown): number => typeof x === "number" ? (Math.abs(x) < 1e11 ? x * 1000 : x) : typeof x === "string" ? Date.parse(x) : x instanceof Date ? x.getTime() : NaN;
const num = (x: unknown): number => typeof x === "number" ? x : x === null || x === undefined || x === "" ? NaN : Number(x);
export const toEpoch = epoch;

/** One series per number field against the first time field (Prometheus: one field per label set, labels on the field). */
export function frameSeries(f: FrameLike): SeriesLike[] {
  const ti = f.fields.findIndex((x) => x.type === "time");
  if (ti < 0) return [];
  const out: SeriesLike[] = [];
  f.fields.forEach((fld, ci) => {
    if (fld.type !== "number") return;
    const points: Pt[] = [], tc = f.values[ti] ?? [], vc = f.values[ci] ?? [];
    for (let i = 0; i < tc.length; i++) { const t = epoch(tc[i]), v = num(vc[i]); if (Number.isFinite(t) && Number.isFinite(v)) points.push({ t, v }); }
    const labels = fld.labels ?? {}, ls = Object.entries(labels).map(([k, v]) => `${k}="${v}"`).join(",");
    out.push({ name: ls ? `${fld.name}{${ls}}` : fld.name, unit: fld.unit, labels, points });
  });
  return out;
}

/** (label, value) pairs from the first string field and first number field of a frame. */
export function frameItems(f: FrameLike): { label: string; value: number }[] {
  const li = f.fields.findIndex((x) => x.type === "string"), vi = f.fields.findIndex((x) => x.type === "number");
  if (vi < 0) return [];
  const out: { label: string; value: number }[] = [];
  for (let i = 0; i < frameRows(f); i++) { const v = num(f.values[vi]?.[i]); if (Number.isFinite(v)) out.push({ label: li < 0 ? String(i + 1) : String(f.values[li]?.[i] ?? ""), value: v }); }
  return out;
}

/** The single number a one-row frame (or the last point of a series) stands for, with its unit. */
export function frameStat(f: FrameLike): { value: number; unit?: string; label: string; spark?: Pt[] } | null {
  const ser = frameSeries(f);
  if (ser.length >= 1 && ser[0]!.points.length) { const s = ser[0]!; return { value: s.points[s.points.length - 1]!.v, unit: s.unit, label: s.name, spark: s.points.length > 1 ? s.points : undefined }; }
  const vi = f.fields.findIndex((x) => x.type === "number");
  if (vi < 0 || frameRows(f) < 1) return null;
  const v = num(f.values[vi]?.[0]);
  return Number.isFinite(v) ? { value: v, unit: f.fields[vi]!.unit, label: f.fields[vi]!.name } : null;
}

/** Long format (time, category, value) to a grid: x = sorted times, y = categories in first-seen order. Cells are NaN where nothing was reported. */
export function frameHeat(f: FrameLike): { xs: number[]; ys: string[]; z: number[][] } | null {
  const ti = f.fields.findIndex((x) => x.type === "time"), ci = f.fields.findIndex((x) => x.type === "string"), vi = f.fields.findIndex((x) => x.type === "number");
  if (ti < 0 || ci < 0 || vi < 0) return null;
  const xs = new Set<number>(), ys: string[] = [], cell = new Map<string, number>();
  for (let i = 0; i < frameRows(f); i++) {
    const t = epoch(f.values[ti]?.[i]), v = num(f.values[vi]?.[i]), y = String(f.values[ci]?.[i] ?? "");
    if (!Number.isFinite(t) || !Number.isFinite(v)) continue;
    xs.add(t); if (!ys.includes(y)) ys.push(y); cell.set(t + "|" + y, v);
  }
  const sx = [...xs].sort((a, b) => a - b);
  return sx.length ? { xs: sx, ys, z: ys.map((y) => sx.map((t) => cell.get(t + "|" + y) ?? NaN)) } : null;
}

/** Visualizations a frame can show, best first. */
export function compatibleViz(f: FrameLike): VizKind[] {
  const shape = shapeOf(f), rows = frameRows(f), nums = f.fields.filter((x) => x.type === "number").length, strs = f.fields.filter((x) => x.type === "string").length;
  const out: VizKind[] = [];
  if (shape === "timeseries") out.push(rows === 1 && nums === 1 ? "stat" : "timeseries", ...(rows > 1 ? (["stat"] as VizKind[]) : []), "bar");
  else if (shape === "table") {
    if (rows === 1 && nums === 1 && strs === 0) out.push("stat");
    if (nums >= 1 && strs >= 1 && f.fields.some((x) => x.type === "time") && rows > 1) out.push("heatmap");
    if (nums >= 1 && strs >= 1 && rows <= 50 && !f.fields.some((x) => x.type === "time")) out.unshift("bar");
    if (nums >= 1 && f.fields.some((x) => x.type === "time") && strs === 0 && rows > 1) out.unshift("timeseries");
  }
  out.push("table");
  return [...new Set(out)];
}
/** The default visualization for a frame: what a person would most likely want to see first. */
export const pickViz = (f: FrameLike): VizKind => compatibleViz(f)[0] ?? "table";
