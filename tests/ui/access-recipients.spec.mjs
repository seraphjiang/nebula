// X25.p51-1 / X25.p51-2: the remedy of a notice is doable where the notice lands.
//   - the person removed from an email channel leaves it with no recipients: the notice is raised, See details opens Access, Notifications
//   - that card says "No recipients", lists nothing, and lets an administrator add a domain or an address; the count grows, the warning goes, the notice resolves
//   - a recipient can be removed again (the warning returns); a wrong domain is refused beside the field before any request
//   - 390/1440, light/dark, axe, no sideways scroll, 40 px targets at 390
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b42[02]\b/, /\b50[234]\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const ARGS = ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"];
let srv, cookie;
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookie, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookie)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  srv = await startServer({ testMode: false, env: { ...ALLOW_LOOPBACK, NEBULA_SERVICEIDENTITY_LEVEL: "open", NEBULA_NOTIFY_THIRD_PARTY: "1" }, args: ARGS, fixtures: ["notify-webhook", "notify-slack", "notify-email"].map((d) => join(import.meta.dirname, "../../extensions", d)) });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((x) => `${x.name}=${x.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  for (const id of ["nebula.notify.webhook", "nebula.notify.slack", "nebula.notify.email"]) {
    const r = await fetch(srv.url + "/v1/extensions", { method: "POST", headers: { Authorization: "Bearer " + tok.json.token, "Content-Type": "application/json", "Idempotency-Key": "i" + id }, body: JSON.stringify({ id, allowUnsigned: true }) });
    if (r.status !== 201) throw new Error("install " + id + " " + r.status + " " + (await r.text()));
    const p = await fetch(srv.url + "/v1/extensions/" + id, { method: "PATCH", headers: { Authorization: "Bearer " + tok.json.token, "Content-Type": "application/json", "Idempotency-Key": "p" + id }, body: JSON.stringify({ policy: "default-on", grantPermissions: ["notify:provide"] }) });
    if (p.status !== 200) throw new Error("enable " + id + " " + p.status + " " + (await p.text()));
  }
});
test.afterAll(async () => { await srv?.stop(); });


let chId;
test.beforeAll(async () => {
  const person = await api("POST", "/v1/auth/users", { username: "rec-person", password: PW + "x", roles: ["viewer"] });
  const ch = await api("POST", "/v1/notify/channels", { name: "Ops mail", type: "nebula.notify.email", host: "example.com", config: { port: "587", from: "nebula@example.com" } });
  if (ch.status !== 200) throw new Error("channel " + ch.status + JSON.stringify(ch.json));
  chId = ch.json.id;
  const r = await api("PATCH", "/v1/notify/channels/" + chId, { recipients: { users: [person.json.id], domains: [], external: [] } });
  if (r.status !== 200) throw new Error("recipients " + r.status);
  const d = await api("DELETE", "/v1/auth/users/" + person.json.id, { password: PW });
  if (d.status >= 300) throw new Error("remove " + d.status + JSON.stringify(d.json));
});
const open = async (browser, path, { width = 1440, scheme = "light" } = {}) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
const notice = (page) => page.locator('[data-testid="notice"][data-kind="notify.channel_no_recipients"]');

test.describe("Access: recipients of an email channel", () => {
  test.describe.configure({ mode: "serial" });

  test("the notice names the Recipients list, leads to it, and adding a recipient clears the warning and resolves the notice", async ({ browser }, testInfo) => {
    const o = await open(browser, "/notices");
    await expect(notice(o.page)).toHaveAttribute("data-resolved", "false");
    await expect(notice(o.page)).toContainText("Recipients");
    await expect(notice(o.page)).not.toContainText("notifications page");
    await notice(o.page).getByTestId("notice-open").click();
    await o.page.getByTestId("tab-notifications").waitFor();
    const box = o.page.getByTestId(`recipients-${chId}`);
    await expect(box.getByTestId("recipients-count")).toHaveText("(0)");
    await expect(box.getByTestId("recipients-none")).toContainText("No recipients");
    await checkA11y(o.page, testInfo);
    // a mistake is refused beside the field, before any request
    let patches = 0;
    await o.page.route(/\/v1\/notify\/channels\//, (r) => { if (r.request().method() === "PATCH") patches++; return r.continue(); });
    await box.getByTestId("recipient-value").fill("not a domain");
    await box.getByTestId("recipient-add").click();
    await expect(box).toContainText("without an @");
    expect(patches).toBe(0);
    await box.getByTestId("recipient-value").fill("Example.com");
    await box.getByTestId("recipient-add").click();
    await expect(box.getByTestId("recipients-count")).toHaveText("(1)");
    await expect(box.getByTestId("recipients-none")).toHaveCount(0);
    await expect(box.getByTestId("recipients-list")).toContainText("Anyone at example.com");
    await expect(o.page.getByTestId("notify-note")).toContainText("example.com can now receive mail");
    await o.page.goto(srv.url + "/notices");
    await o.page.waitForSelector("html[data-ready]");
    await expect(notice(o.page)).toHaveAttribute("data-resolved", "true");
    await o.context.close();
  });

  test("an address is added with an expiry and both can be removed again; the warning returns at zero", async ({ browser }) => {
    const o = await open(browser, "/access/notifications");
    const box = o.page.getByTestId(`recipients-${chId}`);
    await box.getByTestId("recipient-kind").selectOption("address");
    await box.getByTestId("recipient-value").fill("ops@example.com");
    await box.getByTestId("recipient-add").click();
    await expect(box.getByTestId("recipients-count")).toHaveText("(2)");
    await expect(box.getByTestId("recipients-list")).toContainText("ops@example.com, until ");
    // X25.p53-1: the earlier success line goes when a new add is tried (here a refused one), and the refusal keeps a gap to "Allowed for"
    await expect(o.page.getByTestId("notify-note")).toContainText("ops@example.com can now receive mail");
    await box.getByTestId("recipient-value").fill("not an address");
    await box.getByTestId("recipient-add").click();
    await expect(box).toContainText("@");
    await expect(o.page.getByTestId("notify-note")).toHaveCount(0);
    const gap = await box.evaluate((el) => { const inp = el.querySelector('[data-testid="recipient-value"]').closest(".nb-field, div"), sel = el.querySelector('[data-testid="recipient-days"]').closest(".nb-field, div"); return sel.getBoundingClientRect().left - inp.getBoundingClientRect().right; });
    expect(gap).toBeGreaterThanOrEqual(12);
    await box.getByRole("button", { name: "Remove ops@example.com from Ops mail" }).click();
    await expect(box.getByTestId("recipients-count")).toHaveText("(1)");
    await box.getByRole("button", { name: "Remove example.com from Ops mail" }).click();
    await expect(box.getByTestId("recipients-count")).toHaveText("(0)");
    await expect(box.getByTestId("recipients-none")).toBeVisible();
    await o.context.close();
  });

  for (const [width, scheme] of [[390, "light"], [390, "dark"], [1440, "dark"]]) {
    test(`layout at ${width} px, ${scheme}: no sideways scroll, 40 px targets on a phone, axe clean`, async ({ browser }, testInfo) => {
      const o = await open(browser, "/access/notifications", { width, scheme });
      const box = o.page.getByTestId(`recipients-${chId}`);
      await box.getByTestId("recipient-value").waitFor();
      await noSideways(o.page);
      if (width < 600) for (const b of await box.locator("button").all()) expect((await b.boundingBox()).height).toBeGreaterThanOrEqual(39.5);
      await checkA11y(o.page, testInfo);
      await o.context.close();
    });
  }
});
