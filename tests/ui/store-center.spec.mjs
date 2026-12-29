// X45.3b: the Store and centers, on the real shell with the center's answers mocked (the real center is covered by center.spec.mjs).
//   - Add a center: the key is pasted and its fingerprint shown, nothing is fetched on trust, the page says nothing is installed, a tick is required
//   - the one install dialog for an extension a center offers: permission words, signer fingerprint, scan, dependencies;
//     trustSigner is sent only after the explicit tick, and not at all for a signer that is already trusted
//   - the old install dialog (4 permissions and Show all) is left alone for an extension no center offers
//   - at 1440 and 390 px in light and dark, with axe and without sideways scroll
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b50[234]\b/, /Failed to load resource/] } });

const KEY = "RWSuxglOjLARnvJB6gdOXe/au9gHumsx7vX0RKsn34tPqvajY5rFltQF";
const FP = "9E11B08C4E09C6AE";
const MODES = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: ["hello-ext"] });
  const t = (await httpLogin(srv.url, "admin", "acme")).token;
  await installCoreExtensions(srv.url, t);
});
test.afterAll(async () => { await srv?.stop(); });

const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
const open = async (browser, width, scheme) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + "/admin/extensions");
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const json = (r, body, status = 200) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
/** One subscribed center that offers nebula.hello; `trusted` says whether its signer key is already trusted here. */
const mockCenter = async (page, { trusted, seen }) => {
  const center = { name: "acme-center", type: "center", scope: "tenant", default: false, settings: { url: "https://center.example/", indexKey: KEY, namespaces: ["acme."] } };
  await page.route("**/v1/store/registries**", async (r) => {
    const u = new URL(r.request().url()); const m = r.request().method();
    if (m === "POST") { seen.add = r.request().postDataJSON(); return json(r, { registry: center, check: { ok: true, extensions: 1 } }, 201); }
    if (u.pathname.endsWith("/review")) return json(r, { id: "nebula.hello", version: "1.0.0", digest: "sha256:abc", publisher: "nebula", verified: true, permissions: ["kv", "datasource:*", "http:example.org", "events:ready", "agent:invoke", "page:context"], permissionWords: ["Keep its own data", "Query all data sources", "Talk to example.org", "Hear about ready events", "Ask agents to act", "Read the page you are on"], signerFingerprint: FP, signerTrusted: trusted, attested: true, scan: { status: "clean", findings: [] }, dependencies: [{ id: "nebula.kv-helper", range: "^1.0.0" }] });
    if (u.pathname.endsWith("/extensions")) return json(r, { items: [{ id: "nebula.hello", name: "Hello", publisher: "nebula", versions: [{ version: "1.0.0" }] }] });
    return json(r, { items: [center] });
  });
  await page.route("**/v1/extensions", async (r) => {
    if (r.request().method() !== "POST") return r.continue();
    seen.install = r.request().postDataJSON();
    return json(r, { code: "test_stop", message: "stopped by the test" }, 422);
  });
};

for (const [width, scheme] of MODES) {
  test.describe(`${width} px, ${scheme}`, () => {
    test("Add a center: fingerprint shown, no trust on first use, a tick is required, nothing is installed", async ({ browser }, testInfo) => {
      const seen = {};
      const { page, context } = await open(browser, width, scheme);
      await mockCenter(page, { trusted: false, seen });
      await page.getByRole("tab", { name: "Store" }).click();
      await page.getByTestId("add-center").click();
      await page.getByTestId("center-name").fill("acme-center");
      await page.getByTestId("center-url").fill("https://center.example/");
      await page.getByTestId("center-key").fill("not a key");
      await page.getByTestId("center-ns").fill("acme.");
      await page.getByTestId("center-next").click();
      await expect(page.getByTestId("center-form")).toBeVisible(); // refused before any call
      await page.getByTestId("center-key").fill(KEY);
      await page.getByTestId("center-next").click();
      await expect(page.getByTestId("center-fingerprint")).toHaveText(FP);
      await expect(page.getByTestId("center-promises")).toContainText(/nothing is installed/i);
      await expect(page.getByTestId("center-subscribe")).toBeDisabled();
      await page.waitForTimeout(500); // the dialog fades in
      await checkA11y(page, testInfo);
      await noSideways(page);
      await page.getByTestId("center-sure").check();
      await page.getByTestId("center-subscribe").click();
      await expect.poll(() => seen.add?.type).toBe("center");
      expect(seen.add.settings?.indexKey ?? seen.add.settings?.index_key).toBe(KEY);
      expect(seen.install).toBeUndefined();
      await context.close();
    });

    test("install from a center: a new signer is trusted only after the tick; a trusted one sends no trustSigner", async ({ browser }, testInfo) => {
      for (const trusted of [false, true]) {
        const seen = {};
        const { page, context } = await open(browser, width, scheme);
        await mockCenter(page, { trusted, seen });
        await page.getByRole("tab", { name: "Store" }).click();
        await expect(page.getByTestId("center-row")).toHaveCount(1);
        await page.getByTestId("install-nebula.hello").click();
        const dlg = page.getByRole("dialog");
        await expect(dlg.getByTestId("signer-fingerprint")).toHaveText(FP);
        await expect(dlg).toContainText("Query all data sources");
        await expect(dlg.getByTestId("center-deps")).toContainText("nebula.kv-helper");
        await expect(dlg.getByTestId("center-scan")).toBeVisible();
        expect(await dlg.locator(".nbv-perms li").count()).toBe(4); // P10-10 stays: four and Show all
        await dlg.getByTestId("perms-show-all").click();
        expect(await dlg.locator(".nbv-perms li").count()).toBe(6);
        await page.waitForTimeout(500);
        await checkA11y(page, testInfo);
        await noSideways(page);
        if (!trusted) {
          await expect(dlg.getByTestId("install-only")).toBeDisabled();
          await dlg.getByTestId("trust-signer").check();
        } else await expect(dlg.getByTestId("trust-signer")).toHaveCount(0);
        await dlg.getByTestId("install-only").click();
        await expect.poll(() => seen.install?.id).toBe("nebula.hello");
        expect(seen.install.registry).toBe("acme-center");
        expect(seen.install.allowUnsigned).toBeFalsy();
        if (trusted) expect(seen.install.trustSigner).toBeUndefined(); else expect(seen.install.trustSigner).toBe(FP);
        await context.close();
      }
    });
  });
}
