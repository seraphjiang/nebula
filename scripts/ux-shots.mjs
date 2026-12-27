// UX audit screenshots (docs/UX-AUDIT.md). Starts the real binary with the first-party extensions and fake data sources,
// then captures every screen in light/dark at 1440, 1024 and 390 px wide into <out>/<scene>-<theme>-<width>.png.
//   node scripts/ux-shots.mjs <outDir> [sceneFilter,...] [--widths=1440,390] [--themes=light,dark]
// Needs a built binary (npm run build) or sets NEBULA_BIN. Binds loopback ports only; stops everything it started.
import { chromium } from "@playwright/test";
import { existsSync, readdirSync, mkdirSync, readFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { startServer, installExtension, installCoreExtensions } from "../tests/harness/server.mjs";
import { httpLogin } from "../tests/harness/auth.mjs";
import { startFakeTraces } from "../tests/harness/faketrace.mjs";
import { startFakeProm } from "../tests/harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../tests/harness/fakedata.mjs";
import { root } from "../tests/harness/env.mjs";
import { captureRoots } from "../tests/e2e/lib.mjs";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=")[1].split(",");
const pos = args.filter((a) => !a.startsWith("--"));
const out = resolve(pos[0] || "/tmp/nebula-shots");
const only = (pos[1] || "").split(",").filter(Boolean);
const WIDTHS = flag("widths", "1440,1024,390").map(Number), THEMES = flag("themes", "light,dark");
mkdirSync(out, { recursive: true });

function chromiumPath() {
  if (process.env.NEBULA_CHROMIUM) return process.env.NEBULA_CHROMIUM;
  const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
  if (!existsSync(cache)) return undefined;
  const d = readdirSync(cache).filter((x) => /^chromium-\d+$/.test(x)).sort().pop();
  const p = d && join(cache, d, "chrome-linux64/chrome");
  return p && existsSync(p) ? p : undefined;
}
process.env.NEBULA_UI_BIN ||= process.env.NEBULA_BIN || join(root, "bin/nebula");

const SSE = (events) => events.map((e) => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join("");
async function mockAgent(page) {
  await page.route("**/v1/agent/sessions", (r) => r.request().method() === "POST" ? r.fulfill({ status: 201, json: { id: "s1" } }) : r.continue());
  await page.route("**/v1/agent/sessions/*/messages", (r) => r.fulfill({ status: 200, headers: { "content-type": "text/event-stream" }, body: SSE([
    { type: "message", text: "I found one extension that is installed but not yet approved. " },
    { type: "tool_call", id: "t1", name: "listExtensions", input: { state: "installed" } },
    { type: "tool_result", id: "t1", output: { items: [{ id: "nebula.hello", version: "0.1.0", state: "awaiting-approval" }] } },
    { type: "message", text: "I can approve it as opt-in so people can turn it on themselves." },
    { type: "approval_request", approvalId: "a1", action: "setExtensionPolicy", input: { id: "nebula.hello", policy: "opt-in" }, diff: { before: { policy: "blocked" }, after: { policy: "opt-in" } } },
    { type: "done", usage: { tokens: 412 } },
  ]) }));
}

const EXTS = ["hello-ext", "dashboards", "search", "agent-sample", "explorer", "trace", "metrics", "sample-data"];
const IDS = { "hello-ext": "nebula.hello", explore: "nebula.explore", dashboards: "nebula.dashboards", search: "nebula.search", "agent-sample": "nebula.agent-sample", explorer: "nebula.explorer", trace: "nebula.trace", metrics: "nebula.metrics", "sample-data": "nebula.sample-data" };
const grants = (e) => JSON.parse(readFileSync(join(root, "extensions", e, "nebula.json"), "utf8")).permissions ?? [];

const fakeT = await startFakeTraces(), fakeP = await startFakeProm();
const full = await startServer({ env: ALLOW_LOOPBACK, extensions: EXTS });
const bare = await startServer({ env: ALLOW_LOOPBACK, extensions: [] }); // a fresh workspace: nothing installed, no data
const api = (srv, tok) => async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text(); if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`); return t ? JSON.parse(t) : null;
};
const ftok = (await httpLogin(full.url, "admin", "acme")).token;
for (const e of EXTS) await installExtension(full.url, ftok, IDS[e], grants(e)).catch((x) => console.error("install", e, String(x).slice(0, 120)));
const A = api(full, ftok);
await A("POST", "/v1/datasources", { name: "otel-logs", type: "opensearch", config: { baseUrl: fakeT.url } }).catch((x) => console.error(String(x).slice(0, 200)));
await A("POST", "/v1/datasources", { name: "prometheus", type: "prometheus", config: { baseUrl: fakeP.url } }).catch((x) => console.error(String(x).slice(0, 200)));

await installCoreExtensions(full.url, ftok).catch((x) => console.error("core", String(x).slice(0, 160)));
// two saved dashboards, so Dashboards and Search show real rows
const board = (id, name, panels) => ({ id, name, timeRange: { from: "now-1h", to: "now" }, updatedAt: new Date(Date.now() - 3600e3).toISOString(), panels: panels.map(([x, y, w, h], i) => ({ id: "p" + i, title: "Panel " + (i + 1), datasourceId: "x", query: {}, viz: "timeseries", x, y, w, h })) });
for (const b of [board("checkout-health", "Checkout health", [[0, 0, 6, 4], [6, 0, 6, 4], [0, 4, 12, 3]]), board("payments", "Payments latency", [[0, 0, 12, 4]])])
  await A("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:" + b.id, { value: b }).catch((x) => console.error("seed", String(x).slice(0, 160)));

const browser = await chromium.launch({ executablePath: chromiumPath() });
const ready = async (p) => { await p.waitForSelector("html[data-ready]", { timeout: 15000 }); await p.locator(".nb-route-loading").waitFor({ state: "detached", timeout: 8000 }).catch(() => {}); await p.waitForTimeout(500); };

/** On narrow screens the data toolbars fold their options behind a Filters button; open it when it is there. */
const openFilters = async (p) => { const b = p.getByTestId("toolbar-filters"); if (await b.isVisible().catch(() => false)) await b.click(); };
const scenes = {
  async signin(c) { const p = await c.anon(); await p.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: false, localLogin: true, oidc: true } })); await p.goto(c.bareUrl + "/"); await p.getByRole("button", { name: "Sign in", exact: true }).waitFor(); return p; },
  async "signin-error"(c) { const p = await c.anon(); await p.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: false, localLogin: true, oidc: false } })); await p.route("**/auth/login", (r) => r.fulfill({ status: 401, json: { code: "invalid_credentials", message: "That username and password do not match." } })); await p.goto(c.bareUrl + "/"); await p.getByLabel("Username").fill("ada"); await p.getByLabel("Password").fill("nope"); await p.getByRole("button", { name: "Sign in", exact: true }).click(); await p.getByRole("alert").waitFor(); return p; },
  async setup(c) { const p = await c.anon(); await p.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: true, localLogin: true, oidc: false } })); await p.goto(c.bareUrl + "/"); await p.getByRole("button", { name: "Create administrator" }).waitFor(); return p; },
  async home(c) { return c.page("/"); },
  async "home-empty"(c) { return c.page("/", { bare: true }); },
  async settings(c) { return c.page("/settings"); },
  async "admin-installed"(c) { return c.page("/admin/extensions"); },
  async "admin-store"(c) { return c.page("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Store" }).click(); await p.waitForTimeout(400); }); },
  async "admin-audit"(c) { return c.page("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Audit log" }).click(); await p.waitForTimeout(400); }); },
  async "admin-settings"(c) { return c.page("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Settings" }).click(); await p.waitForTimeout(400); }); },
  async "admin-empty"(c) { return c.page("/admin/extensions", { bare: true }); },
  async mine(c) { return c.page("/me/extensions"); },
  async explorer(c) { return c.page("/explorer"); },
  async "explorer-results"(c) { return c.page("/explorer", async (p) => { await p.getByTestId("query-text").fill("source=otel-logs-demo"); await p.getByTestId("run").click(); await p.getByTestId("event-row").first().waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(600); }); },
  async "explorer-open"(c) { return c.page("/explorer", async (p) => { await p.getByTestId("event-row").first().waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("row-toggle-1").click().catch(() => {}); await p.waitForTimeout(500); }); },
  async "explorer-assist"(c) { return c.page("/explorer", async (p) => { await p.getByTestId("event-row").first().waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("query-text").fill("sev"); await p.getByTestId("show-compiled").click().catch(() => {}); await p.waitForTimeout(500); }); },
  async "explorer-empty"(c) { return c.page("/explorer", async (p) => { await p.getByTestId("event-row").first().waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("query-text").fill("service:nosuchservice"); await p.getByTestId("run").click(); await p.getByTestId("no-results").waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(500); }); },
  async "explorer-error"(c) { return c.page("/explorer", async (p) => { await p.getByTestId("query-text").fill("source=((("); await p.getByTestId("run").click(); await p.waitForTimeout(900); }); },
  async metrics(c) { return c.page("/metrics"); },
  async "metrics-results"(c) { return c.page("/metrics", async (p) => { await p.getByTestId("metrics-chart").waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("filter-add-open").click().catch(() => {}); await p.getByTestId("filter-label").selectOption("service").catch(() => {}); await p.getByTestId("filter-value").fill("checkout").catch(() => {}); await p.getByTestId("filter-add").click().catch(() => {}); await p.waitForTimeout(1200); }); },
  async "metrics-promql"(c) { return c.page("/metrics", async (p) => { await p.getByTestId("metrics-chart").waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("edit-promql").click().catch(() => {}); await p.waitForTimeout(600); }); },
  async traces(c) { return c.page("/traces"); },
  async "traces-results"(c) { return c.page("/traces", async (p) => { await p.getByTestId("trace-results").waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(500); }); },
  async "traces-services"(c) { return c.page("/traces", async (p) => { await p.getByRole("tab", { name: "Services" }).click(); await p.getByTestId("red-table").waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(500); }); },
  async "trace-detail"(c) { return c.page("/traces", async (p) => { await p.getByTestId("trace-results").waitFor({ timeout: 8000 }); await p.getByTestId("trace-open-0").click(); await p.getByTestId("trace-title").waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(700); }); },
  async "filters-open"(c) { return c.page("/metrics", async (p) => { await openFilters(p); await p.waitForTimeout(400); }); },
  async "metrics-instant"(c) { return c.page("/metrics", async (p) => { await openFilters(p); await p.getByTestId("options").click().catch(() => {}); await p.getByTestId("mode-instant").click(); await p.waitForTimeout(900); }); },
  async "metrics-error"(c) { return c.page("/metrics", async (p) => { await p.getByTestId("metrics-chart").waitFor({ timeout: 8000 }).catch(() => {}); await p.getByTestId("edit-promql").click(); await p.getByTestId("query-text-A").fill("boom"); await p.getByTestId("run").click(); await p.waitForTimeout(900); }); },
  async "range-custom"(c) { return c.page("/explorer", async (p) => { await openFilters(p); await p.getByTestId("range-custom").click(); await p.waitForTimeout(400); }); },
  async dashboards(c) { return c.page("/dashboards"); },
  async search(c) { return c.page("/search"); },
  async "search-results"(c) { return c.page("/search", async (p) => { await p.getByRole("combobox").fill("checkout"); await p.waitForTimeout(400); }); },
  async "dashboards-new"(c) { return c.page("/dashboards", async (p) => { await p.getByTestId("db-new").first().click(); await p.waitForTimeout(400); }); },
  async "dashboard-view"(c) { return c.page("/dashboards/checkout-health"); },
  async datasources(c) { return c.page("/settings/datasources", async (p) => { await p.getByTestId("ds-test-otel-logs").click().catch(() => {}); await p.waitForTimeout(800); }); },
  async "datasources-menu"(c) { return c.page("/settings/datasources", async (p) => { await p.getByTestId("ds-menu-otel-logs").click(); await p.waitForTimeout(300); }); },
  async "datasources-add"(c) { return c.page("/settings/datasources", async (p) => { await p.getByTestId("ds-add").click(); await p.waitForTimeout(500); }); },
  async "sample-data"(c) { return c.page("/sample-data"); },
  async hello(c) { return c.page("/hello"); },
  async "not-found"(c) { return c.page("/no/such/page"); },
  async palette(c) { return c.page("/", async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(500); }); },
  async "palette-typed"(c) { return c.page("/", async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(400); await p.keyboard.type("ext"); await p.waitForTimeout(400); }); },
  async "agent-open"(c) { return c.page("/", async (p) => { await mockAgent(p); await p.getByRole("button", { name: "Open agent panel" }).click().catch(() => {}); await p.waitForTimeout(500); }); },
  async "agent-approval"(c) { return c.page("/", async (p) => { await mockAgent(p); await p.getByRole("button", { name: "Open agent panel" }).click(); await p.getByLabel("Message").fill("Approve the hello extension for my team"); await p.getByRole("button", { name: "Send", exact: true }).click(); await p.locator("[data-approval]").waitFor({ timeout: 8000 }).catch(() => {}); await p.waitForTimeout(400); }); },
  async "agent-max"(c) { return c.page("/explorer", async (p) => { await mockAgent(p); await p.getByRole("button", { name: "Open agent panel" }).click(); await p.getByRole("button", { name: /maximi[sz]e/i }).first().click().catch(() => {}); await p.waitForTimeout(500); }); },
  async "nav-collapsed"(c) { return c.page("/", async (p) => { await p.evaluate(() => window.nebula.commands.run("layout.nav.toggle", {}).catch(() => {})); await p.waitForTimeout(500); }); },
};

const tokens = {};
async function ctxFor(width, theme) {
  const base = { width, height: width <= 480 ? 844 : 900 };
  const mk = async (srvUrl, srvKey) => {
    if (!tokens[srvKey]) tokens[srvKey] = (await httpLogin(srvUrl, "admin", "acme")).token;
    const context = await browser.newContext({ viewport: base, colorScheme: theme, deviceScaleFactor: 1 });
    await context.addInitScript(([t, th]) => { try { sessionStorage.setItem("nebula.token", t); localStorage.setItem("nebula.theme", th); } catch {} }, [tokens[srvKey], theme]);
    await captureRoots(context, { forceOpen: true }); // closed shadow roots stay reachable for locators
    return context;
  };
  const owned = [];
  return {
    bareUrl: bare.url,
    async anon() { const context = await browser.newContext({ viewport: base, colorScheme: theme }); await context.addInitScript((th) => { try { localStorage.setItem("nebula.theme", th); } catch {} }, theme); owned.push(context); return context.newPage(); },
    async page(path, act) {
      let bareMode = false; if (act && typeof act === "object") { bareMode = !!act.bare; act = null; }
      const srv = bareMode ? bare : full;
      const context = await mk(srv.url, bareMode ? "bare" : "full"); owned.push(context);
      const p = await context.newPage(); await p.goto(srv.url + path); await ready(p); if (act) await act(p); return p;
    },
    async close() { for (const c of owned) await c.close(); },
  };
}

let n = 0;
try {
  for (const w of WIDTHS) for (const theme of THEMES) {
    for (const [name, fn] of Object.entries(scenes)) {
      if (only.length && !only.some((o) => name === o || name.startsWith(o))) continue;
      const c = await ctxFor(w, theme);
      try { const p = await fn(c); await p.screenshot({ path: join(out, `${name}-${theme}-${w}.png`) }); n++; }
      catch (e) { console.error(`FAIL ${name} ${theme} ${w}: ${String(e.message).split("\n")[0]}`); }
      await c.close();
    }
  }
} finally {
  await browser.close(); await full.stop(); await bare.stop(); await fakeT.stop(); await fakeP.stop();
}
console.log(`${n} screenshots in ${out}`);
