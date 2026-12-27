// One-click page capture (X26, ctx.page.capture). The shell renders the visible page itself, in the page, with no permission prompt:
// it clones the DOM (the shell, every open shadow root, and the closed roots the shell created: only the shell holds those, an
// extension never gets a reference), inlines the computed styles into the clone and draws it as an SVG foreignObject image onto a
// canvas. Nothing leaves the page and no network request is made.
//   - Blanked: elements marked data-nebula-redact (box kept, content gone), password and secret-looking inputs (value masked).
//   - Left out: anything marked data-nebula-capture-ignore (the shell's own dialogs, so the feedback form never shows itself), scripts,
//     styles, frames, video, audio; images are inlined only when same-origin pixels can be read.
//   - Known limits (docs/FEEDBACK.md): pseudo-elements (::before, ::after) and web fonts are inlined from same-origin files only, sticky elements are drawn at
//     their natural place, very large pages are cut to 3000 elements.
// If rendering is not possible (a browser that taints the canvas), it falls back to getDisplayMedia({ preferCurrentTab }), which asks.
import type { PageCapture } from "../packages/sdk/src/index";

const SKIP = new Set(["SCRIPT", "STYLE", "LINK", "META", "NOSCRIPT", "TEMPLATE", "IFRAME", "OBJECT", "EMBED", "VIDEO", "AUDIO", "SOURCE", "TRACK", "HEAD", "TITLE", "BASE", "DIALOG"]);
const SECRET_NAME = /pass|secret|token|credential|api.?key|private|bearer|otp|one.?time|cvv|card.?n/i;
const MAX_ELEMENTS = 3000;
const BLANK = "#8a8f98";
const INHERITED = new Set(["color", "font-family", "font-size", "font-style", "font-weight", "line-height", "letter-spacing", "text-align", "text-transform", "white-space", "word-break", "overflow-wrap", "visibility", "list-style-type", "cursor", "fill", "stroke", "text-indent", "font-variant-numeric", "tab-size"]);
const PROPS = [...INHERITED, "display", "position", "top", "right", "bottom", "left", "width", "height", "min-width", "min-height", "max-width", "max-height", "margin-top", "margin-right", "margin-bottom", "margin-left",
  "padding-top", "padding-right", "padding-bottom", "padding-left", "border-top-width", "border-right-width", "border-bottom-width", "border-left-width", "border-top-style", "border-right-style", "border-bottom-style", "border-left-style",
  "border-top-color", "border-right-color", "border-bottom-color", "border-left-color", "border-top-left-radius", "border-top-right-radius", "border-bottom-right-radius", "border-bottom-left-radius", "box-sizing",
  "flex-direction", "flex-wrap", "flex-grow", "flex-shrink", "flex-basis", "align-items", "align-self", "align-content", "justify-content", "justify-items", "justify-self", "order", "gap", "row-gap", "column-gap",
  "grid-template-columns", "grid-template-rows", "grid-column-start", "grid-column-end", "grid-row-start", "grid-row-end", "grid-auto-flow", "overflow-x", "overflow-y", "background-color", "background-image", "background-size", "background-position", "background-repeat",
  "opacity", "transform", "z-index", "box-shadow", "text-decoration-line", "text-overflow", "vertical-align", "object-fit", "float", "clear", "table-layout", "border-collapse", "outline-style", "outline-width", "outline-color", "outline-offset", "-webkit-line-clamp", "-webkit-box-orient"];

export interface Capturer {
  /** The closed shadow root the shell created for a host element (the shell is the only holder). */
  rootOf(host: Element): ShadowRoot | null | undefined;
}
interface St { n: number; blanked: number; vw: number; vh: number; sx: number; sy: number; cap: Capturer }

const xmlSafe = (s: string) => s.replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\uFFFE\uFFFF]/g, "");

function styleOf(el: Element, parent: CSSStyleDeclaration | null, extra = ""): string {
  const cs = getComputedStyle(el);
  let css = "";
  for (const p of PROPS) {
    const v = cs.getPropertyValue(p);
    if (!v) continue;
    // X25.17: font properties are always written: buttons, inputs, kbd and code get their own user agent font and do not inherit it
    if (parent && INHERITED.has(p) && !p.startsWith("font") && !p.startsWith("line-h") && parent.getPropertyValue(p) === v) continue;
    css += p + ":" + (p === "background-image" ? v.replace(/url\([^)]*\)/g, "none") : v) + ";";
  }
  return css + extra;
}

