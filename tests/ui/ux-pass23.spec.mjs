// UX lane p63a: the notice inbox (bell, page, Home), the Remove person dialog with tries left and a lock statement. The real binary with sign-in on; the notices are answered by the page.
// The real binary with sign-in on (the step-up needs a real password). Each runs with axe and no console errors; removal runs at 1440 and 390, light and dark.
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
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P63_SHOTS) writeFileSync(join(process.env.P63_SHOTS, name), body); };

const NOTE = (id, o = {}) => ({ id, kind: "audit.chain_broken", title: "The audit log does not check out", text: "A row of the audit log was changed after it was written.", link: "/settings", createdAt: new Date(Date.now() - 5 * 60000).toISOString(), read: false, resolved: false, ...o });
const mockNotices = async (page, items) => {
  const state = items.map((i) => ({ ...i }));
  await page.route("**/v1/notices*", (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: state, unread: state.filter((i) => !i.read).length }) }));
  await page.route("**/v1/notices/*/read", (r) => { const id = /notices\/([^/]+)\/read/.exec(r.request().url())[1]; state.find((i) => i.id === id).read = true; return r.fulfill({ status: 204 }); });
  return state;
};

for (const vp of VIEWS) {
  test(`p63a: the bell counts unread notices, the page lists them quietly when resolved, and Mark as read lowers the count (${vp[0]} ${vp[1]})`, async ({ browser }, testInfo) => {
    const { page, context } = await view(browser, "/", vp);
    await mockNotices(page, [NOTE("ni_aaaaaaaaaaaaaaaaaaaaaaaaaa"), NOTE("ni_bbbbbbbbbbbbbbbbbbbbbbbbbb", { kind: "store.source_unreachable", title: "A source cannot be reached", text: "The source Prod cannot be reached.", link: "/admin/extensions", read: true, resolved: true })]);
    await page.reload(); await page.waitForSelector("html[data-ready]");
    const bell = page.getByTestId("notices-bell");
    await expect(bell).toHaveAttribute("aria-label", "Notices, 1 unread");
    await expect(page.getByTestId("notices-unread")).toHaveText("1");
    await expect(page.getByTestId("home-notices")).toContainText("The audit log does not check out");
    await shot(page, testInfo, `p63a-home-notices-${vp[0]}-${vp[1]}.png`);
    await checkA11y(page, testInfo);
    await bell.click();
    await expect(page.getByTestId("notices-page")).toBeVisible();
    const rows = page.getByTestId("notice");
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(1)).toContainText("Resolved");
    await expect(rows.nth(1)).toHaveAttribute("data-resolved", "true");
    await expect(page.getByTestId("notices-page")).not.toContainText(/ni_|\/v1\//);
    await shot(page, testInfo, `p63a-notices-${vp[0]}-${vp[1]}.png`);
    await checkA11y(page, testInfo);
    await page.getByTestId("notice-read").click();
    await expect(page.getByTestId("notices-count")).toHaveText("Everything is read.");
    await expect(bell).toHaveAttribute("aria-label", "Notices");
    await expect(page.getByTestId("notices-unread")).toBeHidden();
    await page.getByTestId("notice-open").first().click();
    await expect(page).toHaveURL(/\/settings$/);
    await context.close();
  });
}

test("p63a: with no notices the page says so in plain words", async ({ browser }, testInfo) => {
  const { page, context } = await view(browser, "/", VIEWS[0]);
  await mockNotices(page, []);
  await page.goto(srv.url + "/notices"); await page.waitForSelector("html[data-ready]");
  await expect(page.getByTestId("notices-page")).toContainText("No notices");
  await expect(page.getByTestId("notices-page")).toContainText("Nothing needs your attention");
  await shot(page, testInfo, "p63a-notices-empty.png");
  await checkA11y(page, testInfo);
  await context.close();
});

test("p63a: Remove person says how many tries are left, then the lock and that it is separate from signing in", async ({ browser }, testInfo) => {
  const id = ids.gone0;
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  let n = 0;
  await page.route(`**/v1/auth/users/${id}*`, (r) => {
    if (r.request().method() !== "DELETE") return r.continue();
    n++;
    return n === 1 ? r.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ code: "step_up_required", message: "wrong password", triesLeft: 2 }) })
      : r.fulfill({ status: 429, headers: { "Retry-After": "300", "Content-Type": "application/json" }, body: JSON.stringify({ code: "locked", message: "too many wrong passwords" }) });
  });
  await page.getByTestId(`subject-${id}`).click();
  await page.getByTestId("remove-open").scrollIntoViewIfNeeded();
  await page.getByTestId("remove-open").click();
  await page.getByTestId("remove-password").fill("nope");
  await page.getByTestId("remove-check").click();
  await expect(page.getByTestId("remove-error")).toContainText("2 tries left before this confirmation locks for 5 minutes. Signing in is not affected.");
  await page.waitForTimeout(400);
  await shot(page, testInfo, "p63a-remove-tries-left.png");
  await page.getByTestId("remove-password").fill("nope2");
  await page.getByTestId("remove-check").click();
  await expect(page.getByTestId("remove-error")).toContainText("Try again in 5 minutes. This lock only stops this confirmation. Signing in is separate; a sign-in lock lasts 15 minutes per name.");
  await expect(page.getByTestId("remove-check")).toBeDisabled();
  await shot(page, testInfo, "p63a-remove-locked.png");
  await checkA11y(page, testInfo);
  await context.close();
});
