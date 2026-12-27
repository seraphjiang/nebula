// Heatmap: time (or a category) across, a category down, colour by value (one hue, mix by value). Each cell carries its number in a
// title and in the live region; arrow keys move between cells. Moved out of packages/ui/src/charts (Heatmap) in X28.3.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { formatFull, formatTime, formatValue, frameHeat, frameRows } from "../kit";
import { clamp, isRange, selection, seriesNamer } from "../common";
import { seriesOf } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { scale: "linear" | "log"; min: number | null; max: number | null; showValues: boolean; unit: string }
export const defaults: Options = { scale: "linear", min: null, max: null, showValues: false, unit: "" };
interface Grid { unit?: string; xs: (number | string)[]; ys: string[]; z: number[][]; time: boolean; xName: string; yName: string }

/** (time, category, number) or (category, category, number) rows to a grid. */
export function gridOf(f: Frame | undefined): Grid | null {
  if (!f?.fields) return null;
  const h = frameHeat(f as never);
  const vi = f.fields.findIndex((x) => x.type === "number");
  if (h) return { unit: f.fields[vi]?.unit, xs: h.xs, ys: h.ys, z: h.z, time: true, xName: "time", yName: f.fields.find((x) => x.type === "string")!.name };
  const si = f.fields.map((x, i) => (x.type === "string" ? i : -1)).filter((i) => i >= 0);
  if (si.length < 2 || vi < 0) return null;
  const xs: string[] = [], ys: string[] = [], cell = new Map<string, number>();
  for (let r = 0; r < frameRows(f as never); r++) {
    const x = String(f.values[si[0]!]?.[r] ?? ""), y = String(f.values[si[1]!]?.[r] ?? ""), v = Number(f.values[vi]?.[r]);
    if (!Number.isFinite(v)) continue;
    if (!xs.includes(x)) xs.push(x); if (!ys.includes(y)) ys.push(y);
    cell.set(x + "\u0000" + y, v);
  }
  return xs.length ? { unit: f.fields[vi]!.unit, xs, ys, z: ys.map((y) => xs.map((x) => cell.get(x + "\u0000" + y) ?? NaN)), time: false, xName: f.fields[si[0]!]!.name, yName: f.fields[si[1]!]!.name } : null;
}

const MAX_COLS = 240, MAX_ROWS = 60;
/** A range query (one frame per series): a row per series (named by its labels), a column per timestamp (at most 240 columns: samples share a column, the latest wins; 60 rows). */
export function gridOfSeries(frames: readonly Frame[]): Grid | null {
  const ser = seriesOf(frames).filter((s) => s.points.length).slice(0, MAX_ROWS);
  if (!ser.length) return null;
  const all = [...new Set(ser.flatMap((s) => s.points.map((q) => q.t)))].sort((a, b) => a - b);
  const n = Math.min(all.length, MAX_COLS), col = new Map<number, number>();
  all.forEach((t, i) => col.set(t, Math.min(n - 1, Math.floor((i * n) / all.length))));
  const xs = Array.from({ length: n }, (_, c) => all[Math.floor((c * all.length) / n)]!);
  const nameOf = seriesNamer(ser), names = ser.map((s) => nameOf(s));
  const ys = names.map((nm, i) => (names.indexOf(nm) === i ? nm : `${nm} #${i + 1}`));
  const z = ser.map((s) => { const row: number[] = new Array(n).fill(NaN); for (const q of s.points) row[col.get(q.t)!] = q.v; return row; });
  return { unit: ser[0]!.unit, xs, ys, z, time: true, xName: "time", yName: "series" };
}
/** The grid of a result: long frames (time, category, number) as they are, range queries from their series. */
export const gridOfFrames = (frames: readonly Frame[]): Grid | null => (isRange(frames) ? gridOfSeries(frames) : gridOf(frames[0]));

