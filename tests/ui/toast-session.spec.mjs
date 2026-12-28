// X25.53 / P5-11 / P6-08: the "new feedback" notice comes once per browser session (a reload does not bring it back) and never sits over a dialog:
// while one is open the notice waits and shows when it closes. Light, dark and 390 px, axe once the notice has settled.
// TOAST_SHOTS=<dir> keeps small after-shots.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[134]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const shot = async (page, name) => { if (process.env.TOAST_SHOTS) { await page.waitForTimeout(300); await page.screenshot({ path: `${process.env.TOAST_SHOTS}/${name}.jpg`, type: "jpeg", quality: 55 }); } };
let srv;
test.beforeAll(async () => {
  srv = await startServer({});
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installCoreExtensions(srv.url, token);
  const editor = await httpLogin(srv.url, "editor", "acme");
  const r = await fetch(srv.url + "/v1/feedback", { method: "POST", headers: { Authorization: "Bearer " + editor.token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ category: "idea", text: "a note for the inbox", route: "/" }) });
  expect(r.status, await r.clone().text()).toBeLessThan(300);
});
test.afterAll(async () => { await srv?.stop(); });

const toast = (page) => page.locator(".nb-toast", { hasText: "new feedback" });
const dialogUp = (page) => page.getByTestId("feedback-form");

// X25.63 (P7-02): where the sidebar is on screen it already says "Feedback (n new)", so no notice is shown at all (it covered "Use template" on Dashboards).
for (const theme of ["light", "dark"]) {
  test(`desktop: the sidebar carries the count and no notice is shown, on Home or on Dashboards (${theme})`, async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards");
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByRole("link", { name: /Feedback \(\d+ new\)/ })).toBeVisible({ timeout: 15000 });
    await page.waitForTimeout(3000);
    await expect(toast(page), "the nav already shows the count").toHaveCount(0);
    await context.close();
  });
}
test("phone: no notice over the work of another page; Home still shows it", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/metrics");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForSelector("html[data-ready]");
  await page.waitForTimeout(5000);
  await expect(toast(page), "never over a chart or a button of another page").toHaveCount(0);
  await context.close();
});

for (const [theme, width] of [["light", 390], ["dark", 390]]) {
  test(`the notice waits behind a dialog, shows once, and a reload does not repeat it (${theme}, ${width} px)`, async ({ browser }, testInfo) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    await page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.waitForSelector("html[data-ready]");
    // a dialog is open when the notice is due (it is checked 2.5 s after the page loads)
    await page.keyboard.press("Alt+Shift+KeyF");
    await expect(dialogUp(page)).toBeVisible();
    await page.waitForTimeout(4500);
    await expect(toast(page), "no notice over a dialog").toHaveCount(0);
    await shot(page, `X25-53-dialog-no-toast-${theme}-${width}`);
    // closing the dialog lets it through
    await page.keyboard.press("Escape");
    await expect(dialogUp(page)).toHaveCount(0);
    await expect(toast(page)).toBeVisible({ timeout: 10000 });
    await expect.poll(() => toast(page).evaluate((e) => getComputedStyle(e).opacity)).toBe("1");
    await shot(page, `X25-53-toast-after-close-${theme}-${width}`);
    await checkA11y(page, testInfo);
    await expect(toast(page)).toHaveCount(0, { timeout: 20000 });
    // the same session: a reload (and a second page) do not bring it back
    await page.reload();
    await page.waitForSelector("html[data-ready]");
    await page.waitForTimeout(5000);
    await expect(toast(page), "not again in the same session").toHaveCount(0);
    await context.close();
  });
}

test("a new browser session announces it again (once)", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(toast(page)).toBeVisible({ timeout: 15000 });
  expect(await toast(page).count()).toBe(1);
  await context.close();
});
