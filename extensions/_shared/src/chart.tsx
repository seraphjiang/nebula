// Lightweight SVG time series chart: thin lines, recessive grid, crosshair + tooltip on hover, keyboard
// stepping (Left/Right/Home/End, Escape clears), legend for 2+ series. Series colours come from CSS custom
// properties --series-1..8 (see style.css of each extension), text always uses text tokens.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { Series } from "@nebula/sdk";
import { downsample, extent, formatFull, formatNumber, formatTime, nearestIndex, niceTicks, timeTicks } from "./chart-math";

export const MAX_SERIES = 8;
const M = { l: 48, r: 12, t: 8, b: 22 };

export function TimeSeriesChart(p: { series: Series[]; height?: number; label: string }) {
  const wrap = useRef<HTMLDivElement>(null);
  const [w, setW] = useState(560);
  const [hover, setHover] = useState<number | null>(null); // index into the reference series
  const h = p.height ?? 220;
  useEffect(() => {
    const el = wrap.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => setW(Math.max(160, Math.floor(el.clientWidth))));
    ro.observe(el);
    setW(Math.max(160, Math.floor(el.clientWidth)));
    return () => ro.disconnect();
  }, []);
  const shown = useMemo(() => p.series.filter((s) => s.points.length).slice(0, MAX_SERIES), [p.series]);
  const ex = useMemo(() => extent(shown), [shown]);
  const geo = useMemo(() => {
    if (!ex) return null;
    let v0 = ex.v0, v1 = ex.v1;
    if (v0 >= 0 && v0 <= v1 * 0.3) v0 = 0;
    if (v0 === v1) { v0 -= 1; v1 += 1; }
    const pad = (v1 - v0) * 0.05;
    const lo = v0 === 0 ? 0 : v0 - pad, hi = v1 + pad;
    const t0 = ex.t0, t1 = ex.t1 === ex.t0 ? ex.t0 + 1000 : ex.t1;
    const iw = w - M.l - M.r, ih = h - M.t - M.b;
    const x = (t: number) => M.l + ((t - t0) / (t1 - t0)) * iw;
    const y = (v: number) => M.t + (1 - (v - lo) / (hi - lo)) * ih;
    const paths = shown.map((s) => {
      const pts = downsample(s.points, Math.max(8, Math.floor(iw * 2)));
      return pts.map((q, i) => `${i ? "L" : "M"}${x(q.t).toFixed(1)} ${y(q.v).toFixed(1)}`).join("");
    });
    return { x, y, iw, ih, t0, t1, yt: niceTicks(lo, hi, 4), xt: timeTicks(t0, t1, Math.max(2, Math.floor(iw / 90))), paths };
  }, [ex, shown, w, h]);
  if (!geo || !ex) return <div class="viz-empty">No time series in this result.</div>;
  const ref = shown.reduce((a, s) => (s.points.length > a.points.length ? s : a), shown[0]!);
  const hv = hover !== null && hover < ref.points.length ? ref.points[hover]! : null;
  const rows = hv ? shown.map((s, i) => { const j = nearestIndex(s.points, hv.t); return { s, i, pt: j >= 0 ? s.points[j]! : null }; }) : [];
  const setFromX = (clientX: number, el: Element) => {
    const r = el.getBoundingClientRect();
    const px = ((clientX - r.left) / r.width) * w;
    setHover(nearestIndex(ref.points, geo.t0 + ((px - M.l) / geo.iw) * (geo.t1 - geo.t0)));
  };
  const key = (e: KeyboardEvent) => {
    const n = ref.points.length, cur = hover ?? -1;
    const set = (i: number) => { setHover(Math.max(0, Math.min(n - 1, i))); e.preventDefault(); };
    if (e.key === "ArrowRight") set(cur + 1); else if (e.key === "ArrowLeft") set(cur < 0 ? n - 1 : cur - 1);
    else if (e.key === "Home") set(0); else if (e.key === "End") set(n - 1);
    else if (e.key === "Escape") { setHover(null); }
  };
  const tipLeft = hv ? Math.min(w - 170, Math.max(0, geo.x(hv.t) + 12)) : 0;
  const summary = `${p.label}: ${shown.length} series, ${ref.points.length} points from ${formatFull(geo.t0)} to ${formatFull(geo.t1)}.`;
  return (
    <div class="viz" ref={wrap}>
      <div class="viz-plot" tabIndex={0} role="group" aria-label={`${summary} Use left and right arrow keys to inspect values.`} onKeyDown={key} onBlur={() => setHover(null)}>
        <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} role="img" aria-label={summary}
          onPointerMove={(e) => setFromX(e.clientX, e.currentTarget)} onPointerLeave={() => setHover(null)}>
          {geo.yt.map((v) => (
            <g key={"y" + v}>
              <line class="viz-grid" x1={M.l} x2={w - M.r} y1={geo.y(v)} y2={geo.y(v)} />
              <text class="viz-tick" x={M.l - 6} y={geo.y(v)} text-anchor="end" dominant-baseline="middle">{formatNumber(v)}</text>
            </g>
          ))}
          {geo.xt.map((t) => <text key={"x" + t} class="viz-tick" x={geo.x(t)} y={h - 6} text-anchor="middle">{formatTime(t, geo.t1 - geo.t0)}</text>)}
          <line class="viz-axis" x1={M.l} x2={w - M.r} y1={h - M.b} y2={h - M.b} />
          {geo.paths.map((d, i) => <path key={i} class="viz-line" d={d} style={{ stroke: `var(--series-${i + 1})` }} />)}
          {hv && <line class="viz-cross" x1={geo.x(hv.t)} x2={geo.x(hv.t)} y1={M.t} y2={h - M.b} />}
          {hv && rows.map((r) => r.pt && <circle key={r.i} class="viz-dot" cx={geo.x(r.pt.t)} cy={geo.y(r.pt.v)} r={4} style={{ fill: `var(--series-${r.i + 1})` }} />)}
        </svg>
        {hv && (
          <div class="viz-tip" style={{ left: `${tipLeft}px` }} role="status">
            <div class="viz-tip-time">{formatFull(hv.t)}</div>
            {rows.map((r) => (
              <div class="viz-tip-row" key={r.i}>
                <span class="viz-swatch" style={{ background: `var(--series-${r.i + 1})` }} aria-hidden="true" />
                <span class="viz-tip-name">{r.s.name}</span>
                <span class="viz-tip-val">{r.pt ? formatNumber(r.pt.v) + (r.s.unit ? " " + r.s.unit : "") : "-"}</span>
              </div>
            ))}
          </div>
        )}
      </div>
      {shown.length >= 2 && (
        <ul class="viz-legend" aria-label="Series">
          {shown.map((s, i) => <li key={i}><span class="viz-swatch" style={{ background: `var(--series-${i + 1})` }} aria-hidden="true" />{s.name}</li>)}
        </ul>
      )}
      {p.series.filter((s) => s.points.length).length > MAX_SERIES && <p class="viz-note">Showing the first {MAX_SERIES} of {p.series.length} series. Use the table for the rest.</p>}
    </div>
  );
}
