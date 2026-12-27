import css from "./styles.css";
import { themeSheet } from "./themesource.js";

/** The complete package stylesheet as text. */
export const cssText: string = css;

const sheets = new WeakMap<object, CSSStyleSheet>();

type Root = Document | ShadowRoot;

// Theme sheets (R32-01), see themesource.ts. The shell hands each root its OWN clone of the theme sheet and keeps the clones in sync; no sheet is published on a global.
// - The shell's private kit instance is bound once, at boot, by the shell (bindThemeSource, not exported from the package entry): shell-owned roots
//   (sign-in, token, confirm and settings views) get clones nobody else holds.
// - Any other kit instance (shared, or bundled by an extension) asks the shell through a hook function that returns a fresh clone per call.
/**
 * Install the kit's stylesheet into a document or shadow root. Uses a constructable
 * stylesheet when supported (one per root: the kit is shared by all extensions, so no sheet is shared between roots), otherwise a <style> element.
 * Idempotent per root. Returns a function that removes it again.
 */
export function adoptStyles(root: Root): () => void {
  if (sheets.has(root)) return () => {};
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const win = doc.defaultView as (Window & typeof globalThis) | null;
  const Ctor = win?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try {
      const sheet = new Ctor(); sheet.replaceSync(cssText);
      const t = themeSheet(Ctor);
      const mine = t ? [sheet, t] : [sheet];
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
