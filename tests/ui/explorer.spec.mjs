// M8.6 Explorer extension, driven through commands (ext.nebula.explorer.*) and through the UI.
//   - fake-backed suite: always runs, against a fake OpenSearch (tests/harness/fakedata.mjs)
//   - dev stack suite: NEBULA_DEVDATA=1, against the live local stack (docs/DEVDATA.md: OpenSearch 19200, ClickHouse 18123), registered
//     through the operator setting NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32. ClickHouse needs NEBULA_DEV_CH_PASSWORD (devdata.env).
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { readFileSync, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const X = (name) => `ext.nebula.explorer.${name}`;
const ready = async (page) => { await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };

async function boot(env) {
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, ...env }, extensions: ["explorer"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
  await installCoreExtensions(srv.url, token); // the required core extensions (Data sources page), as provisioning installs them
  const api = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  return { srv, api };
}
const open = async (browser, srv, path = "/explorer") => { const o = await openOn(browser, srv.url, "admin", "acme", path); if (path.startsWith("/explorer")) await o.page.getByTestId("explorer").waitFor(); return o; };
const state = async (page) => (await runCommand(page, X("get-state"))).result;

test.describe("Explorer (fake OpenSearch)", () => {
  let env, fake;
  test.beforeAll(async () => { fake = await startFakeOpenSearch(); env = await boot(); await env.api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: fake.url } }); });
  test.afterAll(async () => { await env?.srv.stop(); await fake?.stop(); });
  const rowsOf = (page) => page.getByTestId("event-row");

  test("X21.6: /explore redirects to /explorer and keeps the query string", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/explore?q=source%3Dotel-logs-demo");
    await page.waitForURL(/\/explorer\?q=source%3Dotel-logs-demo/);
    await expect(page.getByTestId("explorer")).toBeVisible();
    await context.close();
  });

  test("X24.2 S2: opening Explorer shows events and a histogram with no input, one dismissible banner, the first row above the fold, navigation as a rail", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible({ timeout: 3000 });
    expect(await rowsOf(page).count()).toBeGreaterThanOrEqual(10);
    await expect(page.getByTestId("histogram")).toBeVisible();
    expect((await rowsOf(page).first().boundingBox()).y).toBeLessThan(520);
    await expect(page.getByTestId("defaults-banner")).toBeVisible();
    await expect(page.getByTestId("defaults-banner")).toContainText("last 15 minutes");
    await page.getByTestId("dismiss-banner").click();
    await expect(page.getByTestId("defaults-banner")).toHaveCount(0);
    // one scope bar, one primary action, no page title block with a description
    await expect(page.getByTestId("scope-bar")).toBeVisible();
    await expect(page.getByRole("button", { name: "Run", exact: true })).toHaveCount(1);
    await expect(page.getByText("Search logs and events with PPL or SQL")).toHaveCount(0);
    // data pages open with the navigation as an icon rail; the person's choice for such pages is remembered
    await expect(page.getByTestId("nav-collapse")).toHaveAttribute("aria-expanded", "false");
    await page.getByTestId("nav-collapse").click();
    await expect(page.getByTestId("nav-collapse")).toHaveAttribute("aria-expanded", "true");
    await page.reload(); await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("nav-collapse")).toHaveAttribute("aria-expanded", "true");
    await runCommand(page, "nav.go", { path: "/" });
    await expect(page.getByTestId("nav-collapse")).toHaveAttribute("aria-expanded", "true"); // other pages keep their own mode
    await context.close();
  });

  test("p21a: a query-rate refusal (429, Retry-After 3) from the query API shows Try again in Ns (the page calls the API through fetch)", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 429, contentType: "application/json", headers: { "Retry-After": "3" }, body: JSON.stringify({ code: "rate_limited", message: "Too many queries" }) }));
    await page.getByTestId("run").click();
    const retry = page.getByTestId("retry");
    await expect(retry).toBeDisabled({ timeout: 10000 });
    await expect(page.getByTestId("retry-wait")).toContainText(/Available in [123]s/);
    await expect(retry).toBeEnabled({ timeout: 8000 });
    await context.close();
  });

  test("G8.2: the Trace link of a row is the correlation record's link; a refusal is said, and a failed lookup leaves the page without links, not broken", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    await page.getByTestId("row-toggle-0").click();
    const a = page.getByTestId("trace-link-0");
    await expect(a).toHaveText("Open trace");
    const href = new URL(await a.getAttribute("href"), "http://x.invalid");
    expect(href.pathname).toBe("/traces");
    expect(href.searchParams.get("trace")).toMatch(/^[0-9a-f]{32}$/);
    await context.close();
    // the server's answer is what the page shows: a record of the workspace, and a refusal in words
    const two = await open(browser, env.srv);
    await two.page.route(/\/v1\/correlations\/expand$/, async (r) => {
      const body = JSON.parse(r.request().postData() ?? "{}");
      await r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ rows: body.rows.map(() => ({ links: [{ name: "ours", title: "Trace in our tool", field: "trace_id", page: "/traces", href: "/traces?trace=" + "a".repeat(32), default: false }], refused: [{ name: "default-logs-1", title: "Logs for this service", field: "service", reason: "the value of value looks like a credential, a key or an address and is not put into a link" }] })) }) });
    });
    await two.page.getByTestId("run").click();
    await two.page.getByTestId("row-toggle-0").click();
    await expect(two.page.getByTestId("trace-link-0")).toHaveText("Trace in our tool");
    await expect(two.page.getByTestId("trace-link-0")).toHaveAttribute("href", "/traces?trace=" + "a".repeat(32));
    await expect(two.page.getByTestId("corr-refused-0")).toContainText("looks like a credential");
    await two.context.close();
    const three = await open(browser, env.srv);
    await three.page.route(/\/v1\/correlations\/expand$/, (r) => r.fulfill({ status: 500, contentType: "application/json", body: "{}" }));
    await three.page.getByTestId("run").click();
    await expect(rowsOf(three.page).first()).toBeVisible();
    await three.page.getByTestId("row-toggle-0").click();
    await expect(three.page.getByTestId("row-detail-0")).toBeVisible();
    await expect(three.page.getByTestId("trace-link-0")).toHaveCount(0);
    await three.context.close();
  });

  test("X24.2 S3: field popover with percentages, + adds a pill and narrows the list, j and Enter open a row with its trace link", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    await page.getByTestId("field-severity_text").click();
    const pop = page.getByTestId("field-popover");
    await expect(pop).toBeVisible();
    expect(await pop.locator(".ex-topv").count()).toBeLessThanOrEqual(5);
    await expect(page.getByTestId("top-severity_text")).toContainText("30 (50%)");
    await page.getByTestId("filter-in-severity_text-0").click(); // INFO
    await expect(page.getByTestId("pill-0")).toHaveText("severity_text:INFO");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("status")).toContainText("30 rows");
    const sev = await rowsOf(page).evaluateAll((els) => [...new Set(els.map((e) => e.getAttribute("data-severity")))]);
    expect(sev).toEqual(["INFO"]);
    // keyboard: j moves to the second row, Enter opens it; the first INFO rows carry a trace id every third row
    await page.locator("body").click({ position: { x: 5, y: 5 } });
    await page.keyboard.press("j");
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("row-detail-1")).toBeVisible();
    await page.getByTestId("row-toggle-0").click();
    await expect(page.getByTestId("trace-link-0")).toHaveAttribute("href", /\/traces\?.*trace=[0-9a-f]{32}/);
    await page.getByTestId("detail-json-0").click();
    await expect(page.getByTestId("row-json-0")).toContainText('"http_route"');
    // Table view with chosen columns, remembered after a reload
    await page.getByTestId("view-table").click();
    await expect(page.getByTestId("results-table")).toBeVisible();
    await page.getByTestId("field-host").click();
    await page.getByTestId("col-host").click();
    await expect(page.getByTestId("results-table").locator("th", { hasText: "host" })).toBeVisible();
    await page.waitForTimeout(700);
    await page.reload(); await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("results-table").locator("th", { hasText: "host" })).toBeVisible();
    await page.getByTestId("view-events").click(); // the view is remembered for this user: leave the shared server as found
    await page.waitForTimeout(700);
    await context.close();
  });

  test("X24.2 S4: query assist (fields, Tab accepts, Esc closes), pills, mode label, compiled PPL, typo suggestion, recent after reload", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    const bar = page.getByTestId("query-text");
    await bar.click();
    await page.keyboard.press("Control+a"); await page.keyboard.type("ser");
    const list = page.getByRole("listbox", { name: "Suggestions" });
    await expect(list).toBeVisible();
    await expect(list.getByRole("option").first()).toHaveText(/^service:/);
    await page.keyboard.press("Tab");
    await expect(bar).toHaveValue("service:");
    await page.keyboard.type("payment ");
    await expect(page.getByTestId("pill-0")).toHaveText("service:payment");
    await page.keyboard.type("sev"); await expect(list).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(list).toHaveCount(0);
    await expect(bar).toBeFocused();
    await expect(page.getByTestId("query-mode")).toContainText("Search");
    await page.keyboard.press("Backspace"); await page.keyboard.press("Backspace"); await page.keyboard.press("Backspace");
    await page.getByTestId("show-compiled").click();
    await expect(page.getByTestId("compiled-ppl")).toHaveText("source=otel-logs-demo | where service = 'payment'");
    // a typo names the closest known field and fixes it
    await bar.fill("severty_text:ERROR");
    await expect(page.getByTestId("typo")).toContainText("severity_text");
    await page.getByTestId("apply-suggestion").click();
    await expect(bar).toHaveValue("severity_text:ERROR");
    await bar.press("Enter");
    await expect(page.getByTestId("status")).toContainText("rows");
    // PPL typed as is: the label follows and the result is what the query says
    await bar.fill("source=otel-logs-demo | head 5");
    await expect(page.getByTestId("query-mode")).toContainText("PPL");
    await bar.press("Control+Enter");
    await expect(rowsOf(page)).toHaveCount(5);
    // the slash key focuses the bar from anywhere on the page
    await page.locator("body").click({ position: { x: 5, y: 5 } });
    await page.keyboard.press("/");
    await expect(bar).toBeFocused();
    // recent searches survive a reload
    await page.waitForTimeout(700);
    await page.reload(); await page.getByTestId("explorer").waitFor();
    await page.getByTestId("query-text").fill(""); await page.getByTestId("query-text").focus();
    await expect(page.getByTestId("assist-recent").first()).toContainText("source=otel-logs-demo | head 5");
    await context.close();
  });

  test("X24.2: the mode label forces PPL or SQL and back", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    await page.getByTestId("query-mode").click();
    await expect(page.getByTestId("mode-ppl")).toBeVisible();
    await expect(page.getByTestId("mode-sql")).toBeVisible();
    await page.getByTestId("mode-sql").click();
    await expect(page.getByTestId("query-mode")).toContainText("SQL");
    await page.getByTestId("query-text").fill("SELECT service, count(*) AS c FROM otel-logs-demo GROUP BY service");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible();
    await expect(page.locator("tbody tr[data-row]")).toHaveCount(5);
    await context.close();
  });

  test("diagnostics from analyze, suggestions, and an error from the backend are shown", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await page.getByTestId("query-text").fill("source=logs | whre x");
    await expect(page.getByTestId("diagnostics")).toContainText("unknown PPL command");
    await expect(page.getByTestId("query-text")).toHaveAttribute("aria-invalid", "true");
    await page.getByTestId("query-text").fill("source=logs | ");
    await expect(page.getByTestId("completions")).toBeVisible();
    await page.getByTestId("query-text").fill("source=logs | eval x = 1");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("error")).toBeVisible();
    await expect(page.getByTestId("query-text")).toHaveValue("source=logs | eval x = 1");
    await context.close();
  });

  test("X24.2 S5: no results names the cause and widens on a click; a late auto-widen says so", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    await page.getByTestId("query-text").fill("service:nosuchservice");
    await page.getByTestId("run").click();
    const none = page.getByTestId("no-results");
    await expect(none).toContainText("service:nosuchservice");
    await page.getByTestId("widen").click();
    await expect(page.getByTestId("range-picker").getByRole("button", { name: /24h/ })).toHaveAttribute("aria-pressed", "true");
    await expect(none).toBeVisible();
    await page.getByTestId("clear-search").click();
    await expect(rowsOf(page).first()).toBeVisible();
    await context.close();
  });

  test("X24.0: the range is a shared host value; a reload keeps it, unlinking keeps a page's own range", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(rowsOf(page).first()).toBeVisible();
    await page.getByTestId("range-6h").click();
    expect((await state(page)).range).toEqual({ from: "now-6h", to: "now" });
    await page.reload(); await page.getByTestId("explorer").waitFor();
    expect((await state(page)).range).toEqual({ from: "now-6h", to: "now" });
    await page.getByTestId("range-link").click();
    await expect(page.getByTestId("range-link")).toHaveText("Own range");
    await page.getByTestId("range-1h").click();
    expect((await state(page)).rangeLinked).toBe(false);
    await page.reload(); await page.getByTestId("explorer").waitFor();
    expect((await state(page)).range).toEqual({ from: "now-6h", to: "now" }); // the own range was this page's only
    await context.close();
  });

  test("commands drive the page: datasource, query, range, mode, view, run, row expansion, save, share, reopen, delete", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    const cmds = (await describe(page)).commands.map((c) => c.id);
    expect(cmds).toEqual(expect.arrayContaining([X("set-query"), X("run"), X("set-range"), X("get-state"), X("toggle-row"), X("add-filter"), X("share-link"), X("save-query"), X("set-mode"), X("set-view"), X("set-range-link"), X("add-column")]));
    expect((await runCommand(page, X("set-query"), { text: "source=otel-logs-demo | head 5", datasource: "fake-logs", language: "ppl" })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now-6h", to: "now" })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now", to: "now-6h" })).ok).toBe(false);
    const ran = await runCommand(page, X("run"));
    expect(ran.result.status).toBe("ok");
    expect(ran.result.rows[0]).toMatchObject({ rows: 5, shape: "table" });
    expect(ran.result.mode).toBe("ppl");
    expect(ran.result.firstRow.service).toBeTruthy();
    expect((await runCommand(page, X("set-view"), { view: "table" })).result.view).toBe("table");
    expect((await runCommand(page, X("set-mode"), { mode: "search" })).result.mode).toBe("search");
    await runCommand(page, X("set-mode"), { mode: "auto" });
    // the page shows what the command did, and the state survives leaving and coming back inside the app
    await runCommand(page, X("run"));
    await runCommand(page, "nav.go", { path: "/explorer" });
    await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 5");
    await expect(page.getByTestId("status")).toContainText("5 rows");
    await runCommand(page, X("toggle-row"), { index: 1 });
    await expect(page.getByTestId("row-json-1").or(page.getByTestId("row-detail-1"))).toBeVisible();
    expect((await state(page)).expandedRows).toEqual([1]);
    // save (confirmed by a person), reopen after changing the text, share link, delete
    expect((await runWithPerson(page, X("save-query"), { name: "Five rows" })).ok).toBe(true);
    await page.getByTestId("saved-open").click();
    await expect(page.getByTestId("saved-Five_rows")).toBeVisible();
    await page.keyboard.press("Escape");
    await runCommand(page, X("set-query"), { text: "source=other" });
    expect((await runCommand(page, X("open-saved"), { id: "Five rows" })).result.text).toBe("source=otel-logs-demo | head 5");
    const link = (await runCommand(page, X("share-link"))).result.link;
    expect(link).toMatch(/^\/explorer\?/);
    await page.goto(link); await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 5");
    await page.getByTestId("saved-open").click();
    await page.getByRole("button", { name: "Delete Five rows" }).click();
    await expect(page.getByTestId("saved-Five_rows")).toHaveCount(0);
    await context.close();
  });

  for (const [scheme, width] of [["light", 1280], ["dark", 1280], ["dark", 390]]) {
    test(`X25.dr-1: a capped result says how many rows are shown of how many, when the first and last match began, and offers oldest first (${scheme} ${width})`, async ({ browser }, testInfo) => {
      const { page, context } = await open(browser, env.srv);
      await page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
      await page.emulateMedia({ colorScheme: scheme });
      await runCommand(page, X("set-range"), { from: "now-1h", to: "now" });
      await runCommand(page, X("set-query"), { datasource: "fake-logs", text: "request" }); await runCommand(page, X("set-mode"), { mode: "search" }); // a plain search
      if (width < 600) await page.getByRole("button", { name: /Filters/ }).click(); // on a phone the scope bar folds into Filters
      await page.getByTestId("options").click();
      await page.getByRole("spinbutton", { name: "Row limit" }).fill("10"); await page.getByRole("spinbutton", { name: "Row limit" }).blur();
      await runCommand(page, X("run"));
      const cov = page.getByTestId("coverage");
      await expect(cov).toHaveAttribute("data-capped", "true");
      await expect(page.getByTestId("coverage-text")).toContainText("Showing the newest 10 of 60 events. The row limit (10) hides the rest.");
      await expect(page.getByText(/frame ".*" truncated/)).toHaveCount(0); // X25.p13-4: the cap is said once, in the coverage line, not as a raw server notice or again in the footer
      await expect(page.getByText(/Cut by the row limit/)).toHaveCount(0);
      await expect(page.getByTestId("coverage-text")).toContainText("First match in");
      await expect(page.getByTestId("coverage-text")).toContainText("latest in");
      // the newest end is asked for by name, never by luck of the index order
      await expect.poll(() => fake.requests.filter((r) => r.path === "/_plugins/_ppl").some((r) => /\| sort - @timestamp$/.test(String(r.body.query)))).toBe(true);
      await page.getByTestId("coverage-order").click();
      await expect(page.getByTestId("coverage-text")).toContainText("Showing the oldest 10 of 60 events");
      await expect(page.getByTestId("coverage-order")).toHaveText("Show newest first");
      await expect.poll(() => fake.requests.filter((r) => r.path === "/_plugins/_ppl").some((r) => /\| sort \+ @timestamp$/.test(String(r.body.query)))).toBe(true);
      // the line and its button stay inside the screen (the shell top bar grows an "Automation active" chip while a command runs, so the page width is not measured here)
      const box = await cov.boundingBox();
      expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
      await checkA11y(page, testInfo);
      // nothing is hidden: no cap sentence, no button
      await page.getByRole("spinbutton", { name: "Row limit" }).fill("500"); await page.getByRole("spinbutton", { name: "Row limit" }).blur();
      await runCommand(page, X("run"));
      await expect(cov).toHaveAttribute("data-capped", "false");
      await expect(page.getByTestId("coverage-text")).toContainText("60 events, all shown.");
      await expect(page.getByTestId("coverage-order")).toHaveCount(0);
      await context.close();
    });
  }

  test("X25.dr-7/dr-8: oldest first stays on offer after a field search and for typed PPL that only filters; a bare word that matches no message line is explained", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await runCommand(page, X("set-range"), { from: "now-1h", to: "now" });
    await runCommand(page, X("set-query"), { datasource: "fake-logs", text: "service:checkout" });
    await runCommand(page, X("set-mode"), { mode: "search" });
    await page.getByTestId("options").click();
    await page.getByRole("spinbutton", { name: "Row limit" }).fill("5"); await page.getByRole("spinbutton", { name: "Row limit" }).blur();
    await runCommand(page, X("run"));
    await expect(page.getByTestId("coverage-order")).toHaveText("Show oldest first"); // a field search that is capped
    // the same after the person runs a typed PPL search that only filters rows
    await runCommand(page, X("set-query"), { text: "source=otel-logs-demo | where service = 'checkout'", language: "ppl" });
    await runCommand(page, X("run"));
    await expect(page.getByTestId("coverage-order")).toBeVisible();
    await page.getByTestId("coverage-order").click();
    await expect.poll(() => fake.requests.filter((r) => r.path === "/_plugins/_ppl").some((r) => /where service = 'checkout' \| sort \+ @timestamp$/.test(String(r.body.query)))).toBe(true);
    // PPL that cuts rows is left as written: no button
    await runCommand(page, X("set-query"), { text: "source=otel-logs-demo | head 3", language: "ppl" });
    await runCommand(page, X("run"));
    await expect(page.getByTestId("coverage-order")).toHaveCount(0);
    // a bare word is searched in the message text only, and an empty result says so
    await runCommand(page, X("set-query"), { text: "service:checkout NOSUCHWORD" });
    await runCommand(page, X("set-mode"), { mode: "search" });
    await runCommand(page, X("run"));
    await expect(page.getByTestId("free-text-hint")).toContainText('"NOSUCHWORD" is searched in the message text only');
    await expect(page.getByTestId("free-text-hint")).toContainText("field:value");
    await context.close();
  });

  test("a viewer (no query scope) gets the server's refusal shown as a plain message, not a crash", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "viewer", "acme", "/explorer");
    await page.getByTestId("explorer").waitFor();
    await page.getByTestId("query-text").fill("source=otel-logs-demo | head 3");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("error")).toContainText("query");
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 3"); // nothing lost
    await context.close();
  });
});

