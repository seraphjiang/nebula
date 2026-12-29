// UX review pass 8 (docs/UX-REVIEW-3.md section 19, X25.70 to X25.76). Findings not covered in the spec of their own page:
//   X25.70/71 Access on a server without sign-in: a plain "not enabled" state, no milestone or doc names, no raw error card
//   X25.72    palette: "sign out" never ranks unrelated agent actions; the user chip says why there is no Sign out
//   X25.73    Dashboards list at 390: the title is not clipped
//   X25.74    Share: the people box says people cannot be listed when the directory is unavailable
//   X25.75    Explorer: the first-run banner goes after the person edits or runs
//   X25.76    Hello sample says why it is loud; Home does not count an all-unsigned workspace as needing attention
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";
import { openOn } from "../harness/agent.mjs";
import { openPalette } from "../harness/palette.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[1234]\b/, /Failed to load resource/] } });
test.describe.configure({ mode: "serial" });
const T = "2026-01-01T00:00:00Z";
let srv, call;
test.beforeAll(async () => {
  srv = await startServer({ extensions: ["dashboards", "hello-ext", "access"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installExtension(srv.url, token, "nebula.hello", JSON.parse(readFileSync(join(root, "extensions", "hello-ext", "nebula.json"), "utf8")).permissions ?? []);
  await installCoreExtensions(srv.url, token);
  call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  await call("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:one", { value: { id: "one", name: "A dashboard with a rather long name", timeRange: { from: "now-1h", to: "now" }, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: T } });
});
test.afterAll(async () => { await srv?.stop(); });
const open = async (path, browser, width = 1280) => {
  const o = await openOn(browser, srv.url, "admin", "acme", path);
  await o.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await o.page.waitForSelector("html[data-ready]");
  return o;
};

test("X25.70 and X25.71: Access without sign-in says so in plain words, with no planning names", async ({ browser }) => {
  const { page, context } = await open("/access", browser);
  const s = page.getByTestId("access-unavailable");
  await expect(s).toBeVisible({ timeout: 15000 });
  await expect(s).toContainText("Sign-in is not enabled on this server");
  const body = (await page.locator("#nb-main").innerText());
  expect(body).not.toMatch(/milestone|PLAN\.md|not implemented|operation list|X36/i);
  await expect(page.getByTestId("load-error")).toHaveCount(0);
  await context.close();
});

test("X25.72: the palette ranks 'sign out' on titles, and the user chip explains a session without a sign-in form", async ({ browser }) => {
  const { page, context } = await open("/", browser);
  const chip = page.getByTestId("user-chip");
  await expect(chip).toHaveAttribute("data-signout", "unavailable");
  await expect(chip).toHaveAttribute("title", /no session to sign out of/);
  await openPalette(page);
  const dlg = page.getByRole("dialog", { name: "Command palette" });
  await dlg.waitFor();
  await dlg.getByRole("combobox").fill("sign out");
  await expect(dlg.getByText("Set the time range")).toHaveCount(0);
  await expect(dlg.getByText("Start the open migration")).toHaveCount(0);
  await context.close();
});

test("X25.73: the Dashboards title is not clipped at 390 and the actions sit below it", async ({ browser }) => {
  const { page, context } = await open("/dashboards", browser, 390);
  const h = page.locator(".db-list .nb-page-title");
  await expect(h).toBeVisible({ timeout: 15000 });
  await expect(page.getByTestId("db-import")).toBeVisible();
  const t = await h.evaluate((e) => ({ clipped: e.scrollWidth > e.clientWidth + 1, w: e.getBoundingClientRect().width, bottom: e.getBoundingClientRect().bottom }));
  expect(t.clipped).toBe(false);
  expect(t.w).toBeGreaterThan(250);
  const act = await page.locator(".db-list .nb-page-actions").evaluate((e) => e.getBoundingClientRect().top);
  expect(act).toBeGreaterThanOrEqual(t.bottom - 1);
  await context.close();
});

test("X25.74: Share says people cannot be listed when the directory is unavailable", async ({ browser }) => {
  const { page, context } = await open("/dashboards/one", browser);
  const share = page.getByTestId("db-share");
  if (!(await share.isVisible().catch(() => false))) await page.getByTestId("db-more").click();
  await page.getByTestId("db-share").click();
  await expect(page.getByTestId("share-dialog")).toBeVisible();
  await expect(page.getByRole("dialog")).toContainText("People cannot be listed on this server; type the exact sign-in name.");
  await context.close();
});

test("X25.76: Hello says why its colours are loud; Home does not count an all-unsigned workspace", async ({ browser }) => {
  const h = await open("/hello", browser);
  await expect(h.page.locator("#hello-note")).toContainText("sample extension");
  await h.context.close();
  const { page, context } = await open("/", browser);
  const stat = page.getByTestId("home-attention");
  await expect(stat).toBeVisible({ timeout: 15000 });
  if (await page.getByTestId("home-unsigned").count()) await expect(stat).toContainText("0");
  await context.close();
});
