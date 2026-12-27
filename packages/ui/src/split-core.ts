// Framework-free parts of the split pane: the separator behaviour (pointer, touch, keyboard, ARIA) and the per-user layout store.
// The shell uses these directly for its own panes; SplitPane (split.tsx) wraps them for extensions. No theme values live here.

export const clampSize = (n: number, min: number, max: number) => Math.min(Math.max(min, max), Math.max(min, Math.round(n)));

export interface SeparatorOpts {
  /** "vertical" = a vertical bar between a left and a right pane (drag horizontally); "horizontal" = a bar between top and bottom. */
  orientation?: "vertical" | "horizontal";
  /** +1 when the pane being sized lies before the bar (left/top), -1 when it lies after it (right/bottom). */
  edge: 1 | -1;
  /** Current limits and size of the sized pane, in px. size 0 means collapsed. */
  get(): { size: number; min: number; max: number };
  /** Called with the new size (already clamped). `final` is false while a drag is in progress. */
  set(size: number, final: boolean): void;
  /** Enter on the bar and the toggle: collapse or expand the sized pane. */
  toggle?(): void;
  /** Double click: back to the default size. */
  reset?(): void;
  step?: number;
}

/** Make `el` a WAI-ARIA window splitter. Returns { sync, dispose }; call sync() after the size changes from outside. */
export function attachSeparator(el: HTMLElement, o: SeparatorOpts): { sync(): void; dispose(): void } {
  const vertical = (o.orientation ?? "vertical") === "vertical";
  const step = o.step ?? 16;
  el.setAttribute("role", "separator");
  el.setAttribute("aria-orientation", vertical ? "vertical" : "horizontal");
  el.tabIndex = 0;
  const sync = () => {
    const s = o.get();
    el.setAttribute("aria-valuemin", "0");
    el.setAttribute("aria-valuemax", String(Math.round(s.max)));
    el.setAttribute("aria-valuenow", String(Math.round(s.size)));
  };
  const to = (size: number, final: boolean) => { const s = o.get(); o.set(size <= 0 ? 0 : clampSize(size, s.min, s.max), final); sync(); };
  let drag: { start: number; size: number; id: number } | null = null;
  const pos = (e: PointerEvent) => (vertical ? e.clientX : e.clientY);
  const down = (e: PointerEvent) => {
    if (e.button > 0 || o.get().size <= 0) return; // a collapsed pane is opened with the toggle or Enter, not dragged
    drag = { start: pos(e), size: o.get().size, id: e.pointerId };
    try { el.setPointerCapture?.(e.pointerId); } catch { /* not supported */ }
    el.setAttribute("data-dragging", "true");
    e.preventDefault();
  };
  const move = (e: PointerEvent) => { if (drag && e.pointerId === drag.id) to(drag.size + o.edge * (pos(e) - drag.start), false); };
  const up = (e: PointerEvent) => {
    if (!drag || e.pointerId !== drag.id) return;
    const d = drag; drag = null;
    el.removeAttribute("data-dragging");
    try { el.releasePointerCapture?.(d.id); } catch { /* ignore */ }
    to(d.size + o.edge * (pos(e) - d.start), true);
  };
  const key = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    const s = o.get();
    const inc = vertical ? "ArrowRight" : "ArrowDown", dec = vertical ? "ArrowLeft" : "ArrowUp";
    const k = e.key;
    const amount = step * (e.shiftKey ? 4 : 1);
    if (k === inc || k === dec) { if (s.size > 0) to(s.size + o.edge * (k === inc ? 1 : -1) * amount, true); }
    else if (k === "Home") to(s.min, true);
    else if (k === "End") to(s.max, true);
    else if (k === "Enter" && o.toggle) o.toggle();
    else return;
    e.preventDefault();
  };
  const dbl = () => o.reset?.();
  el.addEventListener("pointerdown", down); el.addEventListener("pointermove", move); el.addEventListener("pointerup", up); el.addEventListener("pointercancel", up);
  el.addEventListener("keydown", key); el.addEventListener("dblclick", dbl);
  sync();
  return { sync, dispose() { el.removeEventListener("pointerdown", down); el.removeEventListener("pointermove", move); el.removeEventListener("pointerup", up); el.removeEventListener("pointercancel", up); el.removeEventListener("keydown", key); el.removeEventListener("dblclick", dbl); } };
}

// ---- per-user layout store ----
// Layout is a per-user, per-browser preference, kept in localStorage under a key scoped to workspace and user (the shell sets
// <html data-nebula-scope="tenant:user">), so one person's layout never shows up for another. Failure to read or write is silent.
const scope = () => { try { return document.documentElement.dataset.nebulaScope || "anon"; } catch { return "anon"; } };
const lkey = (id: string) => `nebula.layout.${scope()}.${id}`;
/** Field validators for loadLayout: each returns the clean value or undefined (field dropped, caller's default applies). */
export const field = {
  int: (min: number, max: number) => (v: unknown) => (typeof v === "number" && Number.isFinite(v) && Number.isInteger(v) && v >= min && v <= max ? v : undefined),
  bool: (v: unknown) => (typeof v === "boolean" ? v : undefined),
  oneOf: <T extends string>(...ok: T[]) => (v: unknown) => (typeof v === "string" && (ok as string[]).includes(v) ? (v as T) : undefined),
};
Object.freeze(field); // shared by every extension (X23): not writable
type Spec = Record<string, (v: unknown) => unknown>;
/** Read a stored layout, field by field: unknown keys are dropped, a field of the wrong type or range is dropped alone and the rest is kept. Never throws. */
export function loadLayout<S extends Spec>(id: string, spec: S): { [K in keyof S]?: Exclude<ReturnType<S[K]>, undefined> } {
  const out: Record<string, unknown> = {};
  try {
    const raw = localStorage.getItem(lkey(id));
    const j = raw ? JSON.parse(raw) : null;
    if (j && typeof j === "object" && !Array.isArray(j)) for (const k of Object.keys(spec)) { const v = Object.prototype.hasOwnProperty.call(j, k) ? spec[k](j[k]) : undefined; if (v !== undefined) out[k] = v; }
  } catch { /* unreadable or blocked: defaults */ }
  return out as never;
}
export function saveLayout(id: string, value: unknown | null): void {
  try { if (value === null) localStorage.removeItem(lkey(id)); else localStorage.setItem(lkey(id), JSON.stringify(value)); } catch { /* storage blocked */ }
}
