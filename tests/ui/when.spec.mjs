// G6.2: nav entries, a top bar button and commands show and hide by their `when` condition (tests/e2e/fixtures/when-demo). The condition only hides; the
// server still checks every call. A command whose condition does not hold is unavailable to a click, the palette and the automation API alike.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { root } from "../harness/env.mjs";
import { openPalette } from "../harness/palette.mjs";
import { captureRoots } from "../e2e/lib.mjs";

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
  expect(c["acme.when-demo.plain"]).toMatchObject({ available: true });
  expect(c["acme.when-demo.plain"].when).toBeUndefined();
  expect(c["acme.when-demo.shown"]).toMatchObject({ when: "route == '/when-always'", whenHolds: true, available: true });
  expect(c["acme.when-demo.hidden"]).toMatchObject({ when: "route == '/nowhere'", whenHolds: false, available: false });
  expect(c["acme.when-demo.hidden"].reason).toMatch(/condition does not hold/);
  const runnable = await page.evaluate(() => window.nebula.commands.list().map((x) => x.id));
  expect(runnable).toContain("ext.acme.when-demo.acme.when-demo.shown");
  expect(runnable).not.toContain("ext.acme.when-demo.acme.when-demo.hidden");
  await expect(page.evaluate(() => window.nebula.commands.run("ext.acme.when-demo.acme.when-demo.hidden", {}))).rejects.toThrow(/unavailable|condition does not hold/);
  // the page changes: the same command now holds or not as the route says
  await page.evaluate(() => window.nebula.commands.run("nav.go", { path: "/when-admin" }));
  c = await infos(page);
  expect(c["acme.when-demo.shown"]).toMatchObject({ whenHolds: false, available: false });
  await context.close();
});

// X25.p30-1: a route whose nav entry is hidden by `when` is answered the same in the bar and the body: Not found, never the page.
test("a route hidden by its condition is Not found in the bar and in the body; where the condition holds the page opens", async ({ browser }) => {
  const v = await openOn(browser, srv.url, "viewer", "acme", "/when-admin");
  await expect(v.page.locator(".nb-crumbs [aria-current=page]")).toHaveText("Not found");
  await expect(v.page.getByText("Page /when-admin")).toHaveCount(0);
  await expect(v.page.locator("main")).toContainText(/not found/i);
  await v.context.close();
  const a = await openOn(browser, srv.url, "admin", "acme", "/when-admin");
  await expect(a.page.locator(".nb-crumbs [aria-current=page]")).toHaveText("When admin");
  await expect(a.page.getByText("Page /when-admin")).toBeVisible();
  await a.context.close();
});

// X25.p30-3: the command palette follows a command's `when` too.
test("the palette lists a command whose condition holds and not one whose condition does not", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/when-always");
  await openPalette(page);
  await page.keyboard.type("Shown on the always page");
  await expect(page.getByTestId("palette").getByText("Shown on the always page", { exact: true })).toBeVisible({ timeout: 10000 });
  await page.keyboard.press("Control+a"); await page.keyboard.type("Never shown");
  await page.waitForTimeout(600);
  await expect(page.getByTestId("palette").getByText("Never shown", { exact: true })).toHaveCount(0);
  await page.keyboard.press("Control+a"); await page.keyboard.type("Plain command");
  await expect(page.getByTestId("palette").getByText("Plain command", { exact: true })).toBeVisible({ timeout: 10000 });
  await context.close();
});

// R174-02: the evaluator is a lazy chunk. When it cannot be had, a page whose entries all carry a `when` answers Not found (fail closed) instead of rendering nothing.
async function openWithoutEvaluator(browser, how, path) {
  const { storageState, token } = await httpLogin(srv.url, "admin", "acme");
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
  await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await captureRoots(context, { forceOpen: true });
  await context.route(/\/_shell\/chunk-[A-Z0-9]+\.js$/, async (r) => {
    const res = await r.fetch();
    if (!(await res.text()).includes("the condition is too long")) return r.fulfill({ response: res }); // only the evaluator chunk (R202-02: the shell bundles the parser itself, so it is found by one of the parser's own messages, not by an import of it)
    if (how === "fail") return r.abort();
    return new Promise(() => {}); // never answers
  });
  const page = await context.newPage();
  await page.goto(srv.url + path);
  return { page, context };
}
test.describe("the condition evaluator cannot be loaded", () => {
  test.use({ allowedErrors: { any: [/ERR_FAILED|Failed to load resource|Failed to fetch dynamically|net::|evaluator/i] } });
  test("a failed chunk: a deep link to a page hidden by its condition answers Not found, and the entries stay hidden", async ({ browser }) => {
    const { page, context } = await openWithoutEvaluator(browser, "fail", "/when-admin");
    await page.waitForSelector("html[data-ready]", { timeout: 20000 });
    await expect(page.locator(".nb-crumbs [aria-current=page]")).toHaveText("Not found", { timeout: 20000 });
    await expect(page.getByText("Page /when-admin")).toHaveCount(0);
    await expect(page.locator("main")).toContainText(/not found/i, { timeout: 20000 }); // the body answers too, it is not left empty
    await expect(nav(page, "When admin")).toHaveCount(0);
    await expect(nav(page, "When always")).toBeVisible(); // an entry without a condition is unaffected
    await context.close();
  });
  test("a chunk that never arrives: after the shell's wait the same deep link answers Not found", async ({ browser }) => {
    const { page, context } = await openWithoutEvaluator(browser, "hang", "/when-admin");
    await page.waitForSelector("html[data-ready]", { timeout: 20000 });
    await expect(page.locator("main")).toContainText(/not found/i, { timeout: 40000 });
    await expect(page.getByText("Page /when-admin")).toHaveCount(0);
    await context.close();
  });
});
