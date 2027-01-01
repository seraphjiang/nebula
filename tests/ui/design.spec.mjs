// The design system in the real shell: accessibility (axe, includes colour contrast) of every screen in both themes,
// the theme toggle and its persistence, narrow-screen navigation, and the isolation guarantee for tokens.
import { captureRoots } from "../e2e/lib.mjs";
import { test, expect } from "../harness/fixtures.mjs";
import { axePath } from "../harness/a11y.mjs";
import { openPalette } from "../harness/palette.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });

const SCREENS = [
  ["home", "/"], ["my extensions", "/me/extensions"], ["admin extensions", "/admin/extensions"], ["hello extension", "/hello"], ["not found", "/no/such/page"],
];
for (const scheme of ["light", "dark"]) {
  for (const [name, path] of SCREENS) {
    // The sample extension's stylesheet paints a lime background on purpose (it is the CSS-isolation sentinel of the e2e suite),
    // so its text cannot meet contrast in dark mode: that is the extension's own CSS, not the shell's.
    if (name === "hello extension" && scheme === "dark") continue;
    test(`${name} has no serious accessibility violations (${scheme})`, async ({ asRole, a11y }) => {
      const page = await asRole("admin");
      await page.emulateMedia({ colorScheme: scheme });
      await page.goto(path);
      await page.waitForSelector("html[data-ready]");
      await page.locator(".nb-route-loading").waitFor({ state: "detached" });
      if (path === "/admin/extensions") await page.locator("tr[data-ext]").first().waitFor();
      await a11y(page);
    });
  }
  test(`sign-in and setup have no serious accessibility violations (${scheme})`, async ({ browser, baseURL, a11y }) => {
    for (const status of [{ setupRequired: false, localLogin: true, oidc: true }, { setupRequired: true, localLogin: true, oidc: false }]) {
      const ctx = await browser.newContext({ baseURL, colorScheme: scheme });
      await ctx.addInitScript({ path: axePath }); // before boot.js freezes the built-ins
      await captureRoots(ctx, { forceOpen: true }); // the sign-in root is closed (R190-01); axe can only scan an open one
      const page = await ctx.newPage();
      await page.route("**/auth/status", (r) => r.fulfill({ json: status }));
      await page.goto("/");
      await page.getByRole("main").waitFor();
      await page.locator("form").waitFor();
      await a11y(page);
      await ctx.close();
    }
  });
}

test("theme: the menu switches the whole page, persists, and the choice wins over the OS", async ({ asRole }) => {
  const page = await asRole("admin");
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/me/extensions");
  await page.waitForSelector("html[data-ready]");
  const theme = () => page.evaluate(() => document.documentElement.dataset.theme);
  expect(await theme()).toBe("light");
  await page.getByRole("button", { name: /^Theme/ }).click();
  await page.getByRole("menuitemradio", { name: "Dark" }).click();
  expect(await theme()).toBe("dark");
  // the page chrome (light DOM) and the built-in view (shadow DOM) both turned dark
  const bg = () => page.evaluate(() => [getComputedStyle(document.body).backgroundColor, getComputedStyle(document.querySelector("[data-extension] ").shadowRoot.querySelector(".nb-root")).backgroundColor]);
  expect(await bg()).toEqual(["rgb(9, 9, 11)", "rgb(9, 9, 11)"]);
  await page.reload();
  await page.waitForSelector("html[data-ready]");
  expect(await theme()).toBe("dark");
  await page.getByRole("button", { name: /^Theme/ }).click();
  await page.getByRole("menuitemradio", { name: "System" }).click();
  expect(await theme()).toBe("light");
  expect(await page.evaluate(() => localStorage.getItem("nebula.theme"))).toBeNull();
});

test("tokens reach extension shadow roots through custom properties only", async ({ asRole }) => {
  const page = await asRole("admin");
  await page.goto("/hello");
  const host = page.locator('main [data-extension="nebula.hello"]');
  await host.waitFor();
  const v = await host.evaluate((h) => {
    const sr = h.shadowRoot;
    return { fg: getComputedStyle(sr.querySelector("section")).getPropertyValue("--nb-fg").trim(), adopted: sr.adoptedStyleSheets.length, styles: sr.querySelectorAll("style[data-nebula-ui]").length };
  });
  expect(v.fg).toBe("#18181b"); // inherited from <html>, not defined in the shadow root
  expect(v.adopted + v.styles).toBe(0); // the shell never injects the design system's component CSS into an extension
});

test("narrow screens: the sidebar is a drawer opened from the top bar, closed by Escape", async ({ asRole }) => {
  const page = await asRole("admin");
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/");
  await page.waitForSelector("html[data-ready]");
  const nav = page.locator("nav[aria-label=Main]");
  expect((await nav.boundingBox()).x).toBeLessThan(0);
  await page.getByRole("button", { name: "Open navigation" }).click();
  await expect.poll(async () => (await nav.boundingBox()).x).toBeGreaterThanOrEqual(0);
  await page.keyboard.press("Escape");
  await expect.poll(async () => (await nav.boundingBox()).x).toBeLessThan(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true); // no horizontal page scroll
});

test("reduced motion removes animations and transitions durations", async ({ asRole }) => {
  const page = await asRole("admin");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  await page.waitForSelector("html[data-ready]");
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--nb-dur-2").trim())).toBe("0ms");
});

for (const scheme of ["light", "dark"]) {
  test(`agent panel with an approval, and the command palette, have no serious accessibility violations (${scheme})`, async ({ asRole, a11y }) => {
    const page = await asRole("admin");
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" }); // axe would sample the fade-in mid-animation
    const sse = (evs) => evs.map((e) => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join("");
    await page.route("**/v1/agent/sessions", (r) => r.request().method() === "POST" ? r.fulfill({ status: 201, json: { id: "s1" } }) : r.continue());
    await page.route("**/v1/agent/sessions/*/messages", (r) => r.fulfill({ status: 200, headers: { "content-type": "text/event-stream" }, body: sse([
      { type: "message", text: "Done looking." }, { type: "tool_call", id: "t1", name: "listExtensions", input: {} }, { type: "tool_result", id: "t1", output: { items: [] } },
      { type: "approval_request", approvalId: "a1", action: "setExtensionPolicy", input: { id: "x" }, diff: { before: { policy: "blocked" }, after: { policy: "opt-in" } } }, { type: "done" },
    ]) }));
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await page.getByRole("button", { name: "Open agent panel" }).click();
    await page.getByLabel("Message").fill("go");
    await page.getByRole("button", { name: "Send", exact: true }).click();
    await page.locator("[data-approval]").waitFor();
    await a11y(page);
    await openPalette(page);
    await page.getByRole("dialog", { name: "Command palette" }).waitFor();
    await a11y(page);
  });
}
