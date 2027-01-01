// X25.p43-1: the agent dock is keyboard reachable both ways: focus lands in the message box on open, Escape closes it and gives focus back
// to the opener, and a page chosen from the palette closes the phone overlay instead of loading underneath it.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../harness/server.mjs";
import { openOn } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });

for (const [name, size] of [["phone 390", { width: 390, height: 800 }], ["desktop 1440", { width: 1440, height: 900 }]]) {
  test(`dock keyboard at ${name}: focus in the message box, Escape closes and returns focus`, async ({ browser }) => {
    const srv = await startServer({ extensions: [] });
    try {
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
      await page.setViewportSize(size);
      const opener = page.locator('[data-nebula-command="agent.open"]');
      await expect(opener).toBeVisible();
      await opener.focus();
      await page.keyboard.press("Enter");
      const box = page.getByRole("textbox", { name: "Message" });
      await expect(box).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(page.locator("#nb-agent-dock")).toHaveCount(0);
      await expect(page.locator('[data-nebula-command="agent.open"]')).toBeFocused();
      await context.close();
    } finally { await srv.stop(); }
  });
}

test("dock keyboard at phone 390: a page chosen in the palette closes the overlay", async ({ browser }) => {
  const srv = await startServer({ extensions: [] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    await page.setViewportSize({ width: 390, height: 800 });
    await page.locator('[data-nebula-command="agent.open"]').click();
    await expect(page.locator("#nb-agent-dock")).toBeVisible();
    await page.keyboard.press("Control+k");
    const input = page.getByRole("combobox", { name: "Search commands" });
    await expect(input).toBeVisible();
    await input.fill("Settings");
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/settings/);
    await expect(page.locator("#nb-agent-dock")).toHaveCount(0);
    await context.close();
  } finally { await srv.stop(); }
});
