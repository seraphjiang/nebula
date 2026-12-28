// Smoke tests of the current shell: boot, navigation, the sample extension in its shadow root, accessibility,
// and one visual snapshot. Tagged @remote: they also run against a BASE_URL target that has the sample extension.
import { test, expect } from "../harness/fixtures.mjs";
import { captureRoots } from "../e2e/lib.mjs";

test.describe("shell @remote", () => {
  test("boots, shows the nav, and reports no console or network errors", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator("nav[aria-label=Main]")).toBeVisible();
    await expect(page.locator("main")).toBeVisible();
    await expect(page).toHaveTitle(/Nebula/);
  });

  test("nav opens the sample extension inside a closed shadow root, without CSS leaking out", async ({ asRole }) => {
    const page = await asRole("admin");
    await captureRoots(page); // extension roots are closed; tests look inside through this init script only
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await page.locator("nav a", { hasText: "Hello" }).click();
    const host = page.locator('main [data-extension="nebula.hello"]');
    await host.waitFor();
    expect(new URL(page.url()).pathname).toBe("/hello");
    expect(await host.evaluate((h) => window.__root(h)?.querySelector("h1")?.textContent)).toBe("Hello from nebula.hello");
    expect(await page.evaluate(() => document.querySelector("#hello-user"))).toBeNull(); // not in the light DOM
    // the extension's red h1 must not restyle the shell's own heading
    expect(await page.evaluate(() => getComputedStyle(document.querySelector(".nb-nav .nb-brand")).color)).not.toBe("rgb(255, 0, 0)");
  });

  test("shell and extension page have no serious accessibility violations", async ({ asRole, a11y }) => {
    const page = await asRole("viewer");
    await page.goto("/hello");
    await page.locator('main [data-extension="nebula.hello"]').waitFor();
    await a11y(page);
  });

  test("shell looks as expected (visual snapshot)", async ({ asRole }) => {
    test.skip(!!process.env.BASE_URL && !process.env.NEBULA_UI_VISUAL, "visual baselines belong to the local build; set NEBULA_UI_VISUAL=1 to compare a remote target");
    const page = await asRole("admin");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator(".nb-nav")).toHaveScreenshot("nav.png");
  });
});

test.describe("anonymous visitor", () => {
  // The refused boot call (401) and the missing sign-in status route (404, this server has no identity module) are the
  // expected behaviour here, so they and the browser's console lines about them are allowed.
  test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });
  test("is sent to the sign-in page and sees no nav", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: /Sign in to Nebula/ })).toBeVisible();
    await expect(page.locator("nav")).toHaveCount(0);
  });
});
