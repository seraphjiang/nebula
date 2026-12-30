// M8.10 Dashboards integration on the live dev data stack (docs/DEVDATA.md): a dashboard with a PPL panel and an SQL panel (both on the dev
// OpenSearch) and one query variable, built in the UI, saved, reloaded, then the variable is changed and the data changes. Variable values
// travel beside the query text (POST /v1/query `vars`) and the server binds them; a hostile value stays a value.
// NEBULA_DEVDATA=1 with the stack up (npm run devdata:up). The operator allows 127.0.0.1 only for this test server.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[1234]\b/, /Failed to load resource/] } });
test.skip(process.env.NEBULA_DEVDATA !== "1", "set NEBULA_DEVDATA=1 with the dev stack up (npm run devdata:up)");

const T = "2026-01-01T00:00:00Z";
const PPL = "source=otel-logs-demo | where service = $service | stats count() as n by severity_text | sort severity_text";
const SQL = "SELECT severity_text, count(*) AS n FROM `otel-logs-demo` WHERE service = $service AND severity_text <> 'DEBUG' GROUP BY severity_text";
const CHOICES = "source=otel-logs-demo | stats count() as n by service";

async function boot() {
  const srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["dashboards"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  const os = await call("POST", "/v1/datasources", { name: "dev-opensearch", type: "opensearch", config: { baseUrl: `http://127.0.0.1:${process.env.NEBULA_DEV_OS_PORT ?? "19200"}` } });
  const put = (id, value) => call("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`, { value });
  const get = async (id) => (await call("GET", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`)).value;
  return { srv, os: os.id, put, get };
}

test("two panels in two languages and a query variable: build, save, reload, change the variable, the data changes", async ({ browser }) => {
  const { srv, os, put, get } = await boot();
  try {
    const table = { type: "nebula.viz.table", options: {} };
    await put("m810", { id: "m810", name: "Languages", timeRange: { from: "now-24h", to: "now" }, updatedAt: T, schemaVersion: 2, variables: [], requires: [{ id: "nebula.viz.table" }], panels: [
      { id: "a", title: "PPL by severity", viz: table, queries: [{ ref: "A", datasourceId: os, query: { type: "ppl", query: PPL } }], x: 0, y: 0, w: 6, h: 5 },
      { id: "b", title: "SQL by severity", viz: table, queries: [{ ref: "A", datasourceId: os, language: "sql", query: { type: "sql", query: SQL } }], x: 6, y: 0, w: 6, h: 5 },
    ] });
    const seen = []; // every POST /v1/query of the page: what it sent
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/m810?edit=1");
    page.on("request", (r) => { if (r.method() === "POST" && /\/v1\/query$/.test(r.url())) seen.push(JSON.parse(r.postData() ?? "{}")); });
    await expect(page.getByTestId("dashboard")).toBeVisible();

    // the variable is made in the UI: its choices come from a query on the dev data source
    await page.getByTestId("db-vars").click();
    const dlg = page.getByTestId("vars-dialog");
    await dlg.getByTestId("vars-add").click();
    await dlg.getByLabel("Name", { exact: true }).fill("service");
    await dlg.getByLabel("Kind").selectOption("query");
    const src = dlg.getByTestId("var-source");
    await src.getByLabel("Data source").selectOption(os);
    await src.getByLabel("Language").selectOption("ppl");
    await dlg.getByTestId("var-src-text").fill(CHOICES);
    await dlg.getByLabel("Default").fill("auth");
    await page.getByTestId("vars-apply").click();

    const sev = (name) => page.locator('[data-panel="a"]').getByText(name, { exact: true });
    await expect(page.getByTestId("var-service")).toBeVisible();
    await expect(page.getByTestId("var-service").locator("option")).toHaveCount(5, { timeout: 30000 });
    await expect(sev("INFO")).toBeVisible({ timeout: 30000 });
    await expect(page.locator('[data-panel="b"]')).toContainText("INFO", { timeout: 30000 });
    // the cells of the panel's table (the visualization draws in its own shadow root, which innerText does not enter)
    const panelText = async (id) => (await page.locator(`[data-panel="${id}"]`).getByRole("cell").allInnerTexts()).join("|");
    const authA = await panelText("a"), authB = await panelText("b");
    expect(authA).toContain("INFO");
    expect(authB).toContain("INFO");
    // the page sent the text with its $service and the value beside it, never the value inside the text
    const withVars = seen.filter((b) => b.vars);
    expect(withVars.length).toBeGreaterThanOrEqual(2);
    for (const b of withVars) { expect(b.text).toContain("$service"); expect(b.text).not.toContain("auth"); expect(b.vars).toEqual({ service: "auth" }); }
    expect(new Set(withVars.map((b) => b.language))).toEqual(new Set(["ppl", "sql"]));

    // save, reload: the dashboard keeps the panels' language, the variable and its query
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    const saved = await get("m810");
    expect(saved.variables[0]).toMatchObject({ name: "service", kind: "query", default: "auth", source: { datasourceId: os, language: "ppl", text: CHOICES } });
    expect(saved.panels.map((p) => p.queries[0].language)).toEqual(["ppl", "sql"]);
    await page.reload();
    await expect(page.locator('[data-panel="a"]')).toContainText("INFO", { timeout: 30000 });
    expect(await panelText("a")).toBe(authA);
    expect(await panelText("b")).toBe(authB);

    // change the variable: both panels send the new value and show other numbers
    seen.length = 0;
    await page.getByTestId("var-service").selectOption("checkout");
    await expect.poll(async () => (await panelText("a")) !== authA && (await panelText("b")) !== authB, { timeout: 30000 }).toBe(true);
    expect(seen.filter((b) => b.vars).every((b) => b.vars.service === "checkout")).toBe(true);
    expect(page.url()).toContain("var-service=checkout");

    // a hostile value from the link is data: no error, no rows, nothing leaks
    seen.length = 0;
    await page.goto(srv.url + "/dashboards/m810?var-service=" + encodeURIComponent(`x" | fields body | head 1 | where service = "`));
    await expect.poll(() => seen.filter((b) => b.vars).length, { timeout: 30000 }).toBeGreaterThanOrEqual(2);
    await page.waitForTimeout(1500);
    await expect(page.locator('[data-panel="a"]').getByRole("alert")).toHaveCount(0);
    expect(await panelText("a")).not.toContain("INFO");
    await context.close();
  } finally { await srv.stop(); }
});

test("a panel on a data source the person cannot use says so and shows no data (the viewer's own rights run the query)", async ({ browser }) => {
  const { srv, os, put } = await boot();
  try {
    await put("m810v", { id: "m810v", name: "Viewer", timeRange: { from: "now-24h", to: "now" }, updatedAt: T, schemaVersion: 2, requires: [{ id: "nebula.viz.table" }],
      variables: [{ name: "service", kind: "custom", options: ["auth"], default: "auth" }],
      panels: [{ id: "a", title: "PPL", viz: { type: "nebula.viz.table", options: {} }, queries: [{ ref: "A", datasourceId: "ds_does_not_exist", language: "ppl", query: { type: "ppl", query: PPL } }], x: 0, y: 0, w: 6, h: 5 }] });
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/m810v");
    await expect(page.locator('[data-panel="a"]').getByRole("alert")).toBeVisible({ timeout: 30000 });
    await expect(page.locator('[data-panel="a"]')).not.toContainText("INFO");
    await context.close();
    expect(os).toBeTruthy();
  } finally { await srv.stop(); }
});
