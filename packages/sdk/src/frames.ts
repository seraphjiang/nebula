// Typed helpers for Frames (the one result shape of every datasource). Pure functions, no DOM, no dependencies.
import type { Field, Frame } from "./index";

/** Number of rows (all columns of a Frame have the same length). */
export const frameLength = (f: Frame): number => f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);

export const fieldIndex = (f: Frame, name: string): number => f.fields.findIndex((x) => x.name === name);

/** Row-oriented view: one object per row keyed by field name (duplicate names get a numeric suffix). */
export function frameToObjects(f: Frame, limit = Infinity): Record<string, unknown>[] {
  const keys = uniqueNames(f.fields);
  const n = Math.min(frameLength(f), limit);
  const out: Record<string, unknown>[] = [];
  for (let i = 0; i < n; i++) {
    const row: Record<string, unknown> = {};
    for (let c = 0; c < keys.length; c++) row[keys[c]!] = f.values[c]?.[i] ?? null;
    out.push(row);
  }
  return out;
}

export function uniqueNames(fields: readonly Field[]): string[] {
  const seen = new Map<string, number>();
  return fields.map((x) => {
    const n = seen.get(x.name) ?? 0;
    seen.set(x.name, n + 1);
    return n ? `${x.name}_${n + 1}` : x.name;
  });
}

/** Stable text for any cell value (objects as JSON, null as empty). */
export const cellText = (v: unknown): string =>
  v === null || v === undefined ? "" : typeof v === "object" ? JSON.stringify(v) : String(v);

export interface Series {
  /** Display name: the value field's name plus its labels, e.g. `value{series="demo"}`. */
  name: string;
  field: string;
  labels: Record<string, string>;
  unit?: string;
  /** Epoch milliseconds and value; rows with an unparseable time or a non-finite value are dropped. */
  points: { t: number; v: number }[];
}

/** Epoch ms from an RFC 3339 string, a Date, or a number (seconds when below 1e11, otherwise ms). NaN if invalid. */
export function toEpochMs(x: unknown): number {
  if (typeof x === "number") return Number.isFinite(x) ? (Math.abs(x) < 1e11 ? x * 1000 : x) : NaN;
  if (x instanceof Date) return x.getTime();
  if (typeof x === "string") return Date.parse(x);
  return NaN;
}

/** True when the frame has a time field and at least one number field. */
export const isTimeSeries = (f: Frame): boolean => f.fields.some((x) => x.type === "time") && f.fields.some((x) => x.type === "number");

/** One Series per number field, against the first time field. A frame without both returns []. */
export function toSeries(f: Frame): Series[] {
  const ti = f.fields.findIndex((x) => x.type === "time");
  if (ti < 0) return [];
  const out: Series[] = [];
  f.fields.forEach((fld, ci) => {
    if (fld.type !== "number") return;
    const pts: Series["points"] = [];
    const tc = f.values[ti] ?? [], vc = f.values[ci] ?? [];
    for (let i = 0; i < tc.length; i++) {
      const t = toEpochMs(tc[i]), raw = vc[i], v = typeof raw === "number" ? raw : raw === null || raw === undefined || raw === "" ? NaN : Number(raw);
      if (Number.isFinite(t) && Number.isFinite(v)) pts.push({ t, v });
    }
    const lab = fld.labels ?? {};
    const ls = Object.entries(lab).map(([k, v]) => `${k}="${v}"`).join(",");
    out.push({ name: ls ? `${fld.name}{${ls}}` : fld.name, field: fld.name, labels: lab, unit: fld.unit, points: pts });
  });
  return out;
}

/** All time series of a list of frames, with the frame name prefixed when more than one frame is given. */
export function framesToSeries(frames: readonly Frame[]): Series[] {
  const out: Series[] = [];
  for (const f of frames) for (const s of toSeries(f)) out.push(frames.length > 1 && f.name ? { ...s, name: `${f.name}: ${s.name}` } : s);
  return out;
}

/** One-line description of a frame for logs and agents, for example `series: 100 rows, time(time) value(number)`. */
export const describeFrame = (f: Frame): string =>
  `${f.name ?? "frame"}: ${frameLength(f)} rows, ${f.fields.map((x) => `${x.name}(${x.type})`).join(" ")}`;

const REL = /^now(?:([+-])(\d+)(ms|s|m|h|d|w))?$/;
const UNIT: Record<string, number> = { ms: 1, s: 1e3, m: 6e4, h: 36e5, d: 864e5, w: 6048e5 };

/** Resolve "now", "now-15m", "now+1h" or an absolute time to epoch ms. Throws on anything else. */
export function resolveTime(expr: string, now: number = Date.now()): number {
  const m = REL.exec(expr.trim());
  if (m) return m[1] ? now + (m[1] === "-" ? -1 : 1) * Number(m[2]) * UNIT[m[3]!]! : now;
  const t = Date.parse(expr);
  if (!Number.isFinite(t)) throw new Error(`invalid time ${JSON.stringify(expr)}: use RFC 3339 or now-15m`);
  return t;
}

/** The absolute RFC 3339 range for a possibly relative one. */
export function resolveRange(r: { from: string; to: string }, now: number = Date.now()): { from: string; to: string } {
  const f = resolveTime(r.from, now), t = resolveTime(r.to, now);
  if (f > t) throw new Error("time range: from is after to");
  return { from: new Date(f).toISOString(), to: new Date(t).toISOString() };
}
