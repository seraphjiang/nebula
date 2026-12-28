// Browser side of the density measurement: collects raw facts (text, control and graphic rectangles, font sizes, row heights)
// from the visible viewport, piercing open shadow roots, and hands them to density() in ux-metrics-lib.mjs.
import { density } from "./ux-metrics-lib.mjs";

/** Runs inside the page. Returns plain JSON (no functions). */
function collect(opt) {
  const vw = innerWidth, vh = innerHeight;
  const ink = [], fontSizes = [], lineHeights = [], rowHeights = [];
  let firstRowTop = null, title = null;
  const small = []; // controls under 40 px, named, for the report of the screens that miss the bar
  const targets = []; // the smaller side of every control in view (X25.27: the touch bar of 40 px)
  let chars = 0, controls = 0;
  const R = (r) => ({ x: r.left, y: r.top, w: r.width, h: r.height });
  const inView = (r) => r.width > 0 && r.height > 0 && r.right > 0 && r.bottom > 0 && r.left < vw && r.top < vh;
  const CTRL = "a[href],button,input:not([type=hidden]),select,textarea,summary,[role=button],[role=tab],[role=link],[role=checkbox],[role=switch],[role=menuitem],[role=combobox],[role=option],[role=radio]";
  const mainEl = document.querySelector(opt.main);
  const seen = new Set();
  const walk = (root) => {
    for (const e of root.children) {
      const cs = getComputedStyle(e);
      if (cs.display === "none" || cs.visibility === "hidden" || e.getAttribute("aria-hidden") === "true" && e.tagName !== "svg") { continue; }
      const r = e.getBoundingClientRect();
      const tag = e.tagName.toLowerCase();
      if (tag === "script" || tag === "style" || tag === "link") continue;
      if (inView(r) && +cs.opacity > 0) {
        // X25.73 (P8-04): the page title keeps its width and its text is not cut off (a header action row must not squeeze it)
        if (title === null && e.classList && e.classList.contains("nb-page-title")) title = { clipped: e.scrollWidth > e.clientWidth + 1, width: Math.round(r.width) };
        if (e.matches(CTRL) && !e.closest("[aria-hidden=true]") && !(e.type === "checkbox" && r.width < 2)) {
          // a control inside another counted control (button inside role=button) counts once
          const outer = e.parentElement && e.parentElement.closest(CTRL);
          if (!outer || !seen.has(outer)) {
            controls++; seen.add(e); ink.push(R(r));
            // a checkbox or radio is hit through its label
            const box = e.matches("input[type=checkbox],input[type=radio]") ? (e.closest("label") ?? e) : e, b = box.getBoundingClientRect();
            targets.push(Math.min(b.width, b.height));
            if (b.width < 40 || b.height < 40) small.push({ size: Math.round(Math.min(b.width, b.height)), what: `${e.tagName.toLowerCase()}.${String(e.getAttribute("class") || "").split(" ")[0]}${e.getAttribute("data-testid") ? "[" + e.getAttribute("data-testid") + "]" : ""} ${(e.getAttribute("aria-label") || e.textContent || e.getAttribute("placeholder") || "").replace(/\s+/g, " ").trim().slice(0, 40)}` });
          }
        }
        if (tag === "svg" || tag === "canvas" || tag === "img" || tag === "video") { ink.push(R(r)); continue; }
        if (e.matches("tr,[role=row],[role=listitem]") && (!mainEl || mainEl.contains(e) || mainEl.contains(e.getRootNode().host || e))) { rowHeights.push(r.height); if (firstRowTop === null || r.top < firstRowTop) firstRowTop = r.top; }
        for (const c of e.childNodes) {
          if (c.nodeType !== 3) continue;
          const t = c.textContent.replace(/\s+/g, " ").trim();
          if (!t) continue;
          const rg = document.createRange(); rg.selectNodeContents(c);
          let any = false;
          for (const rr of rg.getClientRects()) if (inView(rr)) { ink.push(R(rr)); any = true; }
          if (any) {
            chars += t.length; fontSizes.push(parseFloat(cs.fontSize));
            const lh = parseFloat(cs.lineHeight); lineHeights.push(Number.isNaN(lh) ? parseFloat(cs.fontSize) * 1.2 : lh);
          }
        }
      }
      if (e.shadowRoot) walk(e.shadowRoot);
      walk(e);
    }
  };
  walk(document.body);
  const rect = (sel) => { const e = document.querySelector(sel); if (!e) return null; const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0 ? R(r) : null; };
  const chrome = opt.chrome.map(rect).filter(Boolean);
  // the agent panel host is always present; count it only when it takes space
  const main = rect(opt.main) ?? { x: 0, y: 0, w: vw, h: vh };
  return { vw, vh, chrome, main, ink, targets, small, chars, controls, fontSizes, lineHeights, rowHeights, firstRowTop, title, docHeight: Math.max(document.documentElement.scrollHeight, mainEl ? Math.round(mainEl.scrollHeight + mainEl.getBoundingClientRect().top) : 0) };
}

/** Measure the page as it is now. Waits for fonts so text rectangles are final. */
export async function measurePage(page, opt = { main: "#nb-main", chrome: [".nb-sidebar", ".nb-topbar", "#nb-agent"] }) {
  await page.evaluate(() => document.fonts?.ready);
  const raw = await page.evaluate(collect, opt);
  const d = density(raw);
  d.pageHeight = raw.docHeight;
  d.minTarget = raw.targets.length ? Math.round(Math.min(...raw.targets)) : null; // px, the smallest control in the first screen
  if (raw.title) { d.titleClipped = raw.title.clipped ? 1 : 0; d.titleWidth = raw.title.width; } // X25.73
  d.smallTargets = raw.small.sort((a, b) => a.size - b.size).slice(0, 8); // the worst controls, for the fix list; not part of any budget
  d.scrollScreens = Math.round((raw.docHeight / raw.vh) * 10) / 10;
  return d;
}
