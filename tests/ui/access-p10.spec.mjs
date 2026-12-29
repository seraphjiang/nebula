// UX pass 10 (X25.87 to X25.91) on the real binary: taking a role away asks first and names the effect, removing your own administrator role is
// confirmed and ends on a plain page, the service identity wizard is honest about what the server cannot do, the credential is copyable and not
// lost by Escape. Each runs at 1440 and 390 px, light and dark, with axe and no console errors.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const VIEWS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let std, open_, cookies = {}, ids = {};
const api = async (srv, method, path, body, who = "admin") => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookies[srv.url][who], "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookies[srv.url][who])?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
const boot = async (env) => {
  const srv = await startServer({ testMode: false, env, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  cookies[srv.url] = { admin: (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ") };
  const tok = await api(srv, "POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  return srv;
};
test.beforeAll(async () => {
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  std = await boot({});
  open_ = await boot({ NEBULA_SERVICEIDENTITY_LEVEL: "open", NEBULA_SERVICEIDENTITY_CREDENTIALS: "true" });
  // one pair of people per view: a boss who holds admin through a binding (removes it from themself) and a peer (has it taken away by root)
  for (let i = 0; i < VIEWS.length; i++) {
    for (const u of [`boss${i}`, `peer${i}`]) {
      await api(std, "POST", "/v1/auth/users", { username: u, password: PW, roles: ["viewer"] });
    }
    process.env[`NEBULA_UI_USER_BOSS${i}`] = `boss${i}`; process.env[`NEBULA_UI_PASSWORD_BOSS${i}`] = PW;
  }
  ids = Object.fromEntries((await api(std, "GET", "/v1/auth/users")).json.items.map((u) => [u.username, u.id]));
  for (let i = 0; i < VIEWS.length; i++) for (const u of [`boss${i}`, `peer${i}`]) await api(std, "PUT", "/v1/access/bindings", { kind: "user", principal: ids[u], role: "admin" });
});
test.afterAll(async () => {
  await std?.stop(); await open_?.stop();
  for (const k of Object.keys(process.env)) if (/^NEBULA_UI_(USER|PASSWORD)_(ADMIN|BOSS\d)$/.test(k)) delete process.env[k];
});
const view = async (browser, srv, role, path, [w, scheme]) => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};

test("P11-10: Where it is used is a picker of the jobs the person may use, and a duplicate name reads as a sentence", async ({ browser }, testInfo) => {
  const made = await api(open_, "POST", "/v1/service-identities", { name: "picker-bot", purpose: "picker test", purposeKind: "report", scopes: ["read"], datasources: [] });
  expect([200, 201]).toContain(made.status);
  const dup = await api(open_, "POST", "/v1/service-identities", { name: "picker-bot", purpose: "picker test", purposeKind: "report", scopes: ["read"], datasources: [] });
  expect(dup.status).toBe(409);
  const job = await api(open_, "POST", "/v1/jobs", { name: "Picker heartbeat", kind: "heartbeat", schedules: [{ type: "interval", everySec: 3600 }] });
  expect([200, 201]).toContain(job.status);
  const { page, context } = await view(browser, open_, "admin", "/access/identities", VIEWS[0]);
  await page.getByTestId("open-identity-picker-bot").click();
  await page.getByTestId("binding-kind").selectOption("job");
  const pick = page.getByTestId("binding-subject");
  await expect(pick).toHaveJSProperty("tagName", "SELECT");
  await pick.selectOption({ label: "Picker heartbeat" });
  await page.getByTestId("binding-look").click();
  await expect(page.getByTestId("binding-none")).toBeVisible();
  // a limited look: no word "Credential: none" above the issue button
  await expect(page.locator('[data-testid="identity-panel"]')).not.toContainText("Credential: none");
  await context.close();
});

test.describe("Access, UX pass 10", () => {
  test.describe.configure({ mode: "serial" });
  VIEWS.forEach((v, i) => {
    const tag = `${v[0]} ${v[1]}`;
    test(`take away asks first, names the effect and says what happened (X25.88) at ${tag}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, std, "admin", "/access", v);
      await page.getByTestId(`subject-${ids["peer" + i]}`).click();
      const writes = [];
      page.on("request", (r) => { if (r.method() !== "GET" && r.url().includes("/v1/access/")) writes.push(r.method()); });
      await page.getByTestId("unbind-admin").click();
      const dlg = page.getByRole("dialog");
      await expect(dlg).toContainText(`Take away admin from peer${i}?`);
      await expect(dlg).toContainText("will stop being an administrator");
      await expect(dlg).toContainText("will lose");
      await expect(page.getByTestId("takeaway-cancel")).toBeFocused();
      await axe(page, testInfo);
      await page.screenshot({ path: testInfo.outputPath(`P10-takeaway-${w(v)}.png`) });
      await page.keyboard.press("Escape");
      await expect(dlg).toHaveCount(0);
      expect(writes).toEqual([]);
      await page.getByTestId("unbind-admin").click();
      await page.getByTestId("takeaway-confirm").click();
      await expect(page.getByTestId("panel-done")).toHaveText(`Took admin away from peer${i}.`);
      await expect(page.getByTestId("panel-done")).toBeInViewport(); // P11-11: the result line is not below the fold
      await axe(page, testInfo);
      await context.close();
    });
    test(`removing your own admin role is confirmed and ends on a plain page (X25.87) at ${tag}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, std, `boss${i}`, "/access", v);
      await page.getByTestId(`subject-${ids["boss" + i]}`).click();
      await page.getByTestId("unbind-admin").click();
      await expect(page.getByRole("dialog")).toContainText("You will stop being an administrator. Another administrator can give it back.");
      await expect(page.getByTestId("takeaway-cancel")).toBeFocused();
      await page.screenshot({ path: testInfo.outputPath(`P10-self-${w(v)}.png`) });
      await page.getByTestId("takeaway-confirm").click();
      await expect(page.getByTestId("access-no-longer")).toContainText("You are no longer an administrator");
      // P11-11: the user chip and the navigation follow without a page load (Access is for administrators)
      await expect(page.locator(".nb-user-role")).not.toContainText("admin");
      await expect(page.getByTestId("nav-access")).toHaveCount(0);
      await expect(page.getByTestId("load-error")).toHaveCount(0);
      await axe(page, testInfo);
      await page.getByTestId("access-home").click();
      await expect(page.getByTestId("access-no-longer")).toHaveCount(0);
      await context.close();
    });
    test(`the wizard is honest about what the server cannot do (X25.89) at ${tag}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, std, "admin", "/access/identities", v);
      await expect(page.getByTestId("new-identity")).toBeDisabled();
      await expect(page.getByTestId("new-identity-blocked")).toContainText("cannot ask for that yet");
      await expect(page.getByTestId("new-identity-blocked")).not.toContainText("Sign in again");
      await axe(page, testInfo);
      await page.screenshot({ path: testInfo.outputPath(`P10-svc-blocked-${w(v)}.png`) });
      await context.close();
    });
    test(`the credential is shown once, can be copied and survives Escape (X25.90, X25.91) at ${tag}`, async ({ browser }, testInfo) => {
      const name = `bot${i}`;
      const made = await api(open_, "POST", "/v1/service-identities", { name, purpose: "nightly report", purposeKind: "report", scopes: ["read"], datasources: [] });
      expect([200, 201]).toContain(made.status);
      const { page, context } = await view(browser, open_, "admin", "/access/identities", v);
      await context.grantPermissions(["clipboard-read", "clipboard-write"]).catch(() => {});
      await expect(page.getByTestId("new-identity")).toBeEnabled();
      await page.getByTestId(`open-identity-${name}`).click();
      await expect(page.getByTestId("identity-scopes")).toContainText("Read dashboards and data");
      await page.getByTestId("identity-issue").click();
      const secret = page.getByTestId("identity-secret");
      await expect(secret).toBeVisible();
      const token = await secret.textContent();
      await page.keyboard.press("Escape");
      await expect(secret).toHaveText(token);
      await expect(page.getByTestId("identity-secret-warn")).toContainText("You will not see it again");
      await axe(page, testInfo);
      await page.screenshot({ path: testInfo.outputPath(`P10-secret-${w(v)}.png`) });
      await page.getByTestId("identity-secret-copy").click();
      await expect(page.getByTestId("identity-secret-copied")).toHaveText("Copied to the clipboard.");
      await page.getByTestId("identity-secret-done").click();
      await expect(secret).toHaveCount(0);
      await context.close();
    });
    test(`credentials switched off and the wizard's reasons (X25.91) at ${tag}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, open_, "admin", "/access/identities", v);
      await page.route(/service-identities\/[^/]+\/credentials/, (r) => r.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ code: "credentials_disabled", message: "off", hint: "" }) }));
      await page.reload(); await page.waitForSelector("html[data-ready]");
      await page.getByTestId(`open-identity-bot${i}`).click();
      await expect(page.getByTestId("identity-issue")).toBeDisabled();
      await expect(page.getByTestId("credentials-off")).toContainText("switched off");
      await page.getByTestId("identity-close").click();
      await page.getByTestId("new-identity").click();
      await expect(page.getByTestId("identity-next")).toBeDisabled();
      await expect(page.getByTestId("identity-next-why")).toContainText("Give it a name");
      await page.getByTestId("identity-name").fill("report-bot");
      await page.getByTestId("identity-purpose").fill("monthly numbers");
      await expect(page.getByTestId("identity-next")).toBeEnabled();
      await page.getByTestId("identity-next").click();
      await expect(page.getByTestId("identity-no-ds")).toBeVisible();
      await page.getByTestId("identity-next").click();
      await expect(page.getByTestId("identity-review-no-ds")).toContainText("No data source is chosen");
      await axe(page, testInfo);
      await context.close();
    });
  });
});
const axe = async (page, ti) => { await page.waitForTimeout(450); await checkA11y(page, ti); }; // a dialog's fade in must be over before contrast is measured
const w = (v) => `${v[0]}-${v[1]}`;
