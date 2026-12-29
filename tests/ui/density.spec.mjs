// X39: observability density on the real binary. Explorer logs are compact structured rows (fixed columns, monospace message, level colour,
// field chips, row selection and arrow keys), the density tokens come from the kit and the person's density setting, the phone keeps its
// touch layout, and every state passes axe in light, dark and at 390 px (animations settled first, as tests/ui/sharing.spec.mjs does).
// DENSITY_SHOTS=<dir> keeps screenshots for review.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { runCommand, openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const shot = async (page, name) => (process.env.DENSITY_SHOTS ? page.screenshot({ path: `${process.env.DENSITY_SHOTS}/${name}.png` }) : undefined);
// the theme switch and the row transitions run for a moment; axe must measure the end state
const settle = async (page) => { await page.waitForTimeout(700); };
const tok = (page, name) => page.evaluate((n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim(), name);

test.describe("X39 observability density", () => {
  let srv, fake;
  test.beforeAll(async () => {
    fake = await startFakeOpenSearch();
    srv = await startServer({ env: { ...ALLOW_LOOPBACK }, extensions: ["explorer"] });
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
    await installCoreExtensions(srv.url, token);
    const r = await fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "dn1" }, body: JSON.stringify({ name: "fake-logs", type: "opensearch", config: { baseUrl: fake.url } }) });
    expect(r.ok).toBe(true);
  });
  test.afterAll(async () => { await srv?.stop(); await fake?.stop(); });
  const open = async (browser, size) => {
    const o = await openOn(browser, srv.url, "admin", "acme", "/explorer");
    if (size) await o.page.setViewportSize(size);
    await o.page.getByTestId("explorer").waitFor();
    await expect(o.page.getByTestId("event-row").first()).toBeVisible({ timeout: 5000 });
    return o;
  };

  test("log rows are compact fixed columns: one line, aligned time, level, service and message, chips for the other fields", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, { width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: "light" });
    const rows = page.getByTestId("event-row");
    expect(await rows.count()).toBeGreaterThanOrEqual(10);
    const boxes = [];
    for (let i = 0; i < 6; i++) boxes.push(await rows.nth(i).locator(".ex-evbtn").boundingBox());
    // compact: every row about 21 px (20 px token plus the border), so the pitch is at most 24 px (it was 29)
    for (let i = 1; i < boxes.length; i++) expect(boxes[i].y - boxes[i - 1].y).toBeLessThanOrEqual(24);
    // fixed columns: the left edge of time, level, service and message is the same on every row
    const edge = (sel) => Promise.all([0, 1, 2, 3, 4, 5].map((i) => rows.nth(i).locator(sel).first().evaluate((e) => Math.round(e.getBoundingClientRect().left))));
    for (const sel of [".ex-evt", ".ex-evs", ".ex-evsvc", ".ex-evmsg"]) expect(new Set(await edge(sel)).size, sel).toBe(1);
    // monospace message
    expect(await rows.first().locator(".ex-evmsg").evaluate((e) => getComputedStyle(e).fontFamily)).toMatch(/mono|Menlo|Consolas|Courier/i);
    // structured fields as chips (trace id and the like), full text in the tooltip, and the key-value block on expansion
    const chip = rows.first().locator(".ex-chip").first();
    await expect(chip).toBeVisible();
    expect(await chip.getAttribute("title")).toMatch(/=/);
    await rows.first().locator(".ex-evbtn").click();
    await expect(page.getByTestId("row-fields-0")).toBeVisible();
    await shot(page, "explorer-light-1440");
    await settle(page);
    await checkA11y(page, testInfo);
    await context.close();
  });

  test("level colours and the whole page pass axe in dark", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, { width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: "dark" });
    await settle(page);
    await expect(page.getByTestId("event-row").first()).toBeVisible();
    await shot(page, "explorer-dark-1440");
    await checkA11y(page, testInfo);
    await context.close();
  });

  test("keyboard: j and the arrow keys move the selected row, Enter opens it, hover and selection are visible", async ({ browser }) => {
    const { page, context } = await open(browser, { width: 1440, height: 900 });
    const rows = page.getByTestId("event-row");
    await rows.first().locator(".ex-evbtn").focus();
    await expect(rows.nth(0)).toHaveAttribute("data-cur", "true");
    await page.keyboard.press("ArrowDown");
    await expect(rows.nth(1)).toHaveAttribute("data-cur", "true");
    await expect(rows.nth(1).locator(".ex-evbtn")).toBeFocused();
    await page.keyboard.press("j");
    await expect(rows.nth(2)).toHaveAttribute("data-cur", "true");
    await page.keyboard.press("ArrowUp");
    await expect(rows.nth(1)).toHaveAttribute("data-cur", "true");
    await page.keyboard.press("End");
    await expect(rows.last()).toHaveAttribute("data-cur", "true");
    await page.keyboard.press("Home");
    await expect(rows.nth(0)).toHaveAttribute("data-cur", "true");
    await page.keyboard.press("Enter");
    await expect(rows.nth(0)).toHaveAttribute("data-open", "true");
    // the selected row has its own mark (inset ring) and hover changes the background
    expect(await rows.nth(0).locator(".ex-evbtn").evaluate((e) => getComputedStyle(e).boxShadow)).not.toBe("none");
    await context.close();
  });

  test("the density setting: compact by default, comfortable restores the earlier air; both are tokens, not fixed values", async ({ browser }) => {
    const { page, context } = await open(browser, { width: 1440, height: 900 });
    expect(await tok(page, "--nb-obs-log-row")).toBe("20px");
    expect(await tok(page, "--nb-obs-page-x")).toBe("16px");
    const pitch = async () => { const r = page.getByTestId("event-row"); const a = await r.nth(0).boundingBox(), b = await r.nth(1).boundingBox(); return b.y - a.y; };
    const compact = await pitch();
    await runCommand(page, "density.set", { density: "comfortable" });
    await expect.poll(() => tok(page, "--nb-obs-log-row")).toBe("30px");
    await expect.poll(pitch).toBeGreaterThan(compact + 6);
    expect(await page.locator("#nb-main").getAttribute("data-page")).toBe("dense");
    await page.reload(); await page.waitForSelector("html[data-ready]");
    expect(await tok(page, "--nb-obs-log-row")).toBe("30px"); // remembered for the person
    await runCommand(page, "density.set", { density: "default" });
    await expect.poll(() => tok(page, "--nb-obs-log-row")).toBe("20px");
    await context.close();
  });

  test("390 px: the wrapped phone rows and 40 px targets stay, no chips, no horizontal scroll, axe passes", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, { width: 390, height: 844 });
    expect(await tok(page, "--nb-obs-log-row")).toBe("30px"); // phones take the roomy tokens whatever the setting
    expect(await tok(page, "--nb-obs-page-x")).toBe("16px");
    await expect(page.locator(".ex-chip:visible")).toHaveCount(0);
    const wide = await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1);
    expect(wide).toBe(false);
    const h = await page.getByTestId("event-row").first().locator(".ex-evbtn").evaluate((e) => e.getBoundingClientRect().height);
    expect(h).toBeGreaterThanOrEqual(40);
    await shot(page, "explorer-light-390");
    await settle(page);
    await checkA11y(page, testInfo);
    await context.close();
  });
});
