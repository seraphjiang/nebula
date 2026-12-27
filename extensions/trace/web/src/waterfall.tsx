// The span waterfall: one SVG, an ARIA tree. Rows are focusable treeitems (roving tabindex): Up/Down move, Left/Right collapse, expand or go to parent/child,
// Home/End jump, Enter or Space selects. Colours come from theme tokens through CSS classes (style.css), never hard coded.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { bounds, fmtMs, type Row } from "./model";
import type { TraceStore } from "./store";

const ROW_H = 26, HEAD = 26, INDENT = 14;
// Wide: the SVG scales to its container. Narrow (under 640 px): drawn at 1:1 so text stays readable, the figure scrolls sideways and the label column stays put (sticky).
const GEO = { wide: { label: 330, bar: 560 }, narrow: { label: 150, bar: 420 } };

export function Waterfall({ x, rows }: { x: TraceStore; rows: Row[] }) {
  const t = x.get().trace;
  const b = useMemo(() => bounds(t.spans), [t.spans]);
  const dur = Math.max(b.durationMs, 0.001);
  const [focus, setFocus] = useState(t.selected);
  const ref = useRef<SVGSVGElement>(null);
  const fig = useRef<HTMLElement>(null);
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const el = fig.current;
    if (!el) return;
    const upd = () => setNarrow(el.clientWidth > 0 && el.clientWidth < 640);
    upd();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(upd);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const LABEL_W = narrow ? GEO.narrow.label : GEO.wide.label, BAR_X = LABEL_W + 10, BAR_W = narrow ? GEO.narrow.bar : GEO.wide.bar, W = BAR_X + BAR_W + 90;
  // The label column follows the horizontal scroll through one CSS variable (no re-render per scroll event).
  const onScroll = (e: Event) => { const el = e.currentTarget as HTMLElement; el.style.setProperty("--wf-sx", String(narrow ? el.scrollLeft : 0)); };
  const idx = Math.max(0, rows.findIndex((r) => r.node.span.spanId === focus));
  const cur = rows[idx];
  useEffect(() => { if (t.selected && rows.some((r) => r.node.span.spanId === t.selected)) setFocus(t.selected); }, [t.selected, t.id]);
  const move = (i: number) => {
    const r = rows[Math.max(0, Math.min(rows.length - 1, i))]; if (!r) return;
    setFocus(r.node.span.spanId);
    queueMicrotask(() => (ref.current?.querySelector(`[data-span="${CSS.escape(r.node.span.spanId)}"]`) as SVGElement | null)?.focus());
  };
  const onKey = (e: KeyboardEvent) => {
    if (!cur) return;
    const id = cur.node.span.spanId;
    switch (e.key) {
      case "ArrowDown": move(idx + 1); break;
      case "ArrowUp": move(idx - 1); break;
      case "Home": move(0); break;
      case "End": move(rows.length - 1); break;
      case "ArrowRight": if (cur.hasChildren && !cur.expanded) x.toggle(id, true); else if (cur.hasChildren) move(idx + 1); break;
      case "ArrowLeft": if (cur.hasChildren && cur.expanded) x.toggle(id, false); else { const p = cur.node.parent; if (p) move(rows.findIndex((r) => r.node === p)); } break;
      case "Enter": case " ": x.selectSpan(id); break;
      case "*": x.expandAll(); break;
      default: return;
    }
    e.preventDefault();
  };
  // The critical path is only drawn when it tells something: when every span is on it (a short trace), the outline would be noise.
  const showCrit = t.critical.size > 0 && t.critical.size < t.spans.length;
  const ticks = [0, 0.25, 0.5, 0.75, 1];
  const H = HEAD + rows.length * ROW_H + 4;
  const xOf = (ms: number) => BAR_X + ((ms - b.startMs) / dur) * BAR_W;
  return (
    <figure ref={fig as never} class={"tr-wf" + (narrow ? " wf-narrow" : "")} data-testid="waterfall" onScroll={onScroll}>
      <svg ref={ref} viewBox={`0 0 ${W} ${H}`} width={narrow ? W : "100%"} role="tree" aria-label={`Span waterfall, ${t.spans.length} spans, ${fmtMs(b.durationMs)}`} onKeyDown={onKey}>
        <defs><clipPath id="wf-clip"><rect x={0} y={0} width={LABEL_W} height={H} /></clipPath></defs>
        <g aria-hidden="true">
          {ticks.map((k) => <g key={k}><line class="wf-grid" x1={BAR_X + k * BAR_W} x2={BAR_X + k * BAR_W} y1={HEAD - 4} y2={H} /><text class="wf-tick" x={BAR_X + k * BAR_W} y={14} text-anchor={k === 1 ? "end" : k === 0 ? "start" : "middle"}>{fmtMs(k * dur)}</text></g>)}
        </g>
        {narrow && <rect class="wf-lbg wf-sticky" x={0} y={0} width={LABEL_W + 6} height={HEAD} aria-hidden="true" />}
        {rows.map((r, i) => {
          const s = r.node.span, y = HEAD + i * ROW_H, crit = showCrit && t.critical.has(s.spanId), sel = t.selected === s.spanId;
          const bx = xOf(s.startMs), bw = Math.max(2, (s.durationMs / dur) * BAR_W);
          // The row's name is the drawn text (service, operation, duration) plus what colour and shape show; the drawn pieces carry spaces so their concatenation equals the start of the name (axe label-content-name-mismatch).
          const drawn = `${s.service} ${s.operation} ${fmtMs(s.durationMs)}${r.hidden ? ` (+${r.hidden})` : ""}`;
          const aria = `${drawn}${s.isError ? ", error" : ""}${crit ? ", on the critical path" : ""}${r.hasChildren ? (r.expanded ? ", expanded" : `, collapsed, ${r.hidden} spans hidden`) : ""}`;
          const cy = y + ROW_H / 2;
          return (
            <g key={s.spanId} role="treeitem" aria-level={r.node.depth + 1} aria-selected={sel} aria-expanded={r.hasChildren ? r.expanded : undefined} aria-label={aria}
              tabIndex={i === idx ? 0 : -1} data-span={s.spanId} data-testid={`span-${s.spanId}`} data-depth={r.node.depth} data-error={s.isError ? "true" : undefined} data-critical={crit ? "true" : undefined}
              class={`wf-row${sel ? " wf-sel" : ""}`} onFocus={() => setFocus(s.spanId)} onClick={() => { setFocus(s.spanId); x.selectSpan(s.spanId); }}>
              <rect class="wf-hit" x={0} y={y} width={W} height={ROW_H} />
              <g clip-path="url(#wf-clip)" class={narrow ? "wf-sticky" : undefined}>
                {narrow && <rect class="wf-lbg" x={0} y={y} width={LABEL_W + 6} height={ROW_H} />}
                <g transform={`translate(${6 + r.node.depth * INDENT} 0)`}>
                  {r.hasChildren
                    ? <g class="wf-twisty" data-testid={`toggle-${s.spanId}`} onClick={(e) => { e.stopPropagation(); x.toggle(s.spanId); }}><rect x={0} y={y + 5} width={16} height={16} fill="transparent" /><path d={r.expanded ? `M3 ${y + 10} L13 ${y + 10} L8 ${y + 17} Z` : `M5 ${y + 6} L12 ${y + 13} L5 ${y + 20} Z`} /></g>
                    : <circle class="wf-leaf" cx={8} cy={cy} r={2} />}
                  {s.isError && <path class="wf-errmark" aria-hidden="true" d={`M22 ${y + 19} L28 ${y + 7} L34 ${y + 19} Z`} />}
                  <text class="wf-label" x={s.isError ? 40 : 22} y={y + 17}><tspan class="wf-svc">{s.service}</tspan>{" "}{s.operation}{" "}</text>
                </g>
              </g>
              <rect class={`wf-bar${s.isError ? " wf-err" : ""}${crit ? " wf-crit" : ""}`} x={bx} y={y + 6} width={bw} height={ROW_H - 12} rx={2} />
              <text class="wf-dur" x={Math.min(bx + bw + 6, BAR_X + BAR_W + 4)} y={y + 17}>{" "}{fmtMs(s.durationMs)}{r.hidden ? ` (+${r.hidden})` : ""}</text>
            </g>
          );
        })}
      </svg>
      <figcaption class="nb-hint wf-legend">
        <span><i class="wf-key wf-key-bar" /> span</span> {showCrit && <span><i class="wf-key wf-key-crit" /> critical path</span>} <span><svg class="wf-key-tri" width="12" height="10" viewBox="0 0 12 10" aria-hidden="true"><path d="M6 1 L11 9 H1 Z" /></svg> error</span>
        <span> Arrow keys move, Left/Right collapse and expand, Enter selects.</span>
      </figcaption>
    </figure>
  );
}
