// UX lanes p71a and p72a (X25.p23-2, p23-3, p23-4, p23-6): full sentences for a broken chain, Unlock sign-in in the person panel, a data source first when there is none, and one clear locked sign-in message.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { captureRoots } from "../e2e/lib.mjs";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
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
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"], extensions: ["alerting"], env: { NEBULA_SERVICEIDENTITY_LEVEL: "open" } });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  await installExtension(srv.url, tok.json.token, "nebula.alerting", ["alerts:read", "alerts:write", "alerts:silence", "datasource:opensearch", "datasource:clickhouse", "datasource:prometheus", "kv", "help:viewer"]);
  for (let i = 0; i < VIEWS.length; i++) await api("POST", "/v1/auth/users", { username: `gone${i}`, password: PW, roles: ["viewer"] });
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
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P71_SHOTS) writeFileSync(join(process.env.P71_SHOTS, name), body); };

const BROKEN = (reason) => JSON.stringify({ state: "broken", checkedAt: new Date().toISOString(), cached: false, full: true, anchor: "none", anchorConfigured: false, rowsKeyed: true, headSealed: true, checkpointKeyed: true, anchorGaps: 0, anchorBehind: 0, anchorFailures: 0, notes: [], kind: "row_changed", reason });

test("X25.p23-2: a broken chain reads as full sentences in Settings and on Home", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  await page.route("**/v1/audit/verify*", (r) => r.fulfill({ status: 200, contentType: "application/json", body: BROKEN("Row 4 was changed after it was written") }));
  await page.reload(); await page.waitForSelector("html[data-ready]");
  await expect(page.getByTestId("home-chain-broken")).toContainText("Row 4 was changed after it was written. Treat the log as altered.");
  await shot(page, testInfo, "p23-2-home-broken.png");
  await page.goto(srv.url + "/settings"); await page.waitForSelector("html[data-ready]");
  await page.getByRole("tab", { name: "Workspace" }).click();
  await expect(page.getByTestId("settings-audit-state")).toContainText("Row 4 was changed after it was written. Treat the log as altered and tell the person who runs this server.");
  await shot(page, testInfo, "p23-2-settings-broken.png");
  await checkA11y(page, testInfo);
  await context.close();
});

test("X25.p23-6: a locked sign-in says the time once and shows the real username", async ({ browser }, testInfo) => {
  const ctx = await browser.newContext(); await captureRoots(ctx, { forceOpen: true }); const pg = await ctx.newPage();
  await pg.route("**/auth/login", (r) => r.fulfill({ status: 429, headers: { "Retry-After": "900", "Content-Type": "application/json" }, body: JSON.stringify({ code: "locked", message: "too many failed logins; try again later", hint: "The lock lasts 15 minutes. If you cannot wait ... nebula auth unlock <username> ..." }) }));
  await pg.goto(srv.url + "/");
  await pg.getByLabel("Username").fill("root");
  await pg.getByLabel("Password", { exact: true }).fill("wrong");
  await pg.getByRole("button", { name: "Sign in" }).click();
  const a = pg.getByRole("alert").filter({ hasText: "Too many wrong passwords" });
  await expect(a).toContainText("Try again in 15 minutes. If you cannot wait, ask an administrator to unlock the account.");
  await expect(a).toContainText('nebula auth unlock root');
  expect(((await a.textContent()).match(/15 minutes/g) ?? []).length).toBe(1);
  await expect(a).not.toContainText("<username>");
  await shot(pg, testInfo, "p23-6-signin-locked.png");
  await ctx.close();
});

