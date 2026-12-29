// M2b.6: ctx.agent.ask / the palette's "Ask the agent" put the question in the panel input as an editable draft. Nothing is sent until the person presses Send,
// and text from data is shown as plain text, never as markup.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { openPalette } from "../harness/palette.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });

test("a question from the palette lands in the input as a draft, is editable and is not sent", async ({ asRole }) => {
  const page = await asRole("admin");
  const posts = [];
  page.on("request", (r) => { if (r.method() === "POST" && /\/v1\/agent\//.test(r.url())) posts.push(r.url()); });
  await page.goto("/me/extensions");
  await page.waitForSelector("html[data-ready]");
  const q = 'why is <img src=x onerror="window.__x=1"> slow';
  await openPalette(page);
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
  await openPalette(page);
  await page.getByPlaceholder(/Search pages, run a command/).fill("what changed");
  await page.getByRole("option", { name: /Ask the agent/ }).first().click();
  await expect(box).toHaveValue("what changed");
  expect(posts).toEqual([]);
});

// R106-01, R106-04: an extension's ask() is a draft even with autoSend:true, it says who suggested it, and it sends nothing.
// The agent-sample extension's /suggest command calls ctx.agent.ask(..., { autoSend: true }).
test("an extension's question is a draft with its name on it, even when it asks to be sent", async ({ browser }) => {
  const srv = await startServer({ extensions: ["agent-sample"] });
  try {
    const token = (await httpLogin(srv.url, "admin", "acme")).token;
    await installCoreExtensions(srv.url, token);
    await installExtension(srv.url, token, "nebula.agent-sample", ["agent:contribute"]);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/me/extensions");
    const posts = [];
    page.on("request", (r) => { if (r.method() === "POST" && /\/v1\/agent\/sessions\/[^/]+\/messages$/.test(r.url())) posts.push(r.url()); });
    await page.getByTestId("agent-toggle").click();
    const agent = page.locator("#nb-agent");
    const box = agent.getByRole("textbox", { name: "Message" });
    await expect(agent.getByTestId("draft-from")).toHaveCount(0);
    await box.fill("/suggest");
    await box.press("Enter");
    await expect(box).toHaveValue("How many words are in my notes?");
    await expect(agent.getByTestId("draft-from")).toHaveText(/^Suggested by .+/);
    await page.waitForTimeout(600);
    expect(posts).toEqual([]); // nothing was sent for the person
    expect(await agent.getByRole("log").getByText("How many words are in my notes?").count()).toBe(0); // and it is not in the conversation
    // a draft from the shell itself carries no name
    await openPalette(page);
    await page.getByPlaceholder(/Search pages, run a command/).fill("what changed");
    await page.getByRole("option", { name: /Ask the agent/ }).first().click();
    await expect(box).toHaveValue("what changed");
    await expect(agent.getByTestId("draft-from")).toHaveCount(0);
    expect(posts).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});
