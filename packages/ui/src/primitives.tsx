import type { ComponentChildren, JSX } from "preact";
import { createContext, render } from "preact";
import { useCallback, useContext, useEffect, useId, useMemo, useRef, useState } from "preact/hooks";
import { adoptStyles } from "./styles.js";
import { Icon, Spinner } from "./components.js";

export const cx = (...c: (string | false | null | undefined)[]) => c.filter(Boolean).join(" ");

/** Token scope for use outside a shadow root (or inside, to force a theme). */
export function Root(p: { theme?: "light" | "dark"; density?: "compact" | "comfortable"; children?: ComponentChildren; class?: string }) {
  // Without an explicit theme follow the page: the shell keeps <html data-theme> in step with the user's choice.
  const [docTheme, setDocTheme] = useState(readDocTheme);
  useEffect(() => {
    if (p.theme || typeof MutationObserver === "undefined" || typeof document === "undefined") return;
    const mo = new MutationObserver(() => setDocTheme(readDocTheme()));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    setDocTheme(readDocTheme());
    return () => mo.disconnect();
  }, [p.theme]);
  return <div class={cx("nb-root", p.class)} data-theme={p.theme ?? docTheme} data-density={p.density}>{p.children}</div>;
}
function readDocTheme(): "light" | "dark" | undefined {
  const t = typeof document === "undefined" ? undefined : document.documentElement?.dataset?.theme;
  return t === "dark" || t === "light" ? t : undefined;
}

/** Adopt styles into `root`, render `vnode` inside a Root. Returns an unmount function. */
export function mount(root: ShadowRoot | Document, host: Element, vnode: ComponentChildren, opts: { theme?: "light" | "dark" } = {}): () => void {
  const release = adoptStyles(root);
  render(<Root theme={opts.theme}>{vnode}</Root>, host);
  return () => { render(null, host); release(); };
}

type BtnProps = Omit<JSX.HTMLAttributes<HTMLButtonElement>, "size" | "loading"> & { variant?: "primary" | "secondary" | "outline" | "ghost" | "danger"; size?: "sm" | "md" | "lg"; loading?: boolean; block?: boolean };
export function Button({ variant = "primary", size = "md", class: c, type = "button", onClick, loading, block, children, ...rest }: BtnProps) {
  return <button type={type} class={cx("nb-btn", variant !== "primary" && `nb-btn-${variant}`, size !== "md" && `nb-btn-${size}`, block && "nb-btn-block", c as string)}
    onClick={onClick && ((e) => { if (!rest.disabled && !loading) (onClick as (e: MouseEvent) => void)(e as MouseEvent); })}
    aria-busy={loading ? "true" : undefined} {...rest} disabled={rest.disabled || loading}>{loading && <Spinner />}{children}</button>;
}

/** Square icon-only button (needs an aria-label). */
export function IconButton({ icon, label, class: c, pressed, ...rest }: Omit<JSX.HTMLAttributes<HTMLButtonElement>, "size"> & { icon: string; label: string; pressed?: boolean }) {
  return <button type="button" class={cx("nb-iconbtn", c as string)} aria-label={label} aria-pressed={pressed} {...rest}><Icon name={icon} /></button>;
}

type FieldProps = { label?: string; hint?: string; error?: string };
/** Label + control + hint/error wiring for any control: `<FormField label="Name" hint="..."><input .../></FormField>`. The control gets no ids; use Input/Select for that. */
export function FormField(p: { label: string; hint?: string; error?: string; required?: boolean; htmlFor?: string; children?: ComponentChildren }) {
  return (
    <div class="nb-field">
      <label class="nb-label" for={p.htmlFor}>{p.label}{p.required && <span class="nb-req" aria-hidden="true">*</span>}</label>
      {p.children}
      {(p.error || p.hint) && <span class={p.error ? "nb-error" : "nb-hint"} role={p.error ? "alert" : undefined}>{p.error ?? p.hint}</span>}
    </div>
  );
}
export function Input({ label, hint, error, id, class: c, ...rest }: FieldProps & JSX.HTMLAttributes<HTMLInputElement>) {
  const uid = useId(); const iid = id ?? uid;
  return (
    <div class="nb-field">
      {label && <label class="nb-label" for={iid}>{label}</label>}
      <input id={iid} class={cx("nb-input", c as string)} aria-invalid={error ? "true" : undefined}
        aria-describedby={error || hint ? `${iid}-d` : undefined} {...rest} />
      {(error || hint) && <span id={`${iid}-d`} class={error ? "nb-error" : "nb-hint"}>{error ?? hint}</span>}
    </div>
  );
}

