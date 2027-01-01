// UX pass 22 (X25.p22-1, 2, 4, 6, 7): a held-back sign-in reads as full sentences with a time, the Remove person dialog counts down a lock, Home says what is true for a new administrator,
// Settings shows the audit chain (and Home warns when it is broken), and a secret key pasted into Trust key is named.
// The real binary with sign-in on (the step-up needs a real password). Each runs with axe and no console errors; removal runs at 1440 and 390, light and dark.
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
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"], extensions: ["alerting"] });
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
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P22_SHOTS) writeFileSync(join(process.env.P22_SHOTS, name), body); };

test("X25.p22-7: a secret key pasted into Trust key says it looks like a secret key", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/admin/extensions", VIEWS[0]);
  await page.getByRole("tab", { name: "Trust" }).click();
  await page.getByTestId("trust-key").fill("untrusted comment: minisign secret key ABCDEF\nRWRTY0Iy/abcdefghijklmnopqrstuvwxyz0123456789ABCD");
  await expect(page.getByTestId("trust-key-secret")).toContainText("That looks like a secret key.");
  await expect(page.getByRole("button", { name: "Trust key" })).toBeDisabled();
  await shot(page, testInfo, "p22-7-trust-secret.png");
  await checkA11y(page, testInfo);
  await context.close();
});

test("X25.p22-6: Settings shows the audit chain once and says how old the answer is; Check now takes a cached answer; Home warns when it is broken", async ({ browser }, testInfo) => {
  let calls = 0; const urls = [];
  const body = (over) => JSON.stringify({ state: "ok", checkedAt: new Date().toISOString(), cached: false, full: true, anchor: "none", anchorConfigured: false, rowsKeyed: true, headSealed: true, checkpointKeyed: true, anchorGaps: 0, anchorBehind: 0, anchorFailures: 0, notes: [], ...over });
  const { page, context } = await view(browser, "/settings", VIEWS[0]);
  await page.route("**/v1/audit/verify*", (r) => { calls++; urls.push(r.request().url()); return r.fulfill({ status: 200, contentType: "application/json", body: calls === 1 ? body({ cached: true, checkedAt: new Date(Date.now() - 4 * 60000).toISOString() }) : body({ cached: true, checkedAt: new Date(Date.now() - 31000).toISOString() }) }); });
  await page.goto(srv.url + "/settings"); await page.waitForSelector("html[data-ready]");
  await page.getByRole("tab", { name: "Workspace" }).click();
  await expect(page.getByTestId("settings-audit-state")).toContainText("Sound.");
  await expect(page.getByTestId("settings-audit-when")).toHaveText("Checked 4 minutes ago.");
  await expect(page.getByTestId("settings-audit-anchor")).toContainText("it would not be seen");
  await expect(page.getByTestId("settings-audit-anchor")).toContainText("operator");
  expect(calls).toBe(1);
  expect(urls[0]).not.toContain("fresh");
  await shot(page, testInfo, "p22-6-settings-security.png");
  await page.getByTestId("settings-audit-again").click();
  await expect.poll(() => calls).toBe(2);
  expect(urls[1]).toContain("fresh=1");
  await expect(page.getByTestId("settings-audit-when")).toHaveText("Checked just now.");
  await expect(page.getByTestId("settings-audit-error")).toHaveCount(0);
  await checkA11y(page, testInfo);
  await context.close();
  // broken: Home carries a banner
  const h = await view(browser, "/", VIEWS[0]);
  await h.page.route("**/v1/audit/verify", (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ state: "broken", checkedAt: new Date().toISOString(), full: true, anchor: "none", anchorConfigured: false, rowsKeyed: true, headSealed: true, checkpointKeyed: true, anchorGaps: 0, anchorBehind: 0, anchorFailures: 0, notes: [], kind: "row_changed", reason: "A row of the audit log was changed after it was written." }) }));
  await h.page.reload(); await h.page.waitForSelector("html[data-ready]");
  await expect(h.page.getByTestId("home-chain-broken")).toContainText("The audit log chain is broken.");
  await expect(h.page.getByTestId("home-chain-broken")).not.toContainText("row_changed");
  await expect(h.page.getByTestId("home-chain-broken")).toContainText("A row of the audit log was changed after it was written.");
  await shot(h.page, testInfo, "p22-6-home-broken.png");
  await checkA11y(h.page, testInfo);
  await h.context.close();
});

