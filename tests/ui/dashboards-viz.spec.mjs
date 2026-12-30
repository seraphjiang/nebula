// X28.6 Dashboards v2: v1 dashboards open through the in-memory mapper and save as v2, a panel whose type is not installed shows the
// fallback and the banner, the panel editor (type picker, query field, live preview), variables in a query, and the phone/dark/axe checks.
// The wave 1 packs are core extensions (default-on); a type that no pack provides (sankey) is the missing case under test.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b50[1234]\b/] } });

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
  const ds = await call("POST", "/v1/datasources", { name: "static-demo", type: "static", config: {} });
  const put = (id, value) => call("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`, { value });
  const get = async (id) => (await call("GET", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`)).value;
  return { srv, ds: ds.id, put, get, call };
}
const echo = (text) => ({ mode: "echo", text });
const T = "2026-01-01T00:00:00Z";

test("a v1 dashboard opens, a type that is not installed gets the fallback and the banner, saving writes v2", async ({ browser }) => {
  const { srv, ds, put, get } = await boot();
  try {
    await put("legacy", { id: "legacy", name: "Legacy", timeRange: { from: "now-1h", to: "now" }, updatedAt: T, panels: [
      { id: "a", title: "Echo table", datasourceId: ds, query: echo("hello-v1"), viz: "table", x: 0, y: 0, w: 6, h: 4 },
      { id: "b", title: "Sankey flows", datasourceId: ds, query: echo("flows"), viz: "sankey", x: 6, y: 0, w: 6, h: 4 },
    ] });
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/legacy?edit=1");
    await expect(page.getByTestId("dashboard")).toBeVisible();
    await expect(page.locator('[data-panel="a"]')).toContainText("hello-v1");
    const fb = page.locator('[data-panel="b"]').getByTestId("viz-fallback");
    await expect(fb).toContainText("Sankey");
    await expect(fb).toContainText("not installed");
    await expect(fb).toContainText("flows"); // the data stays visible as a table
    await expect(page.getByTestId("db-needs")).toContainText("1 of 2 panels");
    expect(await get("legacy")).not.toHaveProperty("schemaVersion"); // viewing never rewrites the file
    await page.getByLabel("Dashboard name").fill("Legacy renamed");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    const saved = await get("legacy");
    expect(saved.schemaVersion).toBe(2);
    expect(saved.panels[1].viz.type).toBe("sankey"); // the unknown type is kept for when the pack comes back
    expect(saved.requires.map((r) => r.id)).toEqual(["nebula.viz.table", "sankey"]);
    expect(saved.panels[0].queries[0].datasourceId).toBe(ds);
    await context.close();
  } finally { await srv.stop(); }
});

test("panel editor: query field and live preview, type picker, apply adds a v2 panel", async ({ browser }) => {
  const { srv, ds, put, get } = await boot();
  try {
    await put("empty", { id: "empty", name: "Empty", timeRange: { from: "now-1h", to: "now" }, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: T });
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/empty?edit=1");
    await page.getByTestId("db-add-panel").click();
    await page.getByLabel("Data source", { exact: true }).selectOption(ds);
    const q = page.getByTestId("pd-query");
    await expect(q).toBeVisible(); // a text field for the query, not a JSON box
    await q.fill("typed in the field");
    await page.getByTestId("pd-type").selectOption("nebula.viz.table");
    await expect(page.getByTestId("pd-preview")).toContainText("typed in the field", { timeout: 5000 });
    // the picker lists what the enabled packs offer (viz-basic, viz-text, viz-controls are core extensions, installed by default), never a built-in list
    const labels = await page.getByTestId("pd-type").locator("option").allTextContents();
    for (const t of ["Time series", "Data table", "Stat", "Gauge", "Markdown"]) expect(labels).toContain(t);
    expect(labels).not.toContain("Sankey");
    await page.getByTestId("pd-apply").click();
    await expect(page.locator("[data-panel]")).toContainText("typed in the field");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    const d = await get("empty");
    expect(d.panels).toHaveLength(1);
    expect(d.panels[0].viz).toEqual({ type: "nebula.viz.table", version: "1.0.0", options: {} }); // the pack that draws it is installed: its version is saved with the panel
    expect(d.panels[0].queries[0].query).toMatchObject({ text: "typed in the field" });
    await context.close();
  } finally { await srv.stop(); }
});

test("variables: $name in a query follows the toolbar, the URL keeps the choice, the dialog edits them", async ({ browser }) => {
  const { srv, put, get, call } = await boot();
  try {
    // M8.10: a panel in PPL runs through POST /v1/query and the value travels beside the text. The page is answered here, echoing what it sent.
    const os = await call("POST", "/v1/datasources", { name: "logs", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } });
    await put("vars", { id: "vars", name: "Vars", timeRange: { from: "now-1h", to: "now" }, updatedAt: T, schemaVersion: 2, requires: [],
      variables: [{ name: "env", kind: "custom", options: ["prod", "dev"], default: "prod" }],
      panels: [{ id: "p", title: "Env echo", viz: { type: "nebula.viz.table", options: {} }, queries: [{ ref: "A", datasourceId: os.id, query: { type: "ppl", query: "source=l | where env = $env" } }], x: 0, y: 0, w: 12, h: 4 }] });
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/vars");
    const sent = [];
    await context.route(/\/v1\/query$/, (r) => { const b = JSON.parse(r.request().postData() ?? "{}"); sent.push(b); return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ frames: [{ fields: [{ name: "echo", type: "string" }], values: [[`env=${b.vars?.env}`]] }], language: "ppl", datasource: os.id, datasourceType: "opensearch", text: b.text }) }); });
    await page.reload();
    await expect(page.locator('[data-panel="p"]')).toContainText("env=prod");
    await page.getByTestId("var-env").selectOption("dev");
    await expect(page.locator('[data-panel="p"]')).toContainText("env=dev");
    expect(sent.at(-1)).toMatchObject({ language: "ppl", text: "source=l | where env = $env", vars: { env: "dev" } });
    expect(page.url()).toContain("var-env=dev");
    await page.reload();
    await expect(page.locator('[data-panel="p"]')).toContainText("env=dev");
    await page.getByRole("button", { name: "Edit", exact: true }).click();
    await page.getByTestId("db-vars").click();
    await page.getByTestId("vars-add").click();
    const dlg = page.getByTestId("vars-dialog");
    await dlg.getByLabel("Name").nth(1).fill("1bad");
    await expect(page.getByTestId("vars-apply")).toBeDisabled();
    await dlg.getByLabel("Name").nth(1).fill("region");
    await page.getByTestId("vars-apply").click();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    expect((await get("vars")).variables.map((v) => v.name)).toEqual(["env", "region"]);
    await context.close();
  } finally { await srv.stop(); }
});

for (const [name, size, scheme] of [["light 1280", { width: 1280, height: 800 }, "light"], ["dark 1280", { width: 1280, height: 800 }, "dark"], ["phone 390", { width: 390, height: 800 }, "light"]]) {
  test(`editor and fallback are usable and accessible (${name})`, async ({ browser }, testInfo) => {
    const { srv, ds, put } = await boot();
    try {
      await put("a11y", { id: "a11y", name: "A11y", timeRange: { from: "now-1h", to: "now" }, updatedAt: T, schemaVersion: 2, requires: [],
        variables: [{ name: "env", kind: "custom", options: ["prod"], default: "prod" }],
        panels: [{ id: "b", title: "Sankey flows", viz: { type: "sankey", options: {} }, queries: [{ ref: "A", datasourceId: ds, query: echo("flows") }], x: 0, y: 0, w: 12, h: 4 }] });
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/a11y?edit=1");
      await page.emulateMedia({ colorScheme: scheme });
      await page.setViewportSize(size);
      await expect(page.getByTestId("viz-fallback")).toBeVisible();
      await page.waitForTimeout(500);
      await checkA11y(page, testInfo);
      await page.getByRole("button", { name: "Edit Sankey flows" }).click();
      await expect(page.getByTestId("pd-preview")).toBeVisible();
      await expect(page.getByTestId("pd-preview")).toContainText("flows", { timeout: 5000 }); // preview done and the dialog's fade-in over, so axe sees final colours
      await page.waitForTimeout(500);
      await checkA11y(page, testInfo);
      if (size.width < 500) {
        const small = await page.evaluate(() => [...document.querySelectorAll("*")].filter((e) => e.shadowRoot).flatMap((h) => [...h.shadowRoot.querySelectorAll(".pd button, .pd select, .pd input:not([type=hidden]):not([type=checkbox]), .pd textarea, .pd summary, .vf button")]).filter((e) => e.checkVisibility() && e.getBoundingClientRect().height < 39.5).map((e) => e.outerHTML.slice(0, 120) + " h=" + e.getBoundingClientRect().height));
        expect(small, "touch targets under 40 px").toEqual([]);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
      }
      await page.screenshot({ path: testInfo.outputPath(`editor-${name.replace(/ /g, "-")}.png`) });
      await context.close();
    } finally { await srv.stop(); }
  });
}
