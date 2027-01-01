// UX review pass 10, the sign-in point of X25.95 (P10-17): after a wrong password the cursor is in the (emptied) password field, so the person can type at
// once; checked at 1440 and 390 px, light and dark, with axe.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { captureRoots } from "../e2e/lib.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";

test.describe.configure({ mode: "serial" });
const PW = "Correct-horse-battery-9";
const T = "2026-01-01T00:00:00Z";
let srv, cookie, token;
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookie, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookie)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"], extensions: [] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  token = tok.json.token;
});
test.afterAll(async () => {
  await srv?.stop();
  for (const k of ["NEBULA_UI_USER_ADMIN", "NEBULA_UI_PASSWORD_ADMIN"]) delete process.env[k];
});
const open = async (browser, path, width = 1280) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};


for (const [width, scheme] of [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]]) {
  test(`P10-17: after a wrong password the cursor is in the password field (${width} px, ${scheme})`, async ({ browser }, testInfo) => {
    const ctx = await browser.newContext({ viewport: { width, height: width < 600 ? 844 : 900 }, colorScheme: scheme, baseURL: srv.url });
    await ctx.addInitScript({ path: axePath }); // before the shell freezes the built-ins
    await captureRoots(ctx, { forceOpen: true }); // the sign-in root is closed (R190-01)
    const page = await ctx.newPage();
    await page.goto(srv.url + "/");
    await page.getByLabel("Username").fill("root");
    await page.getByLabel("Password").fill("not the password at all");
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Invalid username or password." })).toBeVisible();
    await expect(page.getByLabel("Password")).toBeFocused();
    await expect(page.getByLabel("Password")).toHaveValue("");
    await page.keyboard.type("x"); // typing works at once
    await expect(page.getByLabel("Password")).toHaveValue("x");
    await checkA11y(page, testInfo);
    await ctx.close();
  });
}
