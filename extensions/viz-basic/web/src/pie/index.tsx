// Pie and donut: one string column (slice name) and one number column (size). Slices past `limit` fold into "Other". The legend is a
// real list with name, value and percent, so the numbers are text and not only angles.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { formatValue } from "../kit";
import { categoriesOf, clamp, color, isRange, rangeItems, selection, sum, type Reducer } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { xField: string; valueField: string; reducer: Reducer; donut: number; limit: number; sort: boolean; label: "none" | "percent" | "value"; unit: string; legend: { show: boolean } }
export const defaults: Options = { xField: "", valueField: "", reducer: "last", donut: 0.55, limit: 8, sort: true, label: "percent", unit: "", legend: { show: true } };

/** SVG path of a ring slice from angle a0 to a1 (radians from 12 o'clock, clockwise). A full circle is drawn as two halves. */
export function arc(cx: number, cy: number, r1: number, r0: number, a0: number, a1: number): string {
  const full = a1 - a0 >= Math.PI * 2 - 1e-6, e = full ? a0 + Math.PI * 2 - 1e-4 : a1;
  const pt = (r: number, a: number) => `${(cx + r * Math.sin(a)).toFixed(2)} ${(cy - r * Math.cos(a)).toFixed(2)}`;
  const big = e - a0 > Math.PI ? 1 : 0;
  return `M${pt(r1, a0)}A${r1} ${r1} 0 ${big} 1 ${pt(r1, e)}${r0 > 0 ? `L${pt(r0, e)}A${r0} ${r0} 0 ${big} 0 ${pt(r0, a0)}Z` : `L${cx} ${cy}Z`}`;
}

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const [cur, setCur] = useState(-1);
  const [kbd, setKbd] = useState(false);
  const items = useMemo(() => {
    const frames = p.input.frames as Frame[];
    let list: { name: string; value: number }[], unit: string | undefined, field: string;
    if (isRange(frames)) { // a range query: one slice per series (its value over time reduced), never one per timestamp
      const r = rangeItems(frames, o.reducer, o.xField);
      list = r.filter((x) => x.value > 0); unit = r[0]?.unit; field = r[0]?.field ?? "series";
    } else {
      const c = categoriesOf(frames[0], { xField: o.xField, valueField: o.valueField });
      const s = c.series[0];
      if (!s) return { list: [] as { name: string; value: number }[], unit: undefined as string | undefined, field: c.catField };
      list = c.cats.map((name, i) => ({ name, value: s.values[i]! })).filter((x) => x.value > 0); unit = s.unit; field = c.catField;
    }
    if (o.sort) list.sort((a, b) => b.value - a.value);
    const lim = Math.max(1, o.limit);
    if (list.length > lim) { const rest = list.slice(lim - 1); list = [...list.slice(0, lim - 1), { name: "Other", value: sum(rest.map((x) => x.value)) }]; }
    return { list, unit, field };
  }, [p.input.frames, o.xField, o.valueField, o.reducer, o.sort, o.limit]);
  if (!hasRoom(p.size)) return <div />;
  const total = sum(items.list.map((x) => x.value));
  if (!items.list.length || total <= 0) return <div class="nbc nbc-empty" role="status" data-testid="viz-pie">No positive values to share out.</div>;
  const unit = o.unit || items.unit, n = items.list.length;
  const pct = (v: number) => `${+((v / total) * 100).toFixed(1)}%`;
  const side = w >= 420 && o.legend.show, size = Math.max(60, side ? Math.min(h, w * 0.5) : Math.min(w, h - (o.legend.show ? Math.min(h * 0.4, 28 * n) : 0)));
  const r = size / 2 - 4, r0 = r * clamp(o.donut, 0, 0.9), cx = size / 2, cy = size / 2;
  let a = 0;
  const slices = items.list.map((it, i) => { const a0 = a, a1 = a + (it.value / total) * Math.PI * 2; a = a1; return { it, i, a0, a1, d: arc(cx, cy, r, r0, a0, a1) }; });
  const pick = (i: number) => p.emit({ type: "click", selection: selection(0, { [items.field || "name"]: items.list[i]!.name, value: items.list[i]!.value }, i) });
  const text = (i: number) => `${items.list[i]!.name}: ${formatValue(items.list[i]!.value, unit)}, ${pct(items.list[i]!.value)}`;
  const onKey = (e: KeyboardEvent) => {
    const go = (i: number) => { setCur(((i % n) + n) % n); setKbd(true); e.preventDefault(); };
    if (e.key === "ArrowRight" || e.key === "ArrowDown") go(cur + 1); else if (e.key === "ArrowLeft" || e.key === "ArrowUp") go(cur < 0 ? n - 1 : cur - 1);
    else if (e.key === "Home") go(0); else if (e.key === "End") go(n - 1);
    else if (e.key === "Enter" && cur >= 0) { e.preventDefault(); pick(cur); } else if (e.key === "Escape") { setCur(-1); setKbd(false); }
  };
  const summary = `${o.donut > 0 ? "Donut" : "Pie"} chart of ${n} slices, total ${formatValue(total, unit)}. Largest: ${text(0 + items.list.reduce((m, x, i) => (x.value > items.list[m]!.value ? i : m), 0))}.`;
  return (
    <div class="nbc nbv-pie" data-testid="viz-pie" data-side={side} style={{ maxHeight: `${h}px` }}>
      <div class="nbc-plot" tabIndex={0} role="group" aria-label={`${summary} Arrow keys move between slices, Enter selects.`} onKeyDown={onKey} onBlur={() => { setCur(-1); setKbd(false); }}>
        <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} role="img" aria-label={summary}>
          {slices.map((s) => <path key={s.it.name} data-testid="slice" d={s.d} fill={color(s.i)} stroke="var(--nb-card)" stroke-width={cur === s.i ? 3 : 1} data-current={cur === s.i} onClick={() => pick(s.i)}><title>{text(s.i)}</title></path>)}
          {o.label !== "none" && slices.map((s) => { const m = (s.a0 + s.a1) / 2, rr = (r + r0) / 2; return s.a1 - s.a0 > 0.5 && size >= 160 ? <text key={s.it.name} class="nbv-slice-label" x={cx + rr * Math.sin(m)} y={cy - rr * Math.cos(m)} text-anchor="middle" dominant-baseline="middle">{o.label === "percent" ? pct(s.it.value) : formatValue(s.it.value, unit)}</text> : null; })}
          {o.donut > 0.3 && size >= 140 && <text class="nbv-center" x={cx} y={cy} text-anchor="middle" dominant-baseline="middle">{formatValue(total, unit)}</text>}
        </svg>
        <span class="nb-sr" role="status" aria-live="polite">{kbd && cur >= 0 ? text(cur) : ""}</span>
      </div>
      {o.legend.show && <ul class="nbv-pie-legend" data-testid="legend" aria-label="Slices">{items.list.map((it, i) => <li key={it.name}><button type="button" class="nbv-lrow" data-current={cur === i} onClick={() => pick(i)}><span class="nbc-swatch" style={{ background: color(i) }} aria-hidden="true" /><span class="nbc-legend-name" title={it.name}>{it.name}</span><span class="nbv-num">{formatValue(it.value, unit)}</span><span class="nbv-num nbv-dim">{pct(it.value)}</span></button></li>)}</ul>}
    </div>
  );
}
export default defineType<Options>({ defaults, view: View, exportSvg: true });
