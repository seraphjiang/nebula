// X25.p48-1: a tab bar wider than its box (Extensions at 390 px) shows an edge cue in both themes and scrolls the focused tab into view,
// so the last tab (Trust) is reachable by keyboard and a touch user sees there is more.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../harness/server.mjs";
import { openOn } from "../harness/agent.mjs";

let srv;
test.beforeAll(async () => { srv = await startServer({ extensions: [] }); });
test.afterAll(async () => { await srv?.stop(); });

for (const scheme of ["light", "dark"]) {
  test(`the Extensions tab bar at 390 px has a cue and reaches the last tab (${scheme})`, async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto(srv.url + "/admin/extensions");
    await page.waitForSelector("html[data-ready]");
    const list = page.locator('[role="tablist"]').first();
    await expect(list).toBeVisible();
    const m = () => list.evaluate((l) => ({ over: l.scrollWidth > l.clientWidth, start: l.hasAttribute("data-fade-start"), end: l.hasAttribute("data-fade-end"), mask: getComputedStyle(l).maskImage || getComputedStyle(l).webkitMaskImage, left: l.scrollLeft }));
    const first = await m();
    expect(first.over).toBe(true); // the premise: the bar is wider than its box
    expect(first.end).toBe(true);
    expect(first.mask).not.toBe("none"); // a visible cue at the end with tabs behind it
    const last = list.locator('[role="tab"]').last();
    await list.locator('[role="tab"][aria-selected="true"]').focus();
    await page.keyboard.press("End");
    await expect(last).toBeFocused();
    await expect.poll(async () => last.evaluate((t) => { const a = t.getBoundingClientRect(), b = t.parentElement.getBoundingClientRect(); return a.right <= b.right + 0.5 && a.left >= b.left - 0.5; })).toBe(true);
    const end = await m();
    expect(end.end).toBe(false); // nothing behind the last tab: no cue there
    expect(end.start).toBe(true); // but the earlier tabs are behind the start
    expect(end.mask).not.toBe("none");
    await context.close();
  });
}
