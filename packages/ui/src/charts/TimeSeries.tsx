// Time series chart in plain SVG: line, area or bars; several series; legend that toggles series; tooltip and crosshair (pointer and
// keyboard); drag to zoom (emits a time range, the caller decides what to do with it); responsive; a data table as the accessible fallback.
// No chart library: the whole chart is about 300 lines. Colours are kit tokens (--nb-series-1..8), text uses text tokens.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import type { SeriesLike } from "./frame.js";
import { downsample, formatFull, formatTime, formatValue, linePath, medianStep, nearestIndex, niceTicks, timeTicks } from "./math.js";
import { adoptChartStyles } from "./styles.js";

export const MAX_SERIES = 24;
const M = { l: 54, r: 12, t: 8, b: 22 };
const PALETTE = 8;
const color = (i: number) => `var(--nb-series-${(i % PALETTE) + 1})`;

export interface TimeSeriesProps {
  series: SeriesLike[];
  kind?: "line" | "area" | "bars";
  label: string;
  height?: number;
  /** Unit for the axis and tooltip when a series has none (see formatValue). */
  unit?: string;
  /** Fixed time axis (epoch ms), for example the queried range, so a gap at the edges stays visible. */
  range?: { from: number; to: number };
  /** Drag over the plot (or Enter, arrows, Enter on the keyboard) to select a range; called with epoch ms. Omit to disable zooming. */
  onZoom?: (r: { from: number; to: number }) => void;
  legend?: boolean;
  testId?: string;
}

const rangeText = (a: number, b: number) => `${formatFull(a)} to ${formatFull(b)}`;

