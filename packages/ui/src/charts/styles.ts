import css from "./charts.css";

/** The charts' stylesheet as text. */
export const chartsCssText: string = css;

const done = new WeakSet<object>();
let shared: CSSStyleSheet | undefined;
/** Adds the chart styles to the document or shadow root a chart lives in (once per root; a <style> element when constructable sheets are missing). */
export function adoptChartStyles(node: Node | null | undefined): void {
  const root = node?.getRootNode?.() as (Document | ShadowRoot) | undefined;
  if (!root || done.has(root)) return;
  done.add(root);
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const Ctor = (doc.defaultView as (Window & typeof globalThis) | null)?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try {
      if (!shared || !(shared instanceof Ctor)) { shared = new Ctor(); shared.replaceSync(chartsCssText); }
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, shared];
      return;
    } catch { /* fall through to <style> */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-charts", "");
  el.textContent = chartsCssText;
  (root === doc ? doc.head : root).prepend(el);
}
