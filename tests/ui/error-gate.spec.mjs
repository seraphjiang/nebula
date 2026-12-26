// The console, page-error and failed-request gate fails tests by default. These tests prove it: each one
// provokes a problem and is marked test.fail(), so the suite is green only when the gate really fails them.
import { test, expect } from "../harness/fixtures.mjs";

test.describe("the gate catches problems", () => {
  test.fail();
  test("console.error", async ({ page }) => {
    await page.goto("about:blank");
    await page.evaluate(() => console.error("boom from the page"));
  });
  test("uncaught page error", async ({ page }) => {
    await page.goto("about:blank");
    await page.evaluate(() => setTimeout(() => { throw new Error("uncaught"); }, 0));
    await page.waitForTimeout(100);
  });
  test("failed request (HTTP 500)", async ({ page, baseURL }) => {
    await page.route("**/boom", (r) => r.fulfill({ status: 500, body: "x" }));
    await page.goto(baseURL + "/");
    await page.evaluate((u) => fetch(u + "/boom"), baseURL);
    await page.waitForTimeout(100);
  });
  test("request that cannot connect", async ({ page, baseURL }) => {
    await page.goto(baseURL + "/");
    await page.evaluate(() => fetch("http://127.0.0.1:1/").catch(() => {}));
    await page.waitForTimeout(100);
  });
  test("problem in a page of another context (asRole)", async ({ asRole }) => {
    const page = await asRole("viewer");
    await page.goto("about:blank");
    await page.evaluate(() => console.error("from an asRole page"));
  });
});

test.describe("an allowlist lets expected problems through, and only those", () => {
  test.use({ allowedErrors: [/expected noise/] });
  test("allowed message passes", async ({ page }) => {
    await page.goto("about:blank");
    await page.evaluate(() => console.error("expected noise"));
  });
  test.describe(() => {
    test.fail();
    test("another message still fails", async ({ page }) => {
      await page.goto("about:blank");
      await page.evaluate(() => console.error("something else"));
    });
  });
});

test("a clean shell passes the gate", async ({ asRole }) => {
  const page = await asRole("admin");
  await page.goto("/");
  await page.waitForSelector("html[data-ready]");
  expect(await page.locator("nav[aria-label=Main]").count()).toBe(1);
});
