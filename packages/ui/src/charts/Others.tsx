// Bar, stat, table and heatmap panels. Each one is readable without the chart: bars and heatmap cells carry their numbers as text or in a data table.
import { useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { DataTable, type Column } from "../primitives.js";
import { frameRows, type FrameLike } from "./frame.js";
import { formatFull, formatValue, formatTime } from "./math.js";
import { adoptChartStyles } from "./styles.js";

const color = (i: number) => `var(--nb-series-${(i % 8) + 1})`;
const useStyles = () => { const r = useRef<HTMLDivElement>(null); useLayoutEffect(() => adoptChartStyles(r.current), []); return r; };

// ---------- bars ----------
export interface BarItem { label: string; value: number }
/** Horizontal bars. A real table underneath: the label, the bar and the value are read in order, so there is no separate fallback. */
export function BarChart(p: { items: BarItem[]; label: string; unit?: string; limit?: number; sort?: boolean; testId?: string }) {
  const ref = useStyles();
  const items = useMemo(() => { const l = p.sort === false ? [...p.items] : [...p.items].sort((a, b) => b.value - a.value); return l.slice(0, p.limit ?? 30); }, [p.items, p.sort, p.limit]);
  if (!items.length) return <div class="nbc nbc-empty" ref={ref} role="status" data-testid={p.testId}>No values to compare.</div>;
  const max = Math.max(...items.map((i) => Math.abs(i.value)), Number.MIN_VALUE);
  return (
    <div class="nbc" ref={ref} data-testid={p.testId}>
      <table class="nbc-bars" aria-label={p.label}>
        <tbody>{items.map((it, i) => (
          <tr key={it.label + i}>
            <th scope="row" title={it.label}>{it.label}</th>
            <td aria-hidden="true"><div class="nbc-bar-track"><div class="nbc-bar" data-testid="bar" style={{ width: `${Math.max(0, (Math.abs(it.value) / max) * 100)}%` }} /></div></td>
            <td class="v">{formatValue(it.value, p.unit)}</td>
          </tr>))}
        </tbody>
      </table>
      {p.items.length > items.length && <p class="nbc-note">Showing {items.length} of {p.items.length}.</p>}
    </div>
  );
}

// ---------- stat ----------
export interface Threshold { value: number; tone: "success" | "warning" | "danger" }
/** One big number with its label, an optional sparkline and a tone from thresholds (the highest threshold at or below the value wins). */
export function StatPanel(p: { value: number | string | null; label: string; unit?: string; spark?: { t: number; v: number }[]; thresholds?: Threshold[]; testId?: string }) {
  const ref = useStyles();
  const n = typeof p.value === "number" ? p.value : NaN;
  const tone = Number.isFinite(n) ? [...(p.thresholds ?? [])].sort((a, b) => b.value - a.value).find((t) => n >= t.value)?.tone : undefined;
  const text = p.value === null || p.value === "" ? "No data" : typeof p.value === "number" ? formatValue(p.value, p.unit) : p.value;
  const sp = p.spark && p.spark.length > 1 ? p.spark : null;
  let d = "";
  if (sp) {
    const vs = sp.map((q) => q.v), lo = Math.min(...vs), hi = Math.max(...vs), t0 = sp[0]!.t, t1 = sp[sp.length - 1]!.t || 1;
    d = sp.map((q, i) => `${i ? "L" : "M"}${(((q.t - t0) / (t1 - t0 || 1)) * 100).toFixed(1)} ${(22 - ((q.v - lo) / (hi - lo || 1)) * 20).toFixed(1)}`).join("");
  }
  return (
    <div class="nbc nbc-stat" ref={ref} role="group" aria-label={`${p.label}: ${text}`} data-tone={tone} data-testid={p.testId}>
      <div class="nbc-stat-v" data-testid="stat-value">{text}</div>
      <div class="nbc-stat-l" title={p.label}>{p.label}</div>
      {sp && <svg viewBox="0 0 100 24" width="120" height="28" preserveAspectRatio="none" aria-hidden="true"><path class="nbc-spark" d={d} vector-effect="non-scaling-stroke" /></svg>}
    </div>
  );
}

// ---------- table ----------
type Row = Record<string, unknown> & { __i: number };
const cell = (v: unknown, unit?: string): string => v === null || v === undefined ? "" : typeof v === "number" ? formatValue(v, unit) : typeof v === "object" ? JSON.stringify(v) : String(v);
/** A frame as a sortable table (the kit's DataTable). Numbers right aligned with units, long results windowed. */
export function FrameTable(p: { frame: FrameLike; caption?: string; maxRows?: number; testId?: string }) {
  const ref = useStyles();
  const cols = useMemo<Column<Row>[]>(() => {
    const seen = new Map<string, number>();
    return p.frame.fields.map((f) => {
      const n = seen.get(f.name) ?? 0; seen.set(f.name, n + 1);
      const key = n ? `${f.name}_${n + 1}` : f.name;
      return { key, header: f.name, sortable: true, render: (r: Row) => <span class={f.type === "number" ? "nb-num" : undefined} title={cell(r[key])}>{f.type === "time" ? cell(r[key]).replace("T", " ") : cell(r[key], f.unit).slice(0, 200)}</span>, sortValue: (r: Row) => (r[key] ?? "") as string | number } as Column<Row>;
    });
  }, [p.frame]);
  const rows = useMemo<Row[]>(() => {
    const n = Math.min(frameRows(p.frame), p.maxRows ?? 5000), out: Row[] = [];
    for (let i = 0; i < n; i++) { const r: Row = { __i: i }; cols.forEach((c, k) => { r[c.key] = p.frame.values[k]?.[i] ?? null; }); out.push(r); }
    return out;
  }, [p.frame, cols, p.maxRows]);
  if (!rows.length) return <div class="nbc nbc-empty" ref={ref} role="status" data-testid={p.testId}>No rows.</div>;
  return (
    <div class="nbc" ref={ref} data-testid={p.testId}>
      <DataTable columns={cols} rows={rows} rowKey={(r) => String(r.__i)} caption={p.caption ?? p.frame.name ?? "Result"} virtual={rows.length > 200 ? { rowHeight: 36, height: 360 } : undefined} />
      {p.frame.meta?.truncated && <p class="nbc-note">The result was cut by the row limit.</p>}
    </div>
  );
}

// ---------- heatmap ----------
export interface HeatData { xs: number[]; ys: string[]; z: number[][] }
/** Basic heatmap: time across, category down, colour by value (one hue, lightness by value). Every cell has its number in a title and in the data table. */
export function Heatmap(p: { data: HeatData; label: string; unit?: string; testId?: string }) {
  const ref = useStyles();
  const [table, setTable] = useState(false);
  const [sel, setSel] = useState<{ r: number; c: number } | null>(null);
  const { xs, ys, z } = p.data;
  const [lo, hi] = useMemo(() => { let a = Infinity, b = -Infinity; for (const row of z) for (const v of row) if (Number.isFinite(v)) { if (v < a) a = v; if (v > b) b = v; } return [a, b]; }, [z]);
  if (!xs.length || !ys.length || lo === Infinity) return <div class="nbc nbc-empty" ref={ref} role="status" data-testid={p.testId}>No data for a heatmap.</div>;
  const L = 96, T = 4, B = 20, cw = Math.max(2, Math.min(40, 560 / xs.length)), ch = 20, W = L + cw * xs.length, H = T + ch * ys.length + B;
  const pct = (v: number) => Math.round(8 + ((v - lo) / (hi - lo || 1)) * 84);
  const cur = sel ? z[sel.r]?.[sel.c] : undefined;
  const MOVES: Record<string, [number, number]> = { ArrowRight: [0, 1], ArrowLeft: [0, -1], ArrowDown: [1, 0], ArrowUp: [-1, 0] };
  const move = (e: KeyboardEvent) => {
    const v = Object.hasOwn(MOVES, e.key) ? MOVES[e.key] : undefined; // own keys only: a key named "constructor" is not a move
    if (!v) { if (e.key === "Escape") setSel(null); return; }
    const s = sel ?? { r: 0, c: 0 };
    e.preventDefault(); setSel({ r: Math.max(0, Math.min(ys.length - 1, s.r + v[0])), c: Math.max(0, Math.min(xs.length - 1, s.c + v[1])) });
  };
  const span = xs[xs.length - 1]! - xs[0]!;
  return (
    <div class="nbc" ref={ref} data-testid={p.testId}>
      <div class="nbc-plot" tabIndex={0} role="group" aria-label={`${p.label}: heatmap of ${ys.length} rows by ${xs.length} times, values from ${formatValue(lo, p.unit)} to ${formatValue(hi, p.unit)}. Arrow keys move between cells.`} onKeyDown={move} onBlur={() => setSel(null)}>
        <svg width="100%" viewBox={`0 0 ${W} ${H}`} role="img" aria-label={p.label} style={{ maxWidth: `${W}px` }}>
          {ys.map((y, r) => <text key={y} class="nbc-tick" x={L - 6} y={T + r * ch + ch / 2} text-anchor="end" dominant-baseline="middle">{y.length > 14 ? y.slice(0, 13) + "\u2026" : y}</text>)}
          {z.map((row, r) => row.map((v, c) => Number.isFinite(v) && (
            <rect key={r + "-" + c} class="nbc-cell" data-testid="cell" x={L + c * cw} y={T + r * ch} width={cw} height={ch}
              style={{ fill: `color-mix(in srgb, var(--nb-series-1) ${pct(v)}%, var(--nb-card))` }}><title>{`${ys[r]} at ${formatFull(xs[c]!)}: ${formatValue(v, p.unit)}`}</title></rect>)))}
          {sel && <rect x={L + sel.c * cw} y={T + sel.r * ch} width={cw} height={ch} fill="none" stroke="var(--nb-fg)" stroke-width="2" />}
          <text class="nbc-tick" x={L} y={H - 5}>{formatTime(xs[0]!, span)}</text>
          <text class="nbc-tick" x={W} y={H - 5} text-anchor="end">{formatTime(xs[xs.length - 1]!, span)}</text>
        </svg>
        <span class="nb-sr" role="status" aria-live="polite">{sel && cur !== undefined ? `${ys[sel.r]} at ${formatFull(xs[sel.c]!)}: ${Number.isFinite(cur) ? formatValue(cur, p.unit) : "no value"}` : ""}</span>
      </div>
      <div class="nbc-foot"><span>{formatValue(lo, p.unit)} to {formatValue(hi, p.unit)}</span>
        <button type="button" class="nbc-link" aria-expanded={table} data-testid="table-toggle" onClick={() => setTable(!table)}>{table ? "Hide data table" : "Show data table"}</button></div>
      {table && <div class="nbc-tablewrap" tabIndex={0} role="region" aria-label="Heatmap data"><table class="nbc-table" data-testid="data-table"><thead><tr><th scope="col">Time (UTC)</th>{ys.map((y) => <th scope="col" class="num" key={y}>{y}</th>)}</tr></thead>
        <tbody>{xs.slice(0, 200).map((t, c) => <tr key={t}><th scope="row">{formatFull(t)}</th>{ys.map((y, r) => <td class="num" key={y}>{Number.isFinite(z[r]![c]!) ? formatValue(z[r]![c]!, p.unit) : ""}</td>)}</tr>)}</tbody></table></div>}
    </div>
  );
}
