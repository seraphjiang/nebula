// G9.2: the generated settings form in the Settings hub (tests/e2e/fixtures/settings-demo declares one setting of each kind). Edit, save (a dry run
// first), reload, reset to the default; a server refusal in plain words next to its setting; who can change what; axe in light and dark; 390px.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { root } from "../harness/env.mjs";
import { checkA11y } from "../harness/a11y.mjs";

const ID = "acme.settings-demo";
let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: [], fixtures: [join(root, "tests/e2e/fixtures/settings-demo")] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, ID, ["settings"]);
});
test.afterAll(async () => { await srv?.stop(); });

test.use({ allowedErrors: [/422/, /validation/i] }); // the refusal test makes the server answer 422 on purpose
const open = async (browser, role = "admin") => {
  const o = await openOn(browser, srv.url, role, "acme", "/settings?tab=extsettings");
  await expect(o.page.getByTestId("xs-form")).toBeVisible();
  return o;
};
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);

test("edit, save, reload and reset to the default", async ({ browser }) => {
  const { page, context } = await open(browser);
  const p = (k) => page.getByTestId("xs-prop-" + k);
  await expect(p("refreshSeconds")).toContainText("Default: 30");
  await expect(p("refreshSeconds")).toHaveAttribute("data-scope", "user");
  await expect(p("mode")).toContainText("Administrators change it");
  await expect(page.getByTestId("xs-save")).toBeDisabled();
  await page.locator("#xs-refreshSeconds").fill("90");
  await page.locator("#xs-mode").selectOption("exact");
  await page.locator("#xs-labels").fill("alpha\nbeta");
  await page.getByTestId("xs-save").click();
  await expect(page.getByTestId("xs-saved")).toBeVisible();
  // X25.p36-2: the notice sits beside the Save button (same row, within a line of it), and is still a status announcement
  await expect(page.getByTestId("xs-saved")).toHaveAttribute("role", "status");
  await expect(async () => { // the form reloads after a save; measure once both are drawn
    const [nb, sb] = [await page.getByTestId("xs-saved").boundingBox(), await page.getByTestId("xs-save").boundingBox()];
    expect(Math.abs(nb.y + nb.height / 2 - (sb.y + sb.height / 2))).toBeLessThan(sb.height);
  }).toPass({ timeout: 5000 });
  await page.reload();
  await expect(page.locator("#xs-refreshSeconds")).toHaveValue("90");
  await expect(page.locator("#xs-mode")).toHaveValue("exact");
  await expect(page.locator("#xs-labels")).toHaveValue("alpha\nbeta");
  await page.getByTestId("xs-reset-refreshSeconds").click();
  await expect(page.locator("#xs-refreshSeconds")).toHaveValue("30");
  await expect(page.getByTestId("xs-reset-refreshSeconds")).toHaveCount(0);
  await context.close();
});

test("the server's refusal is shown in plain words next to the setting, with a next step, and nothing is stored", async ({ browser }) => {
  const { page, context } = await open(browser);
  await page.locator("#xs-code").fill("abc"); // the pattern is the server's to check: the form cannot know it
  await page.getByTestId("xs-save").click();
  await expect(page.getByTestId("xs-error-code")).toContainText(/^Code: /);
  await expect(page.getByTestId("xs-top-error")).toContainText("Correct the marked ones and save again");
  await expect(page.getByTestId("xs-saved")).toHaveCount(0);
  await page.reload();
  await expect(page.locator("#xs-code")).toHaveValue("");
  await context.close();
});

test("X25.p33-2: the limit is beside the field, the problem shows while typing and Save waits", async ({ browser }) => {
  const { page, context } = await open(browser);
  await expect(page.getByTestId("xs-prop-refreshSeconds")).toContainText("Allowed: 5 to 3600.");
  await page.locator("#xs-refreshSeconds").fill("1");
  await expect(page.getByTestId("xs-error-refreshSeconds")).toHaveText("Refresh every (seconds): must be at least 5; you entered 1.");
  await expect(page.getByTestId("xs-save")).toBeDisabled();
  await page.locator("#xs-refreshSeconds").fill("40");
  await expect(page.getByTestId("xs-error-refreshSeconds")).toHaveCount(0);
  await expect(page.getByTestId("xs-save")).toBeEnabled();
  await context.close();
});

test("X25.p33-1: an editor (not an administrator) changes their own settings on My extensions and sees only theirs", async ({ browser }, testInfo) => {
  const { page, context } = await openOn(browser, srv.url, "editor", "acme", "/me/extensions");
  const sec = page.getByTestId("mine-settings");
  await expect(sec).toBeVisible();
  await expect(sec.getByTestId("xs-prop-refreshSeconds")).toBeVisible();
  await expect(sec.getByTestId("xs-prop-compact")).toBeVisible();
  for (const k of ["mode", "labels", "region", "code"]) await expect(sec.getByTestId("xs-prop-" + k)).toHaveCount(0);
  await expect(sec.getByTestId("xs-datasource")).toHaveCount(0);
  await expect(sec.getByTestId("xs-readonly-note")).toHaveCount(0);
  await sec.locator("#xs-refreshSeconds").fill("75");
  await sec.getByTestId("xs-save").click();
  await expect(sec.getByTestId("xs-saved")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("mine-settings").locator("#xs-refreshSeconds")).toHaveValue("75");
  await checkA11y(page, testInfo);
  await context.close();
});

