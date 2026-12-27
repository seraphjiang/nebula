// @nebula/testkit/viz: conformance checks for one visualization type (ADR 0002 section 12, backlog X28.9).
//   conformViz(typeId, { declaration, impl, fixtures, ... }) mounts the type in a real shadow root (happy-dom, loaded on
//   demand so the kit has no hard dependency on it) and returns results in the shape of conformance.mjs
//   ({ check, ok, skipped?, errors[], warnings[] }), so formatResults() prints them.
//   loadVizFixtures(dir, typeId) reads fixtures/<typeId>/*.frame.json (one Frame or an array of Frames each).
// Honest limits: happy-dom has no layout, so target sizes and contrast are not measurable here (the Playwright pass of
// `nebula ext test` and the host specs cover them); axe runs when it can and is reported as skipped when it cannot.
import { readFileSync, readdirSync, existsSync, statSync } from "node:fs";
import { join } from "node:path";
import { gzipSync } from "node:zlib";
import { createRequire } from "node:module";
import { formatResults } from "./conformance.mjs";

export { formatResults };
export const VIZ_CHECKS = [
  "declaration", "defaults-mount", "accepts-render", "resize", "empty-and-bad-data", "theme-change", "no-literal-colours",
  "a11y-structure", "a11y-axe", "keyboard", "export-matches-capabilities", "events-match-interactions", "destroy-clean",
  "no-network", "perf-200k", "bundle-size",
];
const SEMVER = /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/;
const MIN_FONT_PX = 12;
const DEFAULT_BUDGET_GZ = 25 * 1024; // ADR 0002 section 10: basic pack types, per type chunk
const SENTINEL = ["#0a0b0c", "#0d0e0f", "#101112", "#131415"]; // series colours the harness hands in; stripped before the colour scan

/** Read fixtures/<typeId>/*.frame.json. Returns [{ name, frames }] sorted by name; throws on malformed files. */
export function loadVizFixtures(dir, typeId) {
  const d = typeId ? join(dir, typeId) : dir;
  if (!existsSync(d) || !statSync(d).isDirectory()) throw new Error(`no fixtures directory ${d}`);
  const out = [];
  for (const f of readdirSync(d).filter((n) => n.endsWith(".frame.json")).sort()) {
    const j = JSON.parse(readFileSync(join(d, f), "utf8"));
    const frames = Array.isArray(j) ? j : [j];
    for (const fr of frames) {
      if (!Array.isArray(fr?.fields) || !Array.isArray(fr?.values) || fr.fields.length !== fr.values.length) throw new Error(`${f}: not a frame (fields and values must be arrays of equal length)`);
    }
    out.push({ name: f.replace(/\.frame\.json$/, ""), frames });
  }
  if (!out.length) throw new Error(`no *.frame.json in ${d}`);
  return out;
}

export function frameShape(f) { return f.meta?.shape ?? (f.fields[0]?.type === "time" ? "timeseries" : "table"); }
const rowsOf = (f) => (f.values[0]?.length ?? 0);
function kinds(f) { const k = { string: 0, number: 0, time: 0 }; for (const x of f.fields) if (x.type in k) k[x.type]++; return k; }
/** Does a fixture satisfy one `accepts` entry (shape, min column kinds, frame count)? */
export function fixtureSatisfies(fx, a) {
  if (a.max?.frames != null && fx.frames.length > a.max.frames) return false;
  return fx.frames.length > 0 && fx.frames.every((f) => frameShape(f) === a.shape && Object.entries(a.min ?? {}).every(([k, n]) => kinds(f)[k] >= n)) && rowsOf(fx.frames[0]) > 0;
}

/** Default options object from a JSON Schema: `default` of each property, nested objects recursed. */
export function schemaDefaults(s) {
  if (!s || typeof s !== "object") return undefined;
  if ("default" in s) return structuredClone(s.default);
  if (s.type === "object" || s.properties) {
    const o = {};
    for (const [k, v] of Object.entries(s.properties ?? {})) { const d = schemaDefaults(v); if (d !== undefined) o[k] = d; }
    return o;
  }
  return undefined;
}

