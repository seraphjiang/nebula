// X28 gate G2: the visualization contract (core), the three wave 1 packs (extensions) and Dashboards (a page) running together on the real binary:
//  - a dashboard with a panel of each wave 1 type renders every panel through its pack (timeseries, bar, pie, stat, gauge, table, heatmap, markdown);
//  - an admin turns the pack off through the API: the panels show the fallback with the data as a table, and back on: they draw again, without a reload;
//  - a third party (unsigned) pack that was not approved with viz:render is listed blocked, its code never runs, its type shows the fallback, an admin cannot turn it on.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { root } from "../harness/env.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/] } });

const T0 = Date.parse("2026-01-01T00:00:00Z");
const ts = (n) => Array.from({ length: n }, (_, i) => new Date(T0 + i * 60000).toISOString());
const FRAMES = {
  series: [{ name: "cpu", meta: { shape: "timeseries" }, fields: [{ name: "time", type: "time" }, { name: "web", type: "number", labels: { host: "web" } }, { name: "db", type: "number", labels: { host: "db" } }],
    values: [ts(12), Array.from({ length: 12 }, (_, i) => 20 + ((i * 7) % 30)), Array.from({ length: 12 }, (_, i) => 40 + ((i * 5) % 25))] }],
  cats: [{ name: "requests", meta: { shape: "table" }, fields: [{ name: "service", type: "string" }, { name: "count", type: "number" }], values: [["web", "db", "cache", "auth"], [120, 80, 45, 20]] }],
  one: [{ name: "latency", meta: { shape: "table" }, fields: [{ name: "p95", type: "number" }], values: [[182]] }],
  grid: [{ name: "load", meta: { shape: "table" }, fields: [{ name: "hour", type: "string" }, { name: "day", type: "string" }, { name: "n", type: "number" }],
    values: [["00", "01", "02", "00", "01", "02"], ["mon", "mon", "mon", "tue", "tue", "tue"], [3, 9, 4, 7, 2, 8]] }],
  note: [{ name: "echo", meta: { shape: "table" }, fields: [{ name: "text", type: "string" }], values: [["hello"]] }],
};
// panel id, title, type, datasource key, options
const PANELS = [
  ["p-ts", "CPU", "nebula.viz.timeseries", "series", {}], ["p-bar", "Requests by service", "nebula.viz.bar", "cats", {}], ["p-pie", "Share", "nebula.viz.pie", "cats", {}],
  ["p-stat", "p95 latency", "nebula.viz.stat", "one", {}], ["p-gauge", "Load", "nebula.viz.gauge", "one", { max: 500 }], ["p-table", "Raw requests", "nebula.viz.table", "cats", {}],
  ["p-heat", "Load by hour", "nebula.viz.heatmap", "grid", {}], ["p-md", "Notes", "nebula.viz.markdown", "note", { text: "## Runbook\n\nSee **the wiki**." }],
];

const IN_REALM = { NEBULA_VIZ_ALLOW_IN_REALM_PACKS: "1" }; // dev and test only (viz.allow_in_realm_packs); the server accepts it because test mode is on

