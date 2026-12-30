import type { ComponentChildren } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { Button, cx } from "../primitives.js";
import { EmptyState, Icon, Kbd, Skeleton } from "../components.js";
import { SplitPane } from "../split.js";
import { useDataStyles } from "./styles.js";

export interface LegendItem { name: string; /** 1..8, the --nb-series-N token */ series: number; hidden?: boolean; onToggle?: () => void }
export interface ChartPanelProps {
  title: string;
  /** Muted text after the title: the unit, the interval, a count. */
  subtitle?: ComponentChildren;
  legend?: LegendItem[];
  /** Buttons at the right of the header (copy, reset zoom, table view). */
  actions?: ComponentChildren;
  /** A line under the plot: hint, row count, note. */
  footer?: ComponentChildren;
  loading?: boolean;
  /** While true, the previous content stays visible and dims slightly (a refresh, not a first load). */
  busy?: boolean;
  skeletonHeight?: number;
  testId?: string;
  class?: string;
  children?: ComponentChildren;
}
/** The frame for a chart or any visual: title, unit, legend and actions in the header, the plot below, a footer line. Loading shows a skeleton of the plot, never a blank. */
export function ChartPanel(p: ChartPanelProps) {
  const ref = useDataStyles<HTMLElement>();
  return (
    <section ref={ref} class={cx("nbd-panel", p.class)} aria-label={p.title} aria-busy={p.loading || p.busy ? "true" : undefined} data-busy={p.busy ? "true" : undefined} data-testid={p.testId}>
      <header class="nbd-panel-head">
        <h3 class="nbd-panel-title">{p.title}{p.subtitle && <span class="nbd-panel-sub">{p.subtitle}</span>}</h3>
        {p.legend && p.legend.length > 0 && (
          <ul class="nbd-legend" aria-label="Series">
            {p.legend.slice(0, 8).map((l) => (
              <li key={l.name}>{l.onToggle
                ? <button type="button" aria-pressed={!l.hidden} onClick={l.onToggle}><i style={{ background: `var(--nb-series-${l.series})` }} aria-hidden="true" />{l.name}</button>
                : <span><i style={{ background: `var(--nb-series-${l.series})` }} aria-hidden="true" />{l.name}</span>}</li>
            ))}
          </ul>
        )}
        {p.actions && <div class="nbd-panel-actions">{p.actions}</div>}
      </header>
      <div class="nbd-panel-body">{p.loading ? <div class="nbd-skel" role="status" aria-label="Loading" style={{ height: `${p.skeletonHeight ?? 160}px` }}><Skeleton lines={4} /></div> : p.children}</div>
      {p.footer && <footer class="nbd-panel-foot">{p.footer}</footer>}
    </section>
  );
}

/** A titled block for the sidebar of a Workbench (fields, saved queries). */
export function SidePanel(p: { title: string; count?: number; actions?: ComponentChildren; children?: ComponentChildren; testId?: string; label?: string; /** the panel can fold: `open` and `onToggle` are controlled by the page */ collapsible?: boolean; open?: boolean; onToggle?: () => void }) {
  const ref = useDataStyles<HTMLElement>();
  const fold = p.collapsible, open = !fold || p.open !== false;
  const head = <>{p.title}{p.count !== undefined && <span class="nbd-count">{p.count}</span>}</>;
  return (
    <section ref={ref} class="nbd-side" aria-label={p.label ?? p.title} data-testid={p.testId} data-open={fold ? String(open) : undefined}>
      <header class="nbd-side-head"><h2 class="nbd-side-title">{fold
        ? <button type="button" class="nbd-side-toggle" aria-expanded={open} data-testid={p.testId ? `${p.testId}-toggle` : undefined} onClick={p.onToggle}><Icon name={open ? "chevron-down" : "chevron-right"} size={14} />{head}</button>
        : head}</h2>{open && p.actions}</header>
      {open && p.children}
    </section>
  );
}

/**
 * The split layout of a data page: a resizable sidebar beside the results. The width persists per user (SplitPane), double-click on the bar resets,
 * Enter hides it, and under 560 px of width the sidebar stacks above the results.
 */
export function Workbench(p: { id: string; sidebar: ComponentChildren; children?: ComponentChildren; sidebarLabel?: string; defaultSize?: number; min?: number; max?: number; class?: string }) {
  const ref = useDataStyles<HTMLDivElement>();
  return (
    <div ref={ref} class={cx("nbd-bench", p.class)}>
      <SplitPane id={p.id} first={<div class="nbd-bench-side">{p.sidebar}</div>} second={<div class="nbd-bench-main">{p.children}</div>}
        firstLabel={p.sidebarLabel ?? "sidebar"} secondLabel="results" defaultSize={p.defaultSize ?? 264} min={p.min ?? 180} max={p.max ?? 480} />
    </div>
  );
}

