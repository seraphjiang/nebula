// Pure maths for the time series chart: ticks, formatting, downsampling, hit testing.
import type { Series } from "@nebula/sdk";

/** About `count` round tick values covering [min, max] (1, 2, 5 x 10^n steps). */
export function niceTicks(min: number, max: number, count = 5): number[] {
  if (!(Number.isFinite(min) && Number.isFinite(max))) return [];
  if (min === max) return [min];
  const raw = (max - min) / Math.max(1, count);
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw)!;
  const out: number[] = [];
  for (let v = Math.ceil(min / step) * step; v <= max + step * 1e-9; v += step) out.push(Math.abs(v) < step * 1e-9 ? 0 : +v.toPrecision(12));
  return out;
}

const STEPS = [1e3, 5e3, 15e3, 3e4, 6e4, 3e5, 9e5, 18e5, 36e5, 108e5, 216e5, 432e5, 864e5, 6048e5, 2592e6];
/** Time ticks (UTC, aligned to the step) covering [t0, t1]. */
export function timeTicks(t0: number, t1: number, count = 6): number[] {
  if (!(t1 > t0)) return Number.isFinite(t0) ? [t0] : [];
  const step = STEPS.find((s) => (t1 - t0) / s <= count) ?? STEPS[STEPS.length - 1]!;
  const out: number[] = [];
  for (let t = Math.ceil(t0 / step) * step; t <= t1; t += step) out.push(t);
  return out;
}

const p2 = (n: number) => String(n).padStart(2, "0");
/** UTC label sized to the span: HH:MM:SS under 10 minutes, HH:MM under 2 days, otherwise MM-DD. */
export function formatTime(t: number, span: number): string {
  const d = new Date(t);
  if (span < 6e5) return `${p2(d.getUTCHours())}:${p2(d.getUTCMinutes())}:${p2(d.getUTCSeconds())}`;
  if (span < 1728e5) return `${p2(d.getUTCHours())}:${p2(d.getUTCMinutes())}`;
  return `${p2(d.getUTCMonth() + 1)}-${p2(d.getUTCDate())}`;
}
export const formatFull = (t: number) => new Date(t).toISOString().replace("T", " ").replace(/\.\d+Z$/, "Z");

/** Compact number: 1.2k, 3.4M, 0.25. */
export function formatNumber(v: number): string {
  const a = Math.abs(v);
  if (a >= 1e9) return +(v / 1e9).toPrecision(3) + "G";
  if (a >= 1e6) return +(v / 1e6).toPrecision(3) + "M";
  if (a >= 1e4) return +(v / 1e3).toPrecision(3) + "k";
  if (a >= 1) return String(+v.toPrecision(4));
  return a === 0 ? "0" : String(+v.toPrecision(3));
}

/** Keeps first, last, min and max of each bucket so spikes survive. Result has at most ~max points (4 per bucket). */
export function downsample<T extends { t: number; v: number }>(pts: readonly T[], max: number): T[] {
  if (pts.length <= max || max < 8) return [...pts];
  const buckets = Math.floor(max / 4), size = pts.length / buckets, out: T[] = [];
  for (let b = 0; b < buckets; b++) {
    const lo = Math.floor(b * size), hi = Math.min(pts.length, Math.floor((b + 1) * size));
    if (lo >= hi) continue;
    let mn = lo, mx = lo;
    for (let i = lo; i < hi; i++) { if (pts[i]!.v < pts[mn]!.v) mn = i; if (pts[i]!.v > pts[mx]!.v) mx = i; }
    for (const i of [...new Set([lo, mn, mx, hi - 1])].sort((a, c) => a - c)) out.push(pts[i]!);
  }
  return out;
}

/** Index of the point whose time is nearest to t (points sorted by time). -1 for an empty list. */
export function nearestIndex(pts: readonly { t: number }[], t: number): number {
  if (!pts.length) return -1;
  let lo = 0, hi = pts.length - 1;
  while (lo < hi) { const mid = (lo + hi) >> 1; if (pts[mid]!.t < t) lo = mid + 1; else hi = mid; }
  return lo > 0 && Math.abs(pts[lo - 1]!.t - t) <= Math.abs(pts[lo]!.t - t) ? lo - 1 : lo;
}

export function extent(series: readonly Series[]): { t0: number; t1: number; v0: number; v1: number } | null {
  let t0 = Infinity, t1 = -Infinity, v0 = Infinity, v1 = -Infinity;
  for (const s of series) for (const p of s.points) { if (p.t < t0) t0 = p.t; if (p.t > t1) t1 = p.t; if (p.v < v0) v0 = p.v; if (p.v > v1) v1 = p.v; }
  return t0 === Infinity ? null : { t0, t1, v0, v1 };
}