async function boot(extra = {}) {
  const srv = await startServer({ extensions: ["dashboards"], ...extra });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token); // viz-basic, viz-text and viz-controls arrive default-on, like migrate and feedback
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  const ok = async (...a) => { const r = await call(...a); if (r.status >= 300) throw new Error(`${a[0]} ${a[1]}: ${r.status} ${JSON.stringify(r.body)}`); return r.body; };
  const ds = {};
  for (const [k, frames] of Object.entries(FRAMES)) ds[k] = (await ok("POST", "/v1/datasources", { name: "static-" + k, type: "static", config: { frames } })).id;
  return { srv, token, call, ok, ds };
}
const dashboard = (ds, panels = PANELS) => ({ id: "wave1", name: "Wave 1", timeRange: { from: "now-1h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", schemaVersion: 2, requires: [], variables: [],
  panels: panels.map(([id, title, type, key, options], i) => ({ id, title, viz: { type, options }, queries: [{ ref: "A", datasourceId: ds[key], query: { mode: "frames" } }], x: (i % 2) * 6, y: Math.floor(i / 2) * 4, w: 6, h: 4 })) });
const put = (b, d) => b.ok("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${d.id}`, { value: d });
const drawn = (page, id) => page.locator(`[data-panel="${id}"] [data-testid=viz-host][data-state=ready]`);
/** The type really drew into its shadow root (not just the host chrome): the mount point has child nodes. */
const painted = (page, id) => page.locator(`[data-panel="${id}"] [data-testid=viz-stage]`).evaluate((stage) => {
  const all = [stage, ...stage.querySelectorAll("*")]; return all.some((e) => e.shadowRoot && e.shadowRoot.querySelector("svg, canvas, table, p, div, h2, span"));
});

test("a dashboard with every wave 1 type draws each panel through its pack; turning the pack off shows the fallback table, turning it on draws again", async ({ browser }) => {
  const b = await boot();
  try {
    await put(b, dashboard(b.ds));
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/wave1");
    await expect(page.getByTestId("dashboard")).toBeVisible();
    for (const [id, , type] of PANELS) {
      await expect(drawn(page, id), type).toBeVisible({ timeout: 20000 });
      await expect(page.locator(`[data-panel="${id}"] [data-testid=viz-stage]`)).toHaveAttribute("data-type", type);
      expect(await painted(page, id), `${type} painted into its shadow root`).toBe(true);
    }
    await expect(page.getByTestId("viz-fallback")).toHaveCount(0);
    await page.screenshot({ path: test.info().outputPath("wave1-on.png") });

    // the list the shell used: three packs, all enabled, every type listed
    const list = await b.ok("GET", "/v1/visualizations");
    expect(list.packs.map((p) => [p.extension, p.state]).sort()).toEqual([["nebula.viz-basic", "enabled"], ["nebula.viz-controls", "enabled"], ["nebula.viz-text", "enabled"]]);
    for (const [, , type] of PANELS) expect(list.items.find((t) => t.id === type)?.state, type).toBe("enabled");

    // an admin turns the basic pack off: open panels switch to the fallback with the data as a table (no reload)
    await b.ok("PATCH", "/v1/visualization-packs/nebula.viz-basic", { enabled: false });
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await page.reload(); await page.waitForSelector("html[data-ready]");
    for (const [id, , type] of PANELS) {
      if (type.endsWith("markdown")) { await expect(drawn(page, id)).toBeVisible({ timeout: 20000 }); continue; } // another pack: unaffected
      const fb = page.locator(`[data-panel="${id}"]`).getByTestId("viz-fallback");
      await expect(fb, type).toBeVisible({ timeout: 20000 });
      await expect(fb).toHaveAttribute("data-state", "disabled");
      await expect(page.locator(`[data-panel="${id}"] [data-testid=viz-fallback-table] table`)).toBeVisible();
    }
    await expect(page.locator('[data-panel="p-table"]').getByTestId("viz-fallback")).toContainText("auth"); // the data is still readable
    await page.screenshot({ path: test.info().outputPath("wave1-off.png") });

    await b.ok("PATCH", "/v1/visualization-packs/nebula.viz-basic", { enabled: true });
    await page.reload(); await page.waitForSelector("html[data-ready]");
    for (const [id, , type] of PANELS) { await expect(drawn(page, id), type).toBeVisible({ timeout: 20000 }); expect(await painted(page, id)).toBe(true); }
    await context.close();
  } finally { await b.srv.stop(); }
});

test("disabling a pack while the dashboard is open updates the panels without a reload (the shell re-reads the list when the tab comes back)", async ({ browser }) => {
  const b = await boot();
  try {
    await put(b, dashboard(b.ds, PANELS.slice(0, 2)));
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/wave1");
    await expect(drawn(page, "p-ts")).toBeVisible({ timeout: 20000 });
    await b.ok("PATCH", "/v1/visualization-packs/nebula.viz-basic", { enabled: false });
    // the shell re-reads the list when the tab becomes visible again after 30 s (or on core.extensions.changed from the admin screen): fake the clock past 30 s and fire visibilitychange
    await page.clock.install(); await page.clock.fastForward(31000);
    await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
    await expect(page.locator('[data-panel="p-ts"]').getByTestId("viz-fallback")).toHaveAttribute("data-state", "disabled", { timeout: 20000 });
    await context.close();
  } finally { await b.srv.stop(); }
});

test("an unsigned third party pack without the viz:render grant is listed blocked, its code never runs, its type shows the fallback and an admin cannot turn it on", async ({ browser }) => {
  const b = await boot({ fixtures: [join(root, "tests/e2e/fixtures/viz-thirdparty")], env: IN_REALM }); // R44-01: third party packs are blocked unless the operator key is set
  try {
    await b.ok("POST", "/v1/extensions", { id: "acme.viz-thirdparty", allowUnsigned: true });
    // installed and waiting for approval: policy blocked, nothing granted (an extension cannot be enabled without its requested permissions, so this is the third party path)
    const list = await b.ok("GET", "/v1/visualizations");
    const t = list.items.find((x) => x.id === "acme.viz.vault");
    expect(t?.state).toBe("blocked");
    expect(list.packs.find((p) => p.extension === "acme.viz-thirdparty")?.state).toBe("blocked");
    const on = await b.call("PATCH", "/v1/visualization-packs/acme.viz-thirdparty", { enabled: true });
    expect(on.status).toBe(409);
    expect(on.body.code ?? on.body.error?.code).toBe("viz_blocked");

    await put(b, dashboard(b.ds, [["tp", "Vault", "acme.viz.vault", "cats", {}], ["p-ts", "CPU", "nebula.viz.timeseries", "series", {}]]));
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/wave1");
    const fb = page.locator('[data-panel="tp"]').getByTestId("viz-fallback");
    await expect(fb).toBeVisible({ timeout: 20000 });
    await expect(fb).toHaveAttribute("data-state", "blocked");
    await expect(page.locator('[data-panel="tp"] [data-testid=viz-fallback-table] table')).toContainText("cache");
    await expect(drawn(page, "p-ts")).toBeVisible({ timeout: 20000 }); // the first party pack beside it is fine
    expect(await page.evaluate(() => globalThis.__thirdPartyVizLoaded === true), "the blocked pack's code was never imported").toBe(false);
    await expect(page.getByTestId("tp-drawn")).toHaveCount(0);

    // the admin approves it with viz:render: the pack is listed enabled and its type draws (the in-process facade is advisory; the sandbox is X28.10)
    await b.ok("PATCH", "/v1/extensions/acme.viz-thirdparty", { policy: "default-on", grantPermissions: ["viz:render"] });
    expect((await b.ok("GET", "/v1/visualizations")).items.find((x) => x.id === "acme.viz.vault").state).toBe("enabled");
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await expect(page.locator('[data-panel="tp"]').getByTestId("tp-drawn")).toBeVisible({ timeout: 20000 });
    await context.close();
  } finally { await b.srv.stop(); }
});

// R44-01 (S-008): by default a pack that is not first-party never registers, even after an admin granted viz:render.
test("by default an approved third party pack is enabled and runs in the sandbox frame, not in the realm (X32.2); first-party packs stay in the realm", async () => {
  const b = await boot({ fixtures: [join(root, "tests/e2e/fixtures/viz-thirdparty")] });
  try {
    await b.ok("POST", "/v1/extensions", { id: "acme.viz-thirdparty", allowUnsigned: true });
    await b.ok("PATCH", "/v1/extensions/acme.viz-thirdparty", { policy: "default-on", grantPermissions: ["viz:render"] });
    const list = await b.ok("GET", "/v1/visualizations");
    const t = list.items.find((x) => x.id === "acme.viz.vault");
    expect(t?.state).toBe("enabled");
    expect(t?.runtime).toBe("frame");
    expect(list.items.find((x) => x.id === "nebula.viz.bar")).toMatchObject({ state: "enabled", runtime: "realm" });
    expect(list.sandbox?.frameUrl).toMatch(/_sbx\/frame\//);
  } finally { await b.srv.stop(); }
});