const THEMES = {
  light: { mode: "light", density: "comfortable", series: SENTINEL, text: "var(--nb-text)", grid: "var(--nb-border)", status: { ok: "var(--nb-ok)", warn: "var(--nb-warn)", error: "var(--nb-error)", info: "var(--nb-info)" }, reducedMotion: true },
  dark: { mode: "dark", density: "comfortable", series: SENTINEL, text: "var(--nb-text)", grid: "var(--nb-border)", status: { ok: "var(--nb-ok)", warn: "var(--nb-warn)", error: "var(--nb-error)", info: "var(--nb-info)" }, reducedMotion: true },
  compact: { mode: "light", density: "compact", series: SENTINEL, text: "var(--nb-text)", grid: "var(--nb-border)", status: { ok: "var(--nb-ok)", warn: "var(--nb-warn)", error: "var(--nb-error)", info: "var(--nb-info)" }, reducedMotion: true },
};
const EVENT_OK = { // which declared interactions allow which emitted event
  brush: (e) => (e.axis === "time" ? ["timeRange", "filter"] : ["filter"]), click: () => ["filter", "select", "action"], hover: () => ["hover"],
  select: () => ["select", "filter"], action: () => ["action"], options: () => ["options"],
};
const GLOBALS = ["window", "document", "navigator", "HTMLElement", "Element", "Node", "SVGElement", "ShadowRoot", "Event", "CustomEvent", "KeyboardEvent", "MouseEvent", "PointerEvent", "getComputedStyle", "ResizeObserver", "MutationObserver", "IntersectionObserver", "CSSStyleSheet", "DOMParser", "OffscreenCanvas", "matchMedia"];

/** Install a happy-dom window as globals for the duration of fn; restores everything. */
async function withDom(opts, fn) {
  let win = opts.window;
  if (!win) {
    let mod;
    try { mod = await import("happy-dom"); } catch { throw new Error("conformViz needs happy-dom (npm install --save-dev happy-dom) or a `window` option"); }
    win = new mod.Window({ width: 1024, height: 768 });
  }
  const saved = new Map();
  for (const k of GLOBALS) {
    const d = Object.getOwnPropertyDescriptor(globalThis, k);
    saved.set(k, d);
    if (win[k] !== undefined) Object.defineProperty(globalThis, k, { value: k === "window" ? win : win[k], configurable: true, writable: true });
  }
  const outer = tracker(win); // also clears timers a broken type leaves behind, so a failing check cannot hang the process
  try { return await fn(win); } finally {
    outer.restore();
    for (const [k, d] of saved) { if (d) Object.defineProperty(globalThis, k, d); else delete globalThis[k]; }
    try { await win.happyDOM?.close?.(); } catch { /* already closed */ }
  }
}

const REAL = { setTimeout, setInterval, clearTimeout, clearInterval };
/** Track timers, rAF, window/document listeners and network use between tracker() and restore(). */
function tracker(win) {
  const timers = new Set(), listeners = new Map(), net = [], undo = [];
  const patch = (o, k, f) => { const prev = o[k]; undo.push(() => { if (prev === undefined) delete o[k]; else o[k] = prev; }); o[k] = f; return prev; };
  const timer = (name, once) => (fn, ...a) => {
    let id; const run = typeof fn === "function" ? (...x) => { if (once) timers.delete(id); return fn(...x); } : fn;
    id = REAL[name](run, ...a); timers.add(id); return id;
  };
  const clear = (name) => (id) => { timers.delete(id); return REAL[name](id); };
  const raf = (fn) => { const id = REAL.setTimeout(() => { timers.delete(id); fn(performance.now()); }, 16); timers.add(id); return id; };
  const deny = (what) => function (...a) {
    net.push(`${what}(${String(a[0]?.url ?? a[0]).slice(0, 80)})`);
    const err = new Error(`a visualization must not use the network (${what})`);
    if (what === "fetch") return Promise.reject(err); // a type that catches fetch errors must still be reported
    throw err;
  };
  for (const o of [globalThis, win]) {
    patch(o, "setTimeout", timer("setTimeout", true)); patch(o, "setInterval", timer("setInterval", false));
    patch(o, "clearTimeout", clear("clearTimeout")); patch(o, "clearInterval", clear("clearInterval"));
    patch(o, "requestAnimationFrame", raf); patch(o, "cancelAnimationFrame", clear("clearTimeout"));
    for (const n of ["fetch", "XMLHttpRequest", "WebSocket", "EventSource"]) patch(o, n, deny(n));
  }
  for (const [name, t] of [["window", win], ["document", win.document]]) {
    const add = t.addEventListener, rm = t.removeEventListener;
    patch(t, "addEventListener", function (type, fn, ...r) { const k = `${name}:${type}`; (listeners.get(k) ?? listeners.set(k, new Set()).get(k)).add(fn); return add.call(t, type, fn, ...r); });
    patch(t, "removeEventListener", function (type, fn, ...r) { listeners.get(`${name}:${type}`)?.delete(fn); return rm.call(t, type, fn, ...r); });
  }
  return {
    net, pendingTimers: () => timers.size, leakedListeners: () => [...listeners].flatMap(([k, s]) => (s.size ? [`${k} x${s.size}`] : [])),
    restore() { for (const u of undo.reverse()) u(); for (const id of timers) { REAL.clearTimeout(id); REAL.clearInterval(id); } },
  };
}

