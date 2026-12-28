// X25.49 / P5-04 / P5-14: the extension scan mode (operator setting extensions.scan.mode) is announced on Installed and Store as one line in the
// warning tone, and the install dialog says what the mode really does (enforce: a serious finding stops it; warn: it is shown; off: no scan).
// Light, dark and 390 px, axe after the dialog finished fading in. SCAN_SHOTS=<dir> keeps small after-shots.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const shot = async (page, name) => { if (process.env.SCAN_SHOTS) { await page.waitForTimeout(300); await page.screenshot({ path: `${process.env.SCAN_SHOTS}/${name}.jpg`, type: "jpeg", quality: 55 }); } };
async function settled(page) {
  await expect.poll(() => page.evaluate(() => {
    const walk = (r) => { const d = r.querySelector("[role=dialog]"); if (d) return d; for (const e of r.querySelectorAll("*")) if (e.shadowRoot) { const x = walk(e.shadowRoot); if (x) return x; } return null; };
    let n = walk(document), worst = 1;
    while (n) { if (n.nodeType === 1) worst = Math.min(worst, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); }
    return worst;
  }), { message: "the dialog finished fading in" }).toBe(1);
}
const boot = async (mode) => {
  const srv = await startServer({ extensions: ["hello-ext"], env: mode ? { NEBULA_EXTENSIONS_SCAN_MODE: mode } : {} });
  await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token);
  return srv;
};
const open = async (browser, srv, width, theme) => {
  const r = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
  await r.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await r.page.emulateMedia({ colorScheme: theme });
  await r.page.waitForSelector("html[data-ready]");
  return r;
};

test("enforce: no notice on Installed or Store, and the dialog says a serious finding stops the install", async ({ browser }) => {
  const srv = await boot();
  try {
    const { page, context } = await open(browser, srv, 1440, "light");
    await expect(page.getByRole("tab", { name: "Installed" })).toBeVisible();
    await expect(page.getByTestId("scan-mode-bar")).toHaveCount(0);
    await page.getByRole("tab", { name: "Store" }).click();
    await expect(page.getByTestId("scan-mode-bar")).toHaveCount(0);
    await page.getByTestId("install-nebula.hello").click();
    await expect(page.getByRole("dialog").getByTestId("scan-note")).toContainText("A serious finding stops the install");
    await context.close();
  } finally { await srv.stop(); }
});

for (const mode of ["warn", "off"]) for (const theme of ["light", "dark"]) for (const width of [1440, 390]) {
  test(`${mode}: one warning line on Installed and Store, dialog text follows the mode (${theme}, ${width} px)`, async ({ browser }, testInfo) => {
    const srv = await boot(mode);
    try {
      const { page, context } = await open(browser, srv, width, theme);
      const bar = page.getByTestId("scan-mode-bar");
      await expect(bar).toBeVisible();
      await expect(bar).toContainText(`Scan mode is ${mode}`);
      // the warning tone, not the red error alert
      await expect(bar.locator(".nb-alert")).toHaveClass(/nb-alert-warning/);
      await shot(page, `X25-49-installed-${mode}-${theme}-${width}`);
      await page.getByRole("tab", { name: "Store" }).click();
      await expect(bar).toBeVisible();
      await page.getByTestId("install-nebula.hello").click();
      const note = page.getByRole("dialog").getByTestId("scan-note");
      await expect(note).toContainText(mode === "warn" ? "does not stop the install" : "without a scan");
      await expect(note).not.toContainText("stops the install");
      await expect(page.getByRole("dialog").getByTestId("install-unsigned-ack")).toBeVisible();
      await settled(page);
      await shot(page, `X25-49-dialog-${mode}-${theme}-${width}`);
      await checkA11y(page, testInfo, { disable: ["label-content-name-mismatch"] });
      await page.keyboard.press("Escape");
      await page.getByRole("tab", { name: "Trust" }).click();
      await expect(page.getByTestId("scan-mode-notice")).toContainText(`Scan mode is ${mode}`);
      await expect(page.getByTestId("scan-mode-bar")).toHaveCount(0); // not twice on the Trust tab
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
      await context.close();
    } finally { await srv.stop(); }
  });
}