/** `group` draws the option under a heading (optgroup) in the order the groups first appear. */
export interface Option { value: string; label: string; disabled?: boolean; group?: string }
export function Select({ label, hint, error, id, options, class: c, ...rest }: FieldProps & { options: Option[] } & JSX.HTMLAttributes<HTMLSelectElement>) {
  const uid = useId(); const iid = id ?? uid;
  return (
    <div class="nb-field">
      {label && <label class="nb-label" for={iid}>{label}</label>}
      <select id={iid} class={cx("nb-select", c as string)} aria-invalid={error ? "true" : undefined}
        aria-describedby={error || hint ? `${iid}-d` : undefined} {...rest}>
        {[...new Set(options.map((o) => o.group))].map((g) => { const r = options.filter((o) => o.group === g).map((o) => <option key={o.value} value={o.value} disabled={o.disabled}>{o.label}</option>); return g ? <optgroup key={g} label={g}>{r}</optgroup> : r; })}
      </select>
      {/* X25.p41-2: the select is left off a printed sheet, so its chosen text is printed in its place */}
      <span class="nb-print-val">{options.find((o) => o.value === String((rest as { value?: unknown }).value ?? ""))?.label}</span>
      {(error || hint) && <span id={`${iid}-d`} class={error ? "nb-error" : "nb-hint"}>{error ?? hint}</span>}
    </div>
  );
}

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** Modal dialog: role=dialog, aria-modal, focus moved in, Tab trapped, Escape and backdrop close, focus restored. */
export function Dialog(p: { open: boolean; onClose: () => void; title: string; description?: string; children?: ComponentChildren; actions?: ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const tid = useId();
  useEffect(() => {
    if (!p.open) return;
    const el = ref.current!;
    const prev = (el.getRootNode() as Document | ShadowRoot).activeElement as HTMLElement | null;
    (el.querySelector<HTMLElement>(FOCUSABLE) ?? el).focus();
    return () => prev?.focus?.();
  }, [p.open]);
  if (!p.open) return null;
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") { e.stopPropagation(); p.onClose(); return; }
    if (e.key !== "Tab") return;
    const f = Array.from(ref.current!.querySelectorAll<HTMLElement>(FOCUSABLE));
    if (!f.length) { e.preventDefault(); return; }
    const active = (ref.current!.getRootNode() as Document | ShadowRoot).activeElement;
    if (e.shiftKey && (active === f[0] || active === ref.current)) { e.preventDefault(); f[f.length - 1].focus(); }
    else if (!e.shiftKey && active === f[f.length - 1]) { e.preventDefault(); f[0].focus(); }
  };
  return (
    <div class="nb-overlay" data-testid="overlay" onMouseDown={(e) => { if (e.target === e.currentTarget) p.onClose(); }}>
      <div ref={ref} class="nb-dialog" role="dialog" aria-modal="true" aria-labelledby={tid} tabIndex={-1} onKeyDown={onKey}>
        <h2 id={tid} class="nb-dialog-title">{p.title}</h2>
        {p.description && <p class="nb-dialog-desc">{p.description}</p>}
        {p.children}
        {p.actions && <div class="nb-dialog-actions">{p.actions}</div>}
      </div>
    </div>
  );
}

export interface TabDef { id: string; label: string; content: ComponentChildren; disabled?: boolean }
/** WAI-ARIA tabs with roving tabindex and arrow/Home/End keys. Controlled or uncontrolled. */
/** R197-04: find a tab by its id without building a selector from it (an id with quotes or brackets is data, not CSS; CSS.escape output is not parsed by every DOM either). */
const tabEl = (list: ParentNode | null | undefined, id: string): HTMLElement | null => [...(list?.querySelectorAll<HTMLElement>("[data-tab]") ?? [])].find((e) => e.dataset.tab === id) ?? null;

