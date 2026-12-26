import { Window } from "happy-dom";
import { render, type ComponentChildren } from "preact";
import { act } from "preact/test-utils";
import { adoptStyles, Root } from "../src/index.js";

// Preact reads these globals at call time; point them at one happy-dom window.
export const win = new Window({ url: "http://localhost/" });
const g = globalThis as Record<string, unknown>;
for (const k of ["document", "Node", "Element", "HTMLElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame"]) {
  try { g[k] = (win as unknown as Record<string, unknown>)[k]; } catch { /* read-only global */ }
}
g.window = win;
export const doc = win.document as unknown as Document;

export interface Mounted { host: HTMLElement; shadow: ShadowRoot; q: <T extends Element = HTMLElement>(sel: string) => T; qa: (sel: string) => HTMLElement[]; unmount: () => void }
/** Mount into a fresh shadow root with the kit's stylesheet adopted. */
export async function mountShadow(vnode: ComponentChildren, theme?: "light" | "dark"): Promise<Mounted> {
  const host = doc.createElement("div"); doc.body.appendChild(host);
  const shadow = host.attachShadow({ mode: "open" });
  const release = adoptStyles(shadow);
  const mount = doc.createElement("div"); shadow.appendChild(mount);
  await act(() => { render(<Root theme={theme}>{vnode}</Root>, mount); });
  return {
    host, shadow,
    q: (s) => shadow.querySelector(s) as never, qa: (s) => Array.from(shadow.querySelectorAll(s)) as HTMLElement[],
    unmount: () => { render(null, mount); release(); host.remove(); },
  };
}
export const fire = (el: Element, type: string, init: Record<string, unknown> = {}) =>
  act(() => { el.dispatchEvent(new (type.startsWith("key") ? win.KeyboardEvent : win.Event)(type, { bubbles: true, cancelable: true, ...init }) as never); });
export const click = (el: Element) => fire(el, "click");
export const key = (el: Element, k: string, extra: Record<string, unknown> = {}) => fire(el, "keydown", { key: k, ...extra });
export const type = (el: Element, v: string) => act(() => { (el as HTMLInputElement).value = v; el.dispatchEvent(new win.Event("input", { bubbles: true }) as never); });
export { act };
