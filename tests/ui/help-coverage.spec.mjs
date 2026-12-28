// X25.46 / P5-01 / P6-01: Help covers every core page. One topic per page (Dashboards incl. editor, templates and Share, Data sources, Extensions,
// Settings, Search, Sample data, Feedback), the top bar Help button, the ? key and the page's own Help link open the matching topic, and a page
// without a guide gets an index that says so, by name, and says what the guides cover. Light, dark and 390 px, axe after the page has settled.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[01]\b/, /Failed to load resource/] } });

const grants = (dir) => JSON.parse(readFileSync(join(root, "extensions", dir, "nebula.json"), "utf8")).permissions ?? [];
let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: ["dashboards", "search", "sample-data", "hello-ext"] });
  const token = (await httpLogin(srv.url, "admin", "acme")).token;
  for (const [id, dir] of [["nebula.dashboards", "dashboards"], ["nebula.search", "search"], ["nebula.sample-data", "sample-data"], ["nebula.hello", "hello-ext"]]) await installExtension(srv.url, token, id, grants(dir));
  await installCoreExtensions(srv.url, token);
});
test.afterAll(async () => { await srv?.stop(); });

// page, the topic that explains it, a selector that says the page is drawn, and whether the page has its own Help link
const PAGES = [
  { path: "/dashboards", topic: "dashboards", wait: "[data-testid=help-topic-x], .nb-page-title", link: false },
  { path: "/settings/datasources", topic: "datasources", wait: "[data-view=datasources]", link: true, section: "add" },
  { path: "/admin/extensions", topic: "extensions", wait: "[data-view=admin-extensions]", link: true, section: "install" },
  { path: "/me/extensions", topic: "extensions", wait: "[data-view=my-extensions]", link: true, section: "mine" },
  { path: "/settings", topic: "settings", wait: "[data-view=settings]", link: true, section: "account" },
  { path: "/search", topic: "search", wait: ".nb-page-title", link: true, section: "search" },
  { path: "/sample-data", topic: "sample-data", wait: "[data-testid=sample-data]", link: true, section: "target" },
  { path: "/feedback", topic: "feedback", wait: "[data-testid=feedback-inbox]", link: true, section: "send" },
];
// HELP_SHOTS=<dir> keeps small jpeg after-shots of the views for the backlog evidence
const shot = async (page, name) => { if (process.env.HELP_SHOTS) { await page.waitForTimeout(300); await page.screenshot({ path: `${process.env.HELP_SHOTS}/${name}.jpg`, type: "jpeg", quality: 55 }); } };
const open = async (browser, path, width = 1440, theme = "light") => {
  const r = await openOn(browser, srv.url, "admin", "acme", path);
  await r.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await r.page.emulateMedia({ colorScheme: theme });
  return r;
};
/** Waits until nothing on the page is still fading in or moving (axe must measure settled colours). */
async function settled(page) {
  await expect.poll(() => page.evaluate(() => {
    const find = (r) => { const x = r.querySelector(".hp-main"); if (x) return x; for (const e of r.querySelectorAll("*")) if (e.shadowRoot) { const y = find(e.shadowRoot); if (y) return y; } return null; };
    let n = find(document), worst = 1;
    while (n) { if (n.nodeType === 1) worst = Math.min(worst, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); }
    return worst;
  }), { message: "the help page finished fading in" }).toBe(1);
}

