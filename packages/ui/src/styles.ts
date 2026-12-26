import css from "./styles.css";

/** The complete package stylesheet as text. */
export const cssText: string = css;

const sheets = new WeakMap<object, CSSStyleSheet>();
let shared: CSSStyleSheet | undefined;

type Root = Document | ShadowRoot;

// A theme (shell/theme) publishes one constructable sheet under this key; every root that adopts the kit follows it,
// including an extension's own bundled copy of the kit, and a theme swap is one replaceSync() on that sheet.
const THEME_SHEET = Symbol.for("nebula.ui.themeSheet");
const themeSheet = (): CSSStyleSheet | undefined => (globalThis as unknown as Record<symbol, CSSStyleSheet | undefined>)[THEME_SHEET];

/**
 * Install the kit's stylesheet into a document or shadow root. Uses a constructable
 * stylesheet when supported (one shared instance across roots), otherwise a <style> element.
 * Idempotent per root. Returns a function that removes it again.
 */
export function adoptStyles(root: Root): () => void {
  if (sheets.has(root)) return () => {};
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const win = doc.defaultView as (Window & typeof globalThis) | null;
  const Ctor = win?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try {
      if (!shared || !(shared instanceof Ctor)) { shared = new Ctor(); shared.replaceSync(cssText); }
      const sheet = shared;
      const t = themeSheet();
      const mine = t && t instanceof Ctor ? [sheet, t] : [sheet];
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, ...mine];
      sheets.set(root, sheet);
      return () => { root.adoptedStyleSheets = root.adoptedStyleSheets.filter((s) => !mine.includes(s)); sheets.delete(root); };
    } catch { /* fall through to <style> */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-ui", "");
  el.textContent = cssText;
  (root === doc ? doc.head : root).prepend(el);
  sheets.set(root, el as unknown as CSSStyleSheet);
  return () => { el.remove(); sheets.delete(root); };
}
