// G9 Settings: the admin /settings page (extensions, data sources link, workspace), the user's /settings/me, and the guards around both.
// Each test starts its own server so installing and uninstalling cannot disturb other specs.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runAgent, openOn } from "../harness/agent.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/] } });
// openOn pages have no axe preloaded (it must run before the shell freezes the built-ins): add it and reload once per page.
const armed = new WeakSet();
const a11yCheck = async (page) => {
  if (!armed.has(page)) { armed.add(page); await page.context().addInitScript({ path: axePath }); await page.reload(); await page.waitForSelector("html[data-ready]"); }
  await checkA11y(page, test.info());
};
const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => {
  const t = sessionStorage.getItem("nebula.token");
  const r = await fetch(p, { method: m, headers: { "Content-Type": "application/json", ...(t ? { Authorization: "Bearer " + t } : {}) }, body: b ? JSON.stringify(b) : undefined });
  return { status: r.status, body: await r.json().catch(() => null) };
}, [method, path, body]);
// `core: true` also installs the required core extensions (the Data sources page); the other specs here are about one extension and want a clean list
const withServer = async (fn, { core = false } = {}) => { const srv = await startServer({ extensions: ["hello-ext"] }); try { if (core) await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token); await fn(srv); } finally { await srv.stop(); } };

test("admin installs, approves, filters, changes policy and uninstalls from /admin/extensions (the one Extensions destination)", async ({ browser }) => {
  await withServer(async (srv) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await expect(page.getByRole("heading", { name: "Extensions", level: 1 })).toBeVisible();
    await expect(page.getByTestId("nav-settings")).toBeVisible();
    await expect(page.getByTestId("nav-admin-extensions")).toHaveAttribute("aria-current", "page");
    // install from the store tab: it starts blocked
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    await page.getByTestId("install-unsigned-ack").check(); // unsigned: the admin accepts the risk
    await page.getByRole("button", { name: "Install only", exact: true }).click();
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true"); // P10-10: the Store tab stays after an install
    await page.getByRole("tab", { name: "Installed" }).click();
    const row = page.locator('tr[data-ext="nebula.hello"]');
    await expect(row).toContainText("Awaiting approval");
    // review the permissions, then approve
    await page.getByTestId("approve-nebula.hello").click();
    const dlg = page.getByRole("dialog");
    await expect(dlg).toContainText("kv");
    await dlg.getByRole("button", { name: "Approve and grant" }).click();
    await expect(row).not.toContainText("Awaiting approval");
    // search and status chips
    await page.getByTestId("installed-search").fill("zzz-no-match");
    await expect(page.getByText("No extensions match")).toBeVisible();
    await page.getByTestId("installed-search").fill("hello");
    await expect(row).toBeVisible();
    await page.getByTestId("installed-status").selectOption("blocked");
    await expect(page.getByText("No extensions match")).toBeVisible();
    await page.getByTestId("installed-status").selectOption("all");
    // policy change
    await page.getByTestId("row-menu-nebula.hello").click();
    await page.getByTestId("policy-nebula.hello-required").click();
    await expect.poll(async () => (await api(page, "GET", "/v1/extensions/nebula.hello")).body?.policy).toBe("required");
    await a11yCheck(page);
    // settings: workspace tabs only (extensions are not repeated there)
    await page.getByTestId("nav-settings").click();
    await expect(page.getByRole("heading", { name: "Settings", level: 1 })).toBeVisible();
    await expect(page.getByRole("tab", { name: "Extensions", exact: true })).toHaveCount(0);
    await expect(page.getByRole("tab", { name: "Data sources" })).toHaveCount(0); // not repeated: Data sources is its own destination
    await page.getByRole("tab", { name: "Workspace", exact: true }).click();
    await expect(page.getByTestId("settings-workspace")).toContainText("acme");
    await expect(page.getByTestId("settings-datasources-missing")).toContainText("Install the Datasources extension"); // not installed on this server
    await page.getByRole("tab", { name: "From extensions" }).click();
    await expect(page.getByText("No extension settings pages")).toBeVisible();
    await a11yCheck(page);
    // uninstall asks first
    await page.getByTestId("nav-admin-extensions").click();
    await page.getByTestId("row-menu-nebula.hello").click();
    await page.getByTestId("uninstall-nebula.hello").click();
    await page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
    await expect(row).toBeVisible();
    await page.getByTestId("row-menu-nebula.hello").click();
    await page.getByTestId("uninstall-nebula.hello").click();
    await page.getByRole("dialog").getByRole("button", { name: "Uninstall", exact: true }).click();
    await expect(row).toHaveCount(0);
    await context.close();
  });
});

