// Dashboard grid: absolutely positioned panels on a 12 column grid. Pointer drag (header handle) and resize
// (corner handle) plus keyboard: arrows move the focused panel, Shift+arrows resize it. Layout maths lives in
// models.ts (movePanel, resizePanel, settle), this file only turns pixels into grid cells.
import { useEffect, useRef, useState } from "preact/hooks";
import type { ComponentChildren } from "preact";
import { COLS, layoutHeight, movePanel, resizePanel, type Placed } from "../../../_shared/src/models";

/** What the grid needs from a panel of either model version. */
type Panel = Placed & { title: string };

/** The comfortable values; the live ones come from the density tokens `--nb-obs-grid-row` and `--nb-obs-grid-gap` (X39) read from the grid element. */
export const ROW_H = 64, GAP = 10;
/** Parse a pixel token value; anything else gives the fallback. */
export const px = (v: string, d: number) => { const n = parseFloat(v); return Number.isFinite(n) && n > 0 ? n : d; };

/** X39: tiles of one size. Of the panels that sit in the same grid row and satisfy `isTile`, every one takes the smallest height of the group (it never grows into the row below), so a row of stat tiles is one height. */
export function evenTiles<T extends Panel>(panels: readonly T[], isTile: (q: T) => boolean): T[] {
  const min = new Map<number, number>();
  for (const q of panels) if (isTile(q)) min.set(q.y, Math.min(min.get(q.y) ?? q.h, q.h));
  return panels.map((q) => (isTile(q) && q.h !== min.get(q.y) ? { ...q, h: min.get(q.y)! } : q));
}

/** One column: every panel full width, in reading order (top to bottom, then left to right), keeping its own height. */
export function stack<T extends Panel>(panels: readonly T[]): T[] {
  let y = 0;
  return [...panels].sort((a, b) => a.y - b.y || a.x - b.x).map((q) => { const h = Math.max(q.h, 3), r = { ...q, x: 0, y, w: COLS, h }; y += h; return r; });
}

export function Grid<T extends Panel>(p: { isTile?: (panel: T) => boolean; panels: T[]; editing: boolean; onChange: (next: T[]) => void; render: (panel: T, bodyHeight: number) => ComponentChildren; actions: (panel: T) => ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(900);
  const [drag, setDrag] = useState<{ id: string; mode: "move" | "resize"; base: T[]; x0: number; y0: number } | null>(null);
  const [preview, setPreview] = useState<T[] | null>(null);
  const [said, setSaid] = useState("");
  const [dim, setDim] = useState({ row: ROW_H, gap: GAP });
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const upd = () => { setWidth(Math.max(320, el.clientWidth)); const cs = getComputedStyle(el); const row = px(cs.getPropertyValue("--gp-row"), ROW_H), gap = px(cs.getPropertyValue("--gp-gap"), GAP); setDim((d) => (d.row === row && d.gap === gap ? d : { row, gap })); };
    upd();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(upd);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const rowH = dim.row, gap = dim.gap;
  const colW = (width - gap * (COLS - 1)) / COLS;
  const cellX = colW + gap, cellY = rowH + gap;
  // Under 560 px twelve columns are unreadable: reading mode stacks the panels full width in their order (editing keeps the grid, the keyboard maths needs it).
  const stacked = width < 560 && !p.editing;
  const base = preview ?? (stacked ? stack(p.panels) : p.panels);
  const panels = p.isTile && !p.editing && !drag ? evenTiles(base, p.isTile) : base;
  const rect = (q: T) => ({ left: q.x * cellX, top: q.y * cellY, width: q.w * colW + (q.w - 1) * gap, height: q.h * rowH + (q.h - 1) * gap });

  const say = (next: T[], id: string) => {
    const q = next.find((x) => x.id === id)!;
    setSaid(`${q.title}: column ${q.x + 1}, row ${q.y + 1}, ${q.w} wide, ${q.h} high`);
  };
  const down = (e: PointerEvent, q: T, mode: "move" | "resize") => {
    if (!p.editing || e.button !== 0) return;
    (e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId);
    e.preventDefault();
    setDrag({ id: q.id, mode, base: p.panels, x0: e.clientX, y0: e.clientY });
  };
  const move = (e: PointerEvent) => {
    if (!drag) return;
    const dx = Math.round((e.clientX - drag.x0) / cellX), dy = Math.round((e.clientY - drag.y0) / cellY);
    setPreview(drag.mode === "move" ? movePanel(drag.base, drag.id, dx, dy) : resizePanel(drag.base, drag.id, dx, dy));
  };
  const up = () => {
    if (drag && preview) { p.onChange(preview); say(preview, drag.id); }
    setDrag(null); setPreview(null);
  };
  const key = (e: KeyboardEvent, q: T) => {
    if (!p.editing || e.target !== e.currentTarget) return;
    const d: Record<string, [number, number]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
    const v = d[e.key];
    if (!v) return;
    e.preventDefault();
    const next = e.shiftKey ? resizePanel(p.panels, q.id, v[0], v[1]) : movePanel(p.panels, q.id, v[0], v[1]);
    p.onChange(next); say(next, q.id);
  };
  return (
    <div class="grid" ref={ref} data-editing={p.editing ? "true" : undefined} style={{ height: `${Math.max(1, layoutHeight(panels)) * cellY}px` }} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      {panels.map((q) => {
        const r = rect(q);
        return (
          <div key={q.id} class={"gp" + (drag?.id === q.id ? " gp-drag" : "")} style={{ left: r.left + "px", top: r.top + "px", width: r.width + "px", height: r.height + "px" }}
            role="group" aria-roledescription={p.editing ? "movable panel" : undefined} aria-label={p.editing ? `${q.title}. Arrow keys move, Shift plus arrow keys resize.` : q.title}
            tabIndex={p.editing ? 0 : undefined} data-panel={q.id} data-grid={`${q.x},${q.y},${q.w},${q.h}`} onKeyDown={(e) => key(e, q)}>
            <header class="gp-head">
              {p.editing && <span class="gp-grip" role="button" aria-label={`Drag ${q.title}`} title="Drag to move" onPointerDown={(e) => down(e, q, "move")}>⠿</span>}
              <h3 class="gp-title">{q.title}</h3>
              <span class="gp-actions">{p.actions(q)}</span>
            </header>
            <div class="gp-body">{p.render(q, Math.max(60, r.height - 44))}</div>
            {p.editing && <span class="gp-resize" role="img" aria-label={`Resize ${q.title}`} title="Drag to resize" onPointerDown={(e) => down(e, q, "resize")} />}
          </div>
        );
      })}
      <div class="nb-sr" aria-live="polite" role="status">{said}</div>
    </div>
  );
}
