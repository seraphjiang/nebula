import css from "./viz.css";

/** The host's stylesheet as text. */
export const vizCssText: string = css;

const done = new WeakSet<object>();
// Same rules as the charts entry: the kit is shared by every extension, so no state crosses roots; each root gets its own sheet.
/** Adds the host styles to the document or shadow root VizHost lives in (once per root). */
export function adoptVizStyles(node: Node | null | undefined): void {
  const root = node?.getRootNode?.() as (Document | ShadowRoot) | undefined;
  if (!root || done.has(root)) return;
  done.add(root);
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const Ctor = (doc.defaultView as (Window & typeof globalThis) | null)?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try {
      const sheet = new Ctor(); sheet.replaceSync(vizCssText);
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
      return;
    } catch { /* fall through to <style> */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-viz", "");
  el.textContent = vizCssText;
  (root === doc ? doc.head : root).prepend(el);
}
