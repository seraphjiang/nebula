// UX lane p82a (X25.p25-1b): the Security row says when a new check runs after Check now was answered from the cache.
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
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P82_SHOTS) writeFileSync(join(process.env.P82_SHOTS, name), body); };



test("X25.p25-1b: Check now answered from the cache says when a new check runs", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  const next = new Date(Date.now() + 25_000);
  const body = JSON.stringify({ state: "ok", checkedAt: new Date(Date.now() - 600_000).toISOString(), cached: true, full: true, anchor: "none", anchorConfigured: false, rowsKeyed: true, headSealed: true, checkpointKeyed: true, anchorGaps: 0, anchorBehind: 0, anchorFailures: 0, notes: [], nextCheckAt: next.toISOString() });
  await page.route("**/v1/audit/verify*", (r) => r.request().url().includes("fresh=1") ? r.fulfill({ status: 200, contentType: "application/json", body }) : r.continue());
  await page.goto(srv.url + "/settings?tab=workspace"); await page.waitForSelector("html[data-ready]");
  await expect(page.getByTestId("settings-audit-state")).toBeVisible();
  await page.getByTestId("settings-audit-again").click();
  await expect(page.getByTestId("settings-audit-next")).toHaveText(new RegExp("a new check can run from " + next.toLocaleTimeString("en-US", { timeStyle: "short" }).replace(/[ \u202f]/g, "\\s") + "\\."));
  await expect(page.getByTestId("settings-audit-when")).toContainText("Showing the check from"); // X25.p26-1
  await shot(page, testInfo, "p25-1b-next-check.png");
  await checkA11y(page, testInfo);
  await context.close();
});
