// The overlay the recorder injects into every page of the recording: a pointer (dot or arrow) that glides to where the mouse moves, a ripple on every
// mouse press, the caption bar and the redaction blur. It lives in a closed shadow root so the page's CSS cannot restyle it, ignores pointer events,
// and keeps its state (caption, pointer position) in sessionStorage so it survives full page navigations. Runs in the page: no imports, plain JS.
export function overlayScript({ theme, redact, showCaptions, vw }) {
  const T = theme;
  const host = document.createElement("div");
  host.setAttribute("data-tutorial-overlay", "");
  host.style.cssText = "all:initial;position:fixed;inset:0;z-index:2147483647;pointer-events:none";
  const root = host.attachShadow({ mode: "closed" });
  const phone = (vw || innerWidth) < 600;
  const fs = T.fontSize === "auto" ? Math.max(18, Math.round((vw || innerWidth) * (phone ? 0.045 : 0.022))) : T.fontSize;
  const pos = T.captionPosition === "top" ? "top" : "bottom";
  const css = `
  :host{all:initial}
  .p{position:fixed;left:0;top:0;width:${T.dotSize}px;height:${T.dotSize}px;margin:${-T.dotSize / 2}px 0 0 ${-T.dotSize / 2}px;opacity:0;transition:transform ${T.glideMs}ms cubic-bezier(.4,0,.2,1),opacity .2s}
  .p.dot{border-radius:50%;background:${T.dotColor}59;border:2px solid ${T.dotColor};box-sizing:border-box}
  .p.arrow{margin:0;width:${T.dotSize}px;height:${T.dotSize}px}
  .p.arrow svg{width:100%;height:100%;filter:drop-shadow(0 1px 2px rgba(0,0,0,.5))}
  .r{position:fixed;left:0;top:0;width:${T.dotSize * 2.4}px;height:${T.dotSize * 2.4}px;margin:${-T.dotSize * 1.2}px 0 0 ${-T.dotSize * 1.2}px;border-radius:50%;border:3px solid ${T.rippleColor};animation:rip .6s ease-out forwards}
  @keyframes rip{from{transform:var(--t) scale(.2);opacity:.9}to{transform:var(--t) scale(1);opacity:0}}
  .c{position:fixed;left:50%;transform:translateX(-50%);${pos}:${T.safeAreaPct}%;max-width:${phone ? 92 : 80}%;box-sizing:border-box;padding:.35em .8em;border-radius:.5em;
     background:${T.captionBackground};color:${T.captionColor};font:600 ${fs}px/1.35 ${T.fontFamily};text-align:center;text-wrap:balance;opacity:0;transition:opacity .2s}
  .c.on{opacity:1}
  @media (prefers-reduced-motion:reduce){.p{transition:opacity .2s}.r{animation:none;opacity:0}}`;
  const style = document.createElement("style");
  style.textContent = css;
  const p = document.createElement("div");
  p.className = "p " + T.cursor;
  if (T.cursor === "arrow") {
    const NS = "http://www.w3.org/2000/svg", svg = document.createElementNS(NS, "svg"), path = document.createElementNS(NS, "path");
    svg.setAttribute("viewBox", "0 0 24 24");
    for (const [k, v] of Object.entries({ d: "M3 2l7 19 3-8 8-3z", fill: T.dotColor, stroke: "#fff", "stroke-width": "1.5", "stroke-linejoin": "round" })) path.setAttribute(k, v);
    svg.append(path);
    p.append(svg);
  }
  const c = document.createElement("div");
  c.className = "c";
  c.setAttribute("role", "presentation");
  root.append(style, p, c);

  const KEY = "__tutorial_state";
  const save = (patch) => { try { const s = { ...JSON.parse(sessionStorage.getItem(KEY) || "{}"), ...patch }; sessionStorage.setItem(KEY, JSON.stringify(s)); } catch {} };
  let moving = false, doneMove = null;
  const place = (x, y, animate) => {
    if (!animate) p.style.transition = "none";
    p.style.transform = `translate(${x}px,${y}px)`;
    p.style.opacity = "1";
    if (!animate) { void p.offsetWidth; p.style.transition = ""; }
  };
  const caption = (text) => { c.textContent = text || ""; c.classList.toggle("on", !!text && showCaptions); save({ caption: text || "" }); };
  p.addEventListener("transitionend", (e) => { if (e.propertyName === "transform") { moving = false; doneMove?.(); } });
  addEventListener("mousemove", (e) => { moving = true; place(e.clientX, e.clientY, true); save({ x: e.clientX, y: e.clientY }); }, true);
  addEventListener("mousedown", (e) => {
    const r = document.createElement("div");
    r.className = "r";
    r.style.setProperty("--t", `translate(${e.clientX}px,${e.clientY}px)`);
    r.style.transform = `translate(${e.clientX}px,${e.clientY}px)`;
    root.append(r);
    setTimeout(() => r.remove(), 700);
  }, true);
  window.__tutorial = {
    caption,
    hide: (on) => { host.style.visibility = on ? "hidden" : "visible"; },
    // resolves when the pointer has arrived (or after the glide time plus a margin when it did not need to move)
    arrived: () => new Promise((res) => { if (!moving) return res(); doneMove = res; setTimeout(res, T.glideMs + 200); }),
  };
  // Restore after a full navigation.
  try { const s = JSON.parse(sessionStorage.getItem(KEY) || "null"); if (s) { if (typeof s.x === "number") place(s.x, s.y, false); if (s.caption) caption(s.caption); } } catch {}
  const mount = () => { if (!host.isConnected && document.documentElement) document.documentElement.append(host); };
  mount();
  document.addEventListener("DOMContentLoaded", mount);
  new MutationObserver(mount).observe(document, { childList: true, subtree: false });

  // Redaction: blur whatever the selectors match, on every page, before it can be painted.
  if (redact?.length) {
    const css2 = redact.map((s) => `${s}{filter:blur(9px)!important;user-select:none!important}`).join("\n");
    try { const sh = new CSSStyleSheet(); sh.replaceSync(css2); document.adoptedStyleSheets = [...document.adoptedStyleSheets, sh]; }
    catch { const st = document.createElement("style"); st.textContent = css2; (document.head || document.documentElement).append(st); }
  }
}