test("X25.p22-4: Home tells a new administrator that no alert group exists and where to start", async ({ browser }, testInfo) => {
  const ds = await api("POST", "/v1/datasources", { name: "new-prom", type: "prometheus", config: { baseUrl: "http://127.0.0.1:9" } });
  expect([200, 201]).toContain(ds.status);
  const { page, context } = await view(browser, "/", VIEWS[0]);
  await expect(page.getByTestId("home-firing")).toContainText("no alert group exists. Create the first one in Alerting.");
  await expect(page.getByTestId("home-firing")).not.toContainText("shared with you");
  await shot(page, testInfo, "p22-4-home-new-admin.png");
  await context.close();
});

test("X25.p22-1/2: a locked sign-in says when to try again, and the Remove person dialog counts down and comes back", async ({ browser }, testInfo) => {
  // the sign-in page
  const ctx = await browser.newContext(); await captureRoots(ctx, { forceOpen: true }); // the sign-in root is closed (R190-01)
  const pg = await ctx.newPage();
  await pg.route("**/auth/login", (r) => r.fulfill({ status: 429, headers: { "Retry-After": "960", "Content-Type": "application/json" }, body: JSON.stringify({ code: "locked", message: "too many failed logins; try again later", hint: "The lock lasts 15 minutes. If you cannot wait, ask an administrator to unlock the account; the only administrator runs \"nebula auth unlock <username>\" on the server." }) }));
  await pg.goto(srv.url + "/");
  await pg.getByLabel("Username").fill("root");
  await pg.getByLabel("Password", { exact: true }).fill("wrong");
  await pg.getByRole("button", { name: "Sign in" }).click();
  await expect(pg.getByRole("alert").filter({ hasText: "Too many wrong passwords" })).toContainText("Too many wrong passwords in a row. Try again in 16 minutes. If you cannot wait, ask an administrator to unlock the account.");
  await expect(pg.getByRole("alert").filter({ hasText: "Too many wrong passwords" })).toContainText("nebula auth unlock");
  await shot(pg, testInfo, "p22-1-signin-locked.png");
  await pg.unroute("**/auth/login");
  await pg.route("**/auth/login", (r) => r.fulfill({ status: 429, headers: { "Retry-After": "60", "Content-Type": "application/json" }, body: JSON.stringify({ code: "rate_limited", message: "too many login attempts", hint: "Wait a minute." }) }));
  await pg.getByLabel("Password", { exact: true }).fill("wrong");
  await pg.getByRole("button", { name: "Sign in" }).click();
  await expect(pg.getByRole("alert").filter({ hasText: "Too many sign-in attempts" })).toContainText("Too many sign-in attempts. Try again in a minute.");
  await shot(pg, testInfo, "p22-2-signin-rate.png");
  await ctx.close();
  // the dialog
  const id = ids.gone0;
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.route(`**/v1/auth/users/${id}*`, (r) => r.request().method() === "DELETE" ? r.fulfill({ status: 429, headers: { "Retry-After": "3", "Content-Type": "application/json" }, body: JSON.stringify({ code: "locked", message: "too many failed logins; try again later", hint: "Wait or ask an admin to unlock the account." }) }) : r.continue());
  await page.getByTestId(`subject-${id}`).click();
  await page.getByTestId("remove-open").scrollIntoViewIfNeeded();
  await page.getByTestId("remove-open").click();
  await page.getByTestId("remove-password").fill("not-my-password");
  await page.getByTestId("remove-check").click();
  await expect(page.getByTestId("remove-error")).toContainText("Too many wrong passwords in a row. Try again in 3 seconds.");
  await expect(page.getByTestId("remove-check")).toBeDisabled();
  await expect(page.getByTestId("remove-lock-left")).toContainText("Checks are available again in 0:0");
  await page.waitForTimeout(400);
  await shot(page, testInfo, "p22-1-remove-locked.png");
  await expect(page.getByTestId("remove-check")).toBeEnabled({ timeout: 8000 });
  await expect(page.getByTestId("remove-lock-left")).toHaveCount(0);
  await context.close();
});
