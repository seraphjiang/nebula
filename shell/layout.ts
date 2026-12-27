// Shell layout state: navigation mode (expanded, icon rail, hidden) and its width. Persisted per user (see saveLayout), applied to
// the app element as data-nav plus the --nb-nav-cur custom property, and operated by the layout.* commands (automation/builtins.ts),
// by the separator on the nav's edge and by the top bar button. Look (colours, spacing) stays in the theme; this file holds no style values
// except the numeric limits of a resize, which are behaviour.
import { attachSeparator, clampSize, field, loadLayout, saveLayout } from "../packages/ui/src/split-core";

export type NavMode = "expanded" | "rail" | "hidden";
export const NAV_LIMITS = { min: 180, max: 420, def: 248, rail: 56 };
const MODES: NavMode[] = ["expanded", "rail", "hidden"];

/**
 * Two kinds of page keep their own navigation mode, so a person's choice on one does not undo the other (X24): "default" pages
 * (Home, admin, forms: expanded unless the person changed it) and "focus" pages, data pages whose manifest asks for the rail
 * (`contributes.nav[].navMode: "rail"`): the icon rail unless the person expanded it there. The kind comes from manifest data; this file never names a page.
 */
export type PageKind = "default" | "focus";
export function createLayout(o: { app: HTMLElement; onChange(mode: NavMode): void }) {
  const saved = loadLayout("shell", { nav: field.oneOf<NavMode>(...MODES), navF: field.oneOf<NavMode>(...MODES), navW: field.int(NAV_LIMITS.min, NAV_LIMITS.max) });
  const modes: Record<PageKind, NavMode> = { default: saved.nav ?? "expanded", focus: saved.navF ?? "rail" };
  let kind: PageKind = "default";
  let mode: NavMode = modes.default;
  let width = saved.navW ?? NAV_LIMITS.def;
  const bar = document.createElement("div");
  bar.className = "nb-nav-bar";
  bar.dataset.testid = "nav-resize";
  bar.setAttribute("aria-label", "Resize navigation");
  bar.setAttribute("aria-controls", "nb-nav");
  const sep = attachSeparator(bar, {
    edge: 1,
    get: () => ({ size: mode === "expanded" ? width : 0, min: NAV_LIMITS.min, max: NAV_LIMITS.max }),
    set: (n, final) => { if (n <= 0) setMode("hidden"); else { width = n; apply(final); } },
    toggle: () => setMode(mode === "expanded" ? "hidden" : "expanded"),
    reset: () => { width = NAV_LIMITS.def; apply(true); },
  });
  function apply(persist = true) {
    o.app.dataset.nav = mode;
    const cur = mode === "expanded" ? width : mode === "rail" ? NAV_LIMITS.rail : 0;
    document.documentElement.style.setProperty("--nb-nav-cur", cur + "px"); // on <html>: the agent sidebar (its own shadow root) reads it too
    bar.hidden = mode !== "expanded";
    sep.sync();
    modes[kind] = mode;
    if (persist) saveLayout("shell", { nav: modes.default, ...(modes.focus !== "rail" ? { navF: modes.focus } : {}), navW: width });
    o.onChange(mode);
  }
  function setMode(m: NavMode) { mode = m; apply(); }
  o.app.append(bar);
  apply(false);
  return {
    bar,
    mode: () => mode,
    width: () => width,
    setMode,
    kind: () => kind,
    /** Called when the page changes: switch to the mode remembered for this kind of page (not persisted by itself). */
    setKind(k: PageKind) { if (k === kind) return; kind = k; mode = modes[k]; apply(false); },
    /** The shortcut and the top bar button: expanded and rail swap; a hidden nav comes back expanded. */
    toggle: () => setMode(mode === "expanded" ? "rail" : "expanded"),
    setWidth(n: number) { width = clampSize(n, NAV_LIMITS.min, NAV_LIMITS.max); if (mode !== "expanded") mode = "expanded"; apply(); return width; },
    reset() { width = NAV_LIMITS.def; mode = "expanded"; apply(); },
  };
}
export type Layout = ReturnType<typeof createLayout>;
