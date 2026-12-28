// X28.2b VizHost in a real browser (ADR 0002): the built kit entries (packages/ui/dist, so run `npm run ui:build` first; npm test does) on a page that serves its own
// fake visualization types. Covers the fallback and the toolbar in light and dark and at 390 px: axe, 40 px phone targets, 12 px minimum font, no horizontal
// overflow, data table toggle, download, theme change reaching the type, keyboard. No nebula server is needed, so this spec has its own loopback server.
import { test, expect } from "@playwright/test";
import { createServer } from "node:http";
import { readFileSync, existsSync } from "node:fs";
import { join, extname } from "node:path";
import { root } from "../harness/env.mjs";
import { checkA11y } from "../harness/a11y.mjs";

const DIST = join(root, "packages/ui/dist"), PREACT = join(root, "node_modules/preact");
const FILES = { "/p/preact.mjs": join(PREACT, "dist/preact.mjs"), "/p/hooks.mjs": join(PREACT, "hooks/dist/hooks.mjs"), "/p/jsx.mjs": join(PREACT, "jsx-runtime/dist/jsxRuntime.mjs") };
const PAGE = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>viz host</title>
<script type="importmap">{"imports":{"preact":"/p/preact.mjs","preact/hooks":"/p/hooks.mjs","preact/jsx-runtime":"/p/jsx.mjs"}}</script>
<script>/* test only: the host makes the type's root closed (H-9); this page opens it so the test can look inside */{const a=Element.prototype.attachShadow;Element.prototype.attachShadow=function(i){return a.call(this,{...i,mode:"open"});};}</script>
<style>html,body{margin:0}body{background:var(--nb-bg,#fff);color:var(--nb-fg,#000);font:14px system-ui}main{padding:12px 16px;max-width:760px}#slot{height:340px}</style></head>
<body><main><h1 style="font-size:16px;margin:0 0 8px">Panel</h1><div id="slot"></div></main>
<script type="module">
import { render, h } from "preact";
import { adoptStyles, Root } from "/ui/index.js";
import { VizHost } from "/ui/viz.js";
const q = new URLSearchParams(location.search), theme = q.get("theme") || "light", scenario = q.get("s") || "ok";
document.documentElement.dataset.theme = theme;
adoptStyles(document);
const log = (window.__log = { mounts: 0, updates: [], destroys: 0, brush: [], filter: [], installs: [], undeclared: [] });
const T = (id, title, over = {}) => ({ id, version: "1.0.0", title, state: "enabled", capabilities: ["export-png", "brush", "click"], interactions: ["filter", "timeRange"], accepts: [{ shape: "table" }, { shape: "timeseries" }], ...over });
const bars = { mount(root, props) {
  log.mounts++;
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("role", "img"); svg.setAttribute("tabindex", "0"); svg.setAttribute("aria-label", "Bars: 2 items, max 9");
  svg.style.cssText = "width:100%;height:100%;display:block";
  const r = document.createElementNS(svg.namespaceURI, "rect"); r.setAttribute("x", "10"); r.setAttribute("y", "10"); r.setAttribute("width", "120"); r.setAttribute("height", "40"); r.setAttribute("fill", "var(--nb-series-1)");
  const t = document.createElementNS(svg.namespaceURI, "text"); t.setAttribute("x", "10"); t.setAttribute("y", "80"); t.setAttribute("font-size", "13"); t.setAttribute("fill", "var(--nb-fg)"); t.textContent = "mode " + props.theme.mode;
  svg.append(r, t); root.append(svg);
  svg.addEventListener("click", () => props.emit({ type: "click", selection: { frame: 0, row: 0, fields: { svc: "a" } } }));
  svg.addEventListener("dblclick", () => props.emit({ type: "brush", axis: "time", from: 1000, to: 2000 }));
  svg.addEventListener("contextmenu", () => props.emit({ type: "hover", selection: null }));
  return { update(p) { log.updates.push(p.theme ? "theme:" + p.theme.mode : Object.keys(p).join()); if (p.theme) t.textContent = "mode " + p.theme.mode; }, resize() {}, export: async () => new Blob(["png"], { type: "image/png" }), focus() { svg.focus(); }, destroy() { log.destroys++; } };
} };
const types = scenario === "ok" || scenario === "error" || scenario === "empty" ? [T("x.viz.bars", "Bars", { optionsSchema: { type: "object", properties: {} } }), T("x.viz.table2", "Grid")] : scenario === "disabled" ? [T("x.viz.bars", "Bars", { state: "disabled" })] : [];
const impls = new Map(scenario === "ok" || scenario === "empty" ? [["x.viz.bars", bars], ["x.viz.table2", bars]] : scenario === "error" ? [["x.viz.bars", { mount() { throw new Error("it broke"); } }]] : []);
const api = {
  list: (o) => types.filter((t) => t.state === "enabled" && (!o?.shape || t.accepts.some((a) => a.shape === o.shape))), get: (id) => types.find((t) => t.id === id),
  resolve: (ref) => { const t = types.find((x) => x.id === ref.type); return !t ? { status: "missing", type: ref.type } : t.state === "enabled" ? { status: "ok", info: t } : { status: t.state, info: t }; },
  impl: (id) => impls.get(id), onChange: () => ({ dispose() {} }),
};
const frames = scenario === "empty" ? [] : [{ name: "q", meta: { shape: "table" }, fields: [{ name: "svc", type: "string" }, { name: "n", type: "number" }], values: [["a", "=cmd()"], [5, 9]] }];
const props = { viz: scenario === "none" ? undefined : api, type: scenario === "none" ? undefined : scenario === "missing" ? "x.viz.sankey" : "x.viz.bars", frames, title: "Requests", admin: true, switcher: true,
  onBrush: (r) => log.brush.push(r), onFilter: (f) => log.filter.push(f.field + "=" + f.value), onInstall: (t) => log.installs.push(t), onUndeclared: (id, e) => log.undeclared.push(e) };
render(h(Root, null, h(VizHost, props)), document.getElementById("slot"));
document.documentElement.dataset.ready = "1";
</script></body></html>`;
const MIME = { ".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css", ".html": "text/html" };

let srv, origin;
test.beforeAll(async () => {
  for (const f of ["index.js", "viz.js"]) if (!existsSync(join(DIST, f))) throw new Error(`packages/ui/dist/${f} is missing: run npm run ui:build first`);
  srv = createServer((req, res) => {
    const u = new URL(req.url, "http://x");
    const file = FILES[u.pathname] ?? (u.pathname.startsWith("/ui/") && /^[\w.-]+\.js$/.test(u.pathname.slice(4)) ? join(DIST, u.pathname.slice(4)) : "");
    if (u.pathname === "/favicon.ico") { res.writeHead(204).end(); return; }
    if (u.pathname === "/") { res.writeHead(200, { "content-type": "text/html" }).end(PAGE); return; }
    if (!file || !existsSync(file)) { res.writeHead(404).end(); return; }
    res.writeHead(200, { "content-type": MIME[extname(file)] ?? "application/octet-stream" }).end(readFileSync(file));
  });
  await new Promise((ok) => srv.listen(0, "127.0.0.1", ok));
  origin = "http://127.0.0.1:" + srv.address().port;
});
test.afterAll(() => srv?.close());

const open = async (page, scenario, theme = "light") => {
  const errors = []; page.on("pageerror", (e) => errors.push(String(e))); page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  await page.emulateMedia({ colorScheme: theme });
  await page.goto(`${origin}/?s=${scenario}&theme=${theme}`);
  await page.waitForSelector("html[data-ready]");
  return errors;
};
const issues = (page) => page.evaluate(() => {
  const host = document.querySelector("#slot"), out = { small: [], font: [], overflow: document.documentElement.scrollWidth > innerWidth };
  const walk = (root) => root.querySelectorAll("*").forEach((el) => {
    if (el.shadowRoot) walk(el.shadowRoot);
    if (el.closest("svg")) return;
    const cs = getComputedStyle(el);
    if (el.matches("button, select, input, [role=button]")) { const r = el.getBoundingClientRect(); if (r.width && r.height < 40) out.small.push(el.textContent.trim().slice(0, 20) + " " + Math.round(r.height)); }
    const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
    if (own && parseFloat(cs.fontSize) < 12) out.font.push(el.tagName + " " + cs.fontSize);
  });
  walk(host.getRootNode() === document ? document.body : host);
  return out;
});

for (const theme of ["light", "dark"]) {
  for (const s of ["ok", "missing", "disabled", "none", "error", "empty"]) {
    test(`${s}: axe clean (${theme})`, async ({ page }, info) => {
      const errors = await open(page, s, theme);
      await expect(page.locator(s === "ok" ? "[data-testid=viz-host][data-state=ready]" : "[data-testid=viz-host]")).toBeVisible();
      if (s !== "ok" && s !== "empty") await expect(page.getByTestId("viz-fallback")).toBeVisible();
      await checkA11y(page, info);
      expect(errors).toEqual([]);
      if (process.env.VIZ_SHOTS) await page.screenshot({ path: join(process.env.VIZ_SHOTS, `${s}-${theme}.png`) });
    });
  }
}

test.describe("phone (390 px)", () => {
  test.use({ viewport: { width: 390, height: 800 }, hasTouch: true, isMobile: true });
  for (const theme of ["light", "dark"]) for (const s of ["ok", "missing", "none", "error"]) {
    test(`${s}: no overflow, 40 px targets, 12 px text (${theme})`, async ({ page }, info) => {
      await open(page, s, theme);
      if (s === "ok") { await page.getByTestId("viz-tools").click(); await expect(page.getByTestId("viz-data-toggle")).toBeVisible(); }
      const r = await issues(page);
      expect(r.overflow, "horizontal page scroll").toBe(false);
      expect(r.small, "controls under 40 px").toEqual([]);
      expect(r.font, "text under 12 px").toEqual([]);
      await checkA11y(page, info);
      if (process.env.VIZ_SHOTS) await page.screenshot({ path: join(process.env.VIZ_SHOTS, `phone-${s}-${theme}.png`) });
    });
  }
});

test("the type is drawn in its own shadow root, gets the page theme, and the host maps its events", async ({ page }) => {
  await open(page, "ok");
  await expect(page.getByTestId("viz-stage")).toBeVisible();
  await expect.poll(() => page.evaluate(() => window.__log.mounts), { timeout: 15000 }).toBe(1); // mount is async: poll, a loaded runner is slower
  expect(await page.evaluate(() => !!document.querySelector(".nbv-mount").shadowRoot.querySelector("svg[role=img]"))).toBe(true);
  expect(await page.evaluate(() => document.querySelector("#slot").querySelector("svg[role=img]"))).toBeNull(); // not in the page's own tree
  const svg = page.locator(".nbv-mount svg");
  await svg.click(); await svg.dblclick(); await svg.click({ button: "right" });
  expect(await page.evaluate(() => window.__log.filter)).toContain("svc=a");
  expect(await page.evaluate(() => window.__log.brush)).toEqual([{ from: 1000, to: 2000 }]);
  expect(await page.evaluate(() => window.__log.undeclared)).toEqual(["hover"], "hover is not in the fake manifest: dropped and audited once");
  await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; });
  await expect.poll(() => page.evaluate(() => window.__log.updates.filter((u) => u === "theme:dark").length)).toBeGreaterThan(0);
  expect(await page.evaluate(() => window.__log.mounts)).toBe(1);
});

test("data table, CSV download with formula escaping, keyboard and Escape", async ({ page }) => {
  await open(page, "ok");
  const tools = page.getByTestId("viz-tools");
  await tools.focus(); await page.keyboard.press("Enter");
  const toggle = page.getByTestId("viz-data-toggle");
  await expect(tools).toHaveAttribute("aria-expanded", "true");
  await toggle.focus(); await page.keyboard.press("Enter");
  await expect(page.locator("[data-testid=viz-data] table tbody tr")).toHaveCount(2);
  await expect(tools).toHaveAttribute("aria-expanded", "false"); // the menu closes after the choice and focus returns to the button
  await expect(tools).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Escape");
  await expect(tools).toHaveAttribute("aria-expanded", "false");
  await tools.click();
  const [dl] = await Promise.all([page.waitForEvent("download"), page.locator("[data-export=csv]").click()]);
  expect(dl.suggestedFilename()).toBe("Requests.csv");
  const text = readFileSync(await dl.path(), "utf8");
  expect(text).toContain("'=cmd()");
  expect(text).not.toMatch(/(^|,)=cmd/m);
  await expect(page.getByTestId("viz-note")).toContainText("Downloaded Requests.csv");
});

test("fallback: admin Install is reported to the page; the table keeps the data", async ({ page }) => {
  await open(page, "missing");
  await expect(page.getByTestId("viz-fallback")).toContainText("Sankey");
  await expect(page.locator("[data-testid=viz-fallback-table] table")).toBeVisible();
  await page.getByTestId("viz-fallback-install").click();
  expect(await page.evaluate(() => window.__log.installs)).toEqual(["x.viz.sankey"]);
});
