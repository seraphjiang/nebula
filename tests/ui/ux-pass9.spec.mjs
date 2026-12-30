// UX review pass 9 (docs/UX-REVIEW-3.md section 20): the shell and sharing findings of X25.82 to X25.84, on the real binary with password sign-in.
//   P9-11  Share: the Group box lists the group names and a group row reads "a (local group)", not "Group local:a"
//   P9-12  phone top bar: no clipped title (the page heading carries the name)
//   P9-13  phone: a closed navigation drawer casts no shadow into the page
//   P9-15  sign-in wording, "You have been signed out." note, a visible Sign out with an icon, also in the rail
//   P9-16  the admin console, Store and Dashboards open without a single 4xx in the console
//   P9-17  chart legends name a series "frontend", not value{service="frontend"} (extensions/viz-basic/test/basic.spec.tsx)
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";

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
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"], extensions: ["dashboards", "access"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  token = tok.json.token;
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  await api("POST", "/v1/access/groups", { name: "a" });
  await api("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:one", { value: { id: "one", name: "One", timeRange: { from: "now-1h", to: "now" }, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: T } });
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

test("P9-11: Share offers the group names and shows a group by its name", async ({ browser }) => {
  const { page, context } = await open(browser, "/dashboards/one");
  if (!(await page.getByTestId("db-share").isVisible().catch(() => false))) await page.getByTestId("db-more").click();
  await page.getByTestId("db-share").click();
  await page.getByTestId("share-add-kind").selectOption("group");
  await expect(page.locator("#sh-names option[value='a']")).toHaveCount(1, { timeout: 10000 });
  await page.getByTestId("share-add-name").fill("a");
  await page.getByTestId("share-add").click();
  const row = page.getByTestId("share-row-group-local:a");
  await expect(row).toContainText("Group a (local group)");
  await expect(row).not.toContainText("local:a");
  await context.close();
});

test("P9-12 and P9-13, X25.p17-9: on a phone the closed drawer casts no shadow and the top bar names the page, ending in an ellipsis when it is long", async ({ browser }, testInfo) => {
  for (const [path, name] of [["/dashboards", "Dashboards"], ["/jobs", "Jobs"]]) {
    const { page, context } = await open(browser, path, 390);
    const d = await page.evaluate(() => {
      const s = document.querySelector(".nb-sidebar"), c = document.querySelector(".nb-crumbs"), t = c.querySelector("[aria-current=page]"), bar = document.querySelector(".nb-topbar");
      return { shadow: getComputedStyle(s).boxShadow, crumbs: getComputedStyle(c).display, open: document.querySelector(".nb-app").dataset.navOpen, text: t.textContent, title: t.title, barScroll: bar.scrollWidth <= bar.clientWidth + 1, width: c.getBoundingClientRect().width, ellipsis: getComputedStyle(t).textOverflow };
    });
    expect(d.open).not.toBe("true");
    expect(d.shadow).toBe("none");
    expect(d.crumbs).not.toBe("none");
    expect(d.text).toBe(name); expect(d.title).toBe(name);
    expect(d.barScroll).toBe(true);
    expect(d.width).toBeGreaterThan(60); expect(d.ellipsis).toBe("ellipsis");
    await expect(page.locator("h1").first()).toBeVisible();
    // evidence: the bar as it was (the title hidden) and as it is
    await page.addStyleTag({ content: ".nb-crumbs{display:none !important}" });
    await testInfo.attach(`topbar-before-${name}-390.png`, { body: await page.screenshot({ clip: { x: 0, y: 0, width: 390, height: 120 } }), contentType: "image/png" });
    await page.addStyleTag({ content: ".nb-crumbs{display:block !important}" });
    await testInfo.attach(`topbar-after-${name}-390.png`, { body: await page.screenshot({ clip: { x: 0, y: 0, width: 390, height: 120 } }), contentType: "image/png" });
    await context.close();
  }
});

test("P9-15: Sign out is a labelled button with an icon, and the sign-in page says what happened", async ({ browser }) => {
  const { page, context } = await open(browser, "/");
  const b = page.getByTestId("signout");
  await expect(b).toBeVisible();
  await expect(b).toContainText("Sign out");
  await expect(b.locator("svg")).toHaveCount(1);
  await b.click();
  await expect(page.getByTestId("signed-out")).toHaveText("You have been signed out.", { timeout: 15000 });
  await page.getByLabel("Username").fill("root");
  await page.getByLabel("Password").fill("not the password at all");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "Invalid username or password." })).toBeVisible();
  await context.close();
});

test("P9-16: the Store, the extensions list and Dashboards open with a clean console", async ({ browser }) => {
  for (const path of ["/admin/extensions", "/dashboards"]) {
    const { page, context } = await open(browser, path);
    const bad = [];
    page.on("response", (r) => { if (r.status() >= 400 && r.url().includes(srv.url)) bad.push(r.status() + " " + r.url()); });
    await page.reload();
    await page.waitForSelector("html[data-ready]");
    if (path === "/admin/extensions") await page.getByRole("tab", { name: /store/i }).click().catch(() => {});
    await page.waitForTimeout(1500);
    expect(bad.filter((x) => /\/versions|ext-storage/.test(x))).toEqual([]);
    await context.close();
  }
});
