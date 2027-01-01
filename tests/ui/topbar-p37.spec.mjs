// X25.p37-1: at 390 px the top bar title is not squeezed to a few letters beside the search button; the page heading below names the page in full.
// At desktop width the bar still shows the title.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";

test("the top bar title leaves a phone screen and stays on a desktop one", async ({ browser }) => {
  const srv = await startServer({ extensions: [] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings");
    const crumb = page.locator(".nb-crumbs");
    const heading = page.getByRole("heading", { name: "Settings", level: 1 }).first();
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect(crumb).toContainText("Settings");
    expect((await crumb.boundingBox()).width).toBeGreaterThan(40);
    await page.setViewportSize({ width: 390, height: 800 });
    await expect(heading).toBeVisible();
    expect((await crumb.boundingBox()).width).toBeLessThanOrEqual(1);
    await expect(crumb).toContainText("Settings"); // still in the page for a screen reader
    const search = page.locator(".nb-topbar .nb-search-hint");
    await expect(search).toBeVisible(); // boundingBox does not wait: right after the resize the bar can still be laying out (it was null in a full run)
    await expect.poll(async () => (await search.boundingBox())?.x ?? 0).toBeGreaterThan(40); // the bar is the menu button, then the buttons: no title squeezed in
    expect(await page.title()).toContain("Settings");
    await context.close();
  } finally { await srv.stop(); }
});