const MOVES: Record<string, [number, number]> = { ArrowRight: [0, 1], ArrowLeft: [0, -1], ArrowDown: [1, 0], ArrowUp: [-1, 0] };
function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const g = useMemo(() => gridOfFrames(p.input.frames as Frame[]), [p.input.frames]);
  const [sel, setSel] = useState<{ r: number; c: number } | null>(null);
  const [lo, hi] = useMemo(() => { let a = Infinity, b = -Infinity; for (const row of g?.z ?? []) for (const v of row) if (Number.isFinite(v)) { if (v < a) a = v; if (v > b) b = v; } return [o.min ?? a, o.max ?? b]; }, [g, o.min, o.max]);
  if (!hasRoom(p.size)) return <div />;
  if (!g || lo === Infinity) return <div class="nbc nbc-empty" role="status" data-testid="viz-heatmap">No data for a heatmap.</div>;
  const { xs, ys, z } = g, unit = o.unit || g.unit, L = 96, T = 4, B = 22, ch = clamp((h - T - B - 24) / ys.length, 20, 32), cw = Math.max(2, Math.min(48, (w - L - 8) / xs.length)), W = L + cw * xs.length, H = T + ch * ys.length + B;
  const frac = (v: number) => clamp(o.scale === "log" ? Math.log1p(Math.max(0, v - lo)) / (Math.log1p(hi - lo) || 1) : (v - lo) / (hi - lo || 1), 0, 1);
  const xl = (i: number) => (g.time ? formatFull(xs[i] as number) : String(xs[i]));
  const text = (r: number, c: number) => `${ys[r]} at ${xl(c)}: ${Number.isFinite(z[r]![c]!) ? formatValue(z[r]![c]!, unit) : "no value"}`;
  const move = (e: KeyboardEvent) => {
    const v = MOVES[e.key];
    if (!v) { if (e.key === "Escape") setSel(null); else if (e.key === "Enter" && sel) { e.preventDefault(); pick(sel.r, sel.c); } return; }
    const s = sel ?? { r: 0, c: 0 }; e.preventDefault();
    setSel({ r: clamp(s.r + v[0], 0, ys.length - 1), c: clamp(s.c + v[1], 0, xs.length - 1) });
  };
  const pick = (r: number, c: number) => p.emit({ type: "click", selection: selection(0, { [g.xName]: xs[c], [g.yName]: ys[r], value: z[r]![c]! }, undefined, g.time ? { from: xs[c] as number, to: (xs[c + 1] as number | undefined) ?? (xs[c] as number) + 1 } : undefined) });
  const span = g.time ? (xs[xs.length - 1] as number) - (xs[0] as number) : 0;
  const every = Math.max(1, Math.ceil(ys.length / Math.max(1, Math.floor((H - T - B) / 16))));
  return (
    <div class="nbc" data-testid="viz-heatmap" data-scale={o.scale}>
      <div class="nbc-plot" tabIndex={0} role="group" aria-label={`Heatmap of ${ys.length} rows by ${xs.length} columns, values from ${formatValue(lo, unit)} to ${formatValue(hi, unit)}. Arrow keys move between cells, Enter selects.`} onKeyDown={move} onBlur={() => setSel(null)}>
        <svg width={Math.min(W, w)} viewBox={`0 0 ${W} ${H}`} role="img" aria-label="Heatmap" style={{ maxWidth: `${W}px` }}>
          {ys.map((y, r) => r % every === 0 && <text key={y} class="nbc-tick" x={L - 6} y={T + r * ch + ch / 2} text-anchor="end" dominant-baseline="middle">{y.length > 14 ? y.slice(0, 13) + "\u2026" : y}</text>)}
          {z.map((row, r) => row.map((v, c) => Number.isFinite(v) && (
            <rect key={r + "-" + c} class="nbc-cell" data-testid="cell" x={L + c * cw} y={T + r * ch} width={cw} height={ch} style={{ fill: `color-mix(in srgb, var(--nb-series-1) ${Math.round(8 + frac(v) * 84)}%, var(--nb-card))` }} onClick={() => pick(r, c)}><title>{text(r, c)}</title></rect>)))}
          {o.showValues && cw >= 32 && z.map((row, r) => row.map((v, c) => Number.isFinite(v) && <text key={"t" + r + "-" + c} class="nbc-tick nbv-cellval" x={L + c * cw + cw / 2} y={T + r * ch + ch / 2} text-anchor="middle" dominant-baseline="middle">{formatValue(v, unit)}</text>))}
          {sel && <rect x={L + sel.c * cw} y={T + sel.r * ch} width={cw} height={ch} fill="none" stroke="var(--nb-fg)" stroke-width="2" />}
          <text class="nbc-tick" x={L} y={H - 5}>{g.time ? formatTime(xs[0] as number, span) : String(xs[0])}</text>
          <text class="nbc-tick" x={W} y={H - 5} text-anchor="end">{g.time ? formatTime(xs[xs.length - 1] as number, span) : String(xs[xs.length - 1])}</text>
        </svg>
        <span class="nb-sr" role="status" aria-live="polite">{sel ? text(sel.r, sel.c) : ""}</span>
      </div>
      <div class="nbc-foot"><span data-testid="range">{formatValue(lo, unit)} to {formatValue(hi, unit)}{o.scale === "log" ? ", log colour scale" : ""}</span></div>
    </div>
  );
}
export default defineType<Options>({ defaults, view: View, exportSvg: true });