test("the workspace section links to the page of the Data sources extension (the old ?tab=datasources opens it)", async ({ browser }) => {
  await withServer(async (srv) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings?tab=datasources");
    await page.getByTestId("settings-open-datasources").click();
    await expect(page).toHaveURL(/\/settings\/datasources$/);
    await context.close();
  }, { core: true });
});

test("a user enables and disables only what the admin made opt-in", async ({ browser }) => {
  await withServer(async (srv) => {
    const admin = await openOn(browser, srv.url, "admin", "acme");
    expect((await api(admin.page, "POST", "/v1/extensions", { id: "nebula.hello", allowUnsigned: true })).status).toBe(201);
    const user = await openOn(browser, srv.url, "viewer", "acme", "/settings/me");
    // still blocked: nothing to enable
    await expect(user.page.getByText("No extensions yet")).toBeVisible();
    expect((await api(admin.page, "PATCH", "/v1/extensions/nebula.hello", { policy: "opt-in", grantPermissions: ["kv"] })).status).toBe(200);
    await user.page.goto(srv.url + "/settings/me"); await user.page.waitForSelector("html[data-ready]");
    const sw = user.page.getByTestId("enable-nebula.hello");
    await expect(sw).not.toBeChecked();
    await a11yCheck(user.page);
    await sw.click(); await expect(sw).toBeChecked();
    await expect(user.page.getByText("Hello enabled")).toBeVisible();
    await expect.poll(async () => (await api(user.page, "GET", "/v1/extensions/nebula.hello")).body?.state).toBe("enabled");
    await sw.click(); await expect(sw).not.toBeChecked();
    await expect.poll(async () => (await api(user.page, "GET", "/v1/extensions/nebula.hello")).body?.state).not.toBe("enabled");
    // required: cannot be turned off
    await api(admin.page, "PATCH", "/v1/extensions/nebula.hello", { policy: "required" });
    await user.page.reload(); await user.page.waitForSelector("html[data-ready]");
    await expect(user.page.getByTestId("enable-nebula.hello")).toBeDisabled();
    await admin.context.close(); await user.context.close();
  });
});

test("a non-admin sees no admin settings, in the client and at the server", async ({ browser }) => {
  await withServer(async (srv) => {
    const admin = await openOn(browser, srv.url, "admin", "acme");
    await api(admin.page, "POST", "/v1/extensions", { id: "nebula.hello", allowUnsigned: true });
    const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/settings");
    await expect(page.getByTestId("admin-only")).toHaveText("This page is for administrators.");
    await expect(page.getByRole("tab", { name: "Extensions", exact: true })).toHaveCount(0);
    await expect(page.getByTestId("nav-settings")).toHaveCount(0);
    const ctx = await describe(page);
    expect(ctx.commands.map((c) => c.id)).not.toContain("extension.install");
    expect(await runCommand(page, "extension.approve", { id: "nebula.hello", policy: "opt-in", grantPermissions: ["kv"] })).toMatchObject({ ok: false });
    // a forged client is still refused by the API
    expect((await api(page, "PATCH", "/v1/extensions/nebula.hello", { policy: "opt-in", grantPermissions: ["kv"] })).status).toBe(403);
    expect((await api(page, "DELETE", "/v1/extensions/nebula.hello")).status).toBe(403);
    expect((await api(admin.page, "GET", "/v1/extensions/nebula.hello")).body.policy).toBe("blocked");
    await admin.context.close(); await context.close();
  });
});

test("a scripted model administers extensions through commands only", async ({ browser }) => {
  await withServer(async (srv) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme");
    const out = await runAgent(page, (ctx, m) => {
      if (!m.results["extension.install"]) return { command: "extension.install", input: { id: "nebula.hello", allowUnsigned: true } };
      if (!m.results["extension.approve"]) return { command: "extension.approve", input: { id: "nebula.hello", policy: "opt-in", grantPermissions: m.results["extension.install"].pendingPermissions ?? ["kv"] } };
      if (ctx.route.path !== "/admin/extensions") return { command: "nav.go", input: { path: "/admin/extensions" } };
      return { done: true, answer: ctx };
    });
    expect(out.trace.map((t) => t.command)).toEqual(["extension.install", "extension.approve", "nav.go"]);
    await expect(page.getByRole("heading", { name: "Extensions", level: 1 })).toBeVisible();
    const ctx = await describe(page);
    expect(ctx.visible.headings).toContain("Extensions");
    expect(ctx.navigation.some((n) => n.route === "/admin/extensions")).toBe(true);
    await expect(page.locator(`tr[data-ext="nebula.hello"] [role="img"][aria-label="Approved"]`)).toBeVisible(); // status is a dot with a text label
    expect((await api(page, "GET", "/v1/extensions/nebula.hello")).body).toMatchObject({ policy: "opt-in", grantedPermissions: ["kv"] });
    await context.close();
  });
});

