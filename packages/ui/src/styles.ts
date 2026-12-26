import css from "./styles.css";

/** The complete package stylesheet as text. */
export const cssText: string = css;

const sheets = new WeakMap<object, CSSStyleSheet>();
let shared: CSSStyleSheet | undefined;

type Root = Document | ShadowRoot;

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
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
      sheets.set(root, sheet);
      return () => { root.adoptedStyleSheets = root.adoptedStyleSheets.filter((s) => s !== sheet); sheets.delete(root); };
    } catch { /* fall through to <style> */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-ui", "");
  el.textContent = cssText;
  (root === doc ? doc.head : root).prepend(el);
  sheets.set(root, el as unknown as CSSStyleSheet);
  return () => { el.remove(); sheets.delete(root); };
}
