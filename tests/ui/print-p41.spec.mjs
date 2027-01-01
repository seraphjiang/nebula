// X25.p41-1/2: a printed sheet says which range and values it shows. The pickers are left off in print, so their chosen text is printed in their place.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { join } from "node:path";
import { readFileSync } from "node:fs";
import { root } from "../harness/env.mjs";
import { openOn } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });

test("print: a dashboard states its time range and each variable's chosen value", async ({ browser }) => {
  const srv = await startServer({ extensions: ["dashboards"] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
    await installCoreExtensions(srv.url, token);
    const r = await fetch(srv.url + "/v1/ext-storage/nebula.dashboards/user/dashboards:pr", { method: "PUT", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() },
      body: JSON.stringify({ value: { id: "pr", name: "Printed", timeRange: { from: "now-6h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", requires: [], schemaVersion: 2,
        variables: [{ name: "cluster", label: "Cluster", kind: "custom", options: ["alpha", "beta"], default: "beta" }], panels: [] } }) });
    expect(r.ok).toBeTruthy();
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/pr");
    await expect(page.getByTestId("var-cluster")).toBeVisible();
    const sum = page.getByTestId("db-print-summary");
    await expect(sum).toBeHidden(); // on screen the pickers show it
    await page.emulateMedia({ media: "print" });
    await expect(page.getByTestId("var-cluster")).toBeHidden();
    await expect(sum).toBeVisible();
    await expect(sum).toContainText("Time range: Last 6 hours");
    await expect(sum).toContainText("Cluster: beta");
    await context.close();
  } finally { await srv.stop(); }
});

test("print: Export and import prints the chosen value next to each label", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: [join(root, "tests/e2e/fixtures/objects-demo")] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "acme.objects-demo", ["kv"]);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings?tab=objects");
    const t = page.getByTestId("objects-transfer");
    await expect(t.getByLabel("Whose objects")).toBeVisible();
    await expect(t.locator(".nb-print-val").first()).toBeHidden(); // on screen the select shows it
    await page.emulateMedia({ media: "print" });
    await expect(t.getByLabel("Whose objects")).toBeHidden();
    const vals = t.locator(".nb-print-val");
    await expect(vals).toHaveCount(2);
    await expect(vals.nth(0)).toBeVisible();
    await expect(vals.nth(0)).not.toHaveText("");
    await expect(vals.nth(1)).toHaveText("Only mine");
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p42-2: print leaves out the per-panel "..." menus and Settings' left tab list; the open section still prints.
test("print: no row/panel menus on a dashboard and no tab list on Settings", async ({ browser }) => {
  const srv = await startServer({ extensions: ["dashboards"] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
    await installCoreExtensions(srv.url, token);
    const r = await fetch(srv.url + "/v1/ext-storage/nebula.dashboards/user/dashboards:pr", { method: "PUT", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() },
      body: JSON.stringify({ value: { id: "pr", name: "Printed", timeRange: { from: "now-6h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", requires: [], schemaVersion: 2, variables: [], panels: [] } }) });
    expect(r.ok).toBeTruthy();
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards");
    const more = page.locator(".nbd-menu-wrap").first();
    await expect(more).toBeVisible();
    await page.emulateMedia({ media: "print" });
    await expect(page.locator(".nbd-menu-wrap")).toBeHidden();
    await page.emulateMedia({ media: "screen" });
    await page.goto(srv.url + "/settings");
    const tabs = page.getByRole("tablist", { name: "Settings" });
    await expect(tabs).toBeVisible();
    await page.emulateMedia({ media: "print" });
    await expect(tabs).toBeHidden();
    await expect(page.locator("#settings-panel")).toBeVisible();
    await context.close();
  } finally { await srv.stop(); }
});

test("print: the per-panel tools menu of the viz kit is hidden in print media (X25.p42-2)", () => {
  const css = readFileSync(join(root, "packages/ui/src/viz/viz.css"), "utf8");
  expect(css).toMatch(/@media print\s*\{\s*\.nbv-tools\s*\{\s*display:\s*none\s*!important/);
});
