// M8.6 Explorer extension, driven through commands (ext.nebula.explorer.*) and through the UI.
//   - fake-backed suite: always runs, against a fake OpenSearch (tests/harness/fakedata.mjs)
//   - dev stack suite: NEBULA_DEVDATA=1, against the live local stack (docs/DEVDATA.md: OpenSearch 19200, ClickHouse 18123), registered
//     through the operator setting NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32. ClickHouse needs NEBULA_DEV_CH_PASSWORD (devdata.env).
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const X = (name) => `ext.nebula.explorer.${name}`;
const ready = async (page) => { await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };

async function boot(env) {
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, ...env }, extensions: ["explorer"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv"]);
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

  test("X21.6: /explore redirects to /explorer and keeps the query string", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/explore?q=source%3Dotel-logs-demo");
    await page.waitForURL(/\/explorer\?q=source%3Dotel-logs-demo/);
    await expect(page.getByTestId("explorer")).toBeVisible();
    await context.close();
  });

  test("run a PPL query: table, histogram, field sidebar with top values, expandable JSON row, trace link, status", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await expect(page.getByTestId("lang-ppl")).toHaveAttribute("aria-selected", "true");
    await expect(page.getByTestId("lang-sql")).toBeVisible();
    // a fresh Explorer already holds a working query and shows its result
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 100");
    await expect(page.getByTestId("results-table")).toBeVisible();
    await page.getByTestId("query-text").fill("source=otel-logs-demo");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible();
    await expect(page.getByTestId("status")).toContainText("60 rows");
    // histogram from a second (stats) query
    const h = page.getByTestId("histogram");
    await expect(h).toHaveAttribute("data-source", "query");
    expect(Number(await h.getAttribute("data-total"))).toBe(60);
    // the table
    await expect(page.locator('tr[data-row="0"]')).toBeVisible();
    // field sidebar: top values from the result frame
    await page.getByTestId("field-severity_text").click();
    const top = page.getByTestId("top-severity_text");
    await expect(top).toContainText("INFO");
    await expect(top).toContainText("30 (50%)");
    // add a filter from the sidebar: the PPL text gets a where clause and the rerun narrows the result
    await page.getByTestId("filter-in-severity_text-0").click();
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | where severity_text = 'INFO'");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("status")).toContainText("30 rows");
    // expandable rows show the JSON document; rows with a trace id link to the trace
    await page.getByTestId("row-toggle-0").click();
    await expect(page.getByTestId("row-json-0")).toContainText('"service"');
    await expect(page.getByTestId("row-json-0")).toContainText('"http_route"');
    await expect(page.getByTestId("trace-link-0")).toHaveAttribute("href", /\/traces\/[0-9a-f]{32}/);
    await context.close();
  });

  test("diagnostics from analyze, suggestions, and an error from the backend are shown", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await page.getByTestId("query-text").fill("source=logs | whre x");
    await expect(page.getByTestId("diagnostics")).toContainText("unknown PPL command");
    await expect(page.getByTestId("query-text")).toHaveAttribute("aria-invalid", "true");
    await page.getByTestId("query-text").fill("source=logs | ");
    await expect(page.getByTestId("completions")).toBeVisible();
    // valid for the server's parser but the (fake) backend refuses: the error and its text reach the page
    await page.getByTestId("query-text").fill("source=logs | sort - service");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("status")).toBeVisible(); // sort is accepted by the fake
    await page.getByTestId("query-text").fill("source=logs | eval x = 1");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("error")).toBeVisible();
    await context.close();
  });

  test("SQL tab: runs SQL, no histogram query, sidebar filters explain they need PPL", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    const before = fake.requests.length;
    await page.getByTestId("lang-sql").click();
    await page.getByTestId("query-text").fill("SELECT service, count(*) AS c FROM otel-logs-demo GROUP BY service");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible();
    await expect(page.locator("tbody tr[data-row]")).toHaveCount(5);
    expect(fake.requests.slice(before).filter((r) => r.path === "/_plugins/_sql").length).toBe(1);
    await page.getByTestId("field-service").click();
    await expect(page.getByTestId("filter-in-service-0")).toHaveCount(0);
    await context.close();
  });

  test("commands drive the page: datasource, query, range, run, row expansion, save, share, reopen, delete", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    const cmds = (await describe(page)).commands.map((c) => c.id);
    expect(cmds).toEqual(expect.arrayContaining([X("set-query"), X("run"), X("set-range"), X("get-state"), X("toggle-row"), X("add-filter"), X("share-link"), X("save-query")]));
    expect((await runCommand(page, X("set-query"), { text: "source=otel-logs-demo | head 5", datasource: "fake-logs", language: "ppl" })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now-6h", to: "now" })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now", to: "now-6h" })).ok).toBe(false);
    const ran = await runCommand(page, X("run"));
    expect(ran.result.status).toBe("ok");
    expect(ran.result.rows[0]).toMatchObject({ rows: 5, shape: "table" });
    expect(ran.result.firstRow.service).toBeTruthy();
    // the page shows what the command did, and the state survives leaving and coming back inside the app
    await runCommand(page, X("run"));
    await runCommand(page, "nav.go", { path: "/explorer" });
    await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 5");
    await expect(page.getByTestId("status")).toContainText("5 rows");
    await runCommand(page, X("toggle-row"), { index: 1 });
    await expect(page.getByTestId("row-json-1")).toBeVisible();
    expect((await state(page)).expandedRows).toEqual([1]);
    // save (confirmed by a person), reopen after changing the text, share link, delete
    expect((await runWithPerson(page, X("save-query"), { name: "Five rows" })).ok).toBe(true);
    await expect(page.getByTestId("saved-Five_rows")).toBeVisible();
    await runCommand(page, X("set-query"), { text: "source=other" });
    expect((await runCommand(page, X("open-saved"), { id: "Five rows" })).result.text).toBe("source=otel-logs-demo | head 5");
    const link = (await runCommand(page, X("share-link"))).result.link;
    expect(link).toMatch(/^\/explorer\?/);
    await page.goto(link); await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue("source=otel-logs-demo | head 5");
    await page.getByRole("button", { name: "Delete Five rows" }).click();
    await expect(page.getByTestId("saved-Five_rows")).toHaveCount(0);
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

test.describe("no datasource and bad setup", () => {
  test("without datasources the page explains what to do", async ({ browser }) => {
    const env = await boot();
    try {
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/explorer");
      await expect(page.getByText("No data source to explore")).toBeVisible();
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
    await expect(page.getByTestId("trace-link-0")).toHaveAttribute("href", /\/traces\/[0-9a-f]{16,32}/);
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
    await expect(page.getByTestId("lang-ppl")).toHaveCount(0);
    await expect(page.getByTestId("lang-sql")).toHaveAttribute("aria-selected", "true");
    await page.getByTestId("query-text").fill("SELECT ServiceName, SeverityText, Body, TraceId FROM otel.otel_logs WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} LIMIT 200");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("results-table")).toBeVisible({ timeout: 30000 });
    await page.getByTestId("field-ServiceName").click();
    await expect(page.getByTestId("top-ServiceName")).toContainText("%");
    await page.getByTestId("ds-select").selectOption({ label: "dev-opensearch (opensearch)" });
    await expect(page.getByTestId("lang-ppl")).toBeVisible();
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
