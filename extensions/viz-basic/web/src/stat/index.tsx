// Stat (OSD "metric"): one big number per series or number column, reduced over rows, optional sparkline, colour from thresholds
// applied to the value or the tile background. Several values lay out as a grid of tiles.
import { formatValue } from "../kit";
import { clamp, maxOf, minOf, selection, singles, toneColor, toneOf, type Reducer, type Threshold } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { reducer: Reducer; colorMode: "value" | "background"; sparkline: boolean; unit: string; prefix: string; suffix: string; thresholds: Threshold[]; maxTiles: number }
export const defaults: Options = { reducer: "last", colorMode: "value", sparkline: true, unit: "", prefix: "", suffix: "", thresholds: [], maxTiles: 12 };

export function sparkPath(sp: { t: number; v: number }[]): string {
  const vs = sp.map((q) => q.v), lo = minOf(vs), hi = maxOf(vs), t0 = sp[0]!.t, t1 = sp[sp.length - 1]!.t;
  return sp.map((q, i) => `${i ? "L" : "M"}${(((q.t - t0) / (t1 - t0 || 1)) * 100).toFixed(1)} ${(22 - ((q.v - lo) / (hi - lo || 1)) * 20).toFixed(1)}`).join("");
}

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  if (!hasRoom(p.size)) return <div />;
  const all = singles(p.input.frames, o.reducer).filter((s) => Number.isFinite(s.value));
  const list = all.slice(0, Math.max(1, o.maxTiles));
  if (!list.length) return <div class="nbc nbc-stat nbc-empty" role="status" data-testid="viz-stat">No data</div>;
  const cols = Math.max(1, Math.min(list.length, Math.floor(w / 140) || 1)), rows = Math.ceil(list.length / cols);
  const fs = clamp(Math.min(w / cols / 6, (h / rows) / 2.6), 16, 64);
  return (
    <div class="nbc nbv-stat-grid" data-testid="viz-stat" tabIndex={0} data-count={list.length} style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`, height: `${h}px` }} role="group" aria-label={`${list.length} values: ${list.map((s) => `${s.name} ${formatValue(s.value, o.unit || s.unit)}`).join(", ")}`}>
      {list.map((s) => {
        const tone = toneOf(s.value, o.thresholds), text = `${o.prefix}${formatValue(s.value, o.unit || s.unit)}${o.suffix}`;
        return (
          <button type="button" class="nbv-tile" key={s.name} data-tone={tone} data-mode={tone ? o.colorMode : undefined} data-testid="stat-tile"
            onClick={() => p.emit({ type: "click", selection: selection(0, { name: s.name, value: s.value }) })}>
            <span class="nbv-big" data-testid="stat-value" style={{ fontSize: `${fs}px`, color: tone ? toneColor(tone) : undefined }}>{text}</span>
            <span class="nbc-stat-l" title={s.name}>{s.name}</span>
            {o.sparkline && s.spark && <svg viewBox="0 0 100 24" width="100%" height="28" preserveAspectRatio="none" aria-hidden="true"><path class="nbc-spark" d={sparkPath(s.spark)} vector-effect="non-scaling-stroke" /></svg>}
          </button>
        );
      })}
      {all.length > list.length && <p class="nbc-note">Showing {list.length} of {all.length}.</p>}
    </div>
  );
}
export default defineType<Options>({ defaults, view: View });
