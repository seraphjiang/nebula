// Data table: sortable columns, pages, optional totals row, hidden columns; numbers right aligned with their unit. Click a row to
// emit its values. Moved out of packages/ui/src/charts (FrameTable) in X28.3.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { formatValue, frameRows } from "../kit";
import { clamp, selection, sum } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { frame: number; pageSize: number; sortable: boolean; totals: boolean; hidden: string[]; maxRows: number }
export const defaults: Options = { frame: 0, pageSize: 25, sortable: true, totals: false, hidden: [], maxRows: 5000 };
const cell = (v: unknown, unit?: string, type?: string): string => v === null || v === undefined ? "" : typeof v === "number" ? formatValue(v, unit) : typeof v === "object" ? JSON.stringify(v) : type === "time" ? String(v).replace("T", " ") : String(v);
const cmp = (a: unknown, b: unknown) => (a === b ? 0 : a === null || a === undefined ? 1 : b === null || b === undefined ? -1 : typeof a === "number" && typeof b === "number" ? a - b : String(a).localeCompare(String(b), undefined, { numeric: true }));

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const f = p.input.frames[o.frame] as Frame | undefined;
  const [sort, setSort] = useState<{ c: number; dir: 1 | -1 } | null>(null);
  const [page, setPage] = useState(0);
  const cols = useMemo(() => (f?.fields ?? []).map((fl, i) => ({ fl, i })).filter((c) => !o.hidden.includes(c.fl.name)), [f, o.hidden]);
  const order = useMemo(() => {
    if (!f) return [] as number[];
    const n = Math.min(frameRows(f), o.maxRows), idx = Array.from({ length: n }, (_, i) => i);
    if (sort) { const col = f.values[sort.c] ?? []; idx.sort((a, b) => cmp(col[a], col[b]) * sort.dir || a - b); }
    return idx;
  }, [f, sort, o.maxRows]);
  if (!hasRoom(p.size)) return <div />;
  if (!f || !order.length || !cols.length) return <div class="nbc nbc-empty" role="status" data-testid="viz-table">No rows.</div>;
  const ps = Math.max(1, o.pageSize), pages = Math.ceil(order.length / ps), pg = clamp(page, 0, pages - 1);
  const slice = order.slice(pg * ps, pg * ps + ps);
  const tot = (c: { fl: { type: string; unit?: string }; i: number }) => c.fl.type === "number" ? formatValue(sum(order.map((r) => Number(f.values[c.i]?.[r])).filter(Number.isFinite)), c.fl.unit) : "";
  const label = f.name ?? "Result";
  return (
    <div class="nbc nbv-table" data-testid="viz-table" style={{ height: `${h}px`, width: `${w}px` }}>
      <div class="nbc-tablewrap nbv-tablewrap" tabIndex={0} role="region" aria-label={`${label}: ${order.length} rows, ${cols.length} columns`}>
        <table class="nbc-table" data-testid="data-table">
          <caption class="nb-sr">{label}</caption>
          <thead><tr>{cols.map((c) => {
            const on = sort?.c === c.i;
            return <th key={c.i} scope="col" class={c.fl.type === "number" ? "num" : undefined} aria-sort={on ? (sort!.dir === 1 ? "ascending" : "descending") : undefined}>
              {o.sortable ? <button type="button" class="nbv-th" data-testid={`sort-${c.fl.name}`} onClick={() => { setPage(0); setSort(on && sort!.dir === -1 ? null : { c: c.i, dir: on ? -1 : 1 }); }}>{c.fl.name}<span aria-hidden="true">{on ? (sort!.dir === 1 ? " \u25B2" : " \u25BC") : ""}</span></button> : c.fl.name}</th>;
          })}</tr></thead>
          <tbody>{slice.map((r) => <tr key={r} class="nbv-row" data-testid="row" onClick={() => p.emit({ type: "click", selection: selection(o.frame, Object.fromEntries(f.fields.map((fl, i) => [fl.name, f.values[i]?.[r] ?? null])), r) })}>
            {cols.map((c) => { const v = f.values[c.i]?.[r]; return <td key={c.i} class={c.fl.type === "number" ? "num" : undefined} title={cell(v)}>{cell(v, c.fl.unit, c.fl.type).slice(0, 200)}</td>; })}</tr>)}</tbody>
          {o.totals && <tfoot><tr>{cols.map((c, k) => <th key={c.i} scope={k ? undefined : "row"} class={c.fl.type === "number" ? "num" : undefined} data-testid="total">{k === 0 && c.fl.type !== "number" ? "Total" : tot(c)}</th>)}</tr></tfoot>}
        </table>
      </div>
      {(pages > 1 || f.meta?.truncated) && <div class="nbc-foot">
        <span>{pg * ps + 1} to {Math.min(order.length, pg * ps + ps)} of {order.length}{f.meta?.truncated ? " (cut by the row limit)" : ""}</span>
        {pages > 1 && <span class="nbv-pager"><button type="button" class="nbc-link" data-testid="prev" disabled={pg === 0} onClick={() => setPage(pg - 1)}>Previous</button><button type="button" class="nbc-link" data-testid="next" disabled={pg >= pages - 1} onClick={() => setPage(pg + 1)}>Next</button></span>}
      </div>}
    </div>
  );
}
export default defineType<Options>({ defaults, view: View });
