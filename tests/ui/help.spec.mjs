// X30 Help extension (extensions/help, id nebula.help) and the core contributes.help point, against the real binary with fake data sources:
//   - the Help top bar button and the ? key open help for the page you are on; deep links (?s=section) scroll to and focus the section; search
//   - the contextual Help links on Explorer, Metrics, Traces and Migration go through ctx.help (hidden when no extension can show help), 1440 and 390 px
//   - the quick tour videos: no autoplay, controls, captions track on by default, transcript, same-origin media with the right types, CSP media-src 'self'
//   - light and dark, axe, 40 px targets and 12 px text at 390 px, no horizontal scroll
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeTraces } from "../harness/faketrace.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/] } });

const grants = (dir) => JSON.parse(readFileSync(join(root, "extensions", dir, "nebula.json"), "utf8")).permissions ?? [];
let srv, bare, token, fakeT, fakeP;
test.beforeAll(async () => {
  fakeT = await startFakeTraces(); fakeP = await startFakeProm();
  srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["explorer", "trace", "metrics", "migrate"] });
  token = (await httpLogin(srv.url, "admin", "acme")).token;
  const api = (method, path, body) => fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: JSON.stringify(body) });
  for (const [id, dir] of [["nebula.explorer", "explorer"], ["nebula.trace", "trace"], ["nebula.metrics", "metrics"], ["nebula.migrate", "migrate"]]) await installExtension(srv.url, token, id, grants(dir));
  await installCoreExtensions(srv.url, token);
  await api("POST", "/v1/datasources", { name: "otel-logs", type: "opensearch", config: { baseUrl: fakeT.url } });
  await api("POST", "/v1/datasources", { name: "prometheus", type: "prometheus", config: { baseUrl: fakeP.url } });
  // a second workspace where only Explorer is installed: no help extension, so no page may offer a Help link
  bare = await startServer({ env: ALLOW_LOOPBACK, extensions: ["explorer"], core: false });
  const t2 = (await httpLogin(bare.url, "admin", "acme")).token;
  await installExtension(bare.url, t2, "nebula.explorer", grants("explorer"));
  await fetch(bare.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + t2, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ name: "otel-logs", type: "opensearch", config: { baseUrl: fakeT.url } }) });
});
test.afterAll(async () => { await srv?.stop(); await bare?.stop(); await fakeT?.stop(); await fakeP?.stop(); });

const PAGES = [
  { path: "/explorer", topic: "explorer", section: "search", wait: "[data-testid=event-row]", title: "Explorer: search logs" },
  { path: "/metrics", topic: "metrics", section: "query", wait: "[data-testid=builder]", title: "Metrics: charts from Prometheus" },
  { path: "/traces", topic: "traces", section: "search", wait: "[data-testid=search]", title: "Traces: find slow requests" },
  { path: "/migrate", topic: "migrate", section: "start", wait: "[data-testid=new-migration]", title: "Migration: move to OpenTelemetry" },
];
const open = async (browser, path, width = 1440, theme = "light") => {
  const r = await openOn(browser, srv.url, "admin", "acme", path);
  await r.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await r.page.emulateMedia({ colorScheme: theme });
  return r;
};

test.describe("Help landmarks", () => {
  test("X25.p18-8: the Help page has one main landmark, the shell's, not a second one inside it", async ({ browser }) => {
    const { page, context } = await open(browser, "/help");
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator(".hp-main")).toBeVisible();
    expect(await page.locator("main, [role=main]").count(), "one main landmark").toBe(1);
    expect(await page.locator(".hp-main").evaluate((e) => e.tagName.toLowerCase()), "the article column is not a main").not.toBe("main");
    await context.close();
  });
});

