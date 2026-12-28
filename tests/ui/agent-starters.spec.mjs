// X25.50 / P5-05: the agent panel with page data off. A starter that is about what is on the page says it needs page data, and the context line
// names what is sent and what is withheld instead of two counts. Light, dark and 390 px, axe once the panel has settled.
// AGENT_SHOTS=<dir> keeps small after-shots.
import { test, expect } from "../harness/fixtures.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });
const shot = async (page, name) => { if (process.env.AGENT_SHOTS) { await page.waitForTimeout(300); await page.screenshot({ path: `${process.env.AGENT_SHOTS}/${name}.jpg`, type: "jpeg", quality: 55 }); } };
async function settled(page) {
  await expect.poll(() => page.evaluate(() => {
    const find = (r) => { const x = r.querySelector("[data-testid=agent-chips]"); if (x) return x; for (const e of r.querySelectorAll("*")) if (e.shadowRoot) { const y = find(e.shadowRoot); if (y) return y; } return null; };
    let n = find(document), worst = 1;
    while (n) { if (n.nodeType === 1) worst = Math.min(worst, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); }
    return worst;
  }), { message: "the agent panel finished opening" }).toBe(1);
}

for (const theme of ["light", "dark"]) for (const width of [1440, 390]) {
  test(`starters that need page data say so while it is off, and the context line names the items (${theme}, ${width} px)`, async ({ asRole }, testInfo) => {
    const page = await asRole("admin");
    await page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto("/me/extensions");
    await page.waitForSelector("html[data-ready]");
    await page.getByTestId("agent-toggle").click();
    const agent = page.locator("#nb-agent");
    const list = agent.getByRole("list", { name: "Suggested prompts" });
    await expect(list.getByRole("button")).toHaveCount(3);
    const needs = list.getByRole("button", { name: /Summarize what I am looking at/ });
    await expect(needs).toContainText("Needs page data");
    await expect(list.getByRole("button", { name: /What can you do on this page/ })).not.toContainText("Needs page data");
    // the line names what goes: the page and what stays back is listed by name, not counted
    const summary = agent.getByTestId("agent-context-summary");
    await expect(summary).toContainText("Sent to the model: page (My extensions)");
    await expect(summary).not.toContainText(/\(\d/);
    await settled(page);
    await shot(page, `X25-50-agent-starters-${theme}-${width}`);
    await checkA11y(page, testInfo);
    // turning page data on removes the note
    await agent.getByTestId("send-page-data").check();
    await expect(list.getByRole("button", { name: /Summarize what I am looking at/ })).not.toContainText("Needs page data");
    if (width === 390) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
  });
}
