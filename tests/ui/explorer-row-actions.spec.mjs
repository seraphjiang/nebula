// G4.1: the Explorer provides the point explorer.row-actions; an extension that only has a manifest adds an entry to the row menu, and disabling it removes the entry without a reload.
import { fileURLToPath } from "node:url";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { runCommand, openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const CONTRIB = "nebula.explorer-actions-sample";

test.describe("Explorer row actions (explorer.row-actions)", () => {
  let srv, fake, token;
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  test.beforeAll(async () => {
    fake = await startFakeOpenSearch();
    srv = await startServer({ env: { ...ALLOW_LOOPBACK }, extensions: ["explorer"], fixtures: [fileURLToPath(new URL("../../extensions/explorer-actions-sample", import.meta.url))] }); // manifest only: nothing to build
    ({ token } = await httpLogin(srv.url, "admin", "acme"));
    await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
    await call("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: fake.url } });
    expect((await call("POST", "/v1/extensions", { id: CONTRIB, allowUnsigned: true })).status).toBe(201); // the dependency is installed: no plan needed
    expect((await call("PATCH", "/v1/extensions/" + CONTRIB, { policy: "default-on" })).status).toBe(200);
  });
  test.afterAll(async () => { await srv?.stop(); await fake?.stop(); });

  test("the contributed action is in the row menu, opens its route filled from the row, and goes when the contributor is disabled, without a reload", async ({ browser }, testInfo) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/explorer");
    await page.getByTestId("explorer").waitFor();
    const first = page.getByTestId("event-row").first();
    await expect(first).toBeVisible();
    await first.hover();
    await page.getByTestId("row-actions-0").click();
    const entry = page.getByTestId("row-action-find-traces");
    await expect(entry).toHaveText("Find traces for this service");
    await page.waitForTimeout(300);
    await checkA11y(page, testInfo);
    await entry.click();
    await expect(page).toHaveURL(/\/traces\?service=[^&]+/);
    await page.goBack();
    await page.getByTestId("explorer").waitFor();
    // disabling the contributor from this page (the same command the Extensions screen runs) takes the entry away; the page is not reloaded
    await page.evaluate(() => { window.__noReload = true; });
    await runCommand(page, "extension.policy", { id: CONTRIB, policy: "blocked" });
    await expect(page.getByTestId("row-actions-0")).toHaveCount(0);
    expect(await page.evaluate(() => window.__noReload)).toBe(true);
    await runCommand(page, "extension.policy", { id: CONTRIB, policy: "default-on" });
    await expect(page.getByTestId("row-actions-0")).toHaveCount(1);
    await context.close();
  });

  test("X25.p27-2: at 390 the Trace, Metrics and More links sit clear of the time, level and service name on every row", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/explorer");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("row-actions-0")).toBeVisible();
    const overlaps = await page.getByTestId("event-row").evaluateAll((rows) => { // the page is in a shadow root: query from the rows
      const hit = (a, b) => a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5;
      const out = []; let withTrace = 0;
      for (const row of rows) {
        const rel = row.querySelector(".ex-rel")?.getBoundingClientRect(); if (!rel) continue;
        if (row.querySelector('[data-testid^="row-related-trace-"]')) withTrace++;
        for (const sel of [".ex-evt", ".ex-evs", ".ex-evsvc"]) { const el = row.querySelector(sel); if (el && hit(rel, el.getBoundingClientRect())) out.push(row.dataset.row + " " + sel + " " + (el.textContent || "")); }
      }
      return { out, withTrace, wide: document.documentElement.scrollWidth > innerWidth, n: rows.length };
    });
    expect(overlaps.withTrace).toBeGreaterThan(3);
    expect(overlaps.out).toEqual([]);
    expect(overlaps.wide).toBe(false);
    await context.close();
  });

  test("R165-01: the shell refuses a path with a dot segment (also encoded), a backslash or a leading //, and the address does not change", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/explorer");
    await page.getByTestId("explorer").waitFor();
    const before = await page.evaluate(() => location.pathname + location.search);
    for (const path of ["/..//evil.example", "/a/%2e%2e//e.com", "/a/%2E%2e/b", "/a/./b", "/a/..", "/a\\b", "//evil.example", "evil"]) {
      expect((await runCommand(page, "nav.go", { path })).ok, path).toBe(false);
      expect(await page.evaluate(() => location.pathname + location.search), path).toBe(before);
    }
    await context.close();
  });
});