test.describe("Help covers every core page", () => {
  test("the top bar Help button opens the topic of each page, the ? key does the same", async ({ browser }) => {
    for (const p of PAGES) {
      const { page, context } = await open(browser, p.path);
      await page.locator(p.wait).first().waitFor();
      await page.getByTestId("topbar-help").click();
      await expect(page.getByTestId("help-article"), `${p.path} via the button`).toHaveAttribute("data-topic", p.topic);
      await page.goBack();
      await page.locator(p.wait).first().waitFor();
      await page.evaluate(() => document.activeElement instanceof HTMLElement && document.activeElement.blur());
      await page.keyboard.press("?");
      await expect(page.getByTestId("help-article"), `${p.path} via ?`).toHaveAttribute("data-topic", p.topic);
      await context.close();
    }
  });

  for (const width of [1440, 390]) {
    test(`pages with their own Help link open the topic at the section (${width} px)`, async ({ browser }) => {
      for (const p of PAGES.filter((x) => x.link)) {
        const { page, context } = await open(browser, p.path, width);
        await page.locator(p.wait).first().waitFor();
        const link = page.getByTestId("help-link").first();
        await expect(link, `${p.path} has a Help link`).toBeVisible();
        await expect(link).toHaveAttribute("data-help-topic", p.topic);
        await link.click();
        await expect(page.getByTestId("help-article")).toHaveAttribute("data-topic", p.topic);
        expect(page.url()).toContain("s=" + p.section);
        await expect(page.locator(`[data-sec="${p.section}"]`)).toBeVisible();
        await page.getByTestId("help-back").click();
        await expect(page).toHaveURL(new RegExp(p.path.replace(/\//g, "\\/") + "$"));
        await context.close();
      }
    });
  }

  test("a page without a guide: the index says so by name and lists what is covered", async ({ browser }) => {
    const { page, context } = await open(browser, "/hello");
    await page.waitForSelector("html[data-ready]");
    await page.getByTestId("topbar-help").click();
    const note = page.getByTestId("help-no-guide");
    await expect(note).toBeVisible();
    await expect(note).toContainText("No guide for this page yet");
    await expect(note).toContainText("Hello");
    const covers = page.getByTestId("help-covers");
    for (const t of ["Dashboards", "Data sources", "Extensions", "Settings", "Search", "Sample data", "Feedback"]) await expect(covers).toContainText(t);
    // a page that has a guide gets no such note, and the plain index (no page) states the coverage without naming a page
    // R54-08: words smuggled in through the address are never shown as help copy; only a label the shell shows is
    await page.goto(srv.url + "/help?from=%2Fhello&page=Call%20555-0100%20for%20your%20prize");
    await expect(page.getByTestId("help-no-guide")).toContainText("Hello");
    await expect(page.getByTestId("help-no-guide")).not.toContainText("prize");
    await page.goto(srv.url + "/help?from=%2Fnowhere-known&page=Call%20555-0100%20for%20your%20prize");
    await expect(page.getByTestId("help-no-guide")).not.toContainText("prize");
    await expect(page.getByTestId("help-no-guide")).not.toContainText("nowhere-known");
    await page.goto(srv.url + "/help");
    await expect(page.getByTestId("help-covers")).toBeVisible();
    await expect(page.getByTestId("help-no-guide")).toHaveCount(0);
    await context.close();
  });

  for (const theme of ["light", "dark"]) for (const width of [1440, 390]) {
    test(`new topics and the no-guide index are accessible, ${theme} ${width} px`, async ({ browser }, testInfo) => {
      const { page, context } = await open(browser, "/help/dashboards?s=share", width, theme);
      await page.getByTestId("help-article").waitFor();
      for (const t of ["dashboards", "datasources", "extensions", "settings", "search", "sample-data", "feedback"]) {
        await page.goto(srv.url + "/help/" + t);
        await page.getByTestId("help-article").waitFor();
        await expect(page.locator(".hp-sec").first()).toBeVisible();
        await settled(page);
        if (t === "dashboards") await shot(page, `X25-46-help-dashboards-topic-${theme}-${width}`);
        await checkA11y(page, testInfo);
        if (width === 390) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${t} no sideways scroll`).toBe(true);
      }
      await page.goto(srv.url + "/hello");
      await page.waitForSelector("html[data-ready]");
      await page.getByTestId("topbar-help").click();
      await page.getByTestId("help-no-guide").waitFor();
      await settled(page);
      await shot(page, `X25-46-help-no-guide-${theme}-${width}`);
      await checkA11y(page, testInfo);
      if (width === 390) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
      await context.close();
    });
  }
});
