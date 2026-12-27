// R38-01: the DOM APIs the shell's click-time checks rely on (toplayer.ts, pageguard.ts, automation/confirm.ts, tokens.ts) are captured here ONCE,
// when the shell module graph first evaluates and before any extension is imported (shell/app.ts imports this module first, like the Preact seal),
// and are only ever called through Reflect.apply on the captured function, never through the live prototype. An extension that later replaces
// document.elementsFromPoint, Element.prototype.matches, window.MutationObserver, getComputedStyle, checkVisibility, getBoundingClientRect, a
// Node getter or performance.now therefore changes nothing for the shell; boot.js also locks the replaceable ones so the attempt fails loudly.
// Extensions keep the live (unlocked or locked) APIs for their own use. Limit (docs/ISOLATION.md): capture happens once, with no consent step.
const apply = Reflect.apply, construct = Reflect.construct;
const gd = (o: object, k: string): ((this: unknown) => unknown) => {
  for (let p: object | null = o; p; p = Object.getPrototypeOf(p)) { const d = Object.getOwnPropertyDescriptor(p, k); if (d?.get) return d.get; }
  throw new Error("shell/native: no getter " + k);
};
const fn = <T extends (...a: never[]) => unknown>(o: object, k: string): T | undefined => { const v = (o as Record<string, unknown>)[k]; return typeof v === "function" ? (v as T) : undefined; };

const elementsFromPointF = fn<(x: number, y: number) => Element[]>(Document.prototype, "elementsFromPoint")!;
const docQuerySelectorF = fn<(s: string) => Element | null>(Document.prototype, "querySelector")!;
const docQSAF = fn<(s: string) => NodeListOf<Element>>(Document.prototype, "querySelectorAll")!;
const fragQuerySelectorF = fn<(s: string) => Element | null>(DocumentFragment.prototype, "querySelector")!;
// R39-01: navigator.userActivation (getter) and UserActivation.isActive (getter); absent where the browser has no User Activation API.
const userActG = (() => { try { return gd(Navigator.prototype, "userActivation"); } catch { return undefined; } })();
const isActiveG = (() => { try { return typeof UserActivation === "function" ? gd(UserActivation.prototype, "isActive") : undefined; } catch { return undefined; } })();
const nav = navigator;
const matchesF = fn<(s: string) => boolean>(Element.prototype, "matches")!;
const hasAttributeF = fn<(n: string) => boolean>(Element.prototype, "hasAttribute")!;
const rectF = fn<() => DOMRect>(Element.prototype, "getBoundingClientRect")!;
const checkVisibilityF = fn<(o?: object) => boolean>(Element.prototype, "checkVisibility");
const containsF = fn<(n: Node | null) => boolean>(Node.prototype, "contains")!;
const csF = fn<(e: Element) => CSSStyleDeclaration>(window, "getComputedStyle")!;
const getPropF = fn<(n: string) => string>(CSSStyleDeclaration.prototype, "getPropertyValue")!;
// A test clock (Playwright) or the browser may already have put its own now() on the performance object before this module runs; that function is the
// one captured (it is the page's real clock at this moment). Otherwise the prototype method.
const perfNowF = (fn<() => number>(performance, "now") ?? fn<() => number>(Performance.prototype, "now"))!;
const perf = performance, win = window, doc = document;
const MO = window.MutationObserver;
const moObserveF = fn<(t: Node, o: MutationObserverInit) => void>(MO.prototype, "observe")!;
const moDisconnectF = fn<() => void>(MO.prototype, "disconnect")!;
const isConnectedG = gd(Node.prototype, "isConnected"), parentNodeG = gd(Node.prototype, "parentNode");
const removedG = gd(MutationRecord.prototype, "removedNodes");
const listLenG = gd(NodeList.prototype, "length"), listItemF = fn<(i: number) => Node | null>(NodeList.prototype, "item")!;
const dlgOpenG = gd(HTMLDialogElement.prototype, "open");
const currentTargetG = gd(Event.prototype, "currentTarget"), isTrustedD = Object.getOwnPropertyDescriptor(Event.prototype, "isTrusted")?.get;
const clientXG = gd(MouseEvent.prototype, "clientX"), clientYG = gd(MouseEvent.prototype, "clientY"), detailG = gd(UIEvent.prototype, "detail");
const rectGet = (k: string) => gd(DOMRect.prototype, k);
const rectG = { left: rectGet("left"), top: rectGet("top"), right: rectGet("right"), bottom: rectGet("bottom"), width: rectGet("width"), height: rectGet("height") };
const docElG = gd(Document.prototype, "documentElement"), bodyG = gd(Document.prototype, "body");
const winW = Object.getOwnPropertyDescriptor(window, "innerWidth")?.get, winH = Object.getOwnPropertyDescriptor(window, "innerHeight")?.get;
const num = (v: unknown) => v as number;

