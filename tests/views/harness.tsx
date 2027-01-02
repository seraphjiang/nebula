import { Window } from "happy-dom";
import { render, type ComponentChildren } from "preact";
import { act } from "preact/test-utils";
import { adoptStyles, Root } from "@nebula/ui";
import { ApiError, type Api, type ReqOpts } from "../../shell/views/api";

export const win = new Window({ url: "http://localhost/" });
const g = globalThis as Record<string, unknown>;
for (const k of ["document", "Node", "Element", "HTMLElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame", "location", "history", "sessionStorage"]) {
  try { g[k] = (win as unknown as Record<string, unknown>)[k]; } catch { /* read-only global */ }
}
g.window = win;
export const doc = win.document as unknown as Document;
// happy-dom's ShadowRoot.activeElement throws while nothing in the document has focus; real browsers do not.
const anchor = doc.createElement("button");
doc.body.appendChild(anchor);
anchor.focus();

export interface Mounted { host: HTMLElement; shadow: ShadowRoot; q: <T extends Element = HTMLElement>(sel: string) => T; qa: (sel: string) => HTMLElement[]; text: () => string; unmount: () => void }
export async function mountShadow(vnode: ComponentChildren): Promise<Mounted> {
  const host = doc.createElement("div"); doc.body.appendChild(host);
  const shadow = host.attachShadow({ mode: "open" });
  const release = adoptStyles(shadow);
  const m = doc.createElement("div"); shadow.appendChild(m);
  await act(() => { render(<Root>{vnode}</Root>, m); });
  await settle();
  return {
    host, shadow, q: (s) => shadow.querySelector(s) as never, qa: (s) => Array.from(shadow.querySelectorAll(s)) as HTMLElement[],
    text: () => shadow.textContent ?? "", unmount: () => { render(null, m); release(); host.remove(); },
  };
}
/** Let pending promises and effects run. */
export const settle = async () => { for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); }); };
export const fire = (el: Element, type: string, init: Record<string, unknown> = {}) =>
  act(() => { el.dispatchEvent(new (type.startsWith("key") ? win.KeyboardEvent : win.Event)(type, { bubbles: true, cancelable: true, ...init }) as never); });
export const click = async (el: Element) => { (el as HTMLElement).focus?.(); await fire(el, "click"); await settle(); };
export const type = async (el: Element, v: string) => { await act(() => { (el as HTMLInputElement).value = v; el.dispatchEvent(new win.Event("input", { bubbles: true }) as never); }); };
export const submit = async (el: Element) => { await fire(el, "submit"); await settle(); };
export const byText = (m: Mounted, sel: string, t: string | RegExp) => m.qa(sel).find((e) => (typeof t === "string" ? e.textContent === t : t.test(e.textContent ?? "")));
/** The input a <label> points at, the way assistive tech finds it. */
export const field = (m: Mounted, label: string) => {
  const l = m.qa("label").find((x) => x.textContent === label);
  if (l) return m.shadow.getElementById(l.getAttribute("for")!) as HTMLInputElement;
  // a control may carry its name as aria-label instead of a visible label (toolbar search fields)
  const a = m.qa("input,select,textarea").find((x) => x.getAttribute("aria-label") === label);
  if (!a) throw new Error("no label " + label);
  return a as HTMLInputElement;
};

export type Handler = (o: ReqOpts & { method: string; path: string }) => unknown;
export interface FakeApi extends Api { calls: { method: string; path: string; body?: unknown; query?: ReqOpts["query"] }[] }
/** In-memory Api. A handler may return a value or throw an ApiError. Routes are matched by "METHOD /path". */
export function fakeApi(routes: Record<string, Handler | unknown>): FakeApi {
  const calls: FakeApi["calls"] = [];
  const request = async (method: string, path: string, o: ReqOpts = {}) => {
    calls.push({ method, path, body: o.body, query: o.query });
    const h = routes[`${method} ${path}`];
    if (h === undefined) throw new ApiError(404, "not_found", `no route ${method} ${path}`);
    return typeof h === "function" ? (h as Handler)({ ...o, method, path }) : h;
  };
  return { calls, request: request as Api["request"], get: ((path: string, query?: ReqOpts["query"]) => request("GET", path, { query })) as Api["get"] };
}
export const forbidden = () => { throw new ApiError(403, "permission_denied", "admin scope required", "Ask an admin."); };
