// X25.p38-3: the first open of a page of a deferred extension (activationEvents) shows the loading state, on a nav click and on a deep link alike, never the old page and
// never "Not found"; a load that fails says so plainly with Try again, which tries again. The extension is slowed on purpose (its entry waits before it answers).
import { join } from "node:path";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { captureRoots } from "../e2e/lib.mjs";

const base = (id, route, title) => ({ id, name: title, version: "0.0.1", description: "TEST FIXTURE ONLY. X25.p38-3.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js" },
  contributes: { nav: [{ id: "p", title, route }] }, activationEvents: ["onRoute:" + route] });
const page = (route, text, guard = "") => `export default { activate(ctx) { ${guard} ctx.ui.registerRoute({ path: "${route}", mount({ root }) { const h = document.createElement("h1"); h.textContent = "${text}"; h.setAttribute("data-testid", "lazy-title"); root.append(h); return () => {}; } }); } };\n`;
const fixtures = [
  ["acme.slowpage", base("acme.slowpage", "/slowpage", "Slow page"), `await new Promise((r) => setTimeout(r, 2500));\n` + page("/slowpage", "Slow page ready")],
  ["acme.slowdeep", base("acme.slowdeep", "/slowdeep", "Slow deep"), `await new Promise((r) => setTimeout(r, 2500));\n` + page("/slowdeep", "Slow deep ready")],
  // the first activate() throws; with localStorage "p38ok" set it works (the module is already loaded, so Try again runs activate once more)
  ["acme.broken", base("acme.broken", "/broken", "Broken page"), page("/broken", "never", `throw new Error("always broken");`)],
  ["acme.flaky", base("acme.flaky", "/flaky", "Flaky page"), page("/flaky", "Flaky ready", `if (!localStorage.getItem("p38ok")) throw new Error("not this time");`)],
];
let srv, dir;
test.beforeAll(async () => {
  dir = mkdtempSync(join(tmpdir(), "nebula-p38-"));
  const fx = [];
  for (const [id, m, code] of fixtures) {
    const d = join(dir, id); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify(m, null, 2)); writeFileSync(join(d, "web/index.js"), code); fx.push(d);
  }
  srv = await startServer({ extensions: [], fixtures: fx });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  for (const [id] of fixtures) await installExtension(srv.url, token, id, []);
});
test.afterAll(async () => { await srv?.stop(); if (dir) rmSync(dir, { recursive: true, force: true }); });
test.use({ allowedErrors: { any: [/not this time/, /always broken/, /Failed to load resource/, /failed to load/i] } });

/** Samples the page while `ready` is not yet true: the loading state is there, the old page and "Not found" are not. */
async function whileLoading(pg, ready, oldText) {
  let samples = 0;
  const end = Date.now() + 1800;
  while (Date.now() < end && !(await ready.isVisible())) {
    await expect(pg.getByTestId("deferred-loading")).toBeVisible();
    await expect(pg.getByText("Not found")).toHaveCount(0);
    if (oldText) await expect(pg.getByText(oldText)).toHaveCount(0);
    samples++;
    await pg.waitForTimeout(150);
  }
  expect(samples, "the loading state was seen more than once before the page came").toBeGreaterThan(3);
}

test("a nav click on a deferred page replaces the old page at once with the loading state, and never says Not found", async ({ browser }) => {
  const { page: pg, context } = await openOn(browser, srv.url, "admin", "acme", "/");
  await expect(pg.locator("nav a[href='/slowpage']").first()).toBeVisible();
  await expect(pg.getByRole("heading", { level: 1 }).first()).toBeVisible();
  const oldHeading = (await pg.getByRole("heading", { level: 1 }).first().innerText()).trim();
  await pg.locator("nav a[href='/slowpage']").first().click();
  await expect(pg.getByTestId("deferred-loading")).toBeVisible({ timeout: 2000 });
  await expect(pg.getByTestId("deferred-loading")).toHaveAttribute("aria-label", "Loading Slow page");
  await whileLoading(pg, pg.getByTestId("lazy-title"), oldHeading);
  await expect(pg.getByTestId("lazy-title")).toHaveText("Slow page ready", { timeout: 15000 });
  await expect(pg.getByTestId("deferred-loading")).toHaveCount(0);
  await context.close();
});

test("a deep link to a deferred page shows the loading state under the right title, not a blank page", async ({ browser }) => {
  // not openOn: it waits for the page to be ready, and the point is what is on screen before that
  const { storageState, token } = await httpLogin(srv.url, "admin", "acme");
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await captureRoots(context, { forceOpen: true });
  const pg = await context.newPage();
  await pg.goto(srv.url + "/slowdeep", { waitUntil: "commit" });
  await expect(pg.getByTestId("deferred-loading")).toBeVisible({ timeout: 2000 });
  await expect(pg.locator(".nb-crumbs")).toContainText("Slow deep");
  await whileLoading(pg, pg.getByTestId("lazy-title"));
  await expect(pg.getByTestId("lazy-title")).toHaveText("Slow deep ready", { timeout: 15000 });
  await context.close();
});

test("a load that fails says so plainly with Try again, not Not found; Try again loads it", async ({ browser }) => {
  const { page: pg, context } = await openOn(browser, srv.url, "admin", "acme", "/");
  await pg.locator("nav a[href='/flaky']").first().click();
  const failed = pg.getByTestId("deferred-failed");
  await expect(failed).toBeVisible({ timeout: 15000 });
  await expect(failed).toContainText("Flaky page could not be loaded");
  await expect(pg.getByText("Not found")).toHaveCount(0);
  await expect(failed).toContainText("failed to start"); // X25.p39-3: a code error is said as what it is
  await expect(failed).not.toContainText("connection");
  await expect(pg.getByRole("button", { name: "Try again" })).toBeVisible();
  await pg.evaluate(() => localStorage.setItem("p38ok", "1"));
  await pg.getByRole("button", { name: "Try again" }).click();
  await expect(pg.getByTestId("lazy-title")).toHaveText("Flaky ready", { timeout: 15000 });
  await expect(failed).toHaveCount(0);
  await context.close();
});

// X25.p39-2: after a failed load every way to the page ends in the failed block: a deep link, and a nav click again; never "Page not found" whatever the timing.
test("a deep link to an extension that always fails, and a nav click on it again, show the failed block and never Not found", async ({ browser }) => {
  const { page: pg, context } = await openOn(browser, srv.url, "admin", "acme", "/broken");
  const failed = pg.getByTestId("deferred-failed");
  await expect(failed).toBeVisible({ timeout: 15000 });
  await expect(failed).toContainText("Broken page could not be loaded");
  await expect(pg.getByText("Not found")).toHaveCount(0);
  await pg.locator("nav a[href='/']").first().click();
  await expect(failed).toHaveCount(0);
  for (let i = 0; i < 3; i++) {
    await pg.locator("nav a[href='/broken']").first().click();
    await expect(failed).toBeVisible({ timeout: 15000 });
    await expect(pg.getByText("Not found")).toHaveCount(0);
    await pg.locator("nav a[href='/']").first().click();
  }
  await context.close();
});
