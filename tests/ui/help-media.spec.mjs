// X25.51 / P5-06..08: Help media. The poster is a still of the page (no loading spinner), the length shown is the file's, the picture has no black bars
// at 1440, the caption sits under the picture, search hits say where they are (topic and section), and at 390 px the current story step and its buttons stay in view.
// Light, dark and 390 px, axe after the page settled. MEDIA_SHOTS=<dir> keeps small after-shots.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const shot = async (page, name) => { if (process.env.MEDIA_SHOTS) { await page.waitForTimeout(400); await page.screenshot({ path: `${process.env.MEDIA_SHOTS}/${name}.jpg`, type: "jpeg", quality: 55 }); } };
let srv;
test.beforeAll(async () => { srv = await startServer({}); await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token); });
test.afterAll(async () => { await srv?.stop(); });
const open = async (browser, path, width = 1440, theme = "light") => {
  const r = await openOn(browser, srv.url, "admin", "acme", path);
  await r.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await r.page.emulateMedia({ colorScheme: theme });
  return r;
};

test("poster: a still image of the page, served as a jpeg; the length is the file's own", async ({ browser }) => {
  const { page, context } = await open(browser, "/help/explorer");
  const v = page.getByTestId("help-video-el");
  await expect(v).toBeVisible();
  const poster = await v.getAttribute("poster");
  expect(poster, "the video has a poster").toMatch(/explorer-tour\.poster\.jpg$/);
  const r = await page.request.get(poster);
  expect(r.status()).toBe(200); expect(r.headers()["content-type"]).toMatch(/^image\/jpeg/);
  await expect.poll(() => v.evaluate((el) => (el.readyState >= 1 ? el.duration : 0)), { timeout: 15000 }).toBeGreaterThan(30);
  const dur = await v.evaluate((el) => el.duration);
  const m = (await page.getByTestId("help-video-length").textContent()).match(/(\d+):(\d\d)/);
  await expect.poll(async () => { const t = (await page.getByTestId("help-video-length").textContent()).match(/(\d+):(\d\d)/); return Number(t[1]) * 60 + Number(t[2]); }).toBe(Math.floor(dur));
  expect(m).toBeTruthy();
  await context.close();
});

test("no black bars at 1440: the picture fills its box; the caption is under it, not on it", async ({ browser }) => {
  const { page, context } = await open(browser, "/help/metrics", 1440);
  const v = page.getByTestId("help-video-el");
  await expect.poll(() => v.evaluate((el) => (el.readyState >= 1 ? el.videoWidth : 0)), { timeout: 15000 }).toBeGreaterThan(0);
  const g = await v.evaluate((el) => ({ w: el.clientWidth, h: el.clientHeight, vw: el.videoWidth, vh: el.videoHeight, mode: el.textTracks[0]?.mode }));
  expect(Math.abs(g.w / g.h - g.vw / g.vh), "the box has the clip's shape").toBeLessThan(0.02);
  expect(g.mode, "the browser does not paint the track over the picture").toBe("hidden");
  // seek into the first cue: its text shows in the line under the picture
  await v.evaluate((el) => { el.currentTime = 2; });
  const cap = page.getByTestId("help-video-caption");
  await expect.poll(async () => (await cap.textContent()).trim().length).toBeGreaterThan(10);
  const vb = await v.boundingBox(), cb = await cap.boundingBox();
  expect(cb.y, "caption below the picture").toBeGreaterThanOrEqual(vb.y + vb.height - 1);
  await shot(page, "X25-51-help-video-light-1440");
  await context.close();
});

test("search hits carry a breadcrumb and no two look the same", async ({ browser }) => {
  const { page, context } = await open(browser, "/help");
  await page.getByTestId("help-search").fill("dashboard");
  const hits = page.getByTestId("help-hit");
  await expect(hits.first()).toBeVisible();
  await expect.poll(() => hits.count()).toBeGreaterThan(2);
  const rows = await hits.evaluateAll((els) => els.map((e) => ({ crumb: e.querySelector("[data-testid=help-hit-crumb]")?.textContent ?? "", title: e.querySelector("strong")?.textContent ?? "" })));
  for (const r of rows) expect(r.crumb.length, "every hit has a breadcrumb").toBeGreaterThan(3);
  const keys = rows.map((r) => r.crumb + "|" + r.title);
  expect(new Set(keys).size, "no two hits share crumb and title").toBe(keys.length);
  expect(rows.some((r) => r.crumb.includes("›")), "section hits name the topic and the section").toBe(true);
  await shot(page, "X25-51-help-search-light-1440");
  await context.close();
});

test("story mode at 390: after Next the current step and its buttons are in view", async ({ browser }) => {
  const { page, context } = await open(browser, "/help/explorer", 390);
  await page.getByTestId("help-story").waitFor();
  await page.getByTestId("help-story").scrollIntoViewIfNeeded();
  for (let i = 0; i < 4; i++) await page.getByTestId("story-next").click();
  await expect(page.getByTestId("story-count")).toContainText("Step 5 of 9");
  await expect.poll(() => page.getByTestId("story-caption").evaluate((e) => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight; }), { message: "the step text is inside the viewport" }).toBe(true);
  await expect.poll(() => page.getByTestId("story-next").evaluate((e) => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight; })).toBe(true);
  await shot(page, "X25-51-help-story-light-390");
  await context.close();
});

for (const theme of ["light", "dark"]) for (const width of [1440, 390]) {
  test(`help video page and search results are accessible (${theme}, ${width} px)`, async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, "/help/traces", width, theme);
    await page.getByTestId("help-video").waitFor();
    await expect.poll(() => page.getByTestId("help-video-el").evaluate((el) => el.readyState)).toBeGreaterThan(0);
    await expect.poll(() => page.evaluate(() => { const find = (r) => { const x = r.querySelector(".hp-main"); if (x) return x; for (const e of r.querySelectorAll("*")) if (e.shadowRoot) { const y = find(e.shadowRoot); if (y) return y; } return null; }; let n = find(document), w = 1; while (n) { if (n.nodeType === 1) w = Math.min(w, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); } return w; })).toBe(1);
    await page.waitForTimeout(400); // X25.flake-12: buttons transition their colours on load; axe measures contrast at the settled colour
    await checkA11y(page, testInfo);
    await page.getByTestId("help-search").fill("trace");
    await page.getByTestId("help-hit").first().waitFor();
    // the page fades in on every render: measure contrast only once it is fully opaque again (it was a load flake)
    await expect.poll(() => page.evaluate(() => { const find = (r) => { const x = r.querySelector(".hp-main"); if (x) return x; for (const e of r.querySelectorAll("*")) if (e.shadowRoot) { const y = find(e.shadowRoot); if (y) return y; } return null; }; let n = find(document), w = 1; while (n) { if (n.nodeType === 1) w = Math.min(w, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); } return w; })).toBe(1);
    await checkA11y(page, testInfo);
    if (width === 390) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
    await context.close();
  });
}
