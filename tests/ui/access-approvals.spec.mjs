// X34.3a: approving alert groups in the Access extension (extensions/access, tab Approvals) on the real binary with sign-in (a session, not a token).
//   - a group that waits is listed with who it runs as, how often and what it is; the deep link from the Alerting page opens its review
//   - the review shows who it runs as, the interval, every query, what is new, and says approval is session only; a dry run is asked first
//   - the confirm path: approving removes the group from the list and it runs (the group state is active)
//   - a conflict (the group changed meanwhile) is explained and nothing is approved; a refusal no click can fix keeps the button off
//   - permission variants: a person who is not an administrator gets no page; Access without the right to read alerts says so
//   - axe, screenshots, no sideways scroll at 1440 and 390 px in light and dark
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b42[02]\b/, /\b50[234]\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const ENV = { ...ALLOW_LOOPBACK, NEBULA_SERVICEIDENTITY_LEVEL: "open" };
const ARGS = ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"];
const ROOT = join(import.meta.dirname, "../..");
let srv, prom, cookie, groups;
const api = async (method, path, body, s = srv, c = cookie) => {
  const r = await fetch(s.url + path, { method, headers: { Cookie: c, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(c)?.[1] ?? "", Origin: new URL(s.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
const boot = async (opts = {}, only) => {
  const s = await startServer({ testMode: false, env: ENV, args: ARGS, ...opts });
  const setup = /"token":"([^"]+)"/.exec(s.stdout())?.[1];
  const res = await fetch(s.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  const c = (await httpLogin(s.url, "admin", "acme")).storageState.cookies.map((x) => `${x.name}=${x.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 }, s, c);
  if (only) await installExtension(s.url, tok.json.token, "nebula.access", only); else await installCoreExtensions(s.url, tok.json.token);
  return { s, c };
};
const seedGroup = async (s, c, name, queries) => {
  const ds = await api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: prom.url } }, s, c);
  const si = await api("POST", "/v1/service-identities", { name: "alert-eval", purpose: "Evaluates the alert rules of the test group", purposeKind: "alert", scopes: ["query"], datasources: [ds.json.id] }, s, c);
  const g = await api("POST", "/v1/alerting/groups", { name, interval: "1m", identity: si.json.id }, s, c);
  if (g.status >= 300) throw new Error("group " + JSON.stringify(g.json));
  for (const [n, q] of queries) { const r = await api("POST", "/v1/alerting/rules", { group: g.json.id, name: n, expr: { kind: "query", datasource: "fake-prom", query: q }, condition: { op: "lt", value: 1, reduce: "last" }, for: "5m", severity: "critical" }, s, c); if (r.status >= 300) throw new Error("rule " + JSON.stringify(r.json)); }
  return g.json;
};

test.beforeAll(async () => {
  prom = await startFakeProm();
  const b = await boot();
  srv = b.s; cookie = b.c;
  groups = {
    first: await seedGroup(srv, cookie, "Checkout health", [["Checkout is down", "up"], ["Payments are slow", "process_cpu_usage"]]),
  };
  // a second group, for the paths that must not touch the first
  const si = (await api("GET", "/v1/service-identities")).json.items[0];
  const g2 = await api("POST", "/v1/alerting/groups", { name: "Inventory health", interval: "5m", identity: si.id });
  await api("POST", "/v1/alerting/rules", { group: g2.json.id, name: "Stock is low", expr: { kind: "query", datasource: "fake-prom", query: "up" }, condition: { op: "lt", value: 1, reduce: "last" } });
  groups.second = g2.json;
  const g3 = await api("POST", "/v1/alerting/groups", { name: "Search health", interval: "5m", identity: si.id });
  groups.third = g3.json;
});
test.afterAll(async () => { await srv?.stop(); await prom?.stop(); });

const open = async (browser, path, { width = 1440, scheme = "light" } = {}) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);

test.describe("Access: approvals of alert groups", () => {
  test.describe.configure({ mode: "serial" });

  test("groups that wait are listed, and the review shows who it runs as, how often and every query", async ({ browser }, testInfo) => {
    const o = await open(browser, "/access/approvals");
    await expect(o.page.getByRole("tab", { name: "Approvals" })).toHaveAttribute("aria-selected", "true");
    await expect(o.page.getByTestId("approval")).toHaveCount(3);
    await expect(o.page.locator(`[data-testid=approval][data-id="${groups.first.id}"]`)).toContainText("New, needs approval");
    await expect(o.page.getByTestId("approvals-jobs")).toContainText("approved on the Jobs page");
    // X25.p12-05: the identity is named, never shown as an si_ id
    await expect(o.page.locator(`[data-testid=approval][data-id="${groups.first.id}"]`)).toContainText("Runs as alert-eval");
    expect(await o.page.getByTestId("approvals").innerText()).not.toMatch(/si_/);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId(`approve-${groups.first.id}`).click();
    const dlg = o.page.getByRole("dialog");
    await expect(dlg.getByTestId("approve-facts")).toContainText("Runs as");
    await expect(dlg.getByTestId("approve-facts")).toContainText("alert-eval");
    expect(await dlg.getByTestId("approve-facts").innerText()).not.toMatch(/si_/);
    await expect(dlg.getByTestId("approve-facts")).toContainText("1m");
    await expect(dlg.getByTestId("approve-rules")).toContainText("Checkout is down");
    await expect(dlg.getByTestId("approve-rules")).toContainText("on fake-prom"); // X25.p13-6: the data source by name, never its ds_ id
    await expect(dlg.getByTestId("approve-rules")).not.toContainText(/ds_[a-z0-9]/);
    await expect(dlg.getByTestId("approve-rules")).toContainText("process_cpu_usage");
    await expect(dlg.getByTestId("approve-rules")).toContainText("New: never approved");
    await expect(dlg.getByTestId("approve-session")).toContainText("Only a person who is signed in can approve");
    await expect(dlg.getByTestId("approve-confirm")).toBeEnabled();
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.keyboard.press("Escape");
    expect((await api("GET", "/v1/alerting/groups/" + groups.first.id)).json.state).toBe("pending_review"); // looking approves nothing
    await o.context.close();
  });

  test("the link from the Alerting page opens the review of that group", async ({ browser }) => {
    const o = await open(browser, `/access/approvals?group=${groups.second.id}`);
    await expect(o.page.getByRole("dialog")).toContainText('Approve "Inventory health"?');
    await expect(o.page.getByTestId("approve-rules")).toContainText("Stock is low");
    await o.context.close();
  });

  test("a conflict is explained and approves nothing; a refusal no click can fix keeps the button off", async ({ browser }) => {
    const o = await open(browser, "/access/approvals");
    await o.page.route(new RegExp(`/v1/alerting/groups/${groups.third.id}/approve$`), (r) => r.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ code: "version_conflict", message: "changed" }) }));
    await o.page.getByTestId(`approve-${groups.third.id}`).click();
    await o.page.getByTestId("approve-confirm").click();
    await expect(o.page.getByTestId("approve-error")).toContainText("changed this group after you opened it");
    await o.page.getByRole("button", { name: "Not now" }).click();
    await expect(o.page.getByRole("dialog")).toHaveCount(0);
    await o.page.route(new RegExp(`/v1/alerting/groups/${groups.third.id}/approve\\?dryRun=true$`), (r) => r.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ code: "step_up_required", message: "confirm" }) }));
    await o.page.getByTestId(`approve-${groups.third.id}`).click();
    await expect(o.page.getByTestId("approve-blocked")).toContainText("confirm your identity again");
    await expect(o.page.getByTestId("approve-confirm")).toBeDisabled();
    expect((await api("GET", "/v1/alerting/groups/" + groups.third.id)).json.state).toBe("pending_review");
    await o.context.close();
  });

  test("the confirm path: approving sends the hash that was shown, and the group runs", async ({ browser }) => {
    const hash = (await api("GET", "/v1/alerting/groups/" + groups.first.id)).json.hash; // the hash covers the rules, which were added after the group
    const o = await open(browser, `/access/approvals?group=${groups.first.id}`);
    let sent;
    await o.page.route(new RegExp(`/v1/alerting/groups/${groups.first.id}/approve$`), async (r) => { sent = r.request().postDataJSON(); await r.continue(); });
    await expect(o.page.getByRole("dialog")).toContainText('Approve "Checkout health"?');
    await o.page.getByTestId("approve-confirm").click();
    await expect(o.page.getByTestId("approve-done")).toContainText("is approved");
    await expect(o.page.getByTestId("approve-done")).toBeFocused(); // X25.p17-11: focus lands on the answer
    await expect(o.page.getByRole("dialog")).toHaveCount(0);
    expect(sent).toEqual({ hash });
    await expect(o.page.locator(`[data-testid=approval][data-id="${groups.first.id}"]`)).toHaveCount(0);
    expect((await api("GET", "/v1/alerting/groups/" + groups.first.id)).json.state).toBe("active");
    await o.context.close();
  });

  test("a group changed after its approval comes back, with what changed", async ({ browser }) => {
    expect((await api("PATCH", "/v1/alerting/groups/" + groups.first.id, { interval: "5m" })).status).toBe(200);
    const o = await open(browser, "/access/approvals");
    const row = o.page.locator(`[data-testid=approval][data-id="${groups.first.id}"]`);
    await expect(row).toContainText("Changed, needs approval");
    // the server decides whether the approved version still runs (job scheduled): the sentence follows its answer, and says "keeps being checked" only then
    const sched = (await api("GET", "/v1/alerting/groups/" + groups.first.id)).json.schedule?.state;
    if (sched === "scheduled") await expect(row).toContainText("the approved version keeps being checked");
    else { await expect(row).toContainText("needs to be approved again"); await expect(row).not.toContainText("keeps being checked"); }
    await o.page.getByTestId(`approve-${groups.first.id}`).click();
    await expect(o.page.getByTestId("approve-facts")).toContainText("approved before: 1m");
    await expect(o.page.getByRole("dialog")).not.toContainText("none of these rules is checked"); // X25.p17-6: only a first approval says it
    await o.context.close();
  });

  const SHOTS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
  for (const [width, scheme] of SHOTS) {
    test(`approvals at ${width} px in ${scheme}: axe and no sideways scroll, list and review`, async ({ browser }, testInfo) => {
      const o = await open(browser, "/access/approvals", { width, scheme });
      await expect(o.page.getByTestId("approvals")).toBeVisible();
      await noSideways(o.page);
      await checkA11y(o.page, testInfo);
      await o.page.getByTestId(`approve-${groups.second.id}`).click();
      await expect(o.page.getByTestId("approve-rules")).toBeVisible();
      await o.page.waitForTimeout(400);
      await noSideways(o.page);
      await checkA11y(o.page, testInfo);
      await testInfo.attach(`approvals-${width}-${scheme}.png`, { body: await o.page.screenshot(), contentType: "image/png" });
      await o.context.close();
    });
  }

  test("a person who is not an administrator gets no page, and Access without the right to read alerts says so", async ({ browser }) => {
    await api("POST", "/v1/auth/users", { username: "vera", password: PW, roles: ["viewer"] });
    process.env.NEBULA_UI_USER_VIEWER = "vera"; process.env.NEBULA_UI_PASSWORD_VIEWER = PW;
    const v = await openOn(browser, srv.url, "viewer", "acme", "/");
    await v.page.goto(srv.url + "/access/approvals");
    await v.page.waitForSelector("html[data-ready]");
    await expect(v.page.getByTestId("access-denied")).toBeVisible();
    await expect(v.page.getByTestId("approvals")).toHaveCount(0);
    await v.context.close();
    // the same extension asking for less (a grant is all or nothing): the list says why it cannot be shown
    await Promise.resolve();
    const d = join(mkdtempSync(join(tmpdir(), "access-var-")), "access");
    cpSync(join(ROOT, "extensions/access"), d, { recursive: true });
    const m = JSON.parse(readFileSync(join(d, "nebula.json"), "utf8")); m.permissions = ["access:admin", "help:viewer"];
    writeFileSync(join(d, "nebula.json"), JSON.stringify(m));
    const b = await boot({ fixtures: [d] }, m.permissions);
    try {
      const o = await openOn(browser, b.s.url, "admin", "acme", "/");
      await o.page.goto(b.s.url + "/access/approvals");
      await o.page.waitForSelector("html[data-ready]");
      await expect(o.page.getByTestId("approvals-error")).toContainText("not given the right to read alerts");
      await o.context.close();
    } finally { await b.s.stop(); }
  });
});
