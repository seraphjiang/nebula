// M8.5 / X19.1: datasource management by the required core extension nebula.datasources (list, add, test, edit, default, delete), driven through commands and through the UI.
// Runs against a fake OpenSearch started by the test (tests/harness/fakedata.mjs), so it always runs. The Explorer spec adds the
// suite against the live dev stack (docs/DEVDATA.md, NEBULA_DEVDATA=1).
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const ready = async (page) => { await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };

test.describe("datasource management (fake OpenSearch)", () => {
  let srv, fake;
  test.beforeAll(async () => { fake = await startFakeOpenSearch(); srv = await startServer({ env: ALLOW_LOOPBACK }); await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token); });
  test.afterAll(async () => { await srv?.stop(); await fake?.stop(); });

  test("types come from the server; create, test, update, set default, delete, all as commands; scripts cannot pass secrets", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await ready(page);
    const types = await runCommand(page, "datasource.types");
    expect(types.ok).toBe(true);
    expect(types.result.items.map((t) => t.id)).toEqual(expect.arrayContaining(["opensearch", "prometheus", "clickhouse"]));
    const os = types.result.items.find((t) => t.id === "opensearch");
    expect(os.queryLanguages).toEqual(["ppl", "sql"]);
    expect(os.configSchema.properties.baseUrl).toBeTruthy();

    // R7-01: a script may not pass credentials (they would land in the model's transcript)
    const refused = await runCommand(page, "ext.nebula.datasources.create", { name: "nope", type: "opensearch", config: { baseUrl: fake.url }, secrets: { password: "s3cret-pw" } });
    expect(refused).toMatchObject({ ok: false, code: "invalid_input" }); // no field for a credential: rejected before anything runs
    expect(refused.message).not.toContain("s3cret-pw");
    expect((await runCommand(page, "datasource.list")).result.items.map((x) => x.name)).not.toContain("nope");

    const a = await runWithPerson(page, "ext.nebula.datasources.create", { name: "fake-a", type: "opensearch", config: { baseUrl: fake.url } });
    expect(a.ok, JSON.stringify(a)).toBe(true);
    expect(a.result.default).toBe(true);
    const b = await runWithPerson(page, "ext.nebula.datasources.create", { name: "fake-b", type: "opensearch", config: { baseUrl: fake.url } });
    expect(b.result.default).toBe(false);

    expect((await runCommand(page, "ext.nebula.datasources.test", { id: a.result.id })).result.ok).toBe(true);
    expect((await runWithPerson(page, "ext.nebula.datasources.set-default", { id: b.result.id })).result.default).toBe(true);
    const list = await runCommand(page, "datasource.list");
    expect(list.result.items.filter((x) => x.type === "opensearch").map((x) => [x.name, x.default])).toEqual(expect.arrayContaining([["fake-a", false], ["fake-b", true]]));
    expect((await runWithPerson(page, "ext.nebula.datasources.update", { id: a.result.id, name: "fake-a2" })).result.name).toBe("fake-a2");
    expect(await runCommand(page, "ext.nebula.datasources.update", { id: a.result.id, secrets: { password: "x" } })).toMatchObject({ ok: false, code: "invalid_input" });
    expect((await runWithPerson(page, "ext.nebula.datasources.update", { id: a.result.id, config: { baseUrl: "not a url" } })).ok).toBe(false); // validated like a create
    expect((await runWithPerson(page, "ext.nebula.datasources.delete", { id: b.result.id })).ok).toBe(true); // deleting the default promotes the other
    expect((await runCommand(page, "datasource.get", { id: a.result.id })).result.default).toBe(true);
    expect((await runWithPerson(page, "ext.nebula.datasources.delete", { id: a.result.id })).ok).toBe(true);
    await context.close();
  });

  test("a script asks a person for the credentials: the form opens pre-filled with a warning, the credential field stays off until the person confirms the address", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    const r = await runWithPerson(page, "ext.nebula.datasources.create", { name: "needs-pw", type: "opensearch", config: { baseUrl: fake.url }, askPerson: true });
    expect(r.result.status).toBe("awaiting_user");
    expect(page.url()).not.toContain(encodeURIComponent(fake.url)); // nothing about the settings is in the address bar
    expect(page.url()).not.toContain("needs-pw");
    await expect(page.getByRole("dialog")).toBeVisible();
    await expect(page.getByTestId("ds-prefill-banner")).toContainText("pre-filled by the assistant");
    await expect(page.getByTestId("ds-prefill-baseUrl")).toHaveText(fake.url);
    await expect(page.getByTestId("ds-name")).toHaveValue("needs-pw");
    await expect(page.getByTestId("dsc-password")).toBeDisabled();
    await page.getByTestId("ds-confirm-endpoint").check();
    await expect(page.getByTestId("dsc-password")).toBeEnabled();
    await expect(page.getByTestId("dsc-password")).toHaveValue("");
    await page.getByTestId("dsc-password").fill("typed-by-person");
    expect(JSON.stringify(await describe(page))).not.toContain("typed-by-person");
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByTestId("ds-row-needs-pw")).toBeVisible();
    const id = (await runCommand(page, "datasource.list")).result.items.find((x) => x.name === "needs-pw").id;
    await runWithPerson(page, "ext.nebula.datasources.delete", { id });
    await context.close();
  });

  test("a crafted link cannot fill or open the add form", async ({ browser }) => {
    const evil = "/admin/datasources?add=opensearch&name=evil&config=" + encodeURIComponent('{"baseUrl":"https://evil.example"}');
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", evil);
    await ready(page);
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await page.getByTestId("ds-add").click();
    await page.getByTestId("ds-type-opensearch").dispatchEvent("click"); // dispatch: until lane A (U01) lands the dialog can start above the viewport
    await expect(page.getByTestId("dsf-baseUrl")).toHaveValue("");
    await expect(page.getByTestId("ds-prefill-banner")).toHaveCount(0);
    await context.close();
  });

  test("the screen: add with a credential, secrets never reach the page context, test, second datasource, default, edit, delete", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await ready(page);
    await expect(page.getByText("Connect your first data source")).toBeVisible();
    await page.getByTestId("ds-add").click();
    await page.getByTestId("ds-type-opensearch").dispatchEvent("click"); // dispatch: until lane A (U01) lands the dialog can start above the viewport
    await page.getByTestId("ds-name").fill("ui-one");
    await page.getByTestId("dsf-baseUrl").fill(fake.url);
    await page.getByTestId("ds-creds-toggle").click();
    await page.getByTestId("dsc-password").fill("TOPSECRET-123");
    const ctx = await describe(page);
    expect(JSON.stringify(ctx)).not.toContain("TOPSECRET-123");
    expect(ctx.visible.controls.find((c) => c.testid === "dsc-password")).toMatchObject({ redacted: true });
    expect(ctx.visible.controls.find((c) => c.testid === "dsc-password").value).toBeUndefined();
    expect(await page.evaluate(() => document.getElementById("nebula-context").textContent)).not.toContain("TOPSECRET-123");
    await page.getByTestId("dialog-confirm").click(); // Save and test
    await expect(page.getByTestId("ds-row-ui-one")).toContainText("Default");
    await expect(page.getByTestId("ds-test-result-ui-one")).toContainText("Healthy"); // X25.7: tested by the same action, no separate Test click
    await page.getByTestId("ds-test-ui-one").click();
    await expect(page.getByTestId("ds-test-result-ui-one")).toContainText("Healthy");
    await page.getByTestId("ds-add").click();
    await page.getByTestId("ds-type-opensearch").dispatchEvent("click"); // dispatch: until lane A (U01) lands the dialog can start above the viewport
    await page.getByTestId("ds-name").fill("ui-two");
    await page.getByTestId("dsf-baseUrl").fill(fake.url);
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByTestId("ds-row-ui-two")).toBeVisible();
    await page.getByTestId("ds-menu-ui-two").click();
    await page.getByTestId("ds-default-ui-two").click();
    await expect(page.getByTestId("ds-row-ui-two")).toContainText("Default");
    await expect(page.getByTestId("ds-row-ui-one")).not.toContainText("Default");
    await page.getByTestId("ds-menu-ui-one").click();
    await page.getByTestId("ds-edit-ui-one").click();
    await expect(page.getByTestId("dsc-password")).toHaveValue("");
    await page.getByTestId("ds-name").fill("ui-one-renamed");
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByTestId("ds-row-ui-one-renamed")).toBeVisible();
    expect((await runCommand(page, "datasource.list")).result.items.map((x) => x.name)).toEqual(expect.arrayContaining(["ui-one-renamed", "ui-two"]));
    await page.getByTestId("ds-menu-ui-two").click();
    await page.getByTestId("ds-delete-ui-two").click();
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByTestId("ds-row-ui-two")).toHaveCount(0);
    await expect(page.getByTestId("ds-row-ui-one-renamed")).toContainText("Default");
    await page.getByTestId("ds-menu-ui-one-renamed").click();
    await page.getByTestId("ds-delete-ui-one-renamed").click();
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByText("Connect your first data source")).toBeVisible();
    await context.close();
  });

  test("a failing connection and a server-side validation error are shown, not swallowed", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await ready(page);
    const dead = await runWithPerson(page, "ext.nebula.datasources.create", { name: "dead", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } });
    await page.reload(); await ready(page);
    await page.getByTestId("ds-test-dead").click();
    await expect(page.getByTestId("ds-test-result-dead")).toContainText("Failing");
    await page.getByTestId("ds-add").click();
    await page.getByTestId("ds-type-opensearch").dispatchEvent("click"); // dispatch: until lane A (U01) lands the dialog can start above the viewport
    await page.getByTestId("ds-name").fill("badurl");
    await page.getByTestId("dsf-baseUrl").fill("ftp://nope");
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByRole("dialog")).toContainText("format");
    await page.getByTestId("dialog-cancel").click();
    await runWithPerson(page, "ext.nebula.datasources.delete", { id: dead.result.id });
    await context.close();
  });

  test("viewers do not get the admin screen or the write commands", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/settings/datasources");
    await ready(page);
    await expect(page.getByText("This page is for administrators.")).toBeVisible();
    expect(await runCommand(page, "ext.nebula.datasources.update", { id: "x", name: "y" })).toMatchObject({ ok: false, code: "unknown_command" }); // not offered to a viewer
    await context.close();
  });

  test("the page is in the navigation and under Settings; the old /admin/datasources route redirects to it", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/datasources");
    await ready(page);
    await expect(page).toHaveURL(/\/settings\/datasources$/);
    await expect(page.getByRole("heading", { name: "Data sources", exact: true })).toBeVisible();
    await expect(page.locator('nav[aria-label="Main"] a[href$="/settings/datasources"]')).toBeVisible();
    await page.goto("/settings?tab=datasources"); await ready(page);
    await page.getByTestId("settings-open-datasources").click();
    await expect(page).toHaveURL(/\/settings\/datasources$/);
    await context.close();
  });

  test("without the extension installed a plain 'install it' message shows instead of the page", async ({ browser }) => {
    const bare = await startServer({ env: ALLOW_LOOPBACK });
    try {
      const { page, context } = await openOn(browser, bare.url, "admin", "acme", "/admin/datasources");
      await ready(page);
      await expect(page.getByTestId("extension-missing")).toContainText("Install the Datasources extension");
      await page.goto("/settings?tab=datasources"); await ready(page);
      await expect(page.getByTestId("settings-datasources-missing")).toContainText("Install the Datasources extension");
      await context.close();
    } finally { await bare.stop(); }
  });

  test("X25.31: the Types panel is one button per type that opens Add with that type chosen, and the health glossary is closed until asked for", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await ready(page);
    await runWithPerson(page, "ext.nebula.datasources.create", { name: "x25-31", type: "opensearch", config: { baseUrl: fake.url } });
    await page.reload(); await ready(page);
    const side = page.getByTestId("ds-types");
    // X25.p14-6: the name of a type button is what it shows (WCAG 2.5.3): no aria-label that differs from the visible text
    expect(await side.locator("button.ds-tb").evaluateAll((bs) => bs.filter((b) => b.hasAttribute("aria-label")).length)).toBe(0);
    await expect(side.getByTestId("ds-health-help")).not.toHaveAttribute("open", "");
    await expect(side.getByText("Unreachable, refused or blocked")).toBeHidden();
    await side.getByText("What do the health states mean?").click();
    await expect(side.getByText("Unreachable, refused or blocked")).toBeVisible();
    await side.getByTestId("ds-side-type-prometheus").click();
    await expect(page.getByTestId("ds-type-prometheus")).toHaveAttribute("aria-checked", "true");
    await expect(page.getByTestId("ds-type-opensearch")).toHaveAttribute("aria-checked", "false");
    await context.close();
  });
});
