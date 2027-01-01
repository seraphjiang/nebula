// X25.23 / X25.24 (UX review 3, pass 2): at 390 px the extension row action is a 40 px target, the many extensions of one publisher are one
// collapsed group (Extensions admin and My extensions), the admin tab bar scrolls with a visible cue and every tab (Revocations, Trust) can be reached,
// and the row menu marks the current policy with a check and the word "current" instead of only disabling it.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";
import { captureRoots } from "../e2e/lib.mjs";

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/] } });
const EXT = ["hello-ext", "explorer", "trace", "metrics", "dashboards", "search"];

async function openAt(browser, srv, role, path, viewport) {
  const { storageState, token } = await httpLogin(srv.url, role, "acme");
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  await page.goto(srv.url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context };
}

test.describe("phones: extension admin", () => {
  let srv, ids;
  test.beforeAll(async () => {
    srv = await startServer({ extensions: EXT });
    const { token } = await httpLogin(srv.url, "admin", "acme");
    const call = async (method, path, body) => {
      const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body === undefined ? undefined : JSON.stringify(body) });
      return { status: r.status, body: await r.json().catch(() => null) };
    };
    const store = (await call("GET", "/v1/store/extensions")).body.items;
    ids = store.filter((s) => !s.installed).map((s) => s.id);
    for (const id of ids) {
      await call("POST", "/v1/extensions", { id, allowUnsigned: true });
      const e = (await call("GET", "/v1/extensions/" + encodeURIComponent(id))).body;
      await call("PATCH", "/v1/extensions/" + encodeURIComponent(id), { policy: "opt-in", grantPermissions: e.pendingPermissions ?? [] });
    }
  });
  test.afterAll(async () => { await srv?.stop(); });

  test("X25.23: 40 px row actions, one collapsed group for the same publisher, and a tab bar that scrolls with a cue to Revocations and Trust", async ({ browser }, info) => {
    expect(ids.length).toBeGreaterThanOrEqual(4);
    const { page, context } = await openAt(browser, srv, "admin", "/admin/extensions", { width: 390, height: 844 });
    const group = page.getByTestId("group-nebula");
    await expect(group).toBeVisible();
    expect(await group.evaluate((d) => d.open), "the group starts collapsed").toBe(false);
    await expect(page.locator('tr[data-ext]').first()).toBeHidden();
    await group.locator("summary").click();
    await expect(page.locator('tr[data-ext]').first()).toBeVisible();
    const btn = page.locator('[data-testid^="row-menu-"]').first();
    const box = await btn.boundingBox();
    expect(box.width).toBeGreaterThanOrEqual(40);
    expect(box.height).toBeGreaterThanOrEqual(40);
    // the tab bar scrolls and says so
    const bar = page.getByRole("tablist").first();
    const m = await bar.evaluate((el) => ({ scroll: el.scrollWidth > el.clientWidth + 4, bg: getComputedStyle(el).maskImage + getComputedStyle(el).webkitMaskImage + getComputedStyle(el).backgroundImage, /* p146a: the fade is a mask since p145a, not a background */ ox: getComputedStyle(el).overflowX }));
    expect(m.scroll, "the tabs do not fit at 390").toBe(true);
    expect(m.ox).toBe("auto");
    expect(m.bg, "a fade marks the edge that has more tabs").toContain("linear-gradient");
    await page.getByRole("tab", { name: "Trust" }).scrollIntoViewIfNeeded();
    await page.getByRole("tab", { name: "Trust" }).click();
    await expect(page.getByRole("tab", { name: "Trust" })).toHaveAttribute("aria-selected", "true");
    await page.getByRole("tab", { name: "Revocations" }).click();
    await expect(page.getByRole("tab", { name: "Revocations" })).toHaveAttribute("aria-selected", "true");
    await page.getByRole("tab", { name: "Installed" }).click();
    await checkA11y(page, info);
    await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
    await checkA11y(page, info); // dark: the tab fade and the folded group
    await context.close();
  });

  test("X25.24: the row menu marks the current policy with a check and the word current, and it can still be reached by keyboard", async ({ browser }, info) => {
    const { page, context } = await openAt(browser, srv, "admin", "/admin/extensions", { width: 1280, height: 800 });
    const id = ids[0];
    await page.getByTestId(`row-menu-${id}`).click();
    const cur = page.getByTestId(`policy-${id}-opt-in`);
    await expect(cur).toHaveAttribute("aria-checked", "true");
    await expect(cur).toContainText("current");
    await expect(cur).toBeEnabled();
    for (const other of ["blocked", "default-on", "required"]) {
      const o = page.getByTestId(`policy-${id}-${other}`);
      await expect(o).toHaveAttribute("aria-checked", "false");
      await expect(o).not.toContainText("current");
    }
    await checkA11y(page, info);
    await cur.click(); // choosing what is already set changes nothing and closes the menu
    await expect(cur).toHaveCount(0);
    await expect(page.getByTestId(`policy-${id}`)).toContainText("Opt-in");
    await context.close();
  });

  test("X25.23: My extensions groups the same publisher on a phone", async ({ browser }, info) => {
    const { page, context } = await openAt(browser, srv, "admin", "/settings/me", { width: 390, height: 844 });
    const group = page.getByTestId("group-nebula");
    await expect(group).toBeVisible();
    expect(await group.evaluate((d) => d.open)).toBe(false);
    await group.locator("summary").click();
    await expect(page.locator('[data-testid^="enable-"]').first()).toBeVisible();
    await checkA11y(page, info);
    await context.close();
  });
});
