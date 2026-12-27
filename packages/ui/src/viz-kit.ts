// @nebula/ui/viz-kit (X28.3): what a visualization type needs from the kit. The primitives of the chart code (frame helpers, maths,
// unit formatting, the chart stylesheet) plus two small helpers for a type that draws with Preact into the shadow root the host created.
// Until the shell's import map lists the `@nebula/ui/viz-kit` entry (lane 2, scripts/build.mjs) the same names are re-exported by
// `@nebula/ui/charts`, which packs import through one file (`src/kit.ts`) so switching is a one line change.
import { h, render, type FunctionComponent, type VNode } from "preact";
export { frameSeries, frameItems, frameStat, frameHeat, shapeOf, frameRows, toEpoch, type FrameLike, type FieldLike, type SeriesLike } from "./charts/frame.js";
export { formatValue, formatNumber, formatTime, formatFull, niceTicks, timeTicks, downsample, nearestIndex, linePath, medianStep, type Pt } from "./charts/math.js";
export { chartsCssText, adoptChartStyles } from "./charts/styles.js";

const adopted = new WeakMap<object, Set<string>>();
/** Adds a stylesheet (text) to the document or shadow root `node` lives in, once per root and key. Tokens only in the CSS. */
export function adoptCss(node: Node | null | undefined, key: string, css: string): void {
  const root = node?.getRootNode?.() as (Document | ShadowRoot) | undefined;
  if (!root) return;
  const seen = adopted.get(root) ?? new Set<string>();
  if (seen.has(key)) return;
  seen.add(key); adopted.set(root, seen);
  const doc = (root as Document).ownerDocument ?? (root as Document);
  const Ctor = (doc.defaultView as (Window & typeof globalThis) | null)?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : undefined);
  if (Ctor && "adoptedStyleSheets" in root && typeof (Ctor.prototype as CSSStyleSheet).replaceSync === "function") {
    try { const s = new Ctor(); s.replaceSync(css); root.adoptedStyleSheets = [...root.adoptedStyleSheets, s]; return; } catch { /* fall through */ }
  }
  const el = doc.createElement("style");
  el.setAttribute("data-nebula-viz", key); el.textContent = css;
  (root === doc ? doc.head : root).prepend(el);
}

export interface PreactMount<P> { update(patch: Partial<P>): void; destroy(): void; el: HTMLElement }
/** Renders `view` (a component, so it may use hooks) with the props into a container in `root`; `update` merges props and renders again; `destroy` unmounts and is idempotent. */
export function mountPreact<P>(root: ShadowRoot, props: P, view: (p: P) => VNode, css: { key: string; text: string }[] = []): PreactMount<P> {
  const el = (root.ownerDocument ?? document).createElement("div");
  el.setAttribute("data-nbv", "");
  root.appendChild(el);
  for (const c of css) adoptCss(el, c.key, c.text);
  let cur = props, dead = false;
  const draw = () => { if (!dead) render(h(view as FunctionComponent<P & object>, cur as P & object), el); };
  draw();
  return {
    el,
    update(patch) { cur = { ...cur, ...patch }; draw(); },
    destroy() { if (dead) return; dead = true; render(null, el); el.remove(); },
  };
}
