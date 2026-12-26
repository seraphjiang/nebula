import type { ComponentChildren } from "preact";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "preact/hooks";
import { attachSeparator, clampSize, field, loadLayout, saveLayout } from "./split-core.js";
import { cx } from "./primitives.js";

export interface SplitState { size: number; collapsed: boolean }
export interface SplitPaneProps {
  /** Stable id (for example "explorer.main"): sizes persist per user under it, and commands/tests can find it. */
  id: string;
  /** The pane that is sized (left, or top when orientation is "horizontal"). The other pane takes the rest. */
  first: ComponentChildren;
  second: ComponentChildren;
  orientation?: "vertical" | "horizontal";
  /** Which pane is sized: "first" (default) or "second". */
  sized?: "first" | "second";
  defaultSize?: number; min?: number; max?: number;
  /** Accessible names of the panes; the separator is named "Resize <firstLabel>". */
  firstLabel?: string; secondLabel?: string;
  /** Persist size and collapsed state per user (default true). */
  persist?: boolean;
  onChange?(s: SplitState): void;
  class?: string;
}

/** Two panes with a draggable, keyboard operable separator; the sized pane can be collapsed (Enter on the bar, or the bar's button) and restored. */
export function SplitPane(p: SplitPaneProps) {
  const vertical = (p.orientation ?? "vertical") === "vertical";
  const min = p.min ?? 120, max = p.max ?? 960, def = p.defaultSize ?? 320;
  const persist = p.persist !== false;
  const [st, setSt] = useState<SplitState>(() => { const s = persist ? loadLayout("split." + p.id, { size: field.int(0, 10000), collapsed: field.bool }) : {}; return { size: clampSize(s.size ?? def, min, max), collapsed: s.collapsed === true }; });
  const ref = useRef(st); ref.current = st;
  const bar = useRef<HTMLDivElement>(null);
  const uid = useId();
  const commit = (n: SplitState, final = true) => { ref.current = n; setSt(n); if (final) { if (persist) saveLayout("split." + p.id, n); p.onChange?.(n); } };
  useLayoutEffect(() => {
    const a = attachSeparator(bar.current!, {
      orientation: p.orientation, edge: (p.sized ?? "first") === "first" ? 1 : -1,
      get: () => ({ size: ref.current.collapsed ? 0 : ref.current.size, min, max }),
      set: (size, final) => { size <= 0 ? commit({ ...ref.current, collapsed: true }, final) : commit({ size, collapsed: false }, final); },
      toggle: () => commit({ ...ref.current, collapsed: !ref.current.collapsed }),
      reset: () => commit({ size: def, collapsed: false }),
    });
    return a.dispose;
  }, [min, max, def, p.orientation, p.sized]);
  useEffect(() => { bar.current?.setAttribute("aria-valuenow", String(st.collapsed ? 0 : st.size)); }, [st]);
  const sizedFirst = (p.sized ?? "first") === "first";
  const dim = st.collapsed ? "0px" : st.size + "px";
  const label = (sizedFirst ? p.firstLabel : p.secondLabel) ?? "pane";
  const paneStyle = { flex: `0 0 ${dim}`, [vertical ? "width" : "height"]: dim };
  const sizedPane = <div class="nb-split-pane nb-split-sized" id={uid + "-s"} hidden={st.collapsed} style={paneStyle}>{sizedFirst ? p.first : p.second}</div>;
  const restPane = <div class="nb-split-pane nb-split-rest">{sizedFirst ? p.second : p.first}</div>;
  const sep = <div ref={bar} class="nb-split-bar" data-testid={"split-" + p.id} aria-controls={uid + "-s"} aria-label={`Resize ${label}`} data-expanded={String(!st.collapsed)} title="Drag to resize, double-click to reset, Enter to hide or show" />;
  return <div class={cx("nb-split", vertical ? "nb-split-v" : "nb-split-h", p.class)} data-collapsed={st.collapsed ? "true" : undefined}>{sizedFirst ? <>{sizedPane}{sep}{restPane}</> : <>{restPane}{sep}{sizedPane}</>}</div>;
}
