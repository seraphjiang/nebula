// Shell layout state: navigation mode (expanded, icon rail, hidden) and its width. Persisted per user (see saveLayout), applied to
// the app element as data-nav plus the --nb-nav-cur custom property, and operated by the layout.* commands (automation/builtins.ts),
// by the separator on the nav's edge and by the top bar button. Look (colours, spacing) stays in the theme; this file holds no style values
// except the numeric limits of a resize, which are behaviour.
import { attachSeparator, clampSize, loadLayout, saveLayout } from "../packages/ui/src/split-core";

export type NavMode = "expanded" | "rail" | "hidden";
export const NAV_LIMITS = { min: 180, max: 420, def: 248, rail: 56 };
const MODES: NavMode[] = ["expanded", "rail", "hidden"];

export function createLayout(o: { app: HTMLElement; onChange(mode: NavMode): void }) {
  const saved = loadLayout<{ nav?: string; navW?: number }>("shell");
  let mode: NavMode = MODES.includes(saved?.nav as NavMode) ? (saved!.nav as NavMode) : "expanded";
  let width = clampSize(typeof saved?.navW === "number" ? saved.navW : NAV_LIMITS.def, NAV_LIMITS.min, NAV_LIMITS.max);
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
    if (persist) saveLayout("shell", { nav: mode, navW: width });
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
    /** The shortcut and the top bar button: expanded and rail swap; a hidden nav comes back expanded. */
    toggle: () => setMode(mode === "expanded" ? "rail" : "expanded"),
    setWidth(n: number) { width = clampSize(n, NAV_LIMITS.min, NAV_LIMITS.max); if (mode !== "expanded") mode = "expanded"; apply(); return width; },
    reset() { width = NAV_LIMITS.def; mode = "expanded"; apply(); },
  };
}
export type Layout = ReturnType<typeof createLayout>;
