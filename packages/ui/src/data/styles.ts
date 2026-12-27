import { useLayoutEffect, useRef } from "preact/hooks";
import css from "./data.css";

/** The data components' stylesheet as text. */
export const dataCssText: string = css;

const done = new WeakSet<object>();
// Kit modules are shared by every extension (import map), so they keep no cross-root state: each root gets its own sheet and
// one extension cannot restyle another's root through a sheet it adopted.
/** Adds the data styles to the document or shadow root a component lives in (once per root; a <style> element when constructable sheets are missing). */
export function adoptDataStyles(node: Node | null | undefined): void {
  const root = node?.getRootNode?.() as (Document | ShadowRoot) | undefined;
  if (!root || done.has(root)) return;
  done.add(root);
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const Ctor = (doc.defaultView as (Window & typeof globalThis) | null)?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try {
      const sheet = new Ctor(); sheet.replaceSync(dataCssText);
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
      return;
    } catch { /* fall through to <style> */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-data", "");
  el.textContent = dataCssText;
  (root === doc ? doc.head : root).prepend(el);
}

/** Put on the outermost element of a data component: adopts the stylesheet into whatever root the element lives in. */
export function useDataStyles<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  useLayoutEffect(() => { adoptDataStyles(ref.current); }, []);
  return ref;
}
