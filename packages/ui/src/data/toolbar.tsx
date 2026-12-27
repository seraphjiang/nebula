import type { ComponentChildren } from "preact";
import { useEffect, useId, useRef, useState } from "preact/hooks";
import { Button, cx } from "../primitives.js";
import { Icon } from "../components.js";
import { useDataStyles } from "./styles.js";

/**
 * The one row every data page starts with: groups of controls on the left, the primary action (and its shortcut hint) on the right. Wraps by group,
 * never mid-group. With `summary`, narrow screens (under 640 px) keep one row (the group marked `primary`, a Filters button that shows the summary, and
 * the actions) and fold every other group and the second row into a panel that the Filters button opens.
 */
export function DataToolbar(p: { label?: string; children?: ComponentChildren; actions?: ComponentChildren; /** a quieter second row (display options such as step, unit, chart type) */ secondary?: ComponentChildren; /** short text for the Filters button on narrow screens, such as the time range */ summary?: string; class?: string; testId?: string }) {
  const ref = useDataStyles<HTMLDivElement>();
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div ref={ref} class={cx("nbd-toolbar", p.class)} role="toolbar" aria-label={p.label ?? "Data options"} data-testid={p.testId} data-collapsible={p.summary !== undefined ? "true" : undefined} data-open={open ? "true" : undefined}>
      <div class="nbd-toolbar-main" id={id}>{p.children}</div>
      {p.summary !== undefined && (
        <button type="button" class="nbd-filters-btn" aria-expanded={open} aria-controls={id} data-testid="toolbar-filters" onClick={() => setOpen((v) => !v)}>
          <Icon name="settings" size={14} /><span>Filters</span><span class="nbd-filters-sum">{p.summary}</span>
        </button>
      )}
      {p.actions && <div class="nbd-toolbar-actions">{p.actions}</div>}
      {p.secondary && <div class="nbd-toolbar-sub">{p.secondary}</div>}
    </div>
  );
}

/** A labelled cluster of controls inside a DataToolbar (the label is visible, small, above on narrow screens). */
export function ToolbarGroup(p: { label?: string; children?: ComponentChildren; grow?: boolean; /** show the label beside the control on wide screens too */ inline?: boolean; /** stays in the one-row toolbar on narrow screens (the others move behind Filters) */ primary?: boolean }) {
  return <div class={cx("nbd-group", p.grow && "nbd-grow", p.inline && "nbd-inline")} data-primary={p.primary ? "true" : undefined} role="group" aria-label={p.label}>{p.label && <span class="nbd-glabel" aria-hidden="true">{p.label}</span>}<div class="nbd-gbody">{p.children}</div></div>;
}

export interface SegmentedOption { value: string; label: ComponentChildren; title?: string; testId?: string; ariaLabel?: string }
/** Segmented control: one choice of a few. Buttons carry aria-pressed; Left/Right move the choice. */
export function Segmented(p: { options: SegmentedOption[]; value: string; onChange: (v: string) => void; label: string; size?: "sm" | "md" }) {
  const ref = useDataStyles<HTMLDivElement>();
  const key = (e: KeyboardEvent, i: number) => {
    const n = p.options.length, d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    const next = p.options[(i + d + n) % n]!;
    p.onChange(next.value);
    queueMicrotask(() => (ref.current?.querySelectorAll("button")[(i + d + n) % n] as HTMLElement | undefined)?.focus());
  };
  return (
    <div ref={ref} class={cx("nbd-seg", p.size === "sm" && "nbd-seg-sm")} role="group" aria-label={p.label}>
      {p.options.map((o, i) => (
        <button key={o.value} type="button" class="nbd-seg-btn" aria-pressed={p.value === o.value} title={o.title} aria-label={o.ariaLabel} data-testid={o.testId}
          tabIndex={p.value === o.value || (!p.options.some((x) => x.value === p.value) && i === 0) ? 0 : -1}
          onKeyDown={(e) => key(e as KeyboardEvent, i)} onClick={() => p.onChange(o.value)}>{o.label}</button>
      ))}
    </div>
  );
}

export interface DataRange { from: string; to: string }
// Frozen (the kit is shared by every extension, X23): onChange receives a copy of the range, never the table's own object.
export const RANGE_PRESETS: readonly Readonly<{ id: string; label: string; title: string; range: Readonly<DataRange> }>[] = Object.freeze([
  { id: "15m", label: "15m", title: "Last 15 minutes", range: { from: "now-15m", to: "now" } },
  { id: "1h", label: "1h", title: "Last hour", range: { from: "now-1h", to: "now" } },
  { id: "6h", label: "6h", title: "Last 6 hours", range: { from: "now-6h", to: "now" } },
  { id: "24h", label: "24h", title: "Last 24 hours", range: { from: "now-24h", to: "now" } },
  { id: "7d", label: "7d", title: "Last 7 days", range: { from: "now-7d", to: "now" } },
].map((p) => Object.freeze({ ...p, range: Object.freeze(p.range) })));
const same = (a: Readonly<DataRange>, b: Readonly<DataRange>) => a.from === b.from && a.to === b.to;
/** "Last hour" for a preset, otherwise a short "now-3h to now" / date text. */
export const rangeLabel = (r: DataRange) => RANGE_PRESETS.find((x) => same(x.range, r))?.title ?? `${short(r.from)} to ${short(r.to)}`;
const short = (v: string) => (/^\d{4}-\d\d-\d\dT/.test(v) ? v.slice(0, 16).replace("T", " ") : v);

