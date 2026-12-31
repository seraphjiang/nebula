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
  await page.reload();
  await expect(page.locator("#xs-refreshSeconds")).toHaveValue("90");
  await expect(page.locator("#xs-mode")).toHaveValue("exact");
  await expect(page.locator("#xs-labels")).toHaveValue("alpha\nbeta");
  await page.getByTestId("xs-reset-refreshSeconds").click();
  await expect(page.locator("#xs-refreshSeconds")).toHaveValue("30");
  await expect(page.getByTestId("xs-reset-refreshSeconds")).toHaveCount(0);
  await context.close();
});

test("the server's refusal is shown in plain words next to the setting, and nothing is stored", async ({ browser }) => {
  const { page, context } = await open(browser);
  await page.locator("#xs-refreshSeconds").fill("1");
  await page.getByTestId("xs-save").click();
  await expect(page.getByTestId("xs-error-refreshSeconds")).toContainText(/is below 5/);
  await expect(page.getByTestId("xs-saved")).toHaveCount(0);
  await page.reload();
  await expect(page.locator("#xs-refreshSeconds")).toHaveValue("30");
  await context.close();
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
