// Picks and draws a visualization for a result frame. `pickViz` chooses by the frame's meta.shape and columns; the caller may override with `viz`,
// or show the switch (`switcher`) so a person can change it. Several frames render one after the other (time series frames are merged into one chart).
import { useState } from "preact/hooks";
import { BarChart, FrameTable, Heatmap, StatPanel, type Threshold } from "./Others.js";
import { TimeSeries, type TimeSeriesProps } from "./TimeSeries.js";
import { compatibleViz, frameHeat, frameItems, frameRows, frameSeries, frameStat, pickViz, shapeOf, type FrameLike, type VizKind } from "./frame.js";

export interface FrameVizProps {
  /** One frame or several. Several time series frames are drawn in one chart. */
  frames: FrameLike | FrameLike[];
  viz?: VizKind;
  switcher?: boolean;
  label?: string;
  unit?: string;
  height?: number;
  kind?: TimeSeriesProps["kind"];
  range?: TimeSeriesProps["range"];
  onZoom?: TimeSeriesProps["onZoom"];
  thresholds?: Threshold[];
  testId?: string;
}
const NAMES: Record<VizKind, string> = { timeseries: "Time series", bar: "Bars", stat: "Stat", table: "Table", heatmap: "Heatmap" };

export function FrameViz(p: FrameVizProps) {
  const frames = (Array.isArray(p.frames) ? p.frames : [p.frames]).filter((f) => f && f.fields);
  const [chosen, setChosen] = useState<VizKind | null>(null);
  const label = p.label ?? frames[0]?.name ?? "Result";
  if (!frames.length || frames.every((f) => frameRows(f) === 0)) return <div class="nbc nbc-empty" role="status" data-testid={p.testId}>No data.</div>;
  const merged = frames.length > 1 && frames.every((f) => shapeOf(f) === "timeseries");
  const first = frames[0]!;
  const options = merged ? (["timeseries", "table"] as VizKind[]) : compatibleViz(first);
  const kind: VizKind = (p.viz ?? chosen ?? (merged ? "timeseries" : pickViz(first)));
  const body = (f: FrameLike, k: VizKind) => {
    switch (k) {
      case "timeseries": return <TimeSeries series={frames.length > 1 && f === first && merged ? frames.flatMap(frameSeries) : frameSeries(f)} label={label} unit={p.unit} height={p.height} kind={p.kind} range={p.range} onZoom={p.onZoom} testId="viz-timeseries" />;
      case "bar": return <BarChart items={frameItems(f)} label={label} unit={p.unit ?? f.fields.find((x) => x.type === "number")?.unit} testId="viz-bar" />;
      case "stat": { const s = frameStat(f); return <StatPanel value={s ? s.value : null} label={s?.label ?? label} unit={p.unit ?? s?.unit} spark={s?.spark} thresholds={p.thresholds} testId="viz-stat" />; }
      case "heatmap": { const d = frameHeat(f); return d ? <Heatmap data={d} label={label} unit={p.unit} testId="viz-heatmap" /> : <FrameTable frame={f} testId="viz-table" />; }
      default: return <FrameTable frame={f} caption={label} testId="viz-table" />;
    }
  };
  return (
    <div class="nbc-viz" data-testid={p.testId} data-viz={kind}>
      {p.switcher && options.length > 1 && (
        <div class="nbc-viz-switch" role="group" aria-label="Visualization">
          {options.map((o) => <button key={o} type="button" aria-pressed={o === kind} data-viz={o} onClick={() => setChosen(o)}>{NAMES[o]}</button>)}
        </div>
      )}
      {merged ? body(first, kind) : frames.map((f, i) => <div key={i}>{body(f, p.viz ?? chosen ?? pickViz(f))}</div>)}
    </div>
  );
}
