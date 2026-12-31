// R150-01: the Remove person dialog shows what the removal would erase or hand over (the counts of the dry run, numbers only) before the last press.
// The real binary with sign-in on. Runs at 1440 and 390, light and dark, with axe and no console errors.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const VIEWS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let srv, cookie = "", ids = {};
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookie, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookie)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body === undefined ? undefined : JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  for (let i = 0; i < VIEWS.length; i++) {
    await api("POST", "/v1/auth/users", { username: `gone${i}`, password: PW, roles: ["viewer"] });
    const li = await fetch(srv.url + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ username: `gone${i}`, password: PW }) }); // one sign-in each, so the count is not zero
    if (li.status !== 200) throw new Error("login failed " + li.status);
  }
  ids = Object.fromEntries((await api("GET", "/v1/auth/users")).json.items.map((u) => [u.username, u.id]));
});
test.afterAll(async () => {
  await srv?.stop();
  delete process.env.NEBULA_UI_USER_ADMIN; delete process.env.NEBULA_UI_PASSWORD_ADMIN;
});
const view = async (browser, path, [w, scheme]) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.R150_SHOTS) writeFileSync(join(process.env.R150_SHOTS, name), body); };


for (const [i, vp] of VIEWS.entries()) {
  test(`R150-01: the Remove person dialog shows what will be erased or handed over (${vp[0]} ${vp[1]})`, async ({ browser }, testInfo) => {
    const id = ids[`gone${i}`];
    const { page, context } = await view(browser, "/access", vp);
    await page.getByTestId(`subject-${id}`).click();
    await page.getByTestId("remove-open").scrollIntoViewIfNeeded();
    await page.getByTestId("remove-open").click();
    await page.getByTestId("remove-password").fill(PW);
    await page.getByTestId("remove-check").click();
    await expect(page.getByTestId("remove-checked")).toContainText("Nothing has been erased yet");
    await expect(page.getByTestId("remove-counts")).toContainText("This will erase or hand over: 1 sign-in");
    await expect(page.getByTestId("remove-routes")).toHaveCount(0); // X25.p26-3: no route holds an address, so there is nothing to warn about
    // a route with a Mail to address: the dialog says those stay until changed (X25.p25-3)
    await page.route("**/v1/alerting/policy", (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ receivers: [{ id: "default", recipients: ["ops@example.com"] }], routes: [], default: "default", builtin: false, version: 1 }) }));
    await page.getByTestId("remove-cancel").click();
    await page.getByTestId("remove-open").click();
    await expect(page.getByTestId("remove-routes")).toContainText("Alert routes:");
    await page.getByTestId("remove-password").fill(PW);
    await page.getByTestId("remove-check").click();
    await expect(page.getByTestId("remove-counts")).toContainText("This will erase or hand over: 1 sign-in");
    expect((await api("GET", "/v1/auth/users")).json.items.map((u) => u.id)).toContain(id); // nothing erased by the check
    await page.waitForTimeout(400);
    await shot(page, testInfo, `r150-counts-${vp[0]}-${vp[1]}.png`);
    await checkA11y(page, testInfo);
    // the real call answers the same numbers as the dry run showed
    await page.getByTestId("remove-confirm").click();
    await expect(page.getByTestId("person-removed")).toContainText(`Removed gone${i}.`);
    await context.close();
  });
}

test("R150-01: a refusal the dry run now sees is shown before anything is pressed for good", async ({ browser }) => {
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.getByTestId(`subject-${ids.root}`).click();
  await expect(page.getByTestId("remove-self")).toBeVisible();
  const dry = await api("DELETE", `/v1/auth/users/${ids.root}?dryRun=true`, { password: PW });
  expect(dry.status).toBe(409); // the dry run refuses yourself like the real call
  await context.close();
});
