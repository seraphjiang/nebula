// R87-01: stopping a service identity that is not yours needs its scopes and data sources, like taking a role away (R86-02). A restricted
// administrator sees the Disable and Revoke buttons off with the reason beside them; the owner and what he does hold stay enabled.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const VIEWS = [[1440, "light"], [390, "dark"]];
let srv, cookie;
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookie, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookie)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  srv = await startServer({ testMode: false, env: { NEBULA_SERVICEIDENTITY_LEVEL: "open" }, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  expect((await api("PUT", "/v1/access/roles/delegate", { scopes: ["admin", "read", "query"], datasources: ["prometheus"] })).status).toBe(200);
  expect((await api("POST", "/v1/auth/users", { username: "frank", password: PW, roles: ["delegate"] })).status).toBe(201);
  process.env.NEBULA_UI_USER_FRANK = "frank"; process.env.NEBULA_UI_PASSWORD_FRANK = PW;
  for (const [name, ds] of [["wide-bot", ["loki"]], ["narrow-bot", ["prometheus"]]]) {
    const made = await api("POST", "/v1/service-identities", { name, purpose: "nightly report", purposeKind: "report", scopes: ["read"], datasources: ds });
    expect([200, 201]).toContain(made.status);
  }
});
test.afterAll(async () => {
  await srv?.stop();
  for (const k of ["NEBULA_UI_USER_ADMIN", "NEBULA_UI_PASSWORD_ADMIN", "NEBULA_UI_USER_FRANK", "NEBULA_UI_PASSWORD_FRANK"]) delete process.env[k];
});
const view = async (browser, role, [w, scheme]) => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + "/access/identities");
  await o.page.waitForSelector("html[data-ready]");
  return o;
};

test.describe("Access, R87-01", () => {
  VIEWS.forEach((v) => {
    test(`a restricted administrator cannot stop an identity on a data source he cannot reach at ${v[0]} ${v[1]}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, "frank", v);
      await page.getByTestId("open-identity-wide-bot").click();
      await expect(page.getByTestId("identity-disable")).toBeDisabled();
      await expect(page.getByTestId("identity-revoke")).toBeDisabled();
      await expect(page.getByTestId("identity-stop-why")).toContainText("holds more than you do");
      await page.waitForTimeout(450);
      await checkA11y(page, testInfo);
      await page.getByTestId("open-identity-narrow-bot").click();
      await expect(page.getByTestId("identity-stop-why")).toHaveCount(0);
      await expect(page.getByTestId("identity-disable")).toBeEnabled();
      await expect(page.getByTestId("identity-revoke")).toBeEnabled();
      await context.close();
    });
    test(`the administrator who owns them can stop both at ${v[0]} ${v[1]}`, async ({ browser }) => {
      const { page, context } = await view(browser, "admin", v);
      await page.getByTestId("open-identity-wide-bot").click();
      await expect(page.getByTestId("identity-disable")).toBeEnabled();
      await expect(page.getByTestId("identity-stop-why")).toHaveCount(0);
      await context.close();
    });
  });
});
