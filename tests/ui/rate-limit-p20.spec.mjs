// X25.p20-1..3: pages answered with 429 (Retry-After) speak the shared sentence with a countdown, never the server's own wording twice,
// and never show counts for a list that did not load. Stand-in: the data calls of the page are answered 429, the boot calls pass.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { captureRoots } from "../e2e/lib.mjs";

let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: ["sample-data"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installCoreExtensions(srv.url, token);
  await installExtension(srv.url, token, "nebula.sample-data", ["datasource:*", "agent:contribute"]);
});
test.afterAll(async () => { await srv?.stop(); });
async function open(browser, path) {
  const { storageState, token } = await httpLogin(srv.url, "admin", "acme");
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  return { page, context, go: async () => { await page.goto(srv.url + path); await page.waitForSelector("html[data-ready]"); } };
}

const limited = (page, re) => page.route(re, (r) => r.fulfill({ status: 429, contentType: "application/json", headers: { "Retry-After": "7" }, body: JSON.stringify({ code: "rate_limited", message: "Too many queries from you in the last minute.", hint: "Retry after the time in the Retry-After header." }) }));

test.use({ allowedErrors: { any: [/\b429\b/] } });

test.describe("rate limits, pass 20", () => {
  test("p20-1: Sample data shows the shared sentence and a countdown, and no duplicate details", async ({ browser }) => {
    const { page, context, go } = await open(browser, "/sample-data");
    await limited(page, /\/v1\/sampledata\//);
    await go();
    const err = page.getByRole("alert");
    await expect(err).toContainText("Too many requests. Wait a few seconds and try again.");
    await expect(err).not.toContainText("Too many queries from you");
    await expect(err.getByTestId("retry-wait")).toContainText(/Available in [1-7]s/);
    await expect(err.getByRole("button", { name: /^Try again/ })).toBeDisabled();
    expect(await err.getByText("Too many requests. Wait a few seconds and try again.").count()).toBe(1);
    await context.close();
  });

  test("p20-2: Feedback prints no server hint for a 429 and no counts for a list that did not load", async ({ browser }) => {
    const { page, context, go } = await open(browser, "/feedback");
    await limited(page, /\/v1\/feedback(\?|$)/);
    await go();
    await expect(page.getByText("Too many requests. Wait a few seconds and try again.").first()).toBeVisible();
    await expect(page.getByText("Retry after the time in the Retry-After header")).toHaveCount(0);
    await expect(page.getByRole("tab", { name: /^All\b/ }).or(page.getByRole("button", { name: /^All\b/ })).first()).not.toContainText(/\d/);
    await context.close();
  });

  // R140-04: a long server message in an error is capped in height and scrolls (and can be reached by keyboard), at 1440 and 390
  for (const vp of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
    test(`R140-04: a very long error message stays inside a capped, scrollable box (${vp.width})`, async ({ browser }, info) => {
      const { page, context, go } = await open(browser, "/sample-data");
      await page.setViewportSize(vp);
      const long = Array.from({ length: 160 }, (_, i) => `The data source answered line ${i + 1} of a very long message.`).join(" ");
      await page.route(/\/v1\/sampledata\//, (r) => r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ code: "bad_request", message: long }) }));
      await go();
      const box = page.getByRole("alert").locator(".nbd-error-detail");
      await expect(box).toBeVisible();
      const m = await box.evaluate((e) => ({ h: e.getBoundingClientRect().height, sh: e.scrollHeight, ov: getComputedStyle(e).overflowY, ti: e.getAttribute("tabindex") }));
      expect(m.h).toBeLessThanOrEqual(181); expect(m.sh).toBeGreaterThan(m.h); expect(m.ov).toBe("auto");
      // R141-01: it overflows, so it is a named, focusable group with the kit's focus ring (also when the message is JSX, as FriendlyError passes it)
      await expect(box).toHaveAttribute("tabindex", "0"); await expect(box).toHaveAttribute("role", "group"); await expect(box).toHaveAttribute("aria-label", "Details of the error");
      await box.focus(); await page.keyboard.press("Tab"); await page.keyboard.press("Shift+Tab");
      expect(await box.evaluate((e) => getComputedStyle(e).outlineStyle)).not.toBe("none");
      if (process.env.P41_SHOTS) await page.screenshot({ path: `${process.env.P41_SHOTS}/r140-04-${vp.width}.png` });
      await context.close();
    });
  }

  test("R141-01: a short error message gets no tab stop and no group role", async ({ browser }) => {
    const { page, context, go } = await open(browser, "/sample-data");
    await page.route(/\/v1\/sampledata\//, (r) => r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ code: "bad_request", message: "The data source said no." }) }));
    await go();
    const box = page.getByRole("alert").locator(".nbd-error-detail");
    await expect(box).toContainText("The data source said no.");
    for (const a of ["tabindex", "role", "aria-label"]) await expect(box).not.toHaveAttribute(a, /.*/);
    await context.close();
  });

  // R142-03: the container narrows without a window resize (a side panel, a split pane): the overflow check follows the element
  test("R142-03: the tab stop follows the container width, not only the window", async ({ browser }) => {
    const { page, context, go } = await open(browser, "/sample-data");
    await page.setViewportSize({ width: 1440, height: 900 });
    const text = Array.from({ length: 4 }, (_, i) => `Line ${i + 1} of a message that is long enough to need a few lines.`).join(" ");
    await page.route(/\/v1\/sampledata\//, (r) => r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ code: "bad_request", message: text }) }));
    await go();
    const box = page.getByRole("alert").locator(".nbd-error-detail");
    await expect(box).toContainText("Line 1 of");
    await expect(box).not.toHaveAttribute("tabindex", /.*/); // wide: it fits
    await box.evaluate((e) => { e.style.width = "140px"; e.style.maxWidth = "140px"; }); // only the element narrows; no window resize
    await expect(box).toHaveAttribute("tabindex", "0");
    await box.evaluate((e) => { e.style.width = ""; e.style.maxWidth = ""; });
    await expect(box).not.toHaveAttribute("tabindex", /.*/);
    await context.close();
  });
});
