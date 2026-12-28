// Time series: line and area, several series, stacked or percent, step or linear lines, threshold lines, legend that toggles series,
// tooltip and crosshair (pointer and keyboard), drag to brush a time range (emitted, the host decides), click or Enter for a datum.
// Drawing code moved out of packages/ui/src/charts/TimeSeries.tsx (X28.3); no chart library, tokens only.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { downsample, formatFull, formatTime, formatValue, linePath, medianStep, nearestIndex, niceTicks, timeTicks, type SeriesLike } from "../kit";
import { color, legendBox, maxOf, minOf, selection, seriesNamer, seriesOf, toneColor, type Threshold } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export const MAX_SERIES = 24;
export interface Options { mode: "line" | "area"; stacking: "none" | "stacked" | "percent"; interpolation: "linear" | "step"; lineWidth: number; legend: { show: boolean }; unit: string; min: number | null; max: number | null; thresholds: Threshold[] }
export const defaults: Options = { mode: "line", stacking: "none", interpolation: "linear", lineWidth: 2, legend: { show: true }, unit: "", min: null, max: null, thresholds: [] };
const M = { l: 54, r: 12, t: 8, b: 22 };

interface Band { lo: number; hi: number; t: number }
/** Stacked bands per series on the union of timestamps; a missing value counts as 0. Percent scales every timestamp to 0..100. */
export function stack(series: readonly SeriesLike[], percent: boolean): Band[][] {
  const ts = [...new Set(series.flatMap((s) => s.points.map((p) => p.t)))].sort((a, b) => a - b);
  const vals = series.map((s) => new Map(s.points.map((p) => [p.t, p.v])));
  const bands = series.map(() => [] as Band[]);
  for (const t of ts) {
    const tot = vals.reduce((a, m) => a + Math.max(0, m.get(t) ?? 0), 0);
    let acc = 0;
    vals.forEach((m, k) => { const v = Math.max(0, m.get(t) ?? 0), d = percent ? (tot ? (v / tot) * 100 : 0) : v; bands[k]!.push({ t, lo: acc, hi: acc + d }); acc += d; });
  }
  return bands;
}

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const [hover, setHover] = useState<number | null>(null);
  const [kbd, setKbd] = useState(false);
  const [off, setOff] = useState<ReadonlySet<string>>(new Set());
  const [drag, setDrag] = useState<{ a: number; b: number } | null>(null);
  const [anchor, setAnchor] = useState<number | null>(null);
  // P9-17: the legend names a series by what tells it apart ("frontend"), not by the field name and every label (`value{service="frontend"}`); a repeat gets a number so names stay keys
  const all = useMemo(() => {
    const ser = seriesOf(p.input.frames as Frame[]).filter((s) => s.points.length), name = seriesNamer(ser), seen = new Map<string, number>();
    return ser.map((s) => { const n = name(s), k = seen.get(n) ?? 0; seen.set(n, k + 1); return { ...s, name: k ? `${n} (${k + 1})` : n }; });
  }, [p.input.frames]);
  const shown = useMemo(() => all.slice(0, MAX_SERIES).map((s, i) => ({ s, i })).filter((x) => !off.has(x.s.name)), [all, off]);
  const stacked = o.stacking !== "none", pct = o.stacking === "percent", area = o.mode === "area" || stacked;
  const legendH = o.legend.show && all.length > 1 ? legendBox(all.slice(0, MAX_SERIES).map((x) => x.name), w).height : 0, ph = Math.max(60, h - legendH);
  const geo = useMemo(() => {
    if (!shown.length || w <= 0) return null;
    const rng = p.input.timeRange;
    const bands = stacked ? stack(shown.map((x) => x.s), pct) : null;
    let t0 = rng?.from ?? Infinity, t1 = rng?.to ?? -Infinity, v0 = Infinity, v1 = -Infinity;
    shown.forEach(({ s }, k) => {
      if (!rng) { t0 = Math.min(t0, s.points[0]!.t); t1 = Math.max(t1, s.points[s.points.length - 1]!.t); }
      if (bands) for (const b of bands[k]!) { v0 = Math.min(v0, b.lo); v1 = Math.max(v1, b.hi); } else for (const q of s.points) { v0 = Math.min(v0, q.v); v1 = Math.max(v1, q.v); }
    });
    for (const th of o.thresholds) { v0 = Math.min(v0, th.value); v1 = Math.max(v1, th.value); }
    if (t1 <= t0) t1 = t0 + 1000;
    if (area || (v0 >= 0 && v0 <= v1 * 0.3)) v0 = Math.min(v0, 0);
    if (v0 === v1) { v0 -= 1; v1 += 1; }
    const padv = (v1 - v0) * 0.05;
    let lo = v0 === 0 ? 0 : v0 - padv, hi = pct ? 100 : v1 + padv;
    if (o.min !== null) lo = o.min; if (o.max !== null) hi = o.max;
    if (hi <= lo) hi = lo + 1;
    const iw = w - M.l - M.r, ih = ph - M.t - M.b;
    const x = (t: number) => M.l + ((t - t0) / (t1 - t0)) * iw, y = (v: number) => M.t + (1 - (Math.max(lo, Math.min(hi, v)) - lo) / (hi - lo)) * ih;
    const tOf = (px: number) => t0 + ((px - M.l) / iw) * (t1 - t0);
    const base = y(Math.max(lo, Math.min(hi, 0)));
    const cap = Math.max(8, Math.floor(iw * 2));
    const step = o.interpolation === "step";
    const line = (pts: { t: number; v: number }[]) => step ? pts.map((q, i) => (i ? `H${x(q.t).toFixed(1)}V${y(q.v).toFixed(1)}` : `M${x(q.t).toFixed(1)} ${y(q.v).toFixed(1)}`)).join("") : linePath(downsample(pts, cap), x, y);
    const parts = shown.map(({ s }, k) => {
      if (bands) {
        const b = bands[k]!, up = b.map((q) => ({ t: q.t, v: q.hi })), lw = b.map((q) => ({ t: q.t, v: q.lo }));
        const d = line(up);
        const rev = [...lw].reverse().map((q) => `L${x(q.t).toFixed(1)} ${y(q.v).toFixed(1)}`).join("");
        return { d, a: d && `${d}${rev}Z` };
      }
      const pts = s.points, d = line(pts);
      return { d, a: area ? (step ? `${d}L${x(pts[pts.length - 1]!.t).toFixed(1)} ${base.toFixed(1)}L${x(pts[0]!.t).toFixed(1)} ${base.toFixed(1)}Z` : linePath(downsample(pts, cap), x, y, +base.toFixed(1))) : "" };
    });
    return { x, y, tOf, iw, ih, t0, t1, parts, yt: niceTicks(lo, hi, Math.max(2, Math.floor(ih / 50))), xt: timeTicks(t0, t1, Math.max(2, Math.floor(iw / 90))) };
  }, [shown, w, ph, o.mode, o.stacking, o.interpolation, o.min, o.max, o.thresholds, p.input.timeRange?.from, p.input.timeRange?.to]);
  if (!hasRoom(p.size)) return <div />;
  if (!all.length || !geo) return <div class="nbc nbc-empty" role="status" data-testid="viz-timeseries">{all.length ? "All series are hidden. Use the legend to show one." : "No time series in this result."}{!geo && all.length > 0 && <Legend items={all} off={off} setOff={setOff} />}</div>;

  const ref = shown.reduce((a, x) => (x.s.points.length > a.s.points.length ? x : a), shown[0]!).s;
  const hi = hover === null ? -1 : nearestIndex(ref.points, hover), ht = hi >= 0 ? ref.points[hi]!.t : null;
  const ms = Math.max(medianStep(ref.points), 1);
  const rows = ht === null ? [] : shown.map(({ s, i }) => { const j = nearestIndex(s.points, ht); return { s, i, pt: j >= 0 && Math.abs(s.points[j]!.t - ht) <= ms * 1.5 ? s.points[j]! : null }; });
  const fmt = (s: SeriesLike, v: number) => formatValue(v, o.unit || s.unit);
  const px = (e: PointerEvent, el: Element) => { const r = el.getBoundingClientRect(); return r.width ? ((e.clientX - r.left) / r.width) * w : 0; };
  const clampX = (v: number) => Math.max(M.l, Math.min(w - M.r, v));
  const click = (t: number) => p.emit({ type: "click", selection: selection(0, { time: t, ...Object.fromEntries(shown.map(({ s }) => { const j = nearestIndex(s.points, t); return [s.name, j >= 0 ? s.points[j]!.v : null]; })) }, undefined, { from: t, to: t + ms }) });
  const finish = () => {
    if (drag && Math.abs(drag.b - drag.a) >= 6) p.emit({ type: "brush", axis: "time", from: Math.round(geo.tOf(Math.min(drag.a, drag.b))), to: Math.round(geo.tOf(Math.max(drag.a, drag.b))) });
    else if (drag && ht !== null) click(ht);
    setDrag(null);
  };
  const onKey = (e: KeyboardEvent) => {
    const n = ref.points.length;
    const go = (i: number) => { const j = Math.max(0, Math.min(n - 1, i)); setHover(ref.points[j]!.t); setKbd(true); e.preventDefault(); };
    if (e.key === "ArrowRight") go(hi + 1); else if (e.key === "ArrowLeft") go(hi < 0 ? n - 1 : hi - 1);
    else if (e.key === "Home") go(0); else if (e.key === "End") go(n - 1);
    else if (e.key === "Enter" && ht !== null) {
      e.preventDefault();
      if (!e.shiftKey) { click(ht); return; }
      if (anchor === null) { setAnchor(ht); setKbd(true); } else { if (anchor !== ht) p.emit({ type: "brush", axis: "time", from: Math.min(anchor, ht), to: Math.max(anchor, ht) }); setAnchor(null); }
    } else if (e.key === "Escape") { if (anchor !== null) setAnchor(null); else { setHover(null); setKbd(false); } }
  };
  const tipLeft = ht === null ? 0 : Math.min(w - 170, Math.max(0, geo.x(ht) + 12));
  const stats = shown.slice(0, 4).map(({ s }) => { const vs = s.points.map((q) => q.v); return `${s.name}: min ${fmt(s, minOf(vs))}, max ${fmt(s, maxOf(vs))}, last ${fmt(s, vs[vs.length - 1]!)}`; }).join("; ");
  const summary = `${o.mode} chart${stacked ? `, ${o.stacking}` : ""}, ${shown.length} series, ${ref.points.length} points from ${formatFull(geo.t0)} to ${formatFull(geo.t1)}. ${stats}.`;
  const live = kbd && ht !== null ? `${formatFull(ht)}: ${rows.map((r) => `${r.s.name} ${r.pt ? fmt(r.s, r.pt.v) : "no value"}`).join(", ")}${anchor !== null ? `. Range starts at ${formatFull(anchor)}, press Shift+Enter at the end` : ""}` : "";
  const yUnit = o.unit || shown[0]!.s.unit;

  return (
    <div class="nbc" data-testid="viz-timeseries" data-mode={o.mode} data-stacking={o.stacking} data-series={shown.length}>
      <div class="nbc-plot" tabIndex={0} role="group" aria-label={`${summary} Left and right arrows inspect values, Enter selects, Shift+Enter twice selects a time range.`} onKeyDown={onKey} onBlur={() => { setHover(null); setKbd(false); setAnchor(null); }}>
        <svg width={w} height={ph} viewBox={`0 0 ${w} ${ph}`} role="img" aria-label={summary} data-testid="plot"
          onPointerMove={(e) => { const x = clampX(px(e, e.currentTarget)); setKbd(false); setHover(geo.tOf(x)); if (drag) setDrag({ a: drag.a, b: x }); }}
          onPointerLeave={() => { if (!drag) setHover(null); }}
          onPointerDown={(e) => { if (e.button !== 0) return; const x = clampX(px(e, e.currentTarget)); (e.currentTarget as Element).setPointerCapture?.(e.pointerId); setDrag({ a: x, b: x }); }}
          onPointerUp={finish} onPointerCancel={() => setDrag(null)}>
          {geo.yt.map((v) => <g key={"y" + v}><line class="nbc-grid" x1={M.l} x2={w - M.r} y1={geo.y(v)} y2={geo.y(v)} /><text class="nbc-tick" x={M.l - 6} y={geo.y(v)} text-anchor="end" dominant-baseline="middle">{pct ? v + "%" : formatValue(v, yUnit)}</text></g>)}
          {geo.xt.map((t) => <text key={"x" + t} class="nbc-tick" x={geo.x(t)} y={ph - 6} text-anchor="middle">{formatTime(t, geo.t1 - geo.t0)}</text>)}
          <line class="nbc-axis" x1={M.l} x2={w - M.r} y1={ph - M.b} y2={ph - M.b} />
          {geo.parts.map((pt, k) => <g key={shown[k]!.s.name}>
            {pt.a && <path class="nbc-area" d={pt.a} fill={color(shown[k]!.i)} style={stacked ? { opacity: 0.5 } : undefined} />}
            <path class="nbc-line" d={pt.d} stroke={color(shown[k]!.i)} style={{ strokeWidth: o.lineWidth }} />
          </g>)}
          {o.thresholds.map((th) => <g key={th.tone + th.value}><line data-testid="threshold" x1={M.l} x2={w - M.r} y1={geo.y(th.value)} y2={geo.y(th.value)} stroke={toneColor(th.tone)} stroke-width="1.5" stroke-dasharray="6 4" /><title>{`${th.tone} at ${formatValue(th.value, yUnit)}`}</title></g>)}
          {drag && <rect class="nbc-sel" data-testid="selection" x={Math.min(drag.a, drag.b)} y={M.t} width={Math.abs(drag.b - drag.a)} height={geo.ih} />}
          {anchor !== null && <line class="nbc-anchor" x1={geo.x(anchor)} x2={geo.x(anchor)} y1={M.t} y2={ph - M.b} />}
          {ht !== null && <line class="nbc-cross" data-testid="crosshair" x1={geo.x(ht)} x2={geo.x(ht)} y1={M.t} y2={ph - M.b} />}
          {ht !== null && !stacked && rows.map((r) => r.pt && <circle key={r.s.name} class="nbc-dot" cx={geo.x(r.pt.t)} cy={geo.y(r.pt.v)} r={4} fill={color(r.i)} />)}
        </svg>
        {ht !== null && !drag && <div class="nbc-tip" style={{ left: `${tipLeft}px` }} aria-hidden="true" data-testid="tooltip">
          <div class="nbc-tip-time">{formatFull(ht)}</div>
          {rows.map((r) => <div class="nbc-tip-row" key={r.s.name}><span class="nbc-swatch" style={{ background: color(r.i) }} /><span class="nbc-tip-name">{r.s.name}</span><span class="nbc-tip-val">{r.pt ? fmt(r.s, r.pt.v) : "-"}</span></div>)}
        </div>}
        <span class="nb-sr" role="status" aria-live="polite">{live}</span>
      </div>
      {o.legend.show && all.length > 1 && <Legend items={all.slice(0, MAX_SERIES)} off={off} setOff={setOff} maxH={legendH} />}
      {all.length > MAX_SERIES && <p class="nbc-note">Showing the first {MAX_SERIES} of {all.length} series.</p>}
    </div>
  );
}

function Legend(p: { items: SeriesLike[]; off: ReadonlySet<string>; setOff: (s: ReadonlySet<string>) => void; maxH?: number }) {
  const toggle = (name: string, solo: boolean) => {
    const n = new Set(p.off);
    if (solo) { const others = p.items.filter((s) => s.name !== name).map((s) => s.name); const only = others.every((x) => n.has(x)) && !n.has(name); n.clear(); if (!only) others.forEach((x) => n.add(x)); }
    else if (n.has(name)) n.delete(name); else n.add(name);
    p.setOff(n);
  };
  return (
    <ul class="nbc-legend" aria-label="Series. Press to show or hide; Shift shows only this one." data-testid="legend" style={p.maxH ? { maxHeight: p.maxH - 6 + "px", overflowY: "auto" } : undefined}>
      {p.items.map((s, i) => <li key={s.name}><button type="button" aria-pressed={!p.off.has(s.name)} title={s.name} data-series={s.name} onClick={(e) => toggle(s.name, e.shiftKey)}><span class="nbc-swatch" style={{ background: color(i) }} aria-hidden="true" /><span class="nbc-legend-name">{s.name}</span></button></li>)}
    </ul>
  );
}

export default defineType<Options>({ defaults, view: View, exportSvg: true });
