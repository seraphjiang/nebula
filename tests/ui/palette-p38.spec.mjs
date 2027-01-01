// X25.p38-5: typing "dash" lists titles, not agent tool descriptions, with word matches before scattered letters; Escape gives focus back to the button that opens the palette
// when the palette was opened from the page body by the shortcut.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { openPalette } from "../harness/palette.mjs";

test("palette: short titles, prefix matches first, and Escape returns focus to the search button", async ({ browser }) => {
  const srv = await startServer({ extensions: ["dashboards"] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
    await installCoreExtensions(srv.url, token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    await page.locator("body").click({ position: { x: 5, y: 300 } }); // nothing useful has focus
    await openPalette(page);
    await page.getByTestId("palette-input").fill("dash");
    const items = page.getByTestId("palette-item");
    await expect(items.first()).toContainText("Dashboards");
    const texts = await items.allInnerTexts();
    expect(texts.length).toBeGreaterThan(0);
    for (const t of texts) {
      expect(t, "no tool description in the list").not.toMatch(/Destructive/);
      expect(t.split("\n")[0].length, t).toBeLessThanOrEqual(60);
    }
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("palette")).toHaveCount(0);
    await expect(page.getByTestId("palette-open")).toBeFocused();
    await context.close();
  } finally { await srv.stop(); }
});