test("X25.p23-3: an administrator unlocks a person from the person panel with their own password", async ({ browser }, testInfo) => {
  const id = ids.gone0;
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.getByTestId(`subject-${id}`).click();
  await expect(page.getByTestId("unlock-person")).toContainText("Five wrong passwords lock a sign-in name for 15 minutes");
  await page.getByTestId("unlock-open").scrollIntoViewIfNeeded();
  await page.getByTestId("unlock-open").click();
  await page.getByTestId("unlock-password").fill("not-my-password");
  await page.getByTestId("unlock-confirm").click();
  await expect(page.getByTestId("unlock-error")).toContainText("That password is not right.");
  await page.waitForTimeout(400);
  await shot(page, testInfo, "p23-3-unlock-wrong-password.png");
  await checkA11y(page, testInfo);
  await page.getByTestId("unlock-password").fill(PW);
  await page.getByTestId("unlock-confirm").click();
  await expect(page.getByTestId("unlock-done")).toContainText("nothing changed");
  await shot(page, testInfo, "p23-3-unlock-done.png");
  await context.close();
});

test("X25.p23-3 (p72a): a locked person shows when the lock ends, and unlocking removes the line", async ({ browser }, testInfo) => {
  const id = ids.gone1;
  for (let i = 0; i < 6; i++) await fetch(srv.url + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json", Origin: new URL(srv.url).origin }, body: JSON.stringify({ username: "gone1", password: "wrong-" + i }) });
  const listed = (await api("GET", "/v1/auth/users")).json.items.find((u) => u.id === id);
  expect(listed.signInLockedUntil).toBeTruthy();
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.getByTestId(`subject-${id}`).click();
  await expect(page.getByTestId("unlock-locked")).toContainText(/Sign-in is locked until \d{1,2}:\d{2}.* \(in \d+ minutes\)\./);
  await page.getByTestId("unlock-open").scrollIntoViewIfNeeded();
  await shot(page, testInfo, "p72a-person-locked.png");
  await checkA11y(page, testInfo);
  await page.getByTestId("unlock-open").click();
  await page.getByTestId("unlock-password").fill(PW);
  await page.getByTestId("unlock-confirm").click();
  await expect(page.getByTestId("unlock-done")).toContainText("The lock is cleared. gone1 can sign in again.");
  await expect(page.getByTestId("unlock-locked")).toHaveCount(0);
  await expect(page.getByTestId("unlock-not-locked")).toContainText("Sign-in is not locked");
  await expect(page.getByTestId("unlock-open")).toHaveText("Clear a lock anyway");
  await shot(page, testInfo, "p72a-person-unlocked.png");
  await context.close();
});

test("X25.p23-3: your own row has no Unlock", async ({ browser }) => {
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.getByTestId(`subject-${ids.root}`).click();
  await expect(page.getByTestId("remove-self")).toBeVisible();
  await expect(page.getByTestId("unlock-person")).toHaveCount(0);
  await context.close();
});

test("X25.p23-4: with no data source Alerting starts with connecting one, and the identity wizard links to it", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/alerting", VIEWS[0]);
  await expect(page.getByTestId("coverage-ds-step")).toContainText("Connect a data source");
  await expect(page.getByTestId("coverage")).toContainText("Four steps set it up");
  await expect(page.getByTestId("coverage-ds-step")).toBeVisible();
  await shot(page, testInfo, "p23-4-alerting-no-ds.png");
  await checkA11y(page, testInfo);
  await page.goto(srv.url + "/access/identities"); await page.waitForSelector("html[data-ready]");
  await page.getByTestId("new-identity").click();
  await page.getByTestId("identity-name").fill("alerts-bot");
  await page.getByTestId("identity-kind").selectOption({ index: 0 });
  await page.getByTestId("identity-purpose").fill("Runs alert checks");
  await page.getByTestId("identity-next").click();
  await expect(page.getByTestId("identity-no-sources")).toContainText("There are no data sources yet");
  await expect(page.getByTestId("identity-add-ds")).toHaveAttribute("href", "/settings/datasources");
  await page.waitForTimeout(300);
  await shot(page, testInfo, "p23-4-identity-step2-no-ds.png");
  await checkA11y(page, testInfo);
  await context.close();
});
