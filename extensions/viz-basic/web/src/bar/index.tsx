// Bar chart: vertical or horizontal, one series, grouped, stacked or percent. Categories come from one string (or time) column,
// series from the number columns or from a split field. Horizontal bars are a real table (label, bar, value), vertical bars are SVG.
// Moved out of packages/ui/src/charts (BarChart, the `bars` kind of TimeSeries) in X28.3.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { formatValue, niceTicks } from "../kit";
import { categoriesOf, clamp, color, legendBox, selection, sum } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { orientation: "vertical" | "horizontal"; stacking: "none" | "stacked" | "percent"; xField: string; seriesField: string; valueField: string; sort: boolean; limit: number; unit: string; showValues: boolean; legend: { show: boolean } }
export const defaults: Options = { orientation: "vertical", stacking: "none", xField: "", seriesField: "", valueField: "", sort: true, limit: 30, unit: "", showValues: true, legend: { show: true } };
const M = { l: 54, r: 12, t: 12, b: 44 };
/** Left margin that fits the widest y tick label (about 7 px a character at 12 px). */
const leftFor = (labels: string[]) => Math.max(54, Math.ceil(Math.max(0, ...labels.map((l) => l.length)) * 7) + 14);

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const [cur, setCur] = useState(-1);
  const [kbd, setKbd] = useState(false);
  const d = useMemo(() => {
    const c = categoriesOf(p.input.frames[0] as Frame | undefined, o);
    let order = c.cats.map((_, i) => i);
    if (o.sort && !c.timeX) { const tot = (i: number) => sum(c.series.map((s) => s.values[i]!)); order = order.sort((a, b) => tot(b) - tot(a)); }
    const keep = order.slice(0, Math.max(1, o.limit));
    return { ...c, total: c.cats.length, cats: keep.map((i) => c.cats[i]!), series: c.series.map((s) => ({ ...s, values: keep.map((i) => s.values[i]!) })) };
  }, [p.input.frames, o.xField, o.seriesField, o.valueField, o.sort, o.limit]);
  if (!hasRoom(p.size)) return <div />;
  if (!d.cats.length) return <div class="nbc nbc-empty" role="status" data-testid="viz-bar">No values to compare.</div>;
  const n = d.cats.length, ns = d.series.length, stacked = o.stacking !== "none" && ns > 0, pct = o.stacking === "percent";
  const unit = o.unit || d.unit;
  const tot = d.cats.map((_, i) => sum(d.series.map((s) => Math.max(0, s.values[i]!))));
  const val = (k: number, i: number) => pct ? (tot[i]! ? (Math.max(0, d.series[k]!.values[i]!) / tot[i]!) * 100 : 0) : d.series[k]!.values[i]!;
  const max = pct ? 100 : Math.max(Number.MIN_VALUE, ...(stacked ? tot : d.series.flatMap((s) => s.values.map(Math.abs))));
  const fmt = (v: number) => pct ? `${+v.toFixed(1)}%` : formatValue(v, unit);
  const pick = (i: number, k?: number) => p.emit({ type: "click", selection: selection(0, { [d.catField || "category"]: d.cats[i], ...(k !== undefined && ns > 1 ? { series: d.series[k]!.name } : {}) }, i) });
  const text = (i: number) => `${d.cats[i]}: ${d.series.map((s, k) => `${ns > 1 ? s.name + " " : ""}${fmt(val(k, i))}`).join(", ")}`;
  const horiz = o.orientation === "horizontal";
  const onKey = (e: KeyboardEvent) => {
    const nx = horiz ? "ArrowDown" : "ArrowRight", pv = horiz ? "ArrowUp" : "ArrowLeft";
    const go = (i: number) => { setCur(clamp(i, 0, n - 1)); setKbd(true); e.preventDefault(); };
    if (e.key === nx) go(cur + 1); else if (e.key === pv) go(cur < 0 ? n - 1 : cur - 1); else if (e.key === "Home") go(0); else if (e.key === "End") go(n - 1);
    else if (e.key === "Enter" && cur >= 0) { e.preventDefault(); pick(cur); } else if (e.key === "Escape") { setCur(-1); setKbd(false); }
  };
  const legendOn = o.legend.show && ns > 1;
  const legendH = legendOn ? legendBox(d.series.map((x) => x.name), w).height : 0;
  const summary = `${horiz ? "Horizontal" : "Vertical"} bar chart, ${n} categories${total(d.total, n)}, ${ns} series${stacked ? `, ${o.stacking}` : ""}. Largest: ${d.cats[tot.indexOf(Math.max(...tot))]}.`;
  const group = (children: preact.ComponentChildren) => <div class="nbc-plot" tabIndex={0} role="group" aria-label={`${summary} Arrow keys move between bars, Enter selects.`} onKeyDown={onKey} onBlur={() => { setCur(-1); setKbd(false); }}>{children}<span class="nb-sr" role="status" aria-live="polite">{kbd && cur >= 0 ? text(cur) : ""}</span></div>;
  const legend = legendOn && <ul class="nbc-legend" data-testid="legend" aria-label="Series" style={{ maxHeight: legendH - 6 + "px", overflowY: "auto" }}>{d.series.map((s, k) => <li key={s.name}><span class="nbv-lg"><span class="nbc-swatch" style={{ background: color(k) }} aria-hidden="true" /><span class="nbc-legend-name">{s.name}</span></span></li>)}</ul>;
  const note = d.total > n && <p class="nbc-note">Showing {n} of {d.total}.</p>;

  if (horiz) return (
    <div class="nbc nbv-scroll" data-testid="viz-bar" data-orientation="horizontal" style={{ maxHeight: `${h}px` }}>
      {group(
        <table class="nbc-bars" aria-label={summary}>
          <tbody>{d.cats.map((c, i) => (
            <tr key={c + i} class="nbv-row" data-current={cur === i} onClick={() => pick(i)}>
              <th scope="row" title={c}>{c}</th>
              <td aria-hidden="true"><div class="nbc-bar-track">{stacked
                ? <div class="nbv-stack">{d.series.map((s, k) => <div key={s.name} class="nbc-bar" data-testid="bar" title={`${s.name}: ${fmt(val(k, i))}`} style={{ width: `${(Math.max(0, val(k, i)) / max) * 100}%`, background: color(k) }} />)}</div>
                : d.series.map((s, k) => <div key={s.name} class="nbc-bar" data-testid="bar" title={`${s.name}: ${fmt(val(k, i))}`} style={{ width: `${Math.max(0, (Math.abs(val(k, i)) / max) * 100)}%`, background: color(k), height: `${100 / ns}%` }} />)}</div></td>
              {o.showValues && <td class="v">{stacked ? fmt(pct ? 100 : tot[i]!) : d.series.map((s, k) => fmt(val(k, i))).join(" / ")}</td>}
            </tr>))}
          </tbody>
        </table>)}
      {legend}{note}
    </div>);

  const yl = niceTicks(0, max, Math.max(2, Math.floor((h - M.t - M.b) / 50))).map((v) => (pct ? v + "%" : formatValue(v, unit))), L = leftFor(yl);
  const ph = Math.max(80, h - (legendOn ? legendH : 0) - (note ? 24 : 0)), iw = Math.max(20, w - L - M.r), ih = Math.max(20, ph - M.t - M.b), band = iw / n;
  const yt = niceTicks(0, max, Math.max(2, Math.floor(ih / 50))), top = yt[yt.length - 1]! > max ? yt[yt.length - 1]! : max;
  const y = (v: number) => M.t + (1 - v / top) * ih, bw = stacked ? band * 0.7 : (band * 0.8) / Math.max(1, ns);
  const every = Math.max(1, Math.ceil(n / Math.max(1, Math.floor(iw / 56))));
  return (
    <div class="nbc" data-testid="viz-bar" data-orientation="vertical">
      {group(
        <svg width={w} height={ph} viewBox={`0 0 ${w} ${ph}`} role="img" aria-label={summary}>
          {yt.map((v) => <g key={v}><line class="nbc-grid" x1={L} x2={w - M.r} y1={y(v)} y2={y(v)} /><text class="nbc-tick" x={L - 6} y={y(v)} text-anchor="end" dominant-baseline="middle">{pct ? v + "%" : formatValue(v, unit)}</text></g>)}
          <line class="nbc-axis" x1={L} x2={w - M.r} y1={y(0)} y2={y(0)} />
          {d.cats.map((c, i) => {
            const x0 = L + i * band;
            let acc = 0;
            return <g key={c + i} data-current={cur === i} onClick={() => pick(i)}>
              {cur === i && <rect x={x0} y={M.t} width={band} height={ih} fill="none" stroke="var(--nb-fg)" stroke-width="2" />}
              {d.series.map((s, k) => {
                const v = val(k, i), x = stacked ? x0 + (band - bw) / 2 : x0 + (band - bw * ns) / 2 + k * bw;
                const y1 = y(stacked ? acc + Math.max(0, v) : Math.max(0, v)), y2 = y(stacked ? acc : 0);
                if (stacked) acc += Math.max(0, v);
                return <rect key={s.name} data-testid="bar" x={x} y={y1} width={Math.max(1, bw - 1)} height={Math.max(0, y2 - y1)} fill={color(k)}><title>{`${c}${ns > 1 ? ", " + s.name : ""}: ${fmt(v)}`}</title></rect>;
              })}
              {i % every === 0 && <text class="nbc-tick" x={x0 + band / 2} y={ph - M.b + 16} text-anchor="middle">{c.length > 9 ? c.slice(0, 8) + "\u2026" : c}</text>}
              {o.showValues && !stacked && ns === 1 && band >= 36 && <text class="nbc-tick" x={x0 + band / 2} y={y(Math.max(0, val(0, i))) - 4} text-anchor="middle">{fmt(val(0, i))}</text>}
            </g>;
          })}
        </svg>)}
      {legend}{note}
    </div>);
}
const total = (all: number, shown: number) => (all > shown ? ` (${shown} shown of ${all})` : "");
export default defineType<Options>({ defaults, view: View, exportSvg: true });