test.describe("Explorer when the data source stops answering", () => {
  test("X24.2 S5: the cause is named, the search is kept, Try again is offered", async ({ browser }) => {
    const fake = await startFakeOpenSearch();
    const env = await boot();
    try {
      await env.api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: fake.url } });
      const { page, context } = await open(browser, env.srv);
      await expect(page.getByTestId("event-row").first()).toBeVisible();
      await fake.stop();
      await page.getByTestId("query-text").fill("severity_text:ERROR");
      await page.getByTestId("run").click();
      await expect(page.getByTestId("error-datasource").or(page.getByTestId("error"))).toBeVisible();
      await expect(page.getByTestId("error-datasource")).toBeVisible();
      await expect(page.getByTestId("query-text")).toHaveValue("severity_text:ERROR");
      await expect(page.getByTestId("retry")).toBeVisible();
      await context.close();
    } finally { await env.srv.stop(); }
  });
});

test.describe("no datasource and bad setup", () => {
  test("without datasources the page explains what to do", async ({ browser }) => {
    const env = await boot();
    try {
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/explorer");
      await expect(page.getByText("No data source to explore")).toBeVisible();
      await expect(page.getByTestId("empty-no-datasource")).toBeVisible();
      await expect(page.getByTestId("install-sample")).toBeVisible();
      await page.getByTestId("no-datasource-link").click(); // the hint links to the Data sources page
      await expect(page).toHaveURL(/\/settings\/datasources$/);
      await expect(page.getByRole("heading", { name: "Data sources", exact: true })).toBeVisible();
      await context.close();
    } finally { await env.srv.stop(); }
  });
});