/** A failed load or query: what happened in plain words (the server's message stays visible, it is what you need), and a way to try again. */
/** `retryAfter`: seconds the server asked to wait (Retry-After); Try again is off and counts down until the wait ends (X25.p16-9). The alert text stays static (R125-01) and the button keeps its visible text "Try again" for the whole wait (label in name, R128-01): the countdown is a separate aria-hidden note beside it, and the accessible name ("Try again, available in about N seconds") is set once and dropped when the wait ends. */
export function ErrorState(p: { title: string; message?: string; hint?: string; onRetry?: () => void; retrying?: boolean; retryAfter?: number; testId?: string; compact?: boolean; actions?: ComponentChildren }) {
  const ref = useDataStyles<HTMLDivElement>();
  const r = p.retryAfter, n = Number.isInteger(r) && r! >= 1 ? Math.min(60, r!) : 0;
  const [wait, setWait] = useState(n);
  useEffect(() => { setWait(n); }, [n, p.message]);
  const detail = useRef<HTMLSpanElement>(null), [scrolls, setScrolls] = useState(false);
  useEffect(() => { const el = detail.current; if (!el) { setScrolls(false); return; } const f = () => setScrolls(el.scrollHeight > el.clientHeight + 1); f(); if (typeof ResizeObserver === "function") { const ro = new ResizeObserver(f); ro.observe(el); return () => ro.disconnect(); } window.addEventListener("resize", f); return () => window.removeEventListener("resize", f); }); // the box resizes with its container (a folded side panel, a split pane), not only with the window
  useEffect(() => { if (wait <= 0) return; const t = setTimeout(() => setWait((w) => w - 1), 1000); return () => clearTimeout(t); }, [wait]);
  return (
    <div ref={ref} class={cx("nbd-error", p.compact && "nbd-error-compact")} role="alert">
      <EmptyState tone="danger" icon="alert-circle" title={p.title}
        description={<>{p.message && <span ref={detail} class="nbd-error-detail" data-testid={p.testId} {...(scrolls ? { tabIndex: 0, role: "group", "aria-label": "Details of the error" } : {})}>{p.message}</span>}{p.hint && <span class="nbd-error-hint">{p.hint}</span>}</>}
        actions={<>{p.onRetry && <><Button size="sm" variant="outline" loading={p.retrying} disabled={wait > 0} data-testid="retry" aria-label={wait > 0 ? `Try again, available in about ${n} seconds` : undefined} onClick={p.onRetry}><Icon name="refresh" size={14} />Try again</Button>{wait > 0 && <span class="nbd-error-wait" aria-hidden="true" data-testid="retry-wait">Available in {wait}s</span>}</>}{p.actions}</>} />
    </div>
  );
}

/** A row of small suggestion buttons: starter queries, completions, field values. */
export function Chips(p: { label: string; items: { key?: string; label: string; title?: string; onPick: () => void; testId?: string }[]; mono?: boolean; testId?: string; lead?: ComponentChildren }) {
  const ref = useDataStyles<HTMLDivElement>();
  return (
    <div ref={ref} class="nbd-chips" role="group" aria-label={p.label} data-testid={p.testId}>
      {p.lead && <span class="nbd-chips-lead">{p.lead}</span>}
      {p.items.map((c) => <button key={c.key ?? c.label} type="button" class={cx("nbd-chip", p.mono && "nbd-chip-mono")} title={c.title} data-testid={c.testId} onClick={c.onPick}>{c.label}</button>)}
    </div>
  );
}

const isMac = () => typeof navigator !== "undefined" && /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent || "");
/** A shortcut as keycaps: `<KeyHint keys={["Mod", "Enter"]} />` shows Cmd or Ctrl by platform. One keycap; hidden on touch-only and narrow screens by CSS. */
export function KeyHint(p: { keys: string[]; label?: string }) {
  const ref = useDataStyles<HTMLSpanElement>();
  const mac = isMac();
  const names = p.keys.map((k) => (k === "Mod" ? (mac ? "\u2318" : "Ctrl") : k === "Enter" ? (mac ? "\u21B5" : "Enter") : k));
  return <span ref={ref} class="nbd-keys" title={p.label}><Kbd>{names.join(mac ? "" : " ")}</Kbd></span>; // one keycap for the whole shortcut
}