function bigSeries(n) {
  const t = new Array(n), a = new Array(n), b = new Array(n);
  for (let i = 0; i < n; i++) { t[i] = 1.7e12 + i * 1000; a[i] = Math.sin(i / 500) * 50 + 50; b[i] = (i * 7919) % 100; }
  return { fields: [{ name: "time", type: "time" }, { name: "a", type: "number" }, { name: "b", type: "number" }], values: [t, a, b], meta: { shape: "timeseries" } };
}

/**
 * Run the conformance checks for one visualization type.
 * @param {string} typeId id from the manifest
 * @param {object} o
 *   declaration  the `contributes.visualizations[]` entry (object)
 *   impl         the VizType ({ mount, ... }) the pack registers for typeId
 *   fixtures     [{ name, frames }] from loadVizFixtures
 *   bundle       { bytes: number } | { file: string }  built chunk of the type (gzip is measured); omitted: check skipped
 *   budgetGz     bytes, default 25 KB
 *   perfBudgetMs default 1500 (mount + update with 200k rows in happy-dom, no paint)
 *   skip         check names to skip, window  an existing happy-dom window
 */
export async function conformViz(typeId, o = {}) {
  const { declaration: decl, impl, fixtures = [] } = o;
  const skip = new Set(o.skip ?? []);
  const results = [];
  const run = async (check, fn) => {
    const r = { check, ok: true, errors: [], warnings: [] };
    if (skip.has(check)) { r.skipped = "skipped by option"; results.push(r); return; }
    try { const s = await fn(r); if (typeof s === "string") r.skipped = s; } catch (e) { r.errors.push(String(e?.message ?? e).slice(0, 400)); }
    r.ok = r.errors.length === 0; results.push(r);
  };
  const shapes = decl?.accepts ?? [];
  const caps = new Set(decl?.capabilities ?? []);
  const inter = new Set(decl?.interactions ?? []);
  const opts = decl ? schemaDefaults(decl.optionsSchema) ?? {} : {};
  // the checks that need something drawn (keyboard, export, events) use the first fixture with rows: fixtures sort by name and `empty` comes first
  const hasRows = (fx) => fx.frames.some((fr) => fr.values.some((c) => c.length > 0));
  const first = (fixtures.find(hasRows) ?? fixtures[0])?.frames ?? [];

  await run("declaration", async (r) => {
    if (!decl || typeof decl !== "object") return r.errors.push("no declaration");
    if (decl.id !== typeId) r.errors.push(`declaration id ${decl.id} is not ${typeId}`);
    if (!/^[a-z][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)+$/.test(decl.id ?? "")) r.errors.push("id must be dotted lower case");
    if (!SEMVER.test(decl.version ?? "")) r.errors.push("version is not semver");
    if (!decl.title) r.errors.push("title missing");
    if (!decl.engines?.viz) r.errors.push("engines.viz missing");
    if (!decl.optionsSchema || typeof decl.optionsSchema !== "object") r.errors.push("optionsSchema missing");
    if (!shapes.length) r.errors.push("accepts is empty: the host cannot rank or filter the type");
    if (!decl.preview) r.warnings.push("no preview thumbnail for the type chooser");
    for (const k of ["optionsSchema", "editorSchema"]) if (decl[k] && JSON.stringify(decl[k]).length > 64 * 1024) r.errors.push(`${k} is over 64 KB`);
    if (decl.interactions?.length && !decl.capabilities?.length && decl.interactions.includes("hover")) r.warnings.push("hover declared without capabilities");
    if (typeof impl?.mount !== "function") r.errors.push("impl.mount is not a function");
    if (!fixtures.length) r.errors.push("no fixtures: add fixtures/<type>/*.frame.json");
    for (const a of shapes) if (fixtures.length && !fixtures.some((f) => fixtureSatisfies(f, a))) r.errors.push(`no fixture satisfies accepts ${JSON.stringify(a)}`);
  });
  if (results[0].errors.length && typeof impl?.mount !== "function") {
    for (const c of VIZ_CHECKS.slice(1)) results.push({ check: c, ok: true, skipped: "no mountable type", errors: [], warnings: [] });
    return summarize(typeId, results);
  }

  await withDom(o, async (win) => {
    const doc = win.document;
    const mk = () => { const host = doc.createElement("div"); doc.body.append(host); return { host, root: host.attachShadow({ mode: "closed" }) }; };
    const events = [];
    const props = (frames, extra = {}) => ({
      input: { frames, timeRange: { from: 1.7e12, to: 1.7e12 + 3.6e6 } }, options: structuredClone(opts), size: { width: 640, height: 360 }, theme: THEMES.light,
      locale: "en", mode: "view", emit: (e) => events.push(e), report: () => {}, ...extra,
    });
    const flush = () => new Promise((r) => setTimeout(r, 30));
    const mountOne = async (frames, extra) => {
      const { host, root } = mk();
      const inst = impl.mount(root, props(frames, extra));
      if (!inst || typeof inst.update !== "function" || typeof inst.resize !== "function" || typeof inst.destroy !== "function" || typeof inst.export !== "function" || typeof inst.focus !== "function") throw new Error("mount() must return { update, resize, export, focus, destroy }");
      await flush();
      return { host, root, inst };
    };
    const text = (root) => root.innerHTML ?? "";

    await run("defaults-mount", async (r) => {
      let Ajv; try { Ajv = (await import("ajv/dist/2020.js")).default; } catch { try { Ajv = createRequire(import.meta.url)("ajv/dist/2020.js"); } catch { Ajv = null; } }
      if (Ajv) {
        const ajv = new Ajv({ strict: false, useDefaults: true });
        let v; try { v = ajv.compile(decl.optionsSchema); } catch (e) { return r.errors.push("optionsSchema does not compile: " + e.message); }
        if (!v(structuredClone(opts))) r.errors.push("defaults of optionsSchema do not validate: " + ajv.errorsText(v.errors));
        const empty = {}; v(empty); if (JSON.stringify(empty) !== JSON.stringify(opts) && JSON.stringify(empty) !== "{}") r.warnings.push("useDefaults on {} differs from defaults derived from the schema");
      }
      const { root, inst } = await mountOne(first);
      if (!text(root).trim()) r.errors.push("mount with default options and the first fixture rendered nothing");
      inst.destroy();
    });

    await run("accepts-render", async (r) => {
      for (const a of shapes) {
        const fx = fixtures.find((f) => fixtureSatisfies(f, a));
        if (!fx) continue;
        const reports = [];
        const { root, inst } = await mountOne(fx.frames, { report: (s) => reports.push(s) });
        if (!text(root).trim()) r.errors.push(`shape ${a.shape}: fixture ${fx.name} rendered nothing`);
        if (reports.some((s) => s.state === "error")) r.errors.push(`shape ${a.shape}: type reported error on fixture ${fx.name}: ${reports.find((s) => s.state === "error").message ?? ""}`);
        inst.destroy();
      }
    });

    await run("resize", async (r) => {
      const { inst, root } = await mountOne(first);
      for (const s of [{ width: 0, height: 0 }, { width: 1, height: 1 }, { width: 4000, height: 3000 }, { width: 320, height: 200 }]) {
        try { inst.resize(s); inst.update({ size: s }); } catch (e) { r.errors.push(`resize ${s.width}x${s.height} threw: ${e.message}`); }
      }
      if (!text(root).trim()) r.errors.push("nothing left in the root after resizing");
      inst.destroy();
    });

    await run("empty-and-bad-data", async (r) => {
      const shape = shapes[0]?.shape ?? "table";
      const empty = { fields: first[0]?.fields ?? [{ name: "x", type: "number" }], values: (first[0]?.fields ?? [{}]).map(() => []), meta: { shape } };
      const bad = { fields: empty.fields, values: empty.fields.map((f) => [null, NaN, Infinity, -Infinity, undefined, f.type === "number" ? 1e308 : "\u0000<img src=x onerror=alert(1)>"]), meta: { shape } };
      for (const [name, frames] of [["no frames", []], ["empty frame", [empty]], ["null, NaN, Infinity values", [bad]]]) {
        try {
          const reports = [];
          const { inst, root } = await mountOne(frames, { report: (s) => reports.push(s) });
          if (name.startsWith("null") && root.querySelector("img,[onerror]")) r.errors.push("hostile string in a cell reached the DOM as markup");
          inst.destroy();
        } catch (e) { r.errors.push(`${name}: threw ${String(e.message).slice(0, 120)}`); }
      }
    });

    await run("theme-change", async (r) => {
      const { inst, root } = await mountOne(first);
      try { for (const t of [THEMES.dark, THEMES.compact, THEMES.light]) { inst.update({ theme: t }); await flush(); } } catch (e) { r.errors.push("update({theme}) threw: " + e.message); }
      try { inst.update({ options: structuredClone(opts), input: props(first).input }); } catch (e) { r.errors.push("update({options,input}) threw: " + e.message); }
      if (!text(root).trim()) r.errors.push("nothing rendered after theme and data updates");
      inst.destroy();
    });

    await run("no-literal-colours", async (r) => {
      const { inst, root } = await mountOne(first);
      let s = root.innerHTML; for (const c of SENTINEL) s = s.split(c).join("");
      const lits = new Set(s.match(/#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|oklch|oklab|lab|lch|hwb)\(/g) ?? []);
      const named = new Set([...s.matchAll(/(?:fill|stroke|color|background(?:-color)?|stop-color)\s*[:=]\s*["']?\s*(red|green|blue|black|white|gray|grey|orange|yellow|purple|pink|brown|cyan|magenta|teal|navy)\b/gi)].map((m) => m[1]));
      for (const l of [...lits, ...named]) r.errors.push(`literal colour ${l}: use theme.series / CSS variables (--nb-*) so light and dark both work`);
      inst.destroy();
    });

    await run("a11y-structure", async (r) => {
      const { inst, root } = await mountOne(first);
      const q = (sel) => [...root.querySelectorAll(sel)];
      const named = (e) => e.getAttribute("aria-label") || e.getAttribute("aria-labelledby") || e.querySelector?.("title") || e.getAttribute("title");
      if (!root.querySelector("[role],table,svg,canvas,ul,ol,p,figure")) r.errors.push("no semantic root: give the visual a role (img, figure, table, group, list...) and a name");
      for (const e of q("svg,canvas")) {
        if (e.getAttribute("aria-hidden") === "true") continue;
        if (!e.getAttribute("role") || !named(e)) r.errors.push(`<${e.tagName.toLowerCase()}> needs role and an accessible name (aria-label)`);
      }
      for (const e of q("img")) if (e.getAttribute("alt") == null) r.errors.push("<img> without alt");
      for (const e of q("button,[role=button]")) if (!(e.textContent ?? "").trim() && !named(e)) r.errors.push("button without a name");
      for (const e of q("[onclick]")) if (!e.matches("button,a,[tabindex]")) r.errors.push("click handler on a non-focusable element");
      let css = q("style").map((e) => e.textContent).join("\n") + q("[style]").map((e) => e.getAttribute("style")).join("\n");
      for (const m of css.matchAll(/font-size\s*:\s*(\d+(?:\.\d+)?)px/g)) if (+m[1] < MIN_FONT_PX) r.errors.push(`font-size ${m[1]}px is under the ${MIN_FONT_PX}px minimum`);
      for (const m of q("svg text")) { const fs = m.getAttribute("font-size"); if (fs && parseFloat(fs) < MIN_FONT_PX) r.errors.push(`svg text font-size ${fs} is under ${MIN_FONT_PX}`); }
      if (/\boutline\s*:\s*(none|0)\b/.test(css) && !/:focus-visible/.test(css)) r.errors.push("outline removed without a :focus-visible style");
      inst.destroy();
    });

    await run("a11y-axe", async (r) => {
      let axe; try { axe = (await import("axe-core")).default; } catch { return "axe-core not installed"; }
      for (const [name, theme] of Object.entries(THEMES)) {
        const { inst, host } = await mountOne(first, { theme });
        try {
          const res = await axe.run(host, { runOnly: ["wcag2a", "wcag2aa"], rules: { "color-contrast": { enabled: false }, region: { enabled: false } } });
          for (const v of res.violations.filter((x) => x.impact === "serious" || x.impact === "critical")) r.errors.push(`${name}: ${v.id} (${v.impact}): ${v.help}`);
        } catch (e) { inst.destroy(); return `axe cannot run in this DOM (${String(e.message).slice(0, 80)}); covered by the browser pass`; }
        inst.destroy();
      }
    });

    await run("keyboard", async (r) => {
      const { inst, root } = await mountOne(first);
      const interactive = ["filter", "select", "action", "timeRange"].some((i) => inter.has(i)) || caps.has("click") || caps.has("brush");
      try { inst.focus(); } catch (e) { r.errors.push("focus() threw: " + e.message); }
      const active = root.activeElement;
      if (interactive && !active) r.errors.push("declared interactive but focus() leaves no focused element inside the root (needs a tabindex or a focusable control)");
      if (!interactive && !active) r.warnings.push("focus() focuses nothing; fine for a purely static type");
      for (const key of ["Tab", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "Enter", " ", "Escape"]) {
        try { (active ?? root.firstElementChild)?.dispatchEvent(new win.KeyboardEvent("keydown", { key, bubbles: true, composed: true })); } catch (e) { r.errors.push(`keydown ${key} threw: ${e.message}`); }
      }
      inst.destroy();
    });

    await run("export-matches-capabilities", async (r) => {
      const { inst } = await mountOne(first);
      for (const [cap, kind] of [["export-png", "png"], ["export-svg", "svg"], ["export-csv", "csv"]]) {
        let blob, err;
        try { blob = await Promise.race([inst.export(kind), new Promise((_, j) => setTimeout(() => j(new Error("export timed out")), 2000))]); } catch (e) { err = e; }
        if (caps.has(cap)) {
          if (err) r.errors.push(`${cap} declared but export("${kind}") failed: ${err.message}`);
          else if (!(blob instanceof Blob) || blob.size === 0) r.errors.push(`export("${kind}") did not resolve to a non-empty Blob`);
          else if (kind === "csv") { const t = await blob.text(); if (/(^|[\n,"])[=+@-][^\n,"]*/.test(t) && first.some((f) => f.values.some((c) => c.some((v) => typeof v === "string" && /^[=+@-]/.test(v))))) r.warnings.push("csv holds a cell starting with = + - @ (formula injection): the host escapes, but a type that exports itself must too"); }
        } else if (!err) r.errors.push(`export("${kind}") succeeds but "${cap}" is not declared in capabilities`);
      }
      inst.destroy();
    });

    await run("events-match-interactions", async (r) => {
      events.length = 0;
      const { inst, root } = await mountOne(first);
      for (const el of [...root.querySelectorAll("*")].slice(0, 400)) {
        for (const t of ["click", "pointerdown", "pointerup", "mousedown", "mouseup", "mouseover"]) { try { el.dispatchEvent(new win.MouseEvent(t, { bubbles: true, composed: true, clientX: 5, clientY: 5 })); } catch { /* ignore */ } }
      }
      await flush();
      for (const e of events) {
        const allowed = EVENT_OK[e.type]?.(e);
        if (!allowed) r.errors.push(`unknown event type ${e.type}`);
        else if (!allowed.some((i) => inter.has(i))) r.errors.push(`emitted "${e.type}" but interactions declares none of ${allowed.join(", ")}`);
      }
      inst.destroy();
    });

    await run("destroy-clean", async (r) => {
      const t = tracker(win);
      try {
        const { inst, root } = await mountOne(first);
        await flush(); inst.update({ theme: THEMES.dark }); inst.resize({ width: 500, height: 300 });
        inst.destroy(); inst.destroy();
        await flush();
        if (t.pendingTimers() > 0) r.errors.push(`${t.pendingTimers()} timer(s) or animation frame(s) still pending after destroy()`);
        const l = t.leakedListeners(); if (l.length) r.errors.push("listeners left on window/document after destroy(): " + l.join(", "));
        void root;
      } finally { t.restore(); }
    });

    await run("no-network", async (r) => {
      const t = tracker(win);
      try {
        for (const fx of fixtures) { const { inst, root } = await mountOne(fx.frames); 
          for (const e of root.querySelectorAll("[src],[href],[srcset]")) {
            const u = e.getAttribute("src") ?? e.getAttribute("href") ?? e.getAttribute("srcset");
            if (/^(https?:)?\/\//i.test(u ?? "")) r.errors.push(`external resource ${String(u).slice(0, 60)} (needs a net:fetch allowlist and an admin approval; a basic type must not)`);
          }
          if (/@import|url\(\s*["']?https?:/i.test(root.innerHTML)) r.errors.push("stylesheet loads an external resource");
          inst.destroy(); }
        for (const n of t.net) r.errors.push("network call: " + n);
      } catch (e) { if (!/must not use the network/.test(e.message)) throw e; r.errors.push("network call: " + e.message); } finally { t.restore(); }
    });

    await run("perf-200k", async (r) => {
      if (!shapes.some((a) => a.shape === "timeseries" || a.shape === "table")) return "type takes neither timeseries nor table";
      const frame = bigSeries(200_000);
      const budget = o.perfBudgetMs ?? 1500;
      const { host, root } = mk();
      const t0 = performance.now();
      const inst = impl.mount(root, props([frame], { options: opts, theme: THEMES.light }));
      inst.update({ input: props([frame]).input });
      await flush();
      const ms = performance.now() - t0 - 30;
      r.warnings.push(`mount + update with 200000 rows: ${Math.round(ms)} ms (budget ${budget})`);
      if (ms > budget) r.errors.push(`200k rows took ${Math.round(ms)} ms, over ${budget} ms: aggregate or decimate before drawing`);
      if ((root.innerHTML?.length ?? 0) > 20_000_000) r.errors.push("DOM holds more than 20 MB of markup for 200k rows: draw to canvas or decimate");
      inst.destroy(); host.remove();
    });
  });

  await run("bundle-size", async (r) => {
    if (!o.bundle) return "no bundle given";
    const buf = o.bundle.file ? readFileSync(o.bundle.file) : null;
    const gz = buf ? gzipSync(buf, { level: 6 }).length : o.bundle.bytes;
    const budget = o.budgetGz ?? DEFAULT_BUDGET_GZ;
    r.warnings.push(`gzip ${gz} B of ${budget} B budget`);
    if (gz > budget) r.errors.push(`bundle is ${gz} B gzip, over the ${budget} B budget (raise it only with measured numbers and a reason)`);
  });

  // keep the declared order of VIZ_CHECKS in the output
  results.sort((a, b) => VIZ_CHECKS.indexOf(a.check) - VIZ_CHECKS.indexOf(b.check));
  return summarize(typeId, results);
}

function summarize(typeId, results) { const bad = results.filter((r) => !r.ok); return { typeId, ok: bad.length === 0, results, failed: bad.map((r) => r.check) }; }

/** conformViz that throws with a readable report when a check fails (use inside node:test). */
export async function assertConformViz(typeId, o) {
  const s = await conformViz(typeId, o);
  if (!s.ok) throw new Error(`visualization ${typeId} failed conformance:\n` + formatResults(s.results.filter((r) => !r.ok)));
  return s;
}
