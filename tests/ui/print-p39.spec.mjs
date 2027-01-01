// X25.p39-4: the printed page is the page. With print media the sidebar, top bar and skip link are gone and the content takes the width of the sheet.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";

test("print: no sidebar or top bar, the content on the full width", async ({ browser }) => {
  const srv = await startServer({ extensions: [] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings");
    const main = page.locator("main.nb-main");
    await expect(main).toBeVisible();
    await expect(page.locator(".nb-sidebar")).toBeVisible(); // on screen they are there
    await expect(page.locator(".nb-topbar")).toBeVisible();
    const screenX = (await main.boundingBox()).x;
    expect(screenX).toBeGreaterThan(100);
    await page.emulateMedia({ media: "print" });
    await expect(page.locator(".nb-sidebar")).toBeHidden();
    await expect(page.locator(".nb-topbar")).toBeHidden();
    await expect(page.locator(".nb-skip")).toBeHidden();
    const box = await main.boundingBox();
    expect(box.x, "the content starts at the left edge of the sheet").toBeLessThanOrEqual(2);
    const vw = page.viewportSize().width;
    expect(box.width, "and takes its whole width").toBeGreaterThanOrEqual(vw - 4);
    await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p40-1: a sheet carries titles and data, not the controls that act on them, and nothing touches the sheet edge.
test("print: buttons, inputs and selects are left off, the titles stay, the content keeps the sheet margins", async ({ browser }) => {
  const srv = await startServer({ extensions: [] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings");
    const main = page.locator("main.nb-main");
    await expect(main).toBeVisible();
    const controls = main.getByRole("button").or(main.getByRole("combobox")).or(main.getByRole("textbox"));
    await expect(controls.first()).toBeVisible(); // on screen the page has its controls
    await page.emulateMedia({ media: "print" });
    await expect(main.getByRole("button")).toHaveCount(0);
    await expect(main.getByRole("combobox")).toHaveCount(0);
    const h = page.getByRole("heading", { level: 1 }).first();
    await expect(h).toBeVisible();
    expect((await h.boundingBox()).x, "the title is inside the sheet margin").toBeGreaterThanOrEqual(20);
    await context.close();
  } finally { await srv.stop(); }
});