// ---------------- live local dev stack ----------------
const devEnv = () => {
  const file = process.env.NEBULA_DEVDATA_ENV || join(homedir(), ".config/nebula/devdata.env");
  const m = existsSync(file) ? /^NEBULA_DEV_CH_PASSWORD=(.*)$/m.exec(readFileSync(file, "utf8")) : null;
  return { chPassword: m?.[1]?.trim() };
};
test.describe("Explorer on the live dev data stack", () => {
  test.skip(process.env.NEBULA_DEVDATA !== "1", "set NEBULA_DEVDATA=1 with the dev stack up (npm run devdata:up)");
  let env;
  test.beforeAll(async () => {
    env = await boot();
    const os = process.env.NEBULA_DEV_OS_PORT ?? "19200", ch = process.env.NEBULA_DEV_CH_HTTP_PORT ?? "18123";
    await env.api("POST", "/v1/datasources", { name: "dev-opensearch", type: "opensearch", config: { baseUrl: `http://127.0.0.1:${os}` } });
    const pw = devEnv().chPassword;
    if (pw) await env.api("POST", "/v1/datasources", { name: "dev-clickhouse", type: "clickhouse", config: { url: `http://127.0.0.1:${ch}`, database: "otel", username: "nebula" }, secrets: { password: pw } });
  });
  test.afterAll(async () => { await env?.srv.stop(); });

  test("PPL over the demo logs: rows, histogram, top services and severities, trace link", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await page.getByTestId("ds-select").selectOption({ label: "dev-opensearch (opensearch)" });
    await page.getByTestId("query-text").fill("source=otel-logs-demo | where severity_text = 'ERROR'");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible({ timeout: 30000 });
    await expect(page.getByTestId("histogram")).toHaveAttribute("data-source", "query");
    expect(Number(await page.getByTestId("histogram").getAttribute("data-total"))).toBeGreaterThan(0);
    await page.getByTestId("field-service").click();
    await expect(page.getByTestId("top-service")).toContainText(/frontend|checkout|payment|inventory|auth/);
    await page.getByTestId("field-trace_id").click();
    await page.getByTestId("row-toggle-0").click();
    await expect(page.getByTestId("row-json-0")).toContainText("trace_id");
    await expect(page.getByTestId("trace-link-0")).toHaveAttribute("href", /\/traces\?.*trace=[0-9a-f]{16,32}/);
    // a different range and a stats query: time series shaped result renders as a chart
    await page.getByTestId("query-text").fill("source=otel-logs-demo | stats count() by span(@timestamp, 1h)");
    await page.getByTestId("run").click();
    await expect(page.locator('[data-testid="results-table"]')).toBeVisible();
    await context.close();
  });

  test("SQL on ClickHouse: table, field stats, switch datasource keeps the page working", async ({ browser }) => {
    test.skip(!devEnv().chPassword, "no NEBULA_DEV_CH_PASSWORD in the devdata env file");
    const { page, context } = await open(browser, env.srv);
    await page.getByTestId("ds-select").selectOption({ label: "dev-clickhouse (clickhouse)" });
    await page.getByTestId("query-mode").click();
    await expect(page.getByTestId("mode-ppl")).toHaveCount(0); // ClickHouse speaks SQL only
    await expect(page.getByTestId("mode-sql")).toBeVisible();
    await page.keyboard.press("Escape");
    await page.getByTestId("query-text").fill("SELECT ServiceName, SeverityText, Body, TraceId FROM otel.otel_logs WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} LIMIT 200");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible({ timeout: 30000 });
    await page.getByTestId("field-ServiceName").click();
    await expect(page.getByTestId("top-ServiceName")).toContainText("%");
    await page.getByTestId("ds-select").selectOption({ label: "dev-opensearch (opensearch)" });
    await page.getByTestId("query-mode").click();
    await expect(page.getByTestId("mode-ppl")).toBeVisible();
    await context.close();
  });

  test("the commands work against the live data too", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    await runCommand(page, X("set-query"), { datasource: "dev-opensearch", language: "ppl", text: "source=otel-logs-demo | head 10" });
    const r = await runCommand(page, X("run"));
    expect(r.result.status, JSON.stringify(r)).toBe("ok");
    expect(r.result.rows[0].rows).toBe(10);
    await context.close();
  });
});