export function TimeSeries(p: TimeSeriesProps) {
  const wrap = useRef<HTMLDivElement>(null);
  const [w, setW] = useState(560);
  const [hover, setHover] = useState<number | null>(null);   // time under the crosshair (epoch ms)
  const [kbd, setKbd] = useState(false);                     // the crosshair was moved with the keyboard: announce it
  const [off, setOff] = useState<ReadonlySet<string>>(new Set());
  const [drag, setDrag] = useState<{ a: number; b: number } | null>(null); // px in svg space
  const [anchor, setAnchor] = useState<number | null>(null);               // keyboard selection start (epoch ms)
  const [table, setTable] = useState(false);
  const h = p.height ?? 220, kind = p.kind ?? "line";
  useLayoutEffect(() => adoptChartStyles(wrap.current), []);
  useEffect(() => {
    const el = wrap.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => setW(Math.max(160, Math.floor(el.clientWidth))));
    ro.observe(el); setW(Math.max(160, Math.floor(el.clientWidth) || 560));
    return () => ro.disconnect();
  }, []);

  const all = useMemo(() => p.series.filter((s) => s.points.length), [p.series]);
  const cut = all.length > MAX_SERIES;
  const shown = useMemo(() => all.slice(0, MAX_SERIES).map((s, i) => ({ s, i })).filter((x) => !off.has(x.s.name)), [all, off]);
  const geo = useMemo(() => {
    if (!shown.length) return null;
    let t0 = p.range?.from ?? Infinity, t1 = p.range?.to ?? -Infinity, v0 = Infinity, v1 = -Infinity, step = Infinity;
    for (const { s } of shown) {
      if (!p.range) { t0 = Math.min(t0, s.points[0]!.t); t1 = Math.max(t1, s.points[s.points.length - 1]!.t); }
      for (const q of s.points) { if (q.v < v0) v0 = q.v; if (q.v > v1) v1 = q.v; }
      const st = medianStep(s.points); if (st > 0) step = Math.min(step, st);
    }
    if (kind === "bars" && Number.isFinite(step) && !p.range) { t0 -= step / 2; t1 += step / 2; }
    if (t1 <= t0) t1 = t0 + 1000;
    if (kind !== "line" || (v0 >= 0 && v0 <= v1 * 0.3)) v0 = Math.min(v0, 0);
    if (v0 === v1) { v0 -= 1; v1 += 1; }
    const pad = (v1 - v0) * 0.05, lo = v0 === 0 ? 0 : v0 - pad, hi = v1 + pad;
    const iw = w - M.l - M.r, ih = h - M.t - M.b;
    const x = (t: number) => M.l + ((t - t0) / (t1 - t0)) * iw, y = (v: number) => M.t + (1 - (v - lo) / (hi - lo)) * ih;
    const tOf = (px: number) => t0 + ((px - M.l) / iw) * (t1 - t0);
    const base = y(Math.max(lo, Math.min(hi, 0)));
    const k = shown.length;
    const bw = kind === "bars" && Number.isFinite(step) ? Math.max(1, (x(t0 + step) - x(t0)) * 0.8) / k : 0;
    const ds = kind === "bars" ? [] : shown.map(({ s }) => downsample(s.points, Math.max(8, Math.floor(iw * 2))));
    const paths = ds.map((pts) => linePath(pts, x, y)), areas = kind === "area" ? ds.map((pts) => linePath(pts, x, y, +base.toFixed(1))) : [];
    return { x, y, tOf, iw, ih, t0, t1, base, bw, paths, areas, yt: niceTicks(lo, hi, 4), xt: timeTicks(t0, t1, Math.max(2, Math.floor(iw / 90))) };
  }, [shown, w, h, kind, p.range?.from, p.range?.to]);

  if (!all.length || !geo) return <div class="nbc nbc-empty" ref={wrap} data-testid={p.testId} role="status">{all.length ? "All series are hidden. Use the legend to show one." : "No time series in this result."}{!geo && all.length > 0 && <Legend items={all} off={off} setOff={setOff} />}</div>;

  const ref = shown.reduce((a, x) => (x.s.points.length > a.s.points.length ? x : a), shown[0]!).s;
  const hi = hover === null ? -1 : nearestIndex(ref.points, hover);
  const ht = hi >= 0 ? ref.points[hi]!.t : null;
  const rows = ht === null ? [] : shown.map(({ s, i }) => { const j = nearestIndex(s.points, ht); return { s, i, pt: j >= 0 && Math.abs(s.points[j]!.t - ht) <= Math.max(medianStep(ref.points), 1) * 1.5 ? s.points[j]! : null }; });
  const fmt = (s: SeriesLike, v: number) => formatValue(v, s.unit ?? p.unit);
  const px = (e: PointerEvent, el: Element) => { const r = el.getBoundingClientRect(); return r.width ? ((e.clientX - r.left) / r.width) * w : 0; };
  const clampX = (v: number) => Math.max(M.l, Math.min(w - M.r, v));
  const zoomable = !!p.onZoom;
  const finish = () => {
    if (drag && p.onZoom && Math.abs(drag.b - drag.a) >= 6) { const a = geo.tOf(Math.min(drag.a, drag.b)), b = geo.tOf(Math.max(drag.a, drag.b)); p.onZoom({ from: Math.round(a), to: Math.round(b) }); }
    setDrag(null);
  };
  const onKey = (e: KeyboardEvent) => {
    const n = ref.points.length, cur = hi;
    const go = (i: number) => { const j = Math.max(0, Math.min(n - 1, i)); setHover(ref.points[j]!.t); setKbd(true); e.preventDefault(); };
    if (e.key === "ArrowRight") go(cur + 1); else if (e.key === "ArrowLeft") go(cur < 0 ? n - 1 : cur - 1);
    else if (e.key === "Home") go(0); else if (e.key === "End") go(n - 1);
    else if (e.key === "Enter" && zoomable && ht !== null) {
      e.preventDefault();
      if (anchor === null) { setAnchor(ht); setKbd(true); }
      else { if (anchor !== ht) p.onZoom!({ from: Math.min(anchor, ht), to: Math.max(anchor, ht) }); setAnchor(null); }
    } else if (e.key === "Escape") { if (anchor !== null) setAnchor(null); else { setHover(null); setKbd(false); } }
  };
  const tipLeft = ht === null ? 0 : Math.min(w - 170, Math.max(0, geo.x(ht) + 12));
  const stats = shown.slice(0, 4).map(({ s }) => { const vs = s.points.map((q) => q.v); return `${s.name}: min ${fmt(s, Math.min(...vs))}, max ${fmt(s, Math.max(...vs))}, last ${fmt(s, vs[vs.length - 1]!)}`; }).join("; ");
  const summary = `${p.label}: ${kind} chart, ${shown.length} series, ${ref.points.length} points from ${rangeText(geo.t0, geo.t1)}. ${stats}.`;
  const live = kbd && ht !== null ? `${formatFull(ht)}: ${rows.map((r) => `${r.s.name} ${r.pt ? fmt(r.s, r.pt.v) : "no value"}`).join(", ")}${anchor !== null ? `. Selection starts at ${formatFull(anchor)}, press Enter at the end of the range` : ""}` : "";

  return (
    <div class="nbc" ref={wrap} data-testid={p.testId} data-kind={kind} data-series={shown.length}>
      <div class="nbc-plot" tabIndex={0} role="group" aria-label={`${summary} Left and right arrow keys inspect values${zoomable ? ", Enter twice selects a range to zoom to" : ""}.`}
        onKeyDown={onKey} onBlur={() => { setHover(null); setKbd(false); setAnchor(null); }}>
        <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} role="img" aria-label={summary} data-testid="plot"
          onPointerMove={(e) => { const x = clampX(px(e, e.currentTarget)); setKbd(false); setHover(geo.tOf(x)); if (drag) setDrag({ a: drag.a, b: x }); }}
          onPointerLeave={() => { if (!drag) setHover(null); }}
          onPointerDown={zoomable ? (e) => { if (e.button !== 0) return; const x = clampX(px(e, e.currentTarget)); (e.currentTarget as Element).setPointerCapture?.(e.pointerId); setDrag({ a: x, b: x }); } : undefined}
          onPointerUp={zoomable ? finish : undefined} onPointerCancel={() => setDrag(null)}>
          {geo.yt.map((v) => (
            <g key={"y" + v}>
              <line class="nbc-grid" x1={M.l} x2={w - M.r} y1={geo.y(v)} y2={geo.y(v)} />
              <text class="nbc-tick" x={M.l - 6} y={geo.y(v)} text-anchor="end" dominant-baseline="middle">{formatValue(v, p.unit ?? shown[0]!.s.unit)}</text>
            </g>
          ))}
          {geo.xt.map((t) => <text key={"x" + t} class="nbc-tick" x={geo.x(t)} y={h - 6} text-anchor="middle">{formatTime(t, geo.t1 - geo.t0)}</text>)}
          <line class="nbc-axis" x1={M.l} x2={w - M.r} y1={h - M.b} y2={h - M.b} />
          {kind === "bars"
            ? shown.map(({ s, i }, k) => <g key={s.name} fill={color(i)}>{downsample(s.points, Math.max(8, Math.floor(geo.iw))).map((q) => {
                const yy = geo.y(q.v), top = Math.min(yy, geo.base), ht2 = Math.max(1, Math.abs(geo.base - yy));
                return <rect key={q.t} x={geo.x(q.t) - (geo.bw * shown.length) / 2 + k * geo.bw} y={top} width={Math.max(1, geo.bw - 0.5)} height={ht2} />;
              })}</g>)
            : geo.paths.map((d, k) => <g key={shown[k]!.s.name}>
                {kind === "area" && <path class="nbc-area" d={geo.areas[k]} fill={color(shown[k]!.i)} />}
                <path class="nbc-line" d={d} stroke={color(shown[k]!.i)} />
              </g>)}
          {drag && <rect class="nbc-sel" data-testid="selection" x={Math.min(drag.a, drag.b)} y={M.t} width={Math.abs(drag.b - drag.a)} height={geo.ih} />}
          {anchor !== null && <line class="nbc-anchor" x1={geo.x(anchor)} x2={geo.x(anchor)} y1={M.t} y2={h - M.b} />}
          {ht !== null && <line class="nbc-cross" data-testid="crosshair" x1={geo.x(ht)} x2={geo.x(ht)} y1={M.t} y2={h - M.b} />}
          {ht !== null && kind !== "bars" && rows.map((r) => r.pt && <circle key={r.s.name} class="nbc-dot" cx={geo.x(r.pt.t)} cy={geo.y(r.pt.v)} r={4} fill={color(r.i)} />)}
        </svg>
        {ht !== null && !drag && (
          <div class="nbc-tip" style={{ left: `${tipLeft}px` }} aria-hidden="true" data-testid="tooltip">
            <div class="nbc-tip-time">{formatFull(ht)}</div>
            {rows.map((r) => (
              <div class="nbc-tip-row" key={r.s.name}>
                <span class="nbc-swatch" style={{ background: color(r.i) }} />
                <span class="nbc-tip-name">{r.s.name}</span>
                <span class="nbc-tip-val">{r.pt ? fmt(r.s, r.pt.v) : "-"}</span>
              </div>
            ))}
          </div>
        )}
        <span class="nb-sr" role="status" aria-live="polite">{live}</span>
      </div>
      {(p.legend ?? all.length > 1) && <Legend items={all.slice(0, MAX_SERIES)} off={off} setOff={setOff} />}
      {cut && <p class="nbc-note">Showing the first {MAX_SERIES} of {all.length} series. The table has none of the rest either; narrow the query.</p>}
      <div class="nbc-foot">
        <span>{zoomable ? "Drag on the chart to zoom." : ""}</span>
        <button type="button" class="nbc-link" aria-expanded={table} data-testid="table-toggle" onClick={() => setTable(!table)}>{table ? "Hide data table" : "Show data table"}</button>
      </div>
      {table && <DataGrid series={shown.map((x) => x.s)} base={ref} fmt={fmt} />}
    </div>
  );
}

