import { useMemo, useState } from "preact/hooks";
import { cellText, frameLength, frameToObjects, framesToSeries, uniqueNames, type Frame, type QueryResult } from "@nebula/sdk";
import { DataTable, type Column } from "@nebula/ui";
import { TimeSeriesChart } from "./chart";
import { formatNumber } from "./chart-math";

import type { Viz } from "./models";
export type { Viz };

/** Table of one frame (virtualised above 200 rows). */
export function FrameTable(p: { frame: Frame; caption: string; height?: number }) {
  const names = useMemo(() => uniqueNames(p.frame.fields), [p.frame]);
  const rows = useMemo(() => frameToObjects(p.frame, 5000), [p.frame]);
  const cols: Column<Record<string, unknown>>[] = names.map((n) => ({ key: n, header: n, sortable: true, render: (r) => cellText(r[n]), sortValue: (r) => (typeof r[n] === "number" ? (r[n] as number) : cellText(r[n])) }));
  const virtual = rows.length > 200 ? { rowHeight: 34, height: p.height ?? 320 } : undefined;
  return <DataTable columns={cols} rows={rows} rowKey={(_, i) => String(i)} caption={p.caption} virtual={virtual} emptyText="No rows" />;
}

/** Latest value of the first series as a big number. */
export function Stat(p: { frames: Frame[] }) {
  const s = framesToSeries(p.frames)[0];
  const last = s?.points[s.points.length - 1];
  if (!s || !last) {
    const f = p.frames[0];
    const v = f && frameLength(f) ? f.values[0]?.[0] : undefined;
    return <div class="stat" aria-label="Value"><span class="stat-v">{v === undefined ? "-" : cellText(v)}</span></div>;
  }
  return <div class="stat" aria-label={`${s.name} latest value`}><span class="stat-v">{formatNumber(last.v)}</span><span class="stat-n">{s.name}{s.unit ? ` (${s.unit})` : ""}</span></div>;
}

/** Renders a result the way the visualization asks. "timeseries" falls back to the table when there is no series. */
export function ResultView(p: { result: QueryResult; viz: Viz; label: string; height?: number }) {
  const series = useMemo(() => framesToSeries(p.result.frames), [p.result]);
  const [fi, setFi] = useState(0);
  const frames = p.result.frames;
  if (!frames.length) return <div class="viz-empty">The query returned no data.</div>;
  if (p.viz === "stat") return <Stat frames={frames} />;
  if (p.viz === "timeseries" && series.length) return <TimeSeriesChart series={series} label={p.label} height={p.height} />;
  const f = frames[Math.min(fi, frames.length - 1)]!;
  return (
    <div>
      {frames.length > 1 && (
        <label class="frame-pick"><span class="tr-l">Frame</span>
          <select class="nb-select" aria-label="Frame" value={String(fi)} onChange={(e) => setFi(Number((e.currentTarget as HTMLSelectElement).value))}>
            {frames.map((x, i) => <option key={i} value={String(i)}>{x.name || `frame ${i + 1}`} ({frameLength(x)} rows)</option>)}
          </select></label>
      )}
      <FrameTable frame={f} caption={`${p.label} data`} height={p.height} />
      {f.meta?.truncated && <p class="viz-note">Result truncated by the row limit.</p>}
    </div>
  );
}
