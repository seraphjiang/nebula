// The span waterfall: one SVG, an ARIA tree. Rows are focusable treeitems (roving tabindex): Up/Down move, Left/Right collapse, expand or go to parent/child,
// Home/End jump, Enter or Space selects. Colours come from theme tokens through CSS classes (style.css), never hard coded.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { bounds, fmtMs, type Row } from "./model";
import type { TraceStore } from "./store";
import { clip, plural } from "../../../_shared/src/count";

const ROW_H = 26, HEAD = 26, INDENT = 14;
// Wide: the SVG scales to its container. Stacked (container under 560 px, X25.29): the SVG is drawn at 1:1 at the container's width, each span is two lines (its name, then
// its bar across the whole width), so nothing scrolls sideways, names keep their full width (cut with an ellipsis only at the end) and the rows are 46 px high (a touch target).
const GEO = { label: 330, bar: 560 };
const STACK_BELOW = 560, STACK_ROW = 46, STACK_PAD = 12, STACK_INDENT = 10, CHAR_W = 6.6;

export function Waterfall({ x, rows }: { x: TraceStore; rows: Row[] }) {
  const t = x.get().trace;
  const b = useMemo(() => bounds(t.spans), [t.spans]);
  const dur = Math.max(b.durationMs, 0.001);
  const [focus, setFocus] = useState(t.selected);
  const ref = useRef<SVGSVGElement>(null);
  const fig = useRef<HTMLElement>(null);
  const [cw, setCw] = useState(0);
  const narrow = cw > 0 && cw < STACK_BELOW;
  useEffect(() => {
    const el = fig.current;
    if (!el) return;
    const upd = () => setCw(el.clientWidth);
    upd();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(upd);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const LABEL_W = GEO.label, BAR_X = narrow ? STACK_PAD : LABEL_W + 10, BAR_W = narrow ? Math.max(120, cw - 2 * STACK_PAD - 14) : GEO.bar, W = narrow ? Math.max(200, cw - 14) : BAR_X + BAR_W + 90;
  const RH = narrow ? STACK_ROW : ROW_H, TOP = narrow ? 22 : HEAD, IND = narrow ? STACK_INDENT : INDENT;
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
  const H = TOP + rows.length * RH + 4;
  const xOf = (ms: number) => BAR_X + ((ms - b.startMs) / dur) * BAR_W;
  return (
    <figure ref={fig as never} class={"tr-wf" + (narrow ? " wf-stack" : "")} data-testid="waterfall">
      <svg ref={ref} viewBox={`0 0 ${W} ${H}`} width={narrow ? "100%" : "100%"} role="tree" aria-label={`Span waterfall, ${plural(t.spans.length, "span")}, ${fmtMs(b.durationMs)}`} onKeyDown={onKey}>
        <defs><clipPath id="wf-clip"><rect x={0} y={0} width={narrow ? W : LABEL_W} height={H} /></clipPath></defs>
        <g aria-hidden="true">
          {(narrow ? [0, 0.5, 1] : ticks).map((k) => <g key={k}><line class="wf-grid" x1={BAR_X + k * BAR_W} x2={BAR_X + k * BAR_W} y1={TOP - 4} y2={H} /><text class="wf-tick" x={BAR_X + k * BAR_W} y={14} text-anchor={k === 1 ? "end" : k === 0 ? "start" : "middle"}>{fmtMs(k * dur)}</text></g>)}
        </g>
        {rows.map((r, i) => {
          const s = r.node.span, y = TOP + i * RH, crit = showCrit && t.critical.has(s.spanId), sel = t.selected === s.spanId;
          const bx = xOf(s.startMs), bw = Math.max(2, (s.durationMs / dur) * BAR_W);
          // The row's name is the drawn text (service, operation, duration) plus what colour and shape show; the drawn pieces carry spaces so their concatenation equals the start of the name (axe label-content-name-mismatch).
          const drawn = `${s.service} ${s.operation} ${fmtMs(s.durationMs)}${r.hidden ? ` (+${r.hidden})` : ""}`;
          const aria = `${drawn}${s.isError ? ", error" : ""}${crit ? ", on the critical path" : ""}${r.hasChildren ? (r.expanded ? ", expanded" : `, collapsed, ${plural(r.hidden, "span")} hidden`) : ""}`;
          const cy = y + ROW_H / 2;
          // stacked: the name line holds the name, the mark and the duration; the name is cut at the end only (the full name is in the row's label and the detail)
          const room = narrow ? Math.floor((W - STACK_PAD - 76 - (s.isError ? 40 : 22) - STACK_PAD - r.node.depth * IND) / CHAR_W) : Infinity;
          const shown = clip(`${s.service} ${s.operation}`, room), svcShown = shown.slice(0, s.service.length), opShown = shown.length > s.service.length + 1 ? shown.slice(s.service.length + 1) : "";
          return (
            <g key={s.spanId} role="treeitem" aria-level={r.node.depth + 1} aria-selected={sel} aria-expanded={r.hasChildren ? r.expanded : undefined} aria-label={aria}
              tabIndex={i === idx ? 0 : -1} data-span={s.spanId} data-testid={`span-${s.spanId}`} data-depth={r.node.depth} data-error={s.isError ? "true" : undefined} data-critical={crit ? "true" : undefined}
              class={`wf-row${sel ? " wf-sel" : ""}`} onFocus={() => setFocus(s.spanId)} onClick={() => { setFocus(s.spanId); x.selectSpan(s.spanId); }}>
              <rect class="wf-hit" x={0} y={y} width={W} height={RH} />
              <g clip-path="url(#wf-clip)">
                <g transform={`translate(${(narrow ? STACK_PAD : 6) + r.node.depth * IND} 0)`}>
                  {r.hasChildren
                    ? <g class="wf-twisty" data-testid={`toggle-${s.spanId}`} onClick={(e) => { e.stopPropagation(); x.toggle(s.spanId); }}><rect x={narrow ? -STACK_PAD : 0} y={narrow ? y + 3 : y + 5} width={narrow ? 40 : 16} height={narrow ? 40 : 16} fill="transparent" /><path d={narrow ? (r.expanded ? `M3 ${y + 19} L13 ${y + 19} L8 ${y + 26} Z` : `M5 ${y + 15} L12 ${y + 22} L5 ${y + 29} Z`) : (r.expanded ? `M3 ${y + 10} L13 ${y + 10} L8 ${y + 17} Z` : `M5 ${y + 6} L12 ${y + 13} L5 ${y + 20} Z`)} /></g>
                    : <circle class="wf-leaf" cx={8} cy={narrow ? y + 16 : cy} r={2} />}
                  {s.isError && <path class="wf-errmark" aria-hidden="true" d={narrow ? `M22 ${y + 21} L28 ${y + 9} L34 ${y + 21} Z` : `M22 ${y + 19} L28 ${y + 7} L34 ${y + 19} Z`} />}
                  <text class="wf-label" x={s.isError ? 40 : 22} y={narrow ? y + 20 : y + 17}><tspan class="wf-svc">{svcShown}</tspan>{" "}{opShown}{" "}</text>
                </g>
              </g>
              <rect class={`wf-bar${s.isError ? " wf-err" : ""}${crit ? " wf-crit" : ""}`} x={bx} y={narrow ? y + 28 : y + 6} width={bw} height={narrow ? 10 : ROW_H - 12} rx={2} />
              <text class="wf-dur" x={narrow ? W - STACK_PAD : Math.min(bx + bw + 6, BAR_X + BAR_W + 4)} text-anchor={narrow ? "end" : undefined} y={narrow ? y + 20 : y + 17}>{" "}{fmtMs(s.durationMs)}{r.hidden ? ` (+${r.hidden})` : ""}</text>
            </g>
          );
        })}
      </svg>
      <figcaption class="nb-hint wf-legend">
        <span><i class="wf-key wf-key-bar" /> span</span> {showCrit && <span><i class="wf-key wf-key-crit" /> critical path</span>} <span><svg class="wf-key-tri" width="12" height="10" viewBox="0 0 12 10" aria-hidden="true"><path d="M6 1 L11 9 H1 Z" /></svg> error</span>
        <span class="wf-hint-wide"> Arrow keys move, Left/Right collapse and expand, Enter selects.</span><span class="wf-hint-narrow"> Tap a span for its details.</span>
      </figcaption>
    </figure>
  );
}
