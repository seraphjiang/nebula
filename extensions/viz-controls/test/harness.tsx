// Test harness for visualization types: a happy-dom window, a real shadow root, fake VizProps. Same shape the host (VizHost) gives a type.
import { Window } from "happy-dom";
import { act } from "preact/test-utils";
import type { Frame, VizEvent, VizInstance, VizProps, VizType } from "@nebula/sdk";

export const win = new Window({ url: "http://localhost/", width: 1024, height: 768 });
const g = globalThis as Record<string, unknown>;
for (const k of ["document", "Node", "Element", "HTMLElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame", "XMLSerializer", "Blob"]) {
  try { g[k] = (win as unknown as Record<string, unknown>)[k]; } catch { /* read-only global */ }
}
g.window = win;
export const doc = win.document as unknown as Document;

export const THEME = { mode: "light", density: "comfortable", series: ["#000"], text: "#000", grid: "#ccc", status: { ok: "#0a0", warn: "#fa0", error: "#f00", info: "#00f" }, reducedMotion: false } as const;
export interface Mounted {
  inst: VizInstance; shadow: ShadowRoot; events: VizEvent[]; props: VizProps;
  q: <T extends Element = HTMLElement>(sel: string) => T; qa: (sel: string) => HTMLElement[]; html: () => string; text: () => string;
}
export function mountType(type: VizType, frames: Frame[], options: unknown = {}, extra: Partial<VizProps> = {}): Mounted {
  const host = doc.createElement("div"); doc.body.appendChild(host);
  const shadow = host.attachShadow({ mode: "open" });
  const events: VizEvent[] = [];
  const props: VizProps = { input: { frames }, options, size: { width: 600, height: 300 }, theme: THEME as never, locale: "en", mode: "view", emit: (e) => { events.push(e); }, ...extra };
  let inst!: VizInstance;
  act(() => { inst = type.mount(shadow, props); });
  const m: Mounted = { inst, shadow, events, props, q: (s) => shadow.querySelector(s) as never, qa: (s) => Array.from(shadow.querySelectorAll(s)) as HTMLElement[], html: () => shadow.innerHTML, text: () => shadow.textContent ?? "" };
  return m;
}
export const fire = (el: Element, type: string, init: Record<string, unknown> = {}) =>
  act(() => { el.dispatchEvent(new (type.startsWith("key") ? win.KeyboardEvent : type.startsWith("pointer") || type === "click" ? win.MouseEvent : win.Event)(type, { bubbles: true, cancelable: true, ...init }) as never); });
export const click = (el: Element) => fire(el, "click");
export const key = (el: Element, k: string, extra: Record<string, unknown> = {}) => fire(el, "keydown", { key: k, ...extra });
export const update = (m: Mounted, patch: Partial<VizProps>) => act(() => { m.inst.update(patch); });
export { act };
