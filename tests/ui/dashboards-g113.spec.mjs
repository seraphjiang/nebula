// G11.3 the datasource variable and the repeated panel (dashboard schemaVersion 3, ADR 0012), on static data sources so no stack is needed.
// A dashboard of version 2 draws and saves as before; a datasource variable switches the source a panel reads; a repeat draws one panel per picked
// value, is bounded and says so; the editor writes version 3 only when something new is used.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b50[1234]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const T = "2026-01-01T00:00:00Z";

async function boot() {
  const srv = await startServer({ extensions: ["dashboards"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  // three static sources; each answers one row that names it, so a panel shows which source it read
  const mk = async (name) => (await call("POST", "/v1/datasources", { name, type: "static", config: { frames: [{ name, meta: { shape: "table" }, fields: [{ name: "cluster", type: "string" }, { name: "pods", type: "number" }], values: [[name + "-row"], [7]] }] } })).id;
  const ids = { alpha: await mk("alpha"), beta: await mk("beta"), gamma: await mk("gamma") };
  const put = (id, value) => call("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`, { value });
  const get = async (id) => (await call("GET", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`)).value;
  const table = { type: "nebula.viz.table", options: {} };
  const panel = (id, title, ds, x, y, extra = {}) => ({ id, title, viz: table, queries: [{ ref: "A", datasourceId: ds, query: { mode: "frames" } }], x, y, w: 6, h: 4, ...extra });
  const dash = (id, over) => put(id, { id, name: "Clusters", timeRange: { from: "now-1h", to: "now" }, updatedAt: T, requires: [{ id: "nebula.viz.table" }], variables: [], panels: [], schemaVersion: 2, ...over });
  return { srv, ids, put, get, panel, dash, table };
}
const cells = async (page, id) => (await page.locator(`[data-panel="${id}"]`).getByRole("cell").allInnerTexts()).join("|");

test("a version 2 dashboard draws and saves as it always did: no new control, and it stays version 2", async ({ browser }) => {
  const b = await boot();
  try {
    await b.dash("old", { panels: [b.panel("p", "Alpha", b.ids.alpha, 0, 0)] });
    const { page } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/old?edit=1");
    await expect(page.getByTestId("dashboard")).toBeVisible();
    await expect.poll(() => cells(page, "p"), { timeout: 30000 }).toContain("alpha-row");
    await expect(page.getByTestId("db-repeat-notes")).toHaveCount(0);
    await page.getByLabel("Dashboard name").fill("Clusters renamed");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    const saved = await b.get("old");
    expect(saved.schemaVersion).toBe(2);
    expect(saved.name).toBe("Clusters renamed");
    expect(JSON.stringify(saved)).not.toContain("repeat");
  } finally { await b.srv.stop(); }
});

test("a datasource variable switches the source a panel reads; the choices are the sources of its type, by name", async ({ browser }, info) => {
  const b = await boot();
  try {
    await b.dash("ds", { schemaVersion: 3, variables: [{ name: "cluster", kind: "datasource", dsType: "static", default: b.ids.beta }], panels: [b.panel("p", "Pods", "$cluster", 0, 0)] });
    const { page } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/ds");
    const sel = page.getByTestId("var-cluster");
    await expect(sel).toBeVisible();
    await expect(sel.locator("option")).toHaveText(["alpha", "beta", "gamma"]); // names, sorted, never ids
    await expect(sel).toHaveValue(b.ids.beta);
    await expect.poll(() => cells(page, "p"), { timeout: 30000 }).toContain("beta-row");
    await sel.selectOption(b.ids.gamma);
    await expect.poll(() => cells(page, "p"), { timeout: 30000 }).toContain("gamma-row");
    expect(new URL(page.url()).searchParams.get("var-cluster")).toBe(b.ids.gamma); // a link reproduces the view
    await checkA11y(page, info);
  } finally { await b.srv.stop(); }
});

test("a repeat draws one panel per picked value, one under the other, each on its own source; fewer picks, fewer panels", async ({ browser }, info) => {
  const b = await boot();
  try {
    await b.dash("rep", { schemaVersion: 3, variables: [{ name: "cluster", kind: "datasource", dsType: "static", multi: true, default: `${b.ids.alpha},${b.ids.beta}` }],
      panels: [b.panel("p", "Pods", "$cluster", 0, 0, { repeat: { variable: "cluster" } }), b.panel("after", "After", b.ids.gamma, 0, 4)] });
    const { page } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/rep");
    const copy = (name) => page.locator(`[data-panel="p~${b.ids[name]}"]`);
    await expect(copy("alpha")).toBeVisible({ timeout: 30000 });
    await expect(copy("beta")).toBeVisible();
    await expect(copy("gamma")).toHaveCount(0);
    await expect(copy("alpha")).toContainText("Pods · alpha");
    await expect.poll(() => cells(page, `p~${b.ids.alpha}`), { timeout: 30000 }).toContain("alpha-row");
    await expect.poll(() => cells(page, `p~${b.ids.beta}`), { timeout: 30000 }).toContain("beta-row");
    // one under the other, the panel below moved down by the height added
    const [a, bb, below] = await Promise.all([copy("alpha").boundingBox(), copy("beta").boundingBox(), page.locator('[data-panel="after"]').boundingBox()]);
    expect(bb.y).toBeGreaterThan(a.y + a.height - 2);
    expect(below.y).toBeGreaterThan(bb.y + bb.height - 2);
    await expect(page.getByTestId("db-repeat-notes")).toHaveCount(0);
    // the group of checkboxes is the variable's control; picking a third source adds a panel, clearing one removes it
    const group = page.getByTestId("var-cluster");
    await group.getByLabel("gamma").check();
    await expect(copy("gamma")).toBeVisible({ timeout: 30000 });
    await group.getByLabel("alpha").uncheck();
    await expect(copy("alpha")).toHaveCount(0);
    await expect(page.locator('[data-panel^="p~"]')).toHaveCount(2);
    await checkA11y(page, info);
  } finally { await b.srv.stop(); }
});

test("a repeat is bounded and says so in a plain sentence; the note is gone when the panel fits", async ({ browser }) => {
  const b = await boot();
  try {
    await b.dash("cap", { schemaVersion: 3, variables: [{ name: "env", kind: "custom", options: ["a", "b", "c", "d", "e"], multi: true, default: "a,b,c,d,e" }],
      panels: [b.panel("p", "Env $env", b.ids.alpha, 0, 0, { repeat: { variable: "env", max: 2 } })] });
    const { page } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/cap");
    await expect(page.locator('[data-panel^="p~"]')).toHaveCount(2, { timeout: 30000 });
    await expect(page.getByTestId("db-repeat-notes")).toContainText("Env $env shows 2 of 5 values of $env");
    await expect(page.locator('[data-panel="p~a"]')).toContainText("Env a"); // the title names the value where it says $env
    const env = page.getByTestId("var-env"); // X25.p38-1: a multi-value variable with options is a checkbox group
    for (const v of ["c", "d", "e"]) await env.getByRole("checkbox", { name: v }).uncheck();
    await expect(page.getByTestId("db-repeat-notes")).toHaveCount(0);
    await expect(page.locator('[data-panel^="p~"]')).toHaveCount(2);
    for (const v of ["a", "b"]) await env.getByRole("checkbox", { name: v }).uncheck();
    await expect(page.getByTestId("db-repeat-notes")).toContainText("has no value now");
    await expect(page.locator('[data-panel="p"]')).toBeVisible(); // drawn once
  } finally { await b.srv.stop(); }
});

test("the editor makes a datasource variable and a repeat; saving writes version 3, and editing a repeated panel shows it once", async ({ browser }) => {
  const b = await boot();
  try {
    await b.dash("edit", { panels: [b.panel("p", "Pods", b.ids.alpha, 0, 0)] });
    const { page } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/edit?edit=1");
    await expect(page.getByTestId("dashboard")).toBeVisible();
    await page.getByTestId("db-vars").click();
    const dlg = page.getByTestId("vars-dialog");
    await dlg.getByTestId("vars-add").click();
    await dlg.getByLabel("Name", { exact: true }).fill("cluster");
    await dlg.getByLabel("Kind").selectOption("datasource");
    await dlg.getByTestId("var-dstype").selectOption("static");
    await expect(dlg.getByLabel("Default")).toHaveCount(0); // its choices are the sources, it starts at the first one
    await dlg.getByLabel("Allow several values").check();
    await page.getByTestId("vars-apply").click();
    await expect(page.getByTestId("var-cluster")).toBeVisible();
    // the panel reads its source from the variable and repeats
    await page.getByRole("button", { name: "Edit Pods" }).click();
    const pd = page.getByRole("dialog");
    await pd.getByLabel("Data source").selectOption("$cluster");
    await pd.getByTestId("pd-repeat").selectOption("cluster");
    await pd.getByTestId("pd-repeat-max").fill("3");
    await pd.getByTestId("pd-apply").click();
    await expect(page.getByTestId("db-repeat-edit-hint")).toBeVisible();
    await expect(page.locator('[data-panel="p"]')).toBeVisible(); // while editing: once
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    const saved = await b.get("edit");
    expect(saved.schemaVersion).toBe(3);
    expect(saved.variables[0]).toMatchObject({ name: "cluster", kind: "datasource", dsType: "static", multi: true });
    expect(saved.panels[0].repeat).toEqual({ variable: "cluster", max: 3 });
    expect(saved.panels[0].queries[0].datasourceId).toBe("$cluster");
    // done editing: the first source is picked, so the panel is drawn for it
    await page.getByRole("button", { name: "Done editing" }).click();
    await expect(page.locator('[data-panel^="p~"]')).toHaveCount(1, { timeout: 30000 });
    // the saved file is the format: export it and check the envelope says 3
    await page.getByRole("button", { name: "Export" }).click();
    const text = await page.getByLabel("Exported JSON").inputValue();
    expect(JSON.parse(text)).toMatchObject({ kind: "nebula.dashboard", schemaVersion: 3, dashboard: { schemaVersion: 3 } });
  } finally { await b.srv.stop(); }
});
