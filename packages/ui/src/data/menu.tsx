import { useEffect, useId, useRef, useState } from "preact/hooks";
import { Icon } from "../components.js";
import { cx } from "../primitives.js";
import { useDataStyles } from "./styles.js";

export interface MenuItem { id: string; label: string; icon?: string; /** shown in the danger colour; keep these last and behind a confirm */ danger?: boolean; disabled?: boolean; /** a choice that is the current one (X25.24): drawn with a check, announced as checked, and shown with `hint` ("current"); it stays selectable */ checked?: boolean; hint?: string; onSelect: () => void; testId?: string }
export type MenuEntry = MenuItem | "separator";

/**
 * A quiet "..." button that opens a small menu of row actions. The menu is positioned from the button (fixed), so a table frame that scrolls does not clip it.
 * Keyboard: Enter, Space or ArrowDown open it on the first item; arrows, Home and End move; Enter selects; Escape closes and returns focus to the button; Tab closes.
 */
export function RowMenu(p: { label: string; items: MenuEntry[]; testId?: string; class?: string; /** a words button (outlined, with a chevron) instead of the quiet "..." icon: for one grouped action such as "Import" */ text?: string }) {
  const ref = useDataStyles<HTMLSpanElement>();
  const uid = useId();
  const btn = useRef<HTMLButtonElement>(null), list = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState<{ top: number; left: number } | null>(null);
  const open = at !== null;
  const close = (refocus = true) => { setAt(null); if (refocus) btn.current?.focus(); };
  const show = () => {
    const r = btn.current!.getBoundingClientRect();
    const w = 188; // the menu's min width; keeps it inside the viewport when the button is near the right edge
    const vw = typeof window !== "undefined" && window.innerWidth > 0 ? window.innerWidth : r.right + w;
    setAt({ top: r.bottom + 6, left: Math.max(8, Math.min(r.right - w, vw - w - 8)) });
  };
  const items = () => Array.from(list.current?.querySelectorAll<HTMLButtonElement>('[role^="menuitem"]:not(:disabled)') ?? []);
  useEffect(() => { if (open) items()[0]?.focus(); }, [open]);
  useEffect(() => {
    if (!open) return;
    const away = (e: Event) => { if (ref.current && !e.composedPath().includes(ref.current)) setAt(null); };
    const gone = () => setAt(null);
    // A scroll that moves the button away closes the menu; one that leaves it in place (focus scrolling the page a little) does not.
    const moved = () => { const r = btn.current?.getBoundingClientRect(); if (!r || Math.abs(r.bottom + 6 - at!.top) > 2) setAt(null); };
    document.addEventListener("pointerdown", away, true);
    window.addEventListener("resize", gone); window.addEventListener("scroll", moved, true);
    return () => { document.removeEventListener("pointerdown", away, true); window.removeEventListener("resize", gone); window.removeEventListener("scroll", moved, true); };
  }, [open]);
  const onKey = (e: KeyboardEvent) => {
    const els = items(), i = els.indexOf((e.target as HTMLElement) as HTMLButtonElement);
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); }
    else if (e.key === "Tab") close(false);
    else if (e.key === "ArrowDown") { e.preventDefault(); els[(i + 1) % els.length]?.focus(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); els[(i - 1 + els.length) % els.length]?.focus(); }
    else if (e.key === "Home") { e.preventDefault(); els[0]?.focus(); }
    else if (e.key === "End") { e.preventDefault(); els.at(-1)?.focus(); }
  };
  return (
    <span ref={ref} class={cx("nbd-menu-wrap", p.class)}>
      <button ref={btn} type="button" class={cx("nbd-menu-btn", p.text && "nbd-menu-btn-text")} aria-label={p.label} aria-haspopup="menu" aria-expanded={open} aria-controls={open ? uid : undefined} data-testid={p.testId}
        onClick={() => (open ? close(false) : show())} onKeyDown={(e) => { if (e.key === "ArrowDown" && !open) { e.preventDefault(); show(); } }}>
        {p.text ? <>{p.text}<Icon name="chevron-down" size={14} /></> : <Icon name="more" size={16} />}
      </button>
      {open && (
        <div ref={list} id={uid} class="nb-menu nbd-menu" role="menu" aria-label={p.label} style={{ top: `${at!.top}px`, left: `${at!.left}px` }} onKeyDown={onKey as never}>
          {p.items.map((it, i) => it === "separator"
            ? <div key={"s" + i} class="nb-menu-sep" role="separator" />
            : <button key={it.id} type="button" role={it.checked !== undefined ? "menuitemradio" : "menuitem"} aria-checked={it.checked !== undefined ? it.checked : undefined} class={cx("nb-menu-item", it.danger && "nbd-menu-danger", it.checked && "nbd-menu-current")} disabled={it.disabled} data-testid={it.testId}
                onClick={() => { close(false); it.onSelect(); }}>{it.checked !== undefined ? <span class="nbd-menu-check" aria-hidden="true">{it.checked && <Icon name="check" size={14} />}</span> : it.icon && <Icon name={it.icon} size={14} />}{it.label}{it.hint && <span class="nbd-menu-hint">{it.hint}</span>}</button>)}
        </div>
      )}
    </span>
  );
}

/** A 7 px status dot with its words (never the dot alone). Tones: success, danger, warning, neutral. */
export function StatusDot(p: { tone?: "success" | "danger" | "warning" | "neutral"; children?: import("preact").ComponentChildren; class?: string; testId?: string }) {
  const ref = useDataStyles<HTMLSpanElement>();
  return <span ref={ref} class={cx("nbd-sdot", p.class)} data-tone={p.tone ?? "neutral"} data-testid={p.testId}><i aria-hidden="true" />{p.children}</span>;
}