// p113a: a person's own interactive session may write their own user-scope settings at any role, so a viewer edits and saves them on My extensions.
test("p113a: a viewer changes their own settings on My extensions and the value persists", async ({ browser }, testInfo) => {
  const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/me/extensions");
  const sec = page.getByTestId("mine-settings");
  await expect(sec.getByTestId("xs-readonly-note")).toHaveCount(0);
  await expect(sec.locator("#xs-refreshSeconds")).toBeEnabled();
  await sec.locator("#xs-refreshSeconds").fill("90");
  await sec.getByTestId("xs-save").click();
  await expect(sec.getByTestId("xs-saved")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("mine-settings").locator("#xs-refreshSeconds")).toHaveValue("90");
  await checkA11y(page, testInfo);
  await context.close();
});

// X25.p35-1 (carry-over of p34-4): what the viewer sees in the live build. A viewer's own settings are writable (the server says so), so the panel has Save and no
// Discard until something changes; when the server says nothing can be changed (a session that may not write), there is neither, only the note.
test("X25.p35-1: as a viewer, Save is there and Discard appears only after an edit; when nothing is writable, neither is shown", async ({ browser }, testInfo) => {
  const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/me/extensions");
  const sec = page.getByTestId("mine-settings");
  await expect(sec.locator("#xs-refreshSeconds")).toBeEnabled();
  await expect(sec.getByTestId("xs-save")).toBeDisabled();
  await expect(sec.getByTestId("xs-revert")).toHaveCount(0);
  await sec.locator("#xs-refreshSeconds").fill("95");
  await expect(sec.getByTestId("xs-save")).toBeEnabled();
  await expect(sec.getByTestId("xs-revert")).toBeEnabled();
  await sec.getByTestId("xs-revert").click();
  await expect(sec.locator("#xs-refreshSeconds")).not.toHaveValue("95");
  await expect(sec.getByTestId("xs-revert")).toHaveCount(0);
  await context.close();
  // the same page with the answer of a session that may read but not write: every property not writable
  const two = await openOn(browser, srv.url, "viewer", "acme", "/me/extensions");
  await two.page.route(/\/v1\/ext-settings\/[^/?]+(\?.*)?$/, async (r) => {
    if (r.request().method() !== "GET") return r.continue();
    const res = await r.fetch(); const j = await res.json();
    await r.fulfill({ response: res, json: { ...j, schema: (j.schema ?? []).map((p) => ({ ...p, writable: false })) } });
  });
  await two.page.reload();
  const sec2 = two.page.getByTestId("mine-settings");
  await expect(sec2.getByTestId("xs-readonly-note")).toBeVisible();
  await expect(sec2.locator("#xs-refreshSeconds")).toBeDisabled();
  await expect(sec2.getByTestId("xs-save")).toHaveCount(0);
  await expect(sec2.getByTestId("xs-revert")).toHaveCount(0);
  await checkA11y(two.page, testInfo);
  await two.context.close();
});

test("a data source setting waits for a data source and cannot be changed without one", async ({ browser }) => {
  const { page, context } = await open(browser);
  await expect(page.getByTestId("xs-prop-region")).toContainText("Choose a data source first");
  await expect(page.locator("#xs-region")).toBeDisabled();
  await context.close();
});

for (const scheme of ["light", "dark"]) {
  test(`no accessibility violations, ${scheme}`, async ({ browser }, testInfo) => {
    const { page, context } = await open(browser);
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
    await checkA11y(page, testInfo);
    await context.close();
  });
}

test("X25.p33-5: at 390 Reset to default is on the chip row or right aligned, never an indented row of its own", async ({ browser }) => {
  const { page, context } = await open(browser);
  await page.setViewportSize({ width: 390, height: 900 });
  await page.locator("#xs-refreshSeconds").fill("41");
  await page.getByTestId("xs-save").click();
  await expect(page.getByTestId("xs-saved")).toBeVisible();
  const prop = page.getByTestId("xs-prop-refreshSeconds");
  await expect(page.getByTestId("xs-reset-refreshSeconds")).toBeVisible();
  const m = await prop.evaluate((p) => {
    const b = p.querySelector("[data-testid=xs-reset-refreshSeconds]").getBoundingClientRect(), chips = [...p.querySelectorAll(".nbx-meta .nb-badge, .nbx-meta [class*=badge]")].map((c) => c.getBoundingClientRect()), box = p.getBoundingClientRect();
    return { btnRight: b.right, btnLeft: b.left, boxRight: box.right, boxLeft: box.left, sameRow: chips.some((c) => Math.abs(c.top - b.top) < b.height) };
  });
  expect(m.btnRight, "right aligned").toBeGreaterThan(m.boxRight - 12);
  expect(m.btnLeft, "not indented from the left edge of its own row unless right aligned").toBeGreaterThan(m.boxLeft);
  await context.close();
});

test("390px: the form fits, controls are reachable by keyboard", async ({ browser }) => {
  const { page, context } = await open(browser);
  await page.setViewportSize({ width: 390, height: 800 });
  await noSideways(page);
  await page.locator("#xs-labels").focus();
  for (let i = 0; i < 3 && !(await page.locator("#xs-mode").evaluate((e) => e.matches(":focus"))); i++) await page.keyboard.press("Tab"); // a reset button may sit between
  await expect(page.locator("#xs-mode")).toBeFocused();
  await noSideways(page);
  await context.close();
});
