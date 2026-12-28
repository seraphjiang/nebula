// The "Show data table" toggle every visualization gets for free (ADR 0002 section 4.4): the numbers behind the picture, built from the same frames.
import { useMemo, useState } from "preact/hooks";
import { DataTable, type Column } from "../primitives.js";
import type { VizFrameLike } from "./types.js";

/** Rows drawn in the table. The full data stays available through Download CSV. */
export const TABLE_ROW_CAP = 500;
const frameRows = (f: VizFrameLike): number => f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);
function cell(v: unknown, type: string): string {
  if (v === null || v === undefined) return "";
  if (type === "time" && (typeof v === "number" || typeof v === "string")) { const t = typeof v === "number" ? (Math.abs(v) < 1e11 ? v * 1000 : v) : Date.parse(v); if (Number.isFinite(t)) return new Date(t).toISOString().replace("T", " ").replace(/\.000Z$/, "Z"); }
  return typeof v === "object" ? JSON.stringify(v) : String(v);
}

/** A kit DataTable over one frame (capped). Also the body of the fallback panel. */
export function FramesTable(p: { frames: readonly VizFrameLike[]; caption: string; testId?: string }) {
  const frames = p.frames.filter((f) => f?.fields?.length);
  const [i, setI] = useState(0);
  const f = frames[Math.min(i, frames.length - 1)];
  const total = f ? frameRows(f) : 0, n = Math.min(total, TABLE_ROW_CAP);
  const cols = useMemo<Column<number>[]>(() => (f ? f.fields.map((x, c) => ({ key: "c" + c, header: x.name + (x.labels && Object.keys(x.labels).length ? " {" + Object.entries(x.labels).map(([k, v]) => `${k}=${v}`).join(",") + "}" : ""), render: (r: number) => cell(f.values[c]?.[r], x.type) })) : []), [f]);
  const rows = useMemo(() => Array.from({ length: n }, (_, r) => r), [n, f]);
  if (!f) return <p class="nbv-note" role="status">No data.</p>;
  return (
    <div class="nbv-table" data-testid={p.testId} tabIndex={0} role="region" aria-label={p.caption}>
      {frames.length > 1 && (
        <label class="nbv-pick">Frame <select class="nb-select" value={String(i)} onChange={(e) => setI(Number((e.currentTarget as HTMLSelectElement).value))} aria-label="Frame">
          {frames.map((fr, k) => <option key={k} value={String(k)}>{fr.name || `Frame ${k + 1}`}</option>)}
        </select></label>
      )}
      <DataTable columns={cols} rows={rows} rowKey={(r) => String(r)} caption={frames.length > 1 ? `${p.caption}: ${f.name || `frame ${i + 1}`}` : p.caption} emptyText="No rows." />
      {total > n && <p class="nbv-note">Showing the first {n} of {total} rows. Download CSV has all of them.</p>}
    </div>
  );
}

/** Button plus table. Collapsed by default; the toggle is a real button with aria-pressed and aria-controls. */
export function DataToggle(p: { frames: readonly VizFrameLike[]; caption: string; open: boolean; onToggle: (open: boolean) => void; id: string }) {
  return (
    <button type="button" class="nbv-btn nbv-item" aria-pressed={p.open} aria-controls={p.open ? p.id : undefined} data-testid="viz-data-toggle" onClick={() => p.onToggle(!p.open)}>
      {p.open ? "Hide data table" : "Show data table"}
    </button>
  );
}