function Legend(p: { items: SeriesLike[]; off: ReadonlySet<string>; setOff: (s: ReadonlySet<string>) => void }) {
  const toggle = (name: string, solo: boolean) => {
    const n = new Set(p.off);
    if (solo) { const others = p.items.filter((s) => s.name !== name).map((s) => s.name); const only = others.every((o) => n.has(o)) && !n.has(name); n.clear(); if (!only) others.forEach((o) => n.add(o)); }
    else if (n.has(name)) n.delete(name); else n.add(name);
    p.setOff(n);
  };
  return (
    <ul class="nbc-legend" aria-label="Series. Press to show or hide; Shift shows only this one." data-testid="legend">
      {p.items.map((s, i) => (
        <li key={s.name}><button type="button" aria-pressed={!p.off.has(s.name)} title={s.name} data-series={s.name} onClick={(e) => toggle(s.name, e.shiftKey)}>
          <span class="nbc-swatch" style={{ background: color(i) }} aria-hidden="true" /><span class="nbc-legend-name">{s.name}</span></button></li>
      ))}
    </ul>
  );
}

const TABLE_ROWS = 200;
function DataGrid(p: { series: SeriesLike[]; base: SeriesLike; fmt: (s: SeriesLike, v: number) => string }) {
  const pts = p.base.points, step = Math.max(1, Math.ceil(pts.length / TABLE_ROWS));
  const idx: number[] = []; for (let i = 0; i < pts.length; i += step) idx.push(i);
  return (
    <div class="nbc-tablewrap" tabIndex={0} role="region" aria-label="Chart data">
      <table class="nbc-table" data-testid="data-table">
        <caption class="nb-sr">Values of the chart{step > 1 ? `, every ${step}th point` : ""}</caption>
        <thead><tr><th scope="col">Time (UTC)</th>{p.series.map((s) => <th scope="col" class="num" key={s.name}>{s.name}</th>)}</tr></thead>
        <tbody>{idx.map((i) => { const t = pts[i]!.t; return (
          <tr key={t}><th scope="row">{formatFull(t)}</th>{p.series.map((s) => { const j = nearestIndex(s.points, t); const q = j >= 0 && Math.abs(s.points[j]!.t - t) <= Math.max(medianStep(pts), 1) * 0.5 ? s.points[j]! : null; return <td class="num" key={s.name}>{q ? p.fmt(s, q.v) : ""}</td>; })}</tr>); })}</tbody>
      </table>
    </div>
  );
}