export function Tabs(p: { tabs: TabDef[]; value?: string; defaultValue?: string; onChange?: (id: string) => void; label?: string; /** "pill": a quiet segmented bar for tabs nested inside another set of tabs */ variant?: "line" | "pill" }) {
  const uid = useId();
  const [inner, setInner] = useState(p.defaultValue ?? p.tabs[0]?.id);
  const cur = p.value ?? inner;
  const enabled = p.tabs.filter((t) => !t.disabled);
  const select = (id: string) => { setInner(id); p.onChange?.(id); };
  const listRef = useRef<HTMLDivElement>(null);
  // X25.p48-1: a bar wider than its box fades out (mask, so it reads on any background in both themes) at each end that has tabs behind it, and the selected or focused tab is scrolled into view
  const edges = () => {
    const l = listRef.current; if (!l) return;
    const more = l.scrollWidth - l.clientWidth > 1;
    l.toggleAttribute("data-fade-start", more && l.scrollLeft > 1);
    l.toggleAttribute("data-fade-end", more && l.scrollLeft + l.clientWidth < l.scrollWidth - 1);
  };
  const reveal = (t: Element | null) => { try { t?.scrollIntoView({ inline: "nearest", block: "nearest" }); } catch { /* no layout (tests) */ } };
  useEffect(() => {
    const l = listRef.current; if (!l) return;
    edges();
    const ro = typeof ResizeObserver === "function" ? new ResizeObserver(edges) : null;
    ro?.observe(l);
    return () => ro?.disconnect();
  }, [p.tabs.length]);
  useEffect(() => { reveal(tabEl(listRef.current, cur)); edges(); }, [cur]);
  const onKey = (e: KeyboardEvent) => {
    const i = enabled.findIndex((t) => t.id === cur);
    let n = -1;
    if (e.key === "ArrowRight") n = (i + 1) % enabled.length;
    else if (e.key === "ArrowLeft") n = (i - 1 + enabled.length) % enabled.length;
    else if (e.key === "Home") n = 0;
    else if (e.key === "End") n = enabled.length - 1;
    if (n < 0) return;
    e.preventDefault(); select(enabled[n].id);
    const list = e.currentTarget as HTMLElement; // currentTarget is cleared after dispatch
    queueMicrotask(() => tabEl(list, enabled[n].id)?.focus());
  };
  return (
    <div>
      <div class={cx("nb-tablist", p.variant === "pill" && "nb-tablist-pill")} role="tablist" aria-label={p.label} ref={listRef} onKeyDown={onKey} onScroll={edges} onFocusIn={(e) => reveal(e.target as Element)}>
        {p.tabs.map((t) => (
          <button key={t.id} type="button" role="tab" class="nb-tab" data-tab={t.id} id={`${uid}-t-${t.id}`} aria-controls={`${uid}-p-${t.id}`}
            aria-selected={t.id === cur} tabIndex={t.id === cur ? 0 : -1} disabled={t.disabled} onClick={() => select(t.id)}>{t.label}</button>
        ))}
      </div>
      {p.tabs.filter((t) => t.id === cur).map((t) => (
        <div key={t.id} class="nb-tabpanel" role="tabpanel" id={`${uid}-p-${t.id}`} aria-labelledby={`${uid}-t-${t.id}`} tabIndex={0}>{t.content}</div>
      ))}
    </div>
  );
}

export function Table(p: JSX.HTMLAttributes<HTMLTableElement> & { caption?: string }) {
  const { caption, class: c, children, ...rest } = p;
  return <table class={cx("nb-table", c as string)} {...rest}>{caption && <caption class="nb-sr">{caption}</caption>}{children}</table>;
}

export function Badge({ tone = "neutral", dot, ...rest }: { tone?: "neutral" | "primary" | "success" | "warning" | "danger" | "info"; dot?: boolean; children?: ComponentChildren }) {
  return <span class={cx("nb-badge", tone !== "neutral" && `nb-badge-${tone}`, dot && "nb-badge-dot")}>{rest.children}</span>;
}

export function Card(p: { title?: ComponentChildren; actions?: ComponentChildren; footer?: ComponentChildren; children?: ComponentChildren; class?: string }) {
  return (
    <section class={cx("nb-card", p.class)}>
      {(p.title || p.actions) && <header class="nb-card-header"><span style="flex:1">{p.title}</span>{p.actions}</header>}
      <div class="nb-card-body">{p.children}</div>
      {p.footer && <footer class="nb-card-footer">{p.footer}</footer>}
    </section>
  );
}