const isSecretInput = (el: Element) => {
  if (!(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement)) return false;
  const t = (el as HTMLInputElement).type;
  const ac = el.getAttribute("autocomplete") ?? "";
  return t === "password" || el.hasAttribute("data-nebula-secret") || /^(cc-|one-time-code|new-password|current-password)/.test(ac) || SECRET_NAME.test(el.name + " " + el.id + " " + (el.getAttribute("aria-label") ?? ""));
};

function walk(node: Node, st: St, parentCs: CSSStyleDeclaration | null): Node | null {
  if (node.nodeType === Node.TEXT_NODE) return document.createTextNode(xmlSafe(node.textContent ?? ""));
  if (node.nodeType !== Node.ELEMENT_NODE) return null;
  const el = node as Element;
  if (SKIP.has(el.tagName) || el.hasAttribute("data-nebula-capture-ignore") || st.n >= MAX_ELEMENTS) return null;
  const r = el.getBoundingClientRect();
  const cs = getComputedStyle(el);
  if (cs.display === "none") return null;
  if (r.width > 0 && r.height > 0 && (r.bottom < 0 || r.top > st.vh || r.right < 0 || r.left > st.vw) && cs.position !== "fixed") return null;
  st.n++;
  const tag = el.tagName.toLowerCase();
  const fixed = cs.position === "fixed";
  const pos = fixed ? `position:fixed;left:${r.left + st.sx}px;top:${r.top + st.sy}px;right:auto;bottom:auto;width:${r.width}px;height:${r.height}px;margin:0;` : "";

  if (el.matches("[data-nebula-redact]") || el.closest("[data-nebula-redact]")) {
    st.blanked++;
    const d = document.createElement("div");
    d.setAttribute("style", styleOf(el, parentCs, `${pos}display:${cs.display === "inline" ? "inline-block" : cs.display};width:${r.width}px;height:${r.height}px;background:${BLANK};background-image:none;color:transparent;border-color:${BLANK};overflow:hidden;box-shadow:none;`));
    d.setAttribute("aria-hidden", "true");
    return d;
  }
  if (el instanceof SVGElement && tag !== "svg") return null; // reached only through its <svg>
  if (tag === "svg") {
    const s = el.cloneNode(true) as SVGElement;
    s.setAttribute("style", styleOf(el, parentCs, `${pos}width:${r.width}px;height:${r.height}px;`));
    s.querySelectorAll("script,foreignObject,image,use").forEach((x) => x.remove());
    return s;
  }
  let out: Element;
  if (tag === "canvas") {
    out = document.createElement("img");
    try { out.setAttribute("src", (el as HTMLCanvasElement).toDataURL("image/png")); } catch { /* tainted canvas: stays empty */ }
  } else if (tag === "img") {
    out = document.createElement("img");
    const im = el as HTMLImageElement;
    try {
      if (im.complete && im.naturalWidth > 0) {
        const c = document.createElement("canvas");
        const k = Math.min(1, 1024 / Math.max(im.naturalWidth, im.naturalHeight));
        c.width = Math.max(1, Math.round(im.naturalWidth * k)); c.height = Math.max(1, Math.round(im.naturalHeight * k));
        c.getContext("2d")!.drawImage(im, 0, 0, c.width, c.height);
        out.setAttribute("src", c.toDataURL("image/png"));
      }
    } catch { /* cross-origin pixels cannot be read: the box stays, the picture does not */ }
    out.setAttribute("alt", "");
  } else if (tag === "input" || tag === "textarea" || tag === "select") {
    out = document.createElement(tag);
    const inp = el as HTMLInputElement;
    if (tag === "input") {
      const type = inp.type;
      out.setAttribute("type", ["checkbox", "radio", "range", "color"].includes(type) ? type : type === "password" ? "password" : "text");
      if (isSecretInput(el)) { st.blanked++; if (inp.value) out.setAttribute("value", "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022"); }
      else if (type === "checkbox" || type === "radio") { if (inp.checked) out.setAttribute("checked", "checked"); }
      else out.setAttribute("value", xmlSafe(inp.value));
      out.setAttribute("placeholder", xmlSafe(inp.placeholder ?? ""));
    } else if (tag === "textarea") {
      if (isSecretInput(el)) { st.blanked++; out.textContent = inp.value ? "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022" : ""; } else out.textContent = xmlSafe(inp.value);
    } else {
      const sel = el as HTMLSelectElement;
      const o = document.createElement("option"); o.textContent = xmlSafe(sel.selectedOptions[0]?.text ?? ""); o.setAttribute("selected", "selected"); out.append(o);
    }
  } else {
    out = document.createElement(tag === "slot" ? "span" : tag);
    for (const a of ["role", "aria-label", "aria-hidden", "colspan", "rowspan"]) { const v = el.getAttribute(a); if (v != null) out.setAttribute(a, xmlSafe(v)); }
    if (tag === "slot") out.setAttribute("style", "display:contents");
    const sr = st.cap.rootOf(el) ?? (el as HTMLElement).shadowRoot;
    const sl = (el as HTMLElement).scrollLeft, sT = (el as HTMLElement).scrollTop;
    let into: Element = out;
    if (sl || sT) { const w = document.createElement("div"); w.setAttribute("style", `position:relative;transform:translate(${-sl}px,${-sT}px);`); out.append(w); into = w; }
    const kids: Node[] = tag === "slot" ? ((el as HTMLSlotElement).assignedNodes({ flatten: true }).length ? (el as HTMLSlotElement).assignedNodes({ flatten: true }) : [...el.childNodes])
      : sr ? [...sr.childNodes] : [...el.childNodes];
    for (const k of kids) { const c = walk(k, st, cs); if (c) into.append(c); }
    if (tag !== "slot") out.setAttribute("style", styleOf(el, parentCs, pos + (sl || sT ? "overflow:hidden;" : "")));
    return out;
  }
  out.setAttribute("style", styleOf(el, parentCs, pos));
  return out;
}

