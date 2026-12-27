// Vanilla Nebula takes its first extension and gives it back: an extension sits in the registry (the server's extension
// directory, built after the core binary: no core rebuild) but nothing is installed. The admin installs and approves it in
// the admin screen, it shows up in the nav and renders; removing it takes everything away again and the platform is vanilla
// once more. (The registry is read when the server starts; installing from a source at runtime is X16.)
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, openPage } from "../../packages/testkit/src/index.mjs";

test.describe.configure({ mode: "serial" });
let s;
test.beforeAll(async () => { s = await startServer({ extensions: ["hello-ext"] }); });
test.afterAll(async () => { await s?.stop(); });

test("installing a first extension through the admin screen, then removing it", async ({ browser }) => {
  const admin = await s.loginAs("admin");
  const api = (m, p, b) => admin.call(m, p, b);
  expect((await (await api("GET", "/v1/extensions")).json()).items).toEqual([]);

  expect((await (await api("GET", "/v1/boot")).json()).extensions).toEqual([]); // in the registry, installed nowhere
  const o = await openPage(browser, s, { path: "/admin/extensions" });
  const { page } = o;
  try {
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    await page.getByTestId("install-unsigned-ack").check(); // unsigned: the admin accepts that explicitly
    await page.getByRole("button", { name: "Install only", exact: true }).click();
    await page.getByRole("tab", { name: "Installed" }).click();
    await page.getByTestId("approve-nebula.hello").click();
    await page.getByLabel("Who can use it").selectOption("default-on"); // opt-in would leave it off until each user turns it on
    await page.getByRole("button", { name: "Approve and grant" }).click();
    await expect(page.getByText(/approved \(default-on\)/i).first()).toBeVisible(); // the toast (the status filter also has an "Approved (n)" option)
    await page.reload(); // the nav comes from the boot payload: a reload picks up the new extension
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator('nav a[href="/hello"]')).toBeVisible();
    await page.locator('nav a[href="/hello"]').click();
    const host = page.locator('main [data-extension="nebula.hello"]');
    await expect(host.locator("h1")).toHaveText("Hello from nebula.hello");
    expect((await (await api("GET", "/v1/extensions")).json()).items.map((e) => e.id)).toEqual(["nebula.hello"]);

    // remove it again from the same screen
    await page.goto(s.url + "/admin/extensions");
    await page.getByTestId("row-menu-nebula.hello").click();
    await page.getByTestId("uninstall-nebula.hello").click();
    await page.getByRole("button", { name: "Uninstall", exact: true }).last().click();
    await expect(page.getByText("Nothing is installed yet")).toBeVisible();
    await page.reload();
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator('nav a[href="/hello"]')).toHaveCount(0);
  } finally { await o.close(); }
  expect((await (await api("GET", "/v1/extensions")).json()).items).toEqual([]);
  const boot = await (await api("GET", "/v1/boot")).json();
  expect(boot.extensions).toEqual([]);
  expect(boot.importMap.imports).toEqual({});
});

test("the same through the API only: install, approve, use, uninstall", async () => {
  const admin = await s.loginAs("admin");
  const ext = await s.installAndApprove("nebula.hello");
  expect(ext.state).toBe("enabled");
  expect((await (await admin.call("GET", "/v1/boot")).json()).extensions.map((e) => e.id)).toEqual(["nebula.hello"]);
  expect((await admin.call("DELETE", "/v1/extensions/nebula.hello")).status).toBe(204);
  expect((await (await admin.call("GET", "/v1/boot")).json()).extensions).toEqual([]);
});