export function Tooltip(p: { text: string; children: JSX.Element }) {
  const [show, setShow] = useState(false);
  const id = useId();
  useEffect(() => {
    if (!show) return;
    const k = (e: KeyboardEvent) => { if (e.key === "Escape") setShow(false); };
    document.addEventListener("keydown", k); return () => document.removeEventListener("keydown", k);
  }, [show]);
  return (
    <span class="nb-tip-wrap" onMouseEnter={() => setShow(true)} onMouseLeave={() => setShow(false)} onFocusIn={() => setShow(true)} onFocusOut={() => setShow(false)}>
      <span aria-describedby={show ? id : undefined} style="display:inline-flex">{p.children}</span>
      {show && <span role="tooltip" id={id} class="nb-tip">{p.text}</span>}
    </span>
  );
}

export interface ToastOpts { title: string; description?: string; variant?: "default" | "success" | "error"; durationMs?: number }
interface ToastItem extends ToastOpts { id: number }
const ToastCtx = createContext<{ toast: (t: ToastOpts) => number; dismiss: (id: number) => void } | null>(null);
export function useToast() {
  const c = useContext(ToastCtx);
  if (!c) throw new Error("useToast must be used inside <ToastProvider>");
  return c;
}
export function ToastProvider(p: { children?: ComponentChildren }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const seq = useRef(0);
  const timers = useRef(new Map<number, ReturnType<typeof setTimeout>>());
  const dismiss = useCallback((id: number) => { clearTimeout(timers.current.get(id)); timers.current.delete(id); setItems((l) => l.filter((t) => t.id !== id)); }, []);
  const arm = useCallback((id: number, ms: number) => { clearTimeout(timers.current.get(id)); timers.current.set(id, setTimeout(() => dismiss(id), ms)); }, [dismiss]);
  const hold = (id: number) => { clearTimeout(timers.current.get(id)); };
  const toast = useCallback((t: ToastOpts) => {
    const id = ++seq.current;
    setItems((l) => [...l, { ...t, id }]);
    const d = t.durationMs ?? (t.variant === "error" ? 6000 : 3000);
    if (d > 0) arm(id, d);
    return id;
  }, [dismiss, arm]);
  const ctx = useMemo(() => ({ toast, dismiss }), [toast, dismiss]);
  return (
    <ToastCtx.Provider value={ctx}>
      {p.children}
      <div class="nb-toasts" role="region" aria-label="Notifications" aria-live="polite">
        {items.map((t) => (
          <div key={t.id} class={cx("nb-toast", t.variant && t.variant !== "default" && `nb-toast-${t.variant}`)} role={t.variant === "error" ? "alert" : "status"}
            onPointerEnter={() => hold(t.id)} onPointerLeave={() => arm(t.id, 1500)} onFocusIn={() => hold(t.id)} onFocusOut={() => arm(t.id, 1500)}>
            <Icon name={t.variant === "success" ? "check-circle" : t.variant === "error" ? "alert-circle" : "info"} size={18} />
            <div class="nb-toast-body"><div class="nb-toast-title">{t.title}</div>{t.description && <div class="nb-hint">{t.description}</div>}</div>
            <button type="button" class="nb-iconbtn" style="width:24px;height:24px" aria-label="Dismiss" onClick={() => dismiss(t.id)}><Icon name="x" size={14} /></button>
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

export interface Column<T> { key: string; header: string; width?: string; sortable?: boolean; render?: (row: T, index: number) => ComponentChildren; sortValue?: (row: T) => string | number }
export interface Virtualization { rowHeight: number; height: number; overscan?: number }
/** Pure windowing maths, exported so a caller (or test) can drive it without a DOM. */
export function windowRange(total: number, v: Virtualization, scrollTop: number) {
  const over = v.overscan ?? 4;
  const first = Math.max(0, Math.floor(scrollTop / v.rowHeight) - over);
  const last = Math.min(total, Math.ceil((scrollTop + v.height) / v.rowHeight) + over);
  return { start: first, end: Math.max(first, last), padTop: first * v.rowHeight, padBottom: Math.max(0, (total - Math.max(first, last)) * v.rowHeight) };
}
/**
 * Data table. Pass `virtual` to window rows (fixed row height). `rows` may be a plain array
 * or an accessor `{ length, at(i) }` so large or paged data never has to be materialised.
 */
export function DataTable<T>(p: {
  columns: Column<T>[]; rows: readonly T[]; rowKey: (row: T, index: number) => string; caption: string;
  virtual?: Virtualization; selectedKey?: string; onSelect?: (row: T) => void; emptyText?: string;
  sort?: { key: string; dir: "asc" | "desc" }; onSortChange?: (s: { key: string; dir: "asc" | "desc" }) => void;
}) {
  const [innerSort, setInnerSort] = useState(p.sort);
  const [top, setTop] = useState(0);
  const sort = p.sort ?? innerSort;
  const rows = useMemo(() => {
    if (!sort || p.onSortChange) return p.rows; // controlled sort: caller sorts (e.g. server-side)
    const col = p.columns.find((c) => c.key === sort.key);
    const val = col?.sortValue ?? ((r: T) => (r as Record<string, unknown>)[sort.key] as string | number);
    const m = sort.dir === "asc" ? 1 : -1;
    return [...p.rows].sort((a, b) => (val(a) < val(b) ? -m : val(a) > val(b) ? m : 0));
  }, [p.rows, p.columns, sort, p.onSortChange]);
  const w = p.virtual ? windowRange(rows.length, p.virtual, top) : { start: 0, end: rows.length, padTop: 0, padBottom: 0 };
  const toggle = (key: string) => {
    const next = { key, dir: sort?.key === key && sort.dir === "asc" ? ("desc" as const) : ("asc" as const) };
    setInnerSort(next); p.onSortChange?.(next);
  };
  const body = rows.slice(w.start, w.end);
  return (
    <div class="nb-dt-scroll" data-testid="dt-scroll" style={p.virtual ? { height: `${p.virtual.height}px` } : undefined}
      onScroll={p.virtual ? (e) => setTop((e.currentTarget as HTMLElement).scrollTop) : undefined}>
      <Table caption={p.caption} aria-rowcount={rows.length + 1}>
        <thead><tr>
          {p.columns.map((c) => (
            <th key={c.key} scope="col" style={c.width ? { width: c.width } : undefined}
              aria-sort={sort?.key === c.key ? (sort.dir === "asc" ? "ascending" : "descending") : c.sortable ? "none" : undefined}>
              {c.sortable ? <button type="button" class="nb-th-btn" onClick={() => toggle(c.key)}>{c.header}</button> : c.header}
            </th>
          ))}
        </tr></thead>
        <tbody>
          {w.padTop > 0 && <tr class="nb-dt-spacer" aria-hidden="true"><td colSpan={p.columns.length} style={{ height: `${w.padTop}px` }} /></tr>}
          {body.map((r, i) => {
            const gi = w.start + i; const k = p.rowKey(r, gi);
            return (
              <tr key={k} aria-rowindex={gi + 2} aria-selected={p.onSelect ? k === p.selectedKey : undefined}
                style={p.virtual ? { height: `${p.virtual.rowHeight}px` } : undefined} onClick={p.onSelect ? () => p.onSelect!(r) : undefined}>
                {p.columns.map((c) => <td key={c.key}>{c.render ? c.render(r, gi) : String((r as Record<string, unknown>)[c.key] ?? "")}</td>)}
              </tr>
            );
          })}
          {w.padBottom > 0 && <tr class="nb-dt-spacer" aria-hidden="true"><td colSpan={p.columns.length} style={{ height: `${w.padBottom}px` }} /></tr>}
          {!rows.length && <tr><td colSpan={p.columns.length}>{p.emptyText ?? "No data"}</td></tr>}
        </tbody>
      </Table>
    </div>
  );
}

/** Chart-agnostic frame: title, actions, loading/error/empty states. The visual goes in children. */
export function Panel(p: { title: string; actions?: ComponentChildren; loading?: boolean; error?: string; empty?: boolean; emptyText?: string; height?: number | string; children?: ComponentChildren }) {
  const state = p.error ? <div class="nb-panel-state nb-bad" role="alert">{p.error}</div>
    : p.loading ? <div class="nb-panel-state" role="status"><Spinner /> Loading...</div>
    : p.empty ? <div class="nb-panel-state">{p.emptyText ?? "No data"}</div> : null;
  return (
    <section class="nb-panel" aria-label={p.title} aria-busy={p.loading ? "true" : undefined}>
      <header class="nb-panel-head"><h3 class="nb-panel-title">{p.title}</h3>{p.actions}</header>
      <div class="nb-panel-body" style={p.height !== undefined ? { height: typeof p.height === "number" ? `${p.height}px` : p.height } : undefined}>{state ?? p.children}</div>
    </section>
  );
}
