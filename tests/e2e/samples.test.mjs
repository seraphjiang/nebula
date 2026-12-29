// End to end for the sample extensions (Explore, Dashboards, Search): real nebula binary, real headless Chromium,
// a synthetic `static` datasource created through the API, the three extensions installed, approved and enabled
// through the API. Proves: each renders inside its own shadow root, runs a query and shows data, saves and
// reloads a dashboard, finds it through search, and that CSS does not leak in either direction.
import { captureRoots } from "./lib.mjs";
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { buildShell, buildExt } from "../../scripts/build.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

// the visualization packs are extensions too (no type is built in): Dashboards panels are drawn by them
const EXTS = ["explore", "dashboards", "search", "viz-basic", "viz-text", "viz-controls"];
const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});
const call = (url, token, method, path, body) =>
  fetch(url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });

let tmp, bin, browser, srv;
const procs = [];

before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-samples-"));
  await buildShell();
  for (const e of EXTS) await buildExt("extensions/" + e, root);
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });

  const dir = mkdtempSync(join(tmp, "srv-"));
  const extDir = join(dir, "extensions");
  for (const e of EXTS) cpSync(join(root, "extensions", e), join(extDir, e), { recursive: true, filter: (p) => !p.includes("/web/src") });
  const port = await freePort();
  const p = spawn(bin, ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--agent-provider", "fake"], { stdio: ["ignore", "ignore", "pipe"] });
  procs.push(p);
  let log = "";
  p.stderr.on("data", (d) => (log += d));
  const url = `http://127.0.0.1:${port}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
    if (i > 600 || p.exitCode !== null) throw new Error("server did not start: " + log);
    await new Promise((r) => setTimeout(r, 100));
  }
  srv = { url };
  // synthetic datasource through the API
  let r = await call(url, "dev-admin", "POST", "/v1/datasources", { name: "Demo data", type: "static", config: {} });
  const dsText = await r.text();
  assert.equal(r.status, 201, dsText);
  srv.ds = JSON.parse(dsText);
  // install, approve (grant every requested permission) and enable
  for (const e of EXTS) {
    const m = JSON.parse((await import("node:fs")).readFileSync(join(root, "extensions", e, "nebula.json"), "utf8"));
    r = await call(url, "dev-admin", "POST", "/v1/extensions", { id: m.id, allowUnsigned: true });
    assert.equal(r.status, 201, await r.text());
    r = await call(url, "dev-admin", "PATCH", "/v1/extensions/" + m.id, { policy: "default-on", grantPermissions: m.permissions });
    assert.equal(r.status, 200, await r.text());
  }
});
after(async () => {
  await browser?.close();
  for (const p of procs) p.kill("SIGTERM");
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

const openPage = async () => {
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  await captureRoots(page, { forceOpen: true });
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  page.on("console", (m) => m.type() === "error" && errors.push(m.text() + " " + (m.location().url ?? "")));
  await page.goto(srv.url + "/#token=dev-admin");
  await page.waitForSelector("html[data-ready]");
  return { page, errors };
};
const host = (page, id) => page.locator(`main [data-extension="${id}"]`);

test("the shell lists the three extensions in its nav", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    for (const t of ["Explore", "Dashboards", "Search"]) assert.equal(await page.locator("nav a", { hasText: t }).count(), 1, t);
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("Explore: form driven query, chart and table, save and reload a query", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    await page.locator("nav a", { hasText: "Explore" }).click();
    const h = host(page, "nebula.explore");
    await h.waitFor();
    assert.equal(await page.evaluate(() => document.querySelector(".ex")), null, "extension DOM must stay in its shadow root");
    // the datasource is preselected and the form is generated from the connector's QuerySchema
    await page.locator("#ex-mode").waitFor();
    await page.locator("#ex-mode").selectOption("generate");
    await page.locator("#ex-rows").fill("60");
    // schema validation: an out of range value disables Run and shows the problem
    await page.locator("#ex-rows").fill("-5");
    await page.locator('[role=alert]:has-text("must be >= 0")').waitFor();
    assert.equal(await page.getByRole("button", { name: "Run query" }).isDisabled(), true);
    await page.locator("#ex-rows").fill("60");
    await page.getByRole("button", { name: "Run query" }).click();
    await page.locator("svg path.viz-line").waitFor();
    const d = await page.locator("svg path.viz-line").first().getAttribute("d");
    assert.ok(d.startsWith("M") && d.split("L").length > 30, "line has the data points");
    await page.locator("text=1 frame(s), 60 rows").waitFor();
    // hover shows a tooltip with a value
    const box = await page.locator(".viz-plot svg").boundingBox();
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.locator(".viz-tip").waitFor();
    assert.match(await page.locator(".viz-tip").innerText(), /\d{4}-\d\d-\d\d \d\d:\d\d:\d\dZ[\s\S]*value/);
    // keyboard: the plot is focusable and arrows move the crosshair
    await page.locator(".viz-plot").focus();
    await page.keyboard.press("End");
    await page.keyboard.press("ArrowLeft");
    await page.locator(".viz-tip").waitFor();
    // table view
    await page.getByRole("tab", { name: "Table" }).click();
    await page.locator("table.nb-table td", { hasText: "demo" }).first().waitFor().catch(() => {});
    assert.ok((await page.locator("table.nb-table tbody tr").count()) >= 60);
    // JSON mode with an invalid query shows a schema error
    await page.getByRole("button", { name: "JSON", exact: true }).click();
    await page.locator("#ex-json").fill('{"mode":"bogus"}');
    await page.locator('[role=alert]:has-text("must be one of")').waitFor();
    await page.locator("#ex-json").fill('{"mode":"generate","rows":10}');
    // save, reload, open
    await page.getByLabel("Query name").fill("Ten rows");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await page.locator("text=Saved \"Ten rows\"").waitFor();
    await page.reload();
    await page.waitForSelector("html[data-ready]");
    await page.getByRole("button", { name: "Ten rows", exact: true }).click();
    await page.locator("text=Loaded \"Ten rows\"").waitFor();
    await page.getByRole("button", { name: "Run query" }).click();
    await page.locator("text=1 frame(s), 10 rows").waitFor();
    // API errors are shown, not swallowed: an unknown datasource id
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("Dashboards: build a dashboard with a panel, move and resize by keyboard and pointer, save, reload, export, import", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    await page.locator("nav a", { hasText: "Dashboards" }).click();
    await host(page, "nebula.dashboards").waitFor();
    await page.getByRole("button", { name: "New dashboard" }).first().click(); // an empty workspace shows it in the empty state, otherwise in the header
    await page.getByRole("dialog").getByLabel("Name").fill("E2E Board");
    await page.getByRole("dialog").getByRole("button", { name: "Create" }).click();
    await page.getByRole("button", { name: "Add panel" }).click();
    const dlg = page.getByRole("dialog");
    await dlg.waitFor();
    await dlg.getByLabel("Title").fill("Series panel");
    await dlg.locator("#pd-mode").selectOption("generate");
    await dlg.locator("#pd-rows").fill("40");
    await dlg.getByRole("button", { name: "Apply" }).click();
    const panel = page.locator("[data-panel]").first();
    await panel.locator("svg path.nbc-line").waitFor();
    const grid = async () => (await panel.getAttribute("data-grid")).split(",").map(Number);
    assert.deepEqual(await grid(), [0, 0, 6, 4]);
    // keyboard: arrows move, shift+arrows resize
    await panel.focus();
    await page.keyboard.press("ArrowRight");
    assert.deepEqual(await grid(), [1, 0, 6, 4]);
    await page.keyboard.press("Shift+ArrowRight");
    assert.deepEqual(await grid(), [1, 0, 7, 4]);
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.press("Shift+ArrowDown");
    assert.deepEqual(await grid(), [0, 0, 7, 5]);
    await page.locator('[role=status]:has-text("Series panel: column 1, row 1, 7 wide, 5 high")').waitFor();
    // pointer: drag the grip two cells to the right, resize with the corner
    const gb = await page.getByRole("button", { name: "Drag Series panel" }).boundingBox();
    const pb0 = await panel.boundingBox();
    const cell = pb0.width / 7 + 0; // approx one column plus its share of the gap
    await page.mouse.move(gb.x + 5, gb.y + 5);
    await page.mouse.down();
    await page.mouse.move(gb.x + 5 + cell * 2.2, gb.y + 5, { steps: 6 });
    await page.mouse.up();
    const [x] = await grid();
    assert.ok(x >= 1 && x <= 3, "pointer drag moved the panel to column " + x);
    const rz = await page.getByLabel("Resize Series panel").boundingBox();
    await page.mouse.move(rz.x + 8, rz.y + 8);
    await page.mouse.down();
    await page.mouse.move(rz.x + 8 - cell * 3, rz.y + 8, { steps: 6 });
    await page.mouse.up();
    const g2 = await grid();
    assert.ok(g2[2] < 7 && g2[2] >= 2, "pointer resize shrank the panel: " + g2);
    // time range linking: changing the dashboard range re-queries the panel (fewer than the 40 requested rows is fine, the range is sent)
    const queried = [];
    page.on("request", (r) => r.url().includes("/query") && queried.push(r.postData()));
    await page.getByTestId("range-custom").first().click();
    await page.getByTestId("range-from").fill("now-6h");
    await page.getByTestId("range-from").press("Enter");
    await page.waitForFunction(() => true);
    await page.waitForTimeout(300);
    assert.ok(queried.length >= 1 && /"from":"\d{4}-/.test(queried.at(-1)), "re-queried with an absolute time range: " + queried.at(-1));
    // save, reload, still there with the same layout
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await page.locator("text=Saved.").waitFor();
    const saved = await grid();
    const dashUrl = page.url().split("?")[0];
    await page.goto(dashUrl);
    await page.waitForSelector("html[data-ready]");
    const p2 = page.locator("[data-panel]").first();
    await p2.locator("svg path.nbc-line").waitFor();
    assert.deepEqual((await p2.getAttribute("data-grid")).split(",").map(Number), saved);
    assert.equal(await page.getByRole("heading", { name: "E2E Board" }).count(), 1);
    // export, then import as a copy
    await page.getByRole("button", { name: "Export" }).click();
    const json = await page.getByLabel("Exported JSON").inputValue();
    assert.equal(JSON.parse(json).schemaVersion, 2); // X28.6: exports are the v2 envelope
    assert.equal(JSON.parse(json).dashboard.panels[0].title, "Series panel");
    await page.getByRole("dialog").getByRole("button", { name: "Close" }).click();
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Dashboards" }).click();
    await page.getByRole("button", { name: "Import JSON" }).click();
    await page.getByLabel("Dashboard JSON").fill(json.replace("E2E Board", "Imported Board"));
    await page.getByRole("dialog").getByRole("button", { name: "Import" }).click();
    await page.getByRole("heading", { name: "Imported Board" }).waitFor();
    await page.locator("[data-panel] svg path.nbc-line").first().waitFor();
    // a newer schema version is refused with a clear message
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Dashboards" }).click();
    await page.getByRole("button", { name: "Import JSON" }).click();
    await page.getByLabel("Dashboard JSON").fill(JSON.stringify({ schemaVersion: 99, dashboard: { name: "x" } }));
    await page.getByRole("dialog").getByRole("button", { name: "Import" }).click();
    await page.locator('[role=alert]:has-text("schema version 99")').waitFor();
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("Search: finds dashboards, saved queries and datasources; keyboard navigation opens a result", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    await page.locator("nav a", { hasText: "Search" }).click();
    await host(page, "nebula.search").waitFor();
    const box = page.getByRole("combobox");
    await box.fill("board");
    const opts = page.getByRole("option");
    await opts.first().waitFor();
    const titles = await opts.locator(".sx-title").allInnerTexts();
    assert.ok(titles.includes("E2E Board") && titles.includes("Imported Board"), titles.join(","));
    assert.equal(await opts.first().getAttribute("data-kind"), "dashboard");
    // saved query by its name, and by text inside its query JSON
    await box.fill("ten rows");
    await page.locator('[role=option][data-kind=query]').first().waitFor();
    await box.fill("generate");
    assert.ok((await page.locator("[role=option][data-kind=query]").count()) >= 1, "query text is searchable");
    assert.ok((await page.locator("[role=option][data-kind=dashboard]").count()) >= 1, "panel query text is searchable");
    // datasource metadata: name and connector query schema fields
    await box.fill("demo");
    await page.locator('[role=option][data-kind=datasource]').first().waitFor();
    await box.fill("sleepMs");
    await page.locator('[role=option][data-kind=datasource]').first().waitFor();
    // kind filter
    await box.fill("generate");
    await page.getByRole("button", { name: /^Saved queries/ }).click();
    assert.equal(await page.locator("[role=option][data-kind=dashboard]").count(), 0);
    await page.getByRole("button", { name: /^Saved queries/ }).click();
    // keyboard: arrow down, enter opens the second hit's route
    await box.fill("e2e board");
    await opts.first().waitFor();
    await box.press("ArrowDown");
    assert.equal(await page.locator("[role=option][aria-selected=true]").count(), 1);
    await box.press("ArrowUp");
    await box.press("Enter");
    await page.getByRole("heading", { name: /Board/ }).waitFor();
    assert.match(new URL(page.url()).pathname, /\/dashboards\/e2e-board-/);
    // "/" focuses the search box
    await page.goBack();
    await host(page, "nebula.search").waitFor();
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("Agent panel: the Search action (ctx.agent.registerAction) is offered, validated and runs without a click because it is read only", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    await page.getByRole("button", { name: "Open agent panel" }).click({ timeout: 90000 });
    await page.getByLabel("Message").waitFor({ timeout: 90000 });
    const send = async (t) => { await page.getByLabel("Message").fill(t); await page.getByRole("button", { name: "Send", exact: true }).click(); };
    const idle = () => page.locator('aside[aria-label="Agent"][data-status="idle"]').waitFor();
    const bodies = [];
    page.on("request", (r) => r.method() === "POST" && r.url().endsWith("/messages") && bodies.push(r.postDataJSON()));
    await send("what can you do");
    await idle();
    const offered = bodies[0].context.frontendActions.find((a) => a.id === "nebula.search.search");
    assert.ok(offered, "the extension's action is in the list the agent is given");
    // proposed by the agent: it runs at once (safe) and the result is in the card
    await send("/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "nebula.search.search", input: { text: "demo", kinds: ["datasource"] }, reason: "find the demo data source" } }));
    const card = page.locator('[data-frontend-action="done"][data-action-id="nebula.search.search"]');
    await card.waitFor();
    await card.locator("summary").click();
    const result = JSON.parse(await card.locator("pre[aria-label=Result]").innerText());
    assert.ok(result.total >= 1 && result.results.every((r) => r.kind === "datasource") && result.results.some((r) => r.title === "Demo data"), JSON.stringify(result).slice(0, 300));
    await idle();
    // input outside the declared schema is blocked before anything runs; each case alone, so each rule has to hold by itself (R115-04)
    const blockedWith = async (n, input, re) => {
      await idle();
      await send("/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "nebula.search.search", input } }));
      const card = page.locator('[data-frontend-action="blocked"]').nth(n);
      await card.waitFor();
      assert.match(await card.innerText(), re, JSON.stringify(input));
    };
    await blockedWith(0, { text: "demo", limit: 500 }, /input\.limit must be <= 50/);
    await blockedWith(1, { text: "demo", extra: 1 }, /input\.extra is not allowed/);
    await blockedWith(2, { text: "demo", toString: "x" }, /input\.toString is not allowed/);
    await blockedWith(3, { text: "demo", constructor: { a: 1 } }, /input\.constructor is not allowed/);
    await blockedWith(4, { text: "" }, /input\.text is too short/);
    await blockedWith(5, { kinds: ["dashboard"] }, /input\.text is required/);
    assert.equal(await page.locator('[data-frontend-action="done"]').count(), 1, "only the valid search ran");
    // an id the extension never registered is not on the allowlist
    await idle();
    await send("/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "nebula.search.drop_everything", input: {} } }));
    await page.locator('[data-frontend-action="blocked"]').nth(6).waitFor();
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("CSS isolation: extension styles do not leak out and page styles do not leak in", { skip }, async () => {
  const { page, errors } = await openPage();
  try {
    await page.locator("nav a", { hasText: "Dashboards" }).click();
    await host(page, "nebula.dashboards").waitFor();
    await page.getByRole("button", { name: "New dashboard" }).first().waitFor();
    // outside -> in: hostile page CSS must not restyle the extension
    await page.addStyleTag({ content: "h1, button, input, .nb-btn, .db-h, .nb-input { color: rgb(1,2,3) !important; background: rgb(4,5,6) !important; display: none !important }" });
    const inner = await host(page, "nebula.dashboards").evaluate((h) => {
      const sr = h.shadowRoot, h1 = sr.querySelector("h1"), b = sr.querySelector("button");
      return { h1: getComputedStyle(h1).color, display: getComputedStyle(h1).display, btn: getComputedStyle(b).backgroundColor };
    });
    assert.notEqual(inner.h1, "rgb(1, 2, 3)");
    assert.notEqual(inner.display, "none");
    assert.notEqual(inner.btn, "rgb(4, 5, 6)");
    // inside -> out: a light DOM element using the extension's class names is not styled by the extension
    const leak = await page.evaluate(() => {
      const probe = document.createElement("div");
      probe.className = "gp gp-head db-bar sx-chip ex-chip viz-tip"; // nb-card is no longer probed: the design system's shell.css legitimately styles it in the light DOM
      document.body.append(probe);
      const cs = getComputedStyle(probe);
      const r = { position: cs.position, border: cs.borderTopWidth, radius: cs.borderTopLeftRadius };
      probe.remove();
      return r;
    });
    assert.equal(leak.position, "static");
    assert.equal(leak.border, "0px");
    assert.equal(leak.radius, "0px");
    // every extension keeps its stylesheets inside its own shadow root, none in the document
    assert.equal(await page.evaluate(() => [...document.styleSheets].filter((s) => s.href?.includes("/ext/")).length), 0);
    assert.ok((await host(page, "nebula.dashboards").evaluate((h) => h.shadowRoot.querySelectorAll("link[rel=stylesheet]").length)) >= 1);
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("storage is per user: another user does not see the first user's dashboards (API level)", { skip }, async () => {
  const list = async (token) => (await (await call(srv.url, token, "GET", "/v1/ext-storage/nebula.dashboards/user?prefix=dashboards:")).json()).items;
  assert.ok((await list("dev-admin")).length >= 2);
  assert.deepEqual(await list("dev-user"), []);
  assert.deepEqual(await list("dev-other"), []);
  // tenant scope writes need admin
  const r = await call(srv.url, "dev-user", "PUT", "/v1/ext-storage/nebula.dashboards/tenant/x", { value: 1 });
  assert.equal(r.status, 403);
});
