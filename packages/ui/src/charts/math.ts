// Pure maths for the charts: ticks, number and unit formatting, downsampling, hit testing. No DOM.
export interface Pt { t: number; v: number }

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
  if (!Number.isFinite(v)) return String(v);
  const a = Math.abs(v);
  if (a >= 1e9) return +(v / 1e9).toPrecision(3) + "G";
  if (a >= 1e6) return +(v / 1e6).toPrecision(3) + "M";
  if (a >= 1e4) return +(v / 1e3).toPrecision(3) + "k";
  if (a >= 1) return String(+v.toPrecision(4));
  return a === 0 ? "0" : String(+v.toPrecision(3));
}

const sig = (v: number) => String(+v.toPrecision(3));
/**
 * Value with its unit. Known units (Grafana style ids): `percent` (0-100), `percentunit` (0-1), `s`, `ms`, `us`, `ns`,
 * `bytes` (1024 steps), `bits`, `bps`, `Bps`, `reqps`, `ops`, `none`/`short` (compact number). Anything else is appended as written.
 */
export function formatValue(v: number, unit?: string): string {
  if (!Number.isFinite(v)) return String(v);
  const a = Math.abs(v);
  switch (unit) {
    case undefined: case "": case "none": case "short": return formatNumber(v);
    case "percent": return sig(v) + "%";
    case "percentunit": return sig(v * 100) + "%";
    case "ns": case "us": case "ms": case "s": {
      const s = v * { ns: 1e-9, us: 1e-6, ms: 1e-3, s: 1 }[unit];
      const x = Math.abs(s);
      if (x === 0) return "0 s";
      if (x < 1e-6) return sig(s * 1e9) + " ns";
      if (x < 1e-3) return sig(s * 1e6) + " \u00b5s";
      if (x < 1) return sig(s * 1e3) + " ms";
      if (x < 120) return sig(s) + " s";
      if (x < 7200) return sig(s / 60) + " min";
      if (x < 172800) return sig(s / 3600) + " h";
      return sig(s / 86400) + " d";
    }
    case "bytes": case "bits": case "Bps": case "bps": {
      const names = unit === "bytes" ? ["B", "KiB", "MiB", "GiB", "TiB", "PiB"] : unit === "Bps" ? ["B/s", "KiB/s", "MiB/s", "GiB/s", "TiB/s", "PiB/s"] : unit === "bits" ? ["b", "kb", "Mb", "Gb", "Tb", "Pb"] : ["b/s", "kb/s", "Mb/s", "Gb/s", "Tb/s", "Pb/s"];
      const base = unit === "bytes" || unit === "Bps" ? 1024 : 1000;
      let i = 0, x = a;
      while (x >= base && i < names.length - 1) { x /= base; i++; }
      return sig(Math.sign(v) * x) + " " + names[i];
    }
    case "reqps": return formatNumber(v) + " req/s";
    case "ops": return formatNumber(v) + " ops/s";
    default: return formatNumber(v) + " " + unit;
  }
}

/** Keeps first, last, min and max of each bucket so spikes survive. Result has at most ~max points (4 per bucket). */
export function downsample<T extends Pt>(pts: readonly T[], max: number): T[] {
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

/** Typical gap between samples (median), 0 for fewer than two points. */
export function medianStep(pts: readonly { t: number }[]): number {
  if (pts.length < 2) return 0;
  const d: number[] = [];
  for (let i = 1; i < pts.length; i++) d.push(pts[i]!.t - pts[i - 1]!.t);
  d.sort((a, b) => a - b);
  return d[d.length >> 1]!;
}

/** SVG path for points, broken into separate runs where the time gap is over 2.5 x the typical step (a missing scrape is a gap, not a slope). */
export function linePath(pts: readonly Pt[], x: (t: number) => number, y: (v: number) => number, close?: number): string {
  const gap = medianStep(pts) * 2.5;
  let d = "", run: Pt[] = [];
  const flush = () => {
    if (!run.length) return;
    const f = run[0]!, l = run[run.length - 1]!;
    d += run.map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)} ${y(p.v).toFixed(1)}`).join("");
    if (close !== undefined) d += `L${x(l.t).toFixed(1)} ${close}L${x(f.t).toFixed(1)} ${close}Z`;
    run = [];
  };
  for (const p of pts) { if (run.length && gap > 0 && p.t - run[run.length - 1]!.t > gap) flush(); run.push(p); }
  flush();
  return d;
}