// X25.17: an SVG drawn as an image cannot use the page's web fonts, so text fell back to a wider system font and labels were cut
// or overlapped. The page's @font-face rules (same-origin files only) are inlined as data URLs into the SVG.
const fontCache = new Map<string, Promise<string>>();
/** R39-02: only the shell's own and installed extensions' static files are fetched for font inlining, never an arbitrary same-origin URL named by a stylesheet. */
export function fontUrlAllowed(abs: URL, origin = location.origin, base = ""): boolean {
  return abs.origin === origin && (abs.pathname.startsWith(base + "/_shell/") || abs.pathname.startsWith(base + "/ext/")) && !abs.pathname.includes("..");
}
/** XML-escape a value pasted into the SVG style (exported for tests). */
export const xmlEsc = (v: string): string => v.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const fontBase = (): string => String((window as unknown as { __NEBULA__?: { base?: string } }).__NEBULA__?.base ?? "").replace(/\/$/, "");
function fontData(url: string): Promise<string> {
  let p = fontCache.get(url);
  if (!p) {
    p = (async () => {
      const r = await fetch(url, { credentials: "same-origin" });
      if (!r.ok) return "";
      const ct = r.headers.get("content-type") || "";
      if (ct && !/^(font\/|application\/(font|x-font|vnd\.ms-fontobject|octet-stream))/i.test(ct)) return "";
      const b = new Uint8Array(await r.arrayBuffer());
      if (b.length > 600_000) return "";
      let bin = ""; for (let i = 0; i < b.length; i += 0x8000) bin += String.fromCharCode(...b.subarray(i, i + 0x8000));
      return `data:${r.headers.get("content-type") || "font/woff2"};base64,${btoa(bin)}`;
    })().catch(() => "");
    fontCache.set(url, p);
  }
  return p;
}
/** @font-face rules of the page with their same-origin files inlined (exported for tests). */
export async function inlineFontFaces(): Promise<string> {
  let out = "";
  for (const sheet of Array.from(document.styleSheets)) {
    let rules: CSSRuleList;
    try { rules = sheet.cssRules; } catch { continue; }
    const base = sheet.href || document.baseURI;
    for (const rule of Array.from(rules)) {
      if (!(rule instanceof CSSFontFaceRule)) continue;
      const st = rule.style;
      const src = st.getPropertyValue("src");
      const m = /url\(["']?([^"')]+)["']?\)/.exec(src);
      if (!m) continue;
      let abs: URL;
      try { abs = new URL(m[1], base); } catch { continue; }
      if (!fontUrlAllowed(abs, location.origin, fontBase())) continue;
      const data = await fontData(abs.href);
      if (!data) continue;
      const fmt = /format\(([^)]+)\)/.exec(src)?.[1] ?? '"woff2"';
      out += `@font-face{font-family:${xmlEsc(st.getPropertyValue("font-family"))};font-style:${xmlEsc(st.getPropertyValue("font-style") || "normal")};font-weight:${xmlEsc(st.getPropertyValue("font-weight") || "400")};unicode-range:${xmlEsc(st.getPropertyValue("unicode-range") || "U+0-10FFFF")};src:url(${xmlEsc(data)}) format(${xmlEsc(fmt.replace("woff2-variations", "woff2"))});}`;
    }
  }
  return out;
}