/**
 * Time range: presets as a segmented control, plus a "Custom" button that opens an absolute (or relative, now-6h) from/to form.
 * `validate` returns an error text for an invalid range (the caller owns the time syntax); only valid ranges are emitted.
 */
export function RangePicker(p: { value: DataRange; onChange: (r: DataRange) => void; validate?: (r: DataRange) => string; label?: string }) {
  const ref = useDataStyles<HTMLDivElement>();
  const uid = useId();
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState(p.value.from), [to, setTo] = useState(p.value.to);
  useEffect(() => { setFrom(p.value.from); setTo(p.value.to); }, [p.value.from, p.value.to]);
  const preset = RANGE_PRESETS.find((x) => same(x.range, p.value));
  const draft = { from: from.trim(), to: to.trim() };
  const err = !draft.from || !draft.to ? "Enter both times." : p.validate?.(draft) ?? "";
  const btn = useRef<HTMLButtonElement>(null), first = useRef<HTMLInputElement>(null);
  useEffect(() => { if (open) first.current?.focus(); }, [open]);
  const close = (refocus = true) => { setOpen(false); if (refocus) { btn.current?.focus(); requestAnimationFrame(() => btn.current?.focus()); } };
  useEffect(() => {
    if (!open) return;
    const away = (e: Event) => { const path = e.composedPath(); if (ref.current && !path.includes(ref.current)) setOpen(false); };
    document.addEventListener("pointerdown", away, true);
    return () => document.removeEventListener("pointerdown", away, true);
  }, [open]);
  const apply = () => { if (err) return; if (!same(draft, p.value)) p.onChange(draft); close(); };
  const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") { e.stopPropagation(); close(); } else if (e.key === "Enter") { e.preventDefault(); apply(); } };
  return (
    <div ref={ref} class="nbd-range" role="group" aria-label={p.label ?? "Time range"} data-testid="range-picker" onKeyDown={open ? ((e: KeyboardEvent) => { if (e.key === "Escape") { e.stopPropagation(); close(); } }) as never : undefined}>
      <Segmented label="Presets" size="sm" value={preset?.id ?? ""} onChange={(id) => p.onChange({ ...RANGE_PRESETS.find((x) => x.id === id)!.range })}
        options={RANGE_PRESETS.map((x) => ({ value: x.id, label: x.label, title: x.title, ariaLabel: `${x.label}, ${x.title.toLowerCase()}`, testId: `range-${x.id}` }))} />
      <button ref={btn} type="button" class="nbd-custom" aria-pressed={!preset} aria-expanded={open} aria-haspopup="dialog" aria-controls={uid + "-pop"} data-testid="range-custom" onClick={() => setOpen(!open)}>
        <Icon name="clock" size={14} /><span>{preset ? "Custom" : rangeLabel(p.value)}</span><Icon name="chevron-down" size={12} />
      </button>
      {open && (
        <div id={uid + "-pop"} class="nbd-pop" role="dialog" aria-label="Custom time range" onKeyDown={onKey as never} data-testid="range-popover">
          <label class="nb-field"><span class="nb-label">From</span><input ref={first} class="nb-input" data-testid="range-from" aria-label="From" value={from} aria-invalid={err ? "true" : undefined} placeholder="now-6h or 2026-03-04T10:00:00Z" onInput={(e) => setFrom((e.currentTarget as HTMLInputElement).value)} /></label>
          <label class="nb-field"><span class="nb-label">To</span><input class="nb-input" data-testid="range-to" aria-label="To" value={to} aria-invalid={err ? "true" : undefined} placeholder="now" onInput={(e) => setTo((e.currentTarget as HTMLInputElement).value)} /></label>
          {err ? <p class="nb-error" role="alert">{err}</p> : <p class="nb-hint">Relative (now-15m) or RFC 3339 times.</p>}
          <div class="nbd-pop-actions"><Button size="sm" variant="ghost" onClick={() => close()}>Cancel</Button><Button size="sm" data-testid="range-apply" disabled={!!err} onClick={apply}>Apply</Button></div>
        </div>
      )}
    </div>
  );
}
