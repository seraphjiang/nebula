// UX lane p77a (X25.p24-1, p24-4, p24-5): no false Page not found on a cold deep link, See details on an audit notice opens the Security row, a loading panel says Loading.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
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
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P77_SHOTS) writeFileSync(join(process.env.P77_SHOTS, name), body); };


test("X25.p24-1: a cold deep link never draws Page not found before the real page", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  // the shell's own host is the one the built-in not found page mounts into: record every time one appears on a path that is not the shell's
  await page.addInitScript(() => {
    window.__flash = [];
    new MutationObserver(() => { if (location.pathname !== "/" && document.querySelector('[data-extension="nebula.shell"]')) window.__flash.push(location.pathname); }).observe(document, { subtree: true, childList: true });
  });
  await page.route("**/ext/**", async (r) => { await new Promise((x) => setTimeout(x, 400)); await r.continue(); });
  for (const path of ["/access", "/alerting"]) {
    await page.goto(srv.url + path); await page.waitForSelector("html[data-ready]");
    await expect(page.locator(`[data-extension="nebula.${path.slice(1)}"]`)).toHaveCount(1);
    expect(await page.evaluate(() => window.__flash)).toEqual([]);
  }
  await page.goto(srv.url + "/nothing-here"); await page.waitForSelector("html[data-ready]");
  await expect(page.locator('[data-extension="nebula.shell"]')).toHaveCount(1); // a path nobody owns still gets the page, once the list is in
  await context.close();
});

test("X25.p24-4: See details on the audit notice opens the Security row in Settings", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  const items = [{ id: "ni_a", kind: "audit.chain_broken", title: "The audit log failed its integrity check", text: "Treat this as a security incident.", link: "/", createdAt: new Date().toISOString(), read: false, resolved: false },
    { id: "ni_b", kind: "audit.chain_broken", title: "The audit log failed its integrity check", text: "Treat this as a security incident.", link: "/", createdAt: new Date(Date.now() - 7200_000).toISOString(), read: true, resolved: true }];
  await page.route("**/v1/notices?*", (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items, unread: 1 }) }));
  await page.goto(srv.url + "/notices"); await page.waitForSelector("html[data-ready]");
  await expect(page.getByTestId("notice").nth(1)).toContainText("First raised 2 hours ago");
  await expect(page.getByTestId("notice").nth(1)).not.toContainText("security incident");
  await shot(page, testInfo, "p24-6-resolved.png");
  await page.getByTestId("notice-open").first().click();
  await expect(page).toHaveURL(/\/settings\?tab=workspace/);
  await expect(page.getByTestId("settings-security")).toBeVisible();
  await shot(page, testInfo, "p24-4-security-row.png");
  await context.close();
});

test("X25.p24-5: Settings, API tokens says Loading while the list is slow", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  await page.route("**/v1/tokens*", async (r) => { if (r.request().method() !== "GET") return r.continue(); await new Promise((x) => setTimeout(x, 1500)); await r.continue(); });
  await page.goto(srv.url + "/settings?tab=tokens"); await page.waitForSelector("html[data-ready]");
  await expect(page.getByTestId("settings-tokens")).toContainText("Loading");
  await shot(page, testInfo, "p24-5-tokens-loading.png");
  await checkA11y(page, testInfo);
  await expect(page.getByTestId("token-new")).toBeVisible();
  await context.close();
});