/** The page as an SVG document string (exported for tests). */
export function pageToSvg(cap: Capturer, fontCss = ""): { svg: string; width: number; height: number; blanked: number } {
  const vw = document.documentElement.clientWidth || window.innerWidth, vh = window.innerHeight;
  const st: St = { n: 0, blanked: 0, vw, vh, sx: window.scrollX, sy: window.scrollY, cap };
  const rootCs = getComputedStyle(document.documentElement);
  const bodyCs = getComputedStyle(document.body);
  const bg = [bodyCs.backgroundColor, rootCs.backgroundColor].find((c) => c && c !== "rgba(0, 0, 0, 0)" && c !== "transparent") ?? "#ffffff";
  const wrap = document.createElement("div");
  wrap.setAttribute("style", `position:relative;width:${vw}px;height:${vh}px;overflow:hidden;background:${bg};color:${rootCs.color};font-family:${rootCs.fontFamily};font-size:${rootCs.fontSize};`);
  const holder = document.createElement("div");
  holder.setAttribute("style", `position:absolute;left:${-st.sx}px;top:${-st.sy}px;width:${document.documentElement.scrollWidth}px;`);
  const b = walk(document.body, st, rootCs);
  if (b) holder.append(b);
  wrap.append(holder);
  wrap.setAttribute("xmlns", "http://www.w3.org/1999/xhtml");
  const body = new XMLSerializer().serializeToString(wrap);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${vw}" height="${vh}" viewBox="0 0 ${vw} ${vh}"><foreignObject x="0" y="0" width="${vw}" height="${vh}">${fontCss ? `<style xmlns="http://www.w3.org/1999/xhtml">${fontCss}</style>` : ""}${body}</foreignObject></svg>`;
  return { svg, width: vw, height: vh, blanked: st.blanked };
}

async function viaDom(cap: Capturer, signal?: AbortSignal): Promise<PageCapture> {
  const { svg, width, height, blanked } = pageToSvg(cap, await inlineFontFaces());
  const img = new Image();
  const loaded = new Promise<void>((res, rej) => { img.onload = () => res(); img.onerror = () => rej(new Error("the browser could not draw the page")); });
  img.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg);
  await loaded;
  if (signal?.aborted) throw new DOMException("aborted", "AbortError");
  const c = document.createElement("canvas");
  c.width = width; c.height = height;
  c.getContext("2d")!.drawImage(img, 0, 0, width, height);
  return { dataUrl: c.toDataURL("image/png"), width, height, method: "dom", blanked }; // throws SecurityError when the canvas is tainted
}

async function viaDisplayMedia(signal?: AbortSignal): Promise<PageCapture> {
  const md = navigator.mediaDevices as MediaDevices & { getDisplayMedia?: (o: unknown) => Promise<MediaStream> };
  if (!md?.getDisplayMedia) throw new Error("this browser cannot capture the page");
  const stream = await md.getDisplayMedia({ video: true, audio: false, preferCurrentTab: true, selfBrowserSurface: "include" });
  try {
    const v = document.createElement("video");
    v.muted = true; v.srcObject = stream;
    await v.play();
    if (signal?.aborted) throw new DOMException("aborted", "AbortError");
    const c = document.createElement("canvas");
    c.width = v.videoWidth; c.height = v.videoHeight;
    c.getContext("2d")!.drawImage(v, 0, 0);
    return { dataUrl: c.toDataURL("image/png"), width: c.width, height: c.height, method: "display-media", blanked: 0 };
  } finally { stream.getTracks().forEach((t) => t.stop()); }
}

/** Render the page; if that is impossible, ask the browser for the current tab. */
export async function capturePage(cap: Capturer, signal?: AbortSignal): Promise<PageCapture> {
  try { return await viaDom(cap, signal); }
  catch (e) {
    if ((e as Error)?.name === "AbortError") throw e;
    try { return await viaDisplayMedia(signal); }
    catch (e2) { throw new Error(`Could not capture the page (${String((e as Error)?.message ?? e)}; ${String((e2 as Error)?.message ?? e2)}). You can paste an image instead.`); }
  }
}