export const native = {
  now: (): number => apply(perfNowF, perf, []),
  elementsFromPoint: (x: number, y: number): Element[] => apply(elementsFromPointF, doc, [x, y]),
  /** document.querySelector with the captured method (the :popover-open / dialog:modal probe). */
  probe: (sel: string): Element | null => apply(docQuerySelectorF, doc, [sel]),
  /** document.querySelectorAll as an array, through the captured method and NodeList accessors (R39-01). */
  queryAll(sel: string): Element[] {
    const l = apply(docQSAF, doc, [sel]), n = num(apply(listLenG, l, [])), out: Element[] = [];
    for (let i = 0; i < n; i++) { const x = apply(listItemF as never, l, [i]) as Element | null; if (x) out.push(x); }
    return out;
  },
  /** querySelector on a shadow root with the captured DocumentFragment method (R39-01). */
  rootProbe: (root: ParentNode, sel: string): Element | null => apply(fragQuerySelectorF, root, [sel]),
  /** navigator.userActivation.isActive through the captured getters; false when the browser has none (R39-01). */
  userActive(): boolean { if (!userActG || !isActiveG) return false; const ua = apply(userActG, nav, []); return !!ua && apply(isActiveG, ua, []) === true; },
  matches: (el: Element, sel: string): boolean => apply(matchesF, el, [sel]),
  hasAttribute: (el: Element, n: string): boolean => apply(hasAttributeF, el, [n]),
  contains: (a: Node, b: Node): boolean => apply(containsF, a, [b]),
  isConnected: (n: Node): boolean => apply(isConnectedG, n, []) as boolean,
  parentNode: (n: Node): Node | null => apply(parentNodeG, n, []) as Node | null,
  body: (): HTMLElement => apply(bodyG, doc, []) as HTMLElement,
  documentElement: (): HTMLElement => apply(docElG, doc, []) as HTMLElement,
  dialogOpen: (d: HTMLDialogElement): boolean => apply(dlgOpenG, d, []) as boolean,
  /** The four numbers a visibility check needs, from the captured getBoundingClientRect and DOMRect getters. */
  rect(el: Element) {
    const r = apply(rectF, el, []);
    const g = (k: keyof typeof rectG) => num(apply(rectG[k], r, []));
    return { left: g("left"), top: g("top"), right: g("right"), bottom: g("bottom"), width: g("width"), height: g("height") };
  },
  viewport: () => ({ w: num(winW ? apply(winW, win, []) : 0), h: num(winH ? apply(winH, win, []) : 0) }),
  /** Computed value of a property, through the captured getComputedStyle and getPropertyValue. */
  style: (el: Element, prop: string): string => apply(getPropF, apply(csF, win, [el]), [prop]) as string,
  /** The browser's own visibility test; true when the browser has none (the other checks still run). */
  checkVisibility: (el: Element, o: object): boolean => (checkVisibilityF ? !!apply(checkVisibilityF, el, [o]) : true),
  /** A MutationObserver built from the captured constructor and methods; the callback gets the removed nodes of each batch. */
  observeRemovals(root: Node, onRemoved: (nodes: Node[]) => void): () => void {
    const mo = construct(MO, [(recs: MutationRecord[]) => {
      const out: Node[] = [];
      for (const r of recs) { const l = apply(removedG, r, []); const n = num(apply(listLenG, l, [])); for (let i = 0; i < n; i++) { const x = apply(listItemF, l, [i]); if (x) out.push(x); } }
      onRemoved(out);
    }]) as MutationObserver;
    apply(moObserveF, mo, [root, { childList: true, subtree: true }]);
    return () => apply(moDisconnectF, mo, []);
  },
  /** Event facts: trusted, pointer position (clientX/Y, detail) and the element the listener sits on. */
  trusted: (ev: Event): boolean => (isTrustedD ? !!apply(isTrustedD, ev, []) : ev.isTrusted),
  currentTarget: (ev: Event): Element | null => apply(currentTargetG, ev, []) as Element | null,
  pointer: (ev: Event) => ({ x: num(apply(clientXG, ev, [])), y: num(apply(clientYG, ev, [])), detail: num(apply(detailG, ev, [])) }),
};
