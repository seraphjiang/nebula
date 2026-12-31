// G6.2: nav entries, a top bar button and commands show and hide by their `when` condition (tests/e2e/fixtures/when-demo). The condition only hides; the
// server still checks every call. A command whose condition does not hold is unavailable to a click, the palette and the automation API alike.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { root } from "../harness/env.mjs";

const ID = "acme.when-demo";
let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: [], fixtures: [join(root, "tests/e2e/fixtures/when-demo")] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, ID, []);
});
test.afterAll(async () => { await srv?.stop(); });

const nav = (page, t) => page.locator("nav a.nb-nav-item", { hasText: t });
const infos = (page) => page.evaluate(async () => Object.fromEntries((await window.nebula.commands.listAll()).filter((c) => c.source === "acme.when-demo").map((c) => [c.id.replace("ext.acme.when-demo.", ""), c])));

test("nav entries and the top bar button follow their conditions; an administrator sees the admin entry, not the viewer one", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/when-always");
  await expect(nav(page, "When always")).toBeVisible();
  await expect(nav(page, "When admin")).toBeVisible();          // 'admin' in user.roles
  await expect(nav(page, "When viewer")).toHaveCount(0);        // !('admin' in user.roles)
  await expect(nav(page, "When prom")).toHaveCount(0);          // datasource.type is not set: false, never an error
  await expect(nav(page, "When here")).toHaveCount(0);          // route == '/when-here' and the page is another
  await expect(page.getByTestId("topbar-wd")).toBeVisible();    // route == '/when-always'
  await nav(page, "When admin").click();
  await expect(page).toHaveURL(/\/when-admin$/);
  await expect(page.getByTestId("topbar-wd")).toHaveCount(0);   // the route changed: the button goes
  await page.evaluate(() => window.nebula.commands.run("nav.go", { path: "/when-here" }));
  await expect(nav(page, "When here")).toBeVisible();           // shown while the route holds ...
  await page.evaluate(() => window.nebula.commands.run("nav.go", { path: "/when-always" }));
  await expect(nav(page, "When here")).toHaveCount(0);          // ... and gone when it does not
  await context.close();
});

test("a viewer sees the viewer entry and not the admin one", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/");
  await expect(nav(page, "When always")).toBeVisible();
  await expect(nav(page, "When viewer")).toBeVisible();
  await expect(nav(page, "When admin")).toHaveCount(0);
  await context.close();
});

test("commands list their condition and whether it holds; one that does not hold is unavailable, to a call as well", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/when-always");
  await expect(nav(page, "When always")).toBeVisible();
  let c = await infos(page);
  expect(c["when.plain"]).toMatchObject({ available: true });
  expect(c["when.plain"].when).toBeUndefined();
  expect(c["when.shown"]).toMatchObject({ when: "route == '/when-always'", whenHolds: true, available: true });
  expect(c["when.hidden"]).toMatchObject({ when: "route == '/nowhere'", whenHolds: false, available: false });
  expect(c["when.hidden"].reason).toMatch(/condition does not hold/);
  const runnable = await page.evaluate(() => window.nebula.commands.list().map((x) => x.id));
  expect(runnable).toContain("ext.acme.when-demo.when.shown");
  expect(runnable).not.toContain("ext.acme.when-demo.when.hidden");
  await expect(page.evaluate(() => window.nebula.commands.run("ext.acme.when-demo.when.hidden", {}))).rejects.toThrow(/unavailable|condition does not hold/);
  // the page changes: the same command now holds or not as the route says
  await page.evaluate(() => window.nebula.commands.run("nav.go", { path: "/when-admin" }));
  c = await infos(page);
  expect(c["when.shown"]).toMatchObject({ whenHolds: false, available: false });
  await context.close();
});