test.describe("Help extension", () => {
  for (const width of [1440, 390]) {
    test(`each page has a Help link that opens its topic and section (${width} px)`, async ({ browser }) => {
      for (const p of PAGES) {
        const { page, context } = await open(browser, p.path, width);
        await page.locator(p.wait).first().waitFor();
        const link = page.getByTestId("help-link").first();
        await expect(link).toBeVisible();
        await expect(link).toHaveAttribute("data-help-topic", p.topic);
        await expect(link).toHaveAttribute("data-help-section", p.section);
        const box = await link.boundingBox();
        expect(box.height, `${p.path} link height`).toBeGreaterThanOrEqual(width < 641 ? 39.5 : 27.5); // 40 px on a phone, as tall as the other controls on a desktop
        await link.click();
        await expect(page).toHaveURL(new RegExp(`/help/${p.topic}\\?`));
        expect(page.url()).toContain("s=" + p.section);
        expect(page.url()).toContain("from=" + encodeURIComponent(p.path));
        await expect(page.getByTestId("help-article")).toHaveAttribute("data-topic", p.topic);
        await expect(page.locator(".nb-page-title")).toHaveText(p.title);
        // "Back to the page" returns to where help was opened
        await page.getByTestId("help-back").click();
        await expect(page).toHaveURL(new RegExp(p.path + "$"));
        await context.close();
      }
    });
  }

  test("the top bar Help button and the ? key open help for the current page; elsewhere they open the index", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces");
    await page.getByTestId("search").waitFor();
    await page.getByTestId("topbar-help").click();
    await expect(page.getByTestId("help-article")).toHaveAttribute("data-topic", "traces");
    await page.goBack();
    await page.getByTestId("search").waitFor();
    await page.locator("body").click({ position: { x: 5, y: 5 } }).catch(() => {});
    await page.evaluate(() => document.activeElement instanceof HTMLElement && document.activeElement.blur());
    await page.keyboard.press("?");
    await expect(page.getByTestId("help-article")).toHaveAttribute("data-topic", "traces");
    // a page that has no topic of its own opens the topic list and says so (the getting started topic covers "/", not /nowhere)
    await page.goto(srv.url + "/nowhere");
    await page.waitForSelector("html[data-ready]");
    await page.getByTestId("topbar-help").click();
    await expect(page.getByTestId("help")).toBeVisible();
    await expect(page.getByTestId("help-article")).toHaveCount(0);
    await expect(page.getByTestId("help-topic-explorer")).toBeVisible();
    await context.close();
  });

  test("? typed into a field of a page types a question mark and does not open help", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("query-text").waitFor();
    await page.getByTestId("query-text").click();
    await page.keyboard.type("why?");
    await expect(page.getByTestId("query-text")).toHaveValue("why?");
    expect(new URL(page.url()).pathname).toBe("/explorer");
    await context.close();
  });

  test("deep link: a section scrolls into view and takes focus; an unknown topic and a hostile section are harmless", async ({ browser }) => {
    const { page, context } = await open(browser, "/help/metrics?s=options", 1440);
    const h = page.locator('[data-sec="options"]');
    await expect(h).toBeVisible();
    await expect(h).toBeFocused();
    await page.goto(srv.url + "/help/nope");
    await expect(page.getByTestId("help-unknown")).toBeVisible();
    await page.goto(srv.url + `/help/metrics?s=${encodeURIComponent('"]<img src=x onerror=alert(1)>')}&from=${encodeURIComponent("https://evil.example/")}`);
    await expect(page.getByTestId("help-article")).toBeVisible();
    await expect(page.getByTestId("help-back")).toHaveCount(0); // a from outside the site is dropped
    await context.close();
  });

  test("search finds words inside sections and opens the section", async ({ browser }) => {
    const { page, context } = await open(browser, "/help");
    await page.getByTestId("help-search").fill("waterfall");
    const hits = page.getByTestId("help-hit");
    await expect(hits.first()).toBeVisible();
    expect(await hits.count()).toBeGreaterThan(0);
    await expect(page.getByTestId("help-results").locator("mark").first()).toBeVisible();
    await hits.first().click();
    await expect(page).toHaveURL(/\/help\/traces/);
    await expect(page.getByTestId("help-article")).toHaveAttribute("data-topic", "traces");
    await page.getByTestId("help-search").fill("zzzzqqqq");
    await expect(page.getByTestId("help-results")).toContainText("Nothing found");
    await context.close();
  });

  test("quick tour video: no autoplay, controls, captions on by default, transcript, same-origin media", async ({ browser }) => {
    const { page, context } = await open(browser, "/help/explorer");
    const v = page.getByTestId("help-video-el");
    await expect(v).toBeVisible();
    const info = await v.evaluate((el) => ({ autoplay: el.autoplay, controls: el.controls, paused: el.paused, loop: el.loop, muted: el.muted, src: el.currentSrc || el.querySelector("source").src, track: el.querySelector("track") && { kind: el.querySelector("track").kind, src: el.querySelector("track").src, def: el.querySelector("track").default }, origin: location.origin }));
    expect(info.autoplay).toBe(false); expect(info.loop).toBe(false); expect(info.controls).toBe(true); expect(info.paused).toBe(true);
    expect(info.track.kind).toBe("captions"); expect(info.track.def).toBe(true);
    for (const u of [info.src, info.track.src]) expect(new URL(u).origin).toBe(info.origin);
    await expect.poll(() => v.evaluate((el) => el.readyState >= 1 ? el.duration : 0), { timeout: 15000 }).toBeGreaterThan(30);
    expect(await v.evaluate((el) => el.paused)).toBe(true); // loading the page did not start it
    // the files: types, and the CSP of the page allows only same-origin media
    const media = await page.request.get(info.src), vtt = await page.request.get(info.track.src);
    expect(media.status()).toBe(200); expect(media.headers()["content-type"]).toMatch(/^video\/webm/);
    expect(vtt.status()).toBe(200); expect(vtt.headers()["content-type"]).toMatch(/^text\/vtt/);
    expect(Number(media.headers()["content-length"] ?? (await media.body()).length)).toBeLessThan(640 * 1024);
    const shell = await page.request.get(srv.url + "/");
    expect(shell.headers()["content-security-policy"]).toContain("media-src 'self'");
    // the transcript is text next to the video
    await page.locator(".hp-transcript summary, details summary").first().click().catch(async () => { await page.getByText("Transcript").first().click(); });
    await expect(page.getByTestId("help-transcript")).toContainText("Explorer is where you search your logs");
    await context.close();
  });

  test("story mode: the same steps as the video, by button and keyboard, the video follows, nothing moves by itself", async ({ browser }) => {
    const { page, context } = await open(browser, "/help/explorer");
    const story = page.getByTestId("help-story");
    await expect(story).toBeVisible();
    const count = page.getByTestId("story-count"), cap = page.getByTestId("story-caption");
    await expect(count).toContainText("Step 1 of 9");
    const first = await cap.textContent();
    expect(first).toContain("Explorer is where you search your logs");
    // the timeline lists every step, and the first one is the current one
    await expect(story.locator("ol li")).toHaveCount(9);
    await expect(story.locator('[aria-current="step"]')).toHaveCount(1);
    await page.getByTestId("story-next").click();
    await expect(count).toContainText("Step 2 of 9");
    // keys: from a story control, Right and Left step, End and Home jump
    await page.getByTestId("story-next").focus();
    await page.keyboard.press("ArrowRight");
    await expect(count).toContainText("Step 3 of 9");
    await page.keyboard.press("End");
    await expect(count).toContainText("Step 9 of 9");
    await expect(page.getByTestId("story-next")).toHaveAttribute("aria-disabled", "true");
    await page.keyboard.press("Home");
    await expect(count).toContainText("Step 1 of 9");
    await expect(page.getByTestId("story-prev")).toHaveAttribute("aria-disabled", "true");
    // choosing a step shows that moment of the video, still paused
    await page.getByTestId("story-step-row").click();
    const v = page.getByTestId("help-video-el");
    await expect.poll(() => v.evaluate((el) => Math.round(el.currentTime))).toBeGreaterThan(15);
    expect(await v.evaluate((el) => el.paused)).toBe(true);
    // the steps follow the video when it is moved
    await v.evaluate((el) => { el.currentTime = 1; });
    await expect(count).toContainText("Step 1 of 9");
    // play only on a press; the pointer lands on the first step again
    await page.getByTestId("story-play").click();
    await expect.poll(() => v.evaluate((el) => el.paused)).toBe(false);
    await v.evaluate((el) => el.pause());
    // reduced motion: the story has no transitions or animations
    await page.emulateMedia({ reducedMotion: "reduce" });
    expect(await story.locator(".hp-st-item").first().evaluate((el) => getComputedStyle(el).transitionDuration)).toMatch(/^0s$|^0\.0+s$/);
    // the words are text: a hostile caption would stay a text node (parseStory is covered in tests/unit/tour-source.test.mjs)
    expect(await story.evaluate((el) => el.querySelectorAll("img, script, iframe, style, svg[onload]").length)).toBe(0);
    await context.close();
  });

  test("without the help extension no page offers a Help link and nothing breaks", async ({ browser }) => {
    const { page, context } = await openOn(browser, bare.url, "admin", "acme", "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await expect(page.getByTestId("help-link")).toHaveCount(0);
    await expect(page.getByTestId("topbar-help")).toHaveCount(0);
    await page.goto(bare.url + "/help");
    await page.waitForSelector("html[data-ready]");
    await context.close();
  });

  for (const theme of ["light", "dark"]) {
    test(`help page is accessible and readable in ${theme} at 1440 and 390 px (targets, font size, no sideways scroll)`, async ({ browser }, testInfo) => {
      for (const width of [1440, 390]) {
        const { page, context } = await open(browser, "/help/migrate?s=preview", width, theme);
        await page.getByTestId("help-article").waitFor();
        // axe reads the colour a button has right now; a kit button still fading into the dark theme under load reads wrong (X25.flake-15, R124-03).
        // Under reduced motion the kit sets --nb-dur-1..3 to 0, so nothing fades: emulate it and load the page again, so no transition ever starts.
        await page.emulateMedia({ colorScheme: theme, reducedMotion: "reduce" });
        await page.reload();
        await page.getByTestId("help-article").waitFor();
        await checkA11y(page, testInfo);
        if (width === 390) {
          const bad = await page.evaluate(() => {
            const out = [], walk = (r) => { for (const e of r.querySelectorAll("*")) { if (e.shadowRoot) walk(e.shadowRoot); } };
            void walk;
            const root = window.__root ? window.__root(document.querySelector("[data-extension='nebula.help']") ?? document.body) : null;
            const scope = root ?? document;
            for (const el of scope.querySelectorAll(".hp a, .hp button, .hp summary, .hp input")) {
              const r = el.getBoundingClientRect();
              if (r.width && r.height && el.closest("li, .hp-toc, .hp-nav, .hp-main, .nb-page-actions") && !el.matches(".hp-sr, .hp-ext, .hp-a") && r.height < 39.5) out.push(el.className + ":" + Math.round(r.height));
            }
            for (const el of scope.querySelectorAll(".hp *")) { const fs = parseFloat(getComputedStyle(el).fontSize); if (el.childNodes.length && [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim()) && fs < 11.99) out.push("font " + el.tagName + " " + fs); }
            return out;
          });
          expect(bad, "controls under 40 px or text under 12 px").toEqual([]);
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
        }
        await context.close();
      }
    });
  }
});