// X21.7c (docs/UX-CRITIQUE.md B3, M10, N4): at most two tab levels, unsigned said once, no empty Categories column, tables are cards at 390 px.
test("settings: two tab levels at most, one unsigned note, no empty Categories column, cards on a phone", async ({ browser }) => {
  await withServer(async (srv) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await expect(page.getByRole("tab", { name: "Installed" })).toBeVisible();
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    await page.getByTestId("install-unsigned-ack").check(); // unsigned: accepted
    await page.getByRole("button", { name: "Install only", exact: true }).click();
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true"); // P10-10: the Store tab stays after an install
    await page.getByRole("tab", { name: "Installed" }).click();
    expect(await page.getByRole("tablist").count(), "the Extensions tabs, nothing more (Extensions is its own destination since X21.7)").toBeLessThanOrEqual(2);
    await expect(page.getByTestId("unsigned-note")).toHaveCount(1);
    await expect(page.locator("tr[data-ext]").first()).not.toContainText("Unsigned");
    await page.getByRole("tab", { name: "Store" }).click();
    await expect(page.locator("tr[data-store]").first()).toBeVisible();
    const cats = await page.getByRole("columnheader", { name: "Categories" }).count();
    const filled = await page.locator('tr[data-store] td[data-label="Categories"] .nb-badge').count();
    expect(cats === 0 || filled > 0, "a Categories column only when some row has a category").toBe(true);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole("tab", { name: "Installed" }).click();
    const first = page.locator("tr[data-ext]").first();
    await expect(first).toBeVisible();
    const b = await first.boundingBox();
    expect(b.width, "a card nearly as wide as the screen").toBeGreaterThan(300);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    const name = await first.locator('td[data-label="Extension"]').boundingBox();
    expect(name.width, "the name is not squeezed to one word per line").toBeGreaterThan(200);
    await context.close();
  });
});

// X25.10: Settings is a hub of grouped sections, opens on the first one, repeats nothing, and says plainly what is unavailable.
test("settings hub: grouped sections, opens on Account, appearance works, tokens and agent are honest, 390 px, axe", async ({ browser }) => {
  await withServer(async (srv) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings");
    const tabs = page.getByRole("tablist", { name: "Settings" }).getByRole("tab");
    await expect(tabs).toHaveText(["Account", "API tokens", "Appearance and density", "Agent provider", "Workspace", "Extension settings", "Export and import", "From extensions"]);
    await expect(tabs.first()).toHaveAttribute("aria-selected", "true");
    await expect(page.getByTestId("settings-account")).toContainText("acme");
    await a11yCheck(page);
    // appearance: density and colour scheme go through the same commands as the theme menu
    await page.getByRole("tab", { name: "Appearance and density" }).click();
    await page.getByTestId("set-density-compact").click();
    await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
    await expect(page.getByTestId("set-density-compact")).toHaveAttribute("aria-pressed", "true");
    await page.getByTestId("set-mode-dark").click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await a11yCheck(page);
    await page.getByTestId("set-mode-light").click();
    await page.getByTestId("set-density-default").click();
    // tokens: either the list or a plain-language unavailable notice, never a raw "not implemented" error
    await page.getByRole("tab", { name: "API tokens" }).click();
    await expect(page.getByTestId("settings-tokens")).toBeVisible();
    await expect(page.getByTestId("settings-tokens")).not.toContainText("defined in the API but not implemented");
    // P11-04: the box reacts to a real mouse click (and to its label), not only to the keyboard
    await expect(page.getByTestId("settings-tokens")).not.toHaveAttribute("aria-busy", "true"); // flake-27: the first answer is in, so what is drawn now stays
    const all = page.getByTestId("token-all");
    if (await all.count()) {
      await all.click(); await expect(all).toBeChecked();
      await all.click(); await expect(all).not.toBeChecked();
      await page.getByText("Show everyone's tokens").click(); await expect(all).toBeChecked();
    }
    // agent provider: facts or a notice, and the key field is a redacted password input
    await page.getByRole("tab", { name: "Agent provider" }).click();
    await expect(page.getByTestId("settings-agent")).toBeVisible();
    const key = page.getByTestId("agent-key");
    if (await key.count()) { await expect(key).toHaveAttribute("type", "password"); await expect(page.getByTestId("agent-key-save")).toBeDisabled(); }
    // keyboard: arrows move between sections
    await page.getByRole("tab", { name: "Account" }).click();
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("tab", { name: "API tokens" })).toHaveAttribute("aria-selected", "true");
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    await expect(page.getByTestId("settings-tab-account")).toBeVisible();
    await a11yCheck(page);
    await context.close();
  });
});
