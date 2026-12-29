// M2b.6: ctx.agent.ask / the palette's "Ask the agent" put the question in the panel input as an editable draft. Nothing is sent until the person presses Send,
// and text from data is shown as plain text, never as markup.
import { test, expect } from "../harness/fixtures.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });

test("a question from the palette lands in the input as a draft, is editable and is not sent", async ({ asRole }) => {
  const page = await asRole("admin");
  const posts = [];
  page.on("request", (r) => { if (r.method() === "POST" && /\/v1\/agent\//.test(r.url())) posts.push(r.url()); });
  await page.goto("/me/extensions");
  await page.waitForSelector("html[data-ready]");
  const q = 'why is <img src=x onerror="window.__x=1"> slow';
  await page.keyboard.press("Control+K");
  await page.getByPlaceholder(/Search pages, run a command/).fill(q);
  await page.getByRole("option", { name: /Ask the agent/ }).first().click();
  const agent = page.locator("#nb-agent");
  const box = agent.getByRole("textbox", { name: "Message" });
  await expect(box).toHaveValue(q);
  await expect(box).toBeFocused();
  await page.waitForTimeout(500);
  expect(posts).toEqual([]); // a draft is never sent by itself
  expect(await page.evaluate(() => window.__x)).toBeUndefined(); // data-borne text is not markup
  expect(await agent.locator("img").count()).toBe(0);
  await box.fill(q + " today"); // editable
  await expect(box).toHaveValue(q + " today");
  expect(posts).toEqual([]);
  // a second draft replaces the first
  await page.keyboard.press("Control+K");
  await page.getByPlaceholder(/Search pages, run a command/).fill("what changed");
  await page.getByRole("option", { name: /Ask the agent/ }).first().click();
  await expect(box).toHaveValue("what changed");
  expect(posts).toEqual([]);
});
