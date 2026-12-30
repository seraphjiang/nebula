// X34.3a: the Alerting extension (extensions/alerting, nebula.alerting) on the real binary. Groups, rules and silences are real; the alert states and the
// history (which the evaluator writes) are mocked at the HTTP edge, and so is a group that is already running (to test pause and resume).
//   - the alerts tab: firing alerts, acknowledge (does not mute), muted marker, masked labels, history
//   - the rules tab: a group that waits for approval says so in plain words, the approval is a link to Access (administrators only, with the reason); a rule is checked (dry run, nothing stored) before it can be created, and a changed form must be checked again
//   - opening the editor from a query link; pause with a reason; resume
//   - silences: the reach is shown before it is saved; end now
//   - permission variants: read only, silence only, nothing; no create, acknowledge or mute control without the right
//   - axe, screenshots, no sideways scroll at 1440 and 390 px in light and dark
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { buildExt } from "../../scripts/build.mjs";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { startFakeOpenSearch, makeDocs } from "../harness/fakedata.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b422\b/, /\b500\b/, /Failed to load resource/] } });

const FULL = ["alerts:read", "alerts:write", "alerts:silence", "datasource:opensearch", "datasource:clickhouse", "datasource:prometheus", "kv", "help:viewer"];
let srv, prom, os, token, seed;
const call = async (url, tok, method, path, body) => {
  const r = await fetch(url + path, { method, headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
  return t ? JSON.parse(t) : null;
};
const ROOT = join(import.meta.dirname, "../..");
/** The same extension asking for fewer permissions (a grant is all or nothing, so a variant is a manifest that asks for less). */
const variant = async (perms) => {
  await buildExt("extensions/alerting", ROOT);
  const d = join(mkdtempSync(join(tmpdir(), "alerting-var-")), "alerting");
  cpSync(join(ROOT, "extensions/alerting"), d, { recursive: true });
  const m = JSON.parse(readFileSync(join(d, "nebula.json"), "utf8")); m.permissions = perms;
  writeFileSync(join(d, "nebula.json"), JSON.stringify(m));
  return d;
};
const api = (m, p, b) => call(srv.url, token, m, p, b);

test.beforeAll(async () => {
  prom = await startFakeProm();
  // the logs: the usual lines and one deploy record 22 minutes ago, for the "changes around this time" strip (X25.dr-2)
  const docs = makeDocs();
  docs.push({ "@timestamp": new Date(Date.now() - 22 * 60000).toISOString().replace("T", " ").replace("Z", ""), service: "checkout", severity_text: "INFO", severity_number: 9, body: "deployed checkout v2.14.0: gateway client timeout lowered", trace_id: null, span_id: "0000000000000001", host: "checkout-1", attributes: {} });
  os = await startFakeOpenSearch({ docs });
  srv = await startServer({ env: { ...ALLOW_LOOPBACK, NEBULA_SERVICEIDENTITY_LEVEL: "open" }, extensions: ["alerting"] });
  token = (await httpLogin(srv.url, "admin", "acme")).token;
  await installCoreExtensions(srv.url, token);
  await installExtension(srv.url, token, "nebula.alerting", FULL);
  const ds = await api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: prom.url } });
  await api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: os.url } });
  const si = await api("POST", "/v1/service-identities", { name: "alert-eval", purpose: "Evaluates the alert rules of the test group", purposeKind: "alert", scopes: ["query"], datasources: [ds.id] });
  const group = await api("POST", "/v1/alerting/groups", { name: "Checkout health", interval: "1m", identity: si.id });
  const rule = await api("POST", "/v1/alerting/rules", { group: group.id, name: "Checkout is down", expr: { kind: "query", datasource: "fake-prom", query: "up" }, condition: { op: "lt", value: 1, reduce: "last" }, for: "5m", severity: "critical" });
  seed = { group, rule };
});
test.afterAll(async () => { await srv?.stop(); await prom?.stop(); await os?.stop(); });

const open = async (browser, path = "/alerting", { width = 1440, scheme = "light", who = "admin", url = srv?.url } = {}) => {
  const o = await openOn(browser, url, who, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  return o;
};
const go = async (o, path, url = srv.url) => { await o.page.goto(url + path); await o.page.waitForSelector("html[data-ready]"); await o.page.getByTestId("alerting").waitFor(); };
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
const shot = async (page, testInfo, name) => {
  const body = await page.screenshot();
  await testInfo.attach(name, { body, contentType: "image/png" });
  if (process.env.ALERTING_SHOTS) writeFileSync(join(process.env.ALERTING_SHOTS, name), body);
};
const tab = (page, name) => page.getByRole("tab", { name: new RegExp("^" + name) }).click();
/** The states the evaluator would have written, served at the HTTP edge. */
const mockStates = async (page, { masked = false } = {}) => {
  const seen = { acks: [] };
  await page.route(/\/v1\/alerting\/instances\?/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [{ rule: "ar_x", fingerprint: "00000000000000a1", state: "firing", since: new Date(Date.now() - 20 * 60000).toISOString() }], truncated: false }) })); // R102-01: Home and the badge ask once
  await page.route(/\/v1\/alerting\/rules\/[^/]+\/instances$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [
    { fingerprint: "00000000000000a1", state: "firing", since: new Date(Date.now() - 20 * 60000).toISOString(), labels: masked ? {} : { service: "checkout" }, masked },
    { fingerprint: "00000000000000a2", state: "pending", since: new Date(Date.now() - 2 * 60000).toISOString(), labels: { service: "payment" } },
    { fingerprint: "00000000000000a3", state: "resolved", since: new Date(Date.now() - 3600000).toISOString(), labels: { service: "auth" } }] }) }));
  await page.route(/\/v1\/alerting\/rules\/[^/]+\/instances\/[0-9a-f]+\/ack$/, (r) => { if (!r.request().url().includes("/instances/0000000000000000/")) seen.acks.push(r.request().postDataJSON()); return r.fulfill({ status: 204 }); }); // the probe of what the extension may do asks about a fingerprint of zeros
  await page.route(/\/v1\/alerting\/rules\/[^/]+\/history/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [
    { id: "e2", rule: seed.rule.id, fingerprint: "a1", from: "pending", to: "firing", at: new Date(Date.now() - 20 * 60000).toISOString(), masked, sample: masked ? undefined : { value: 0 } },
    { id: "e1", rule: seed.rule.id, fingerprint: "a1", from: "normal", to: "pending", at: new Date(Date.now() - 25 * 60000).toISOString(), masked }] }) }));
  return seen;
};

test.describe("Alerting", () => {
  test.describe.configure({ mode: "serial" });

  test("the extension is not installed by default and its permissions are the alert ones", async () => {
    const t = (await httpLogin(srv.url, "admin", "acme")).token;
    const exts = await call(srv.url, t, "GET", "/v1/extensions");
    const x = (exts.items ?? exts).find((e) => e.id === "nebula.alerting");
    expect(x).toBeTruthy();
    expect(x.core ?? false).toBe(false);
    expect([...(x.requestedPermissions ?? x.permissions ?? [])].sort()).toEqual(["alerts:read", "alerts:silence", "alerts:write", "datasource:clickhouse", "datasource:opensearch", "datasource:prometheus", "help:viewer", "kv"]);
  });

  test("X25.p18-4: a viewer who sees an alert but no group is not told there is no group, and is not sent to Rules", async ({ browser }, testInfo) => {
    const o = await open(browser, "/alerting", { who: "editor" });
    const json = (body) => (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
    await o.page.route(/\/v1\/alerting\/groups$/, json({ items: [] }));
    await o.page.route(/\/v1\/alerting\/rules(\?.*)?$/, json({ items: [{ id: "ar_seen", group: "ag_not_shared", name: "Checkout down", expr: { kind: "query", datasource: "d", query: "up" }, condition: { op: "lt", value: 1, reduce: "last" }, for: "5m", severity: "critical", state: "active" }] }));
    await o.page.route(/\/v1\/alerting\/rules\/ar_seen\/instances$/, json({ items: [{ rule: "ar_seen", fingerprint: "00000000000000b1", state: "firing", since: new Date(Date.now() - 20 * 60000).toISOString() }] }));
    await go(o, "/alerting");
    const cov = o.page.getByTestId("coverage");
    await expect(cov).toContainText("You can see these alerts, but not the rule groups behind them");
    await expect(cov).toContainText("not shared with you");
    await expect(cov).not.toContainText("No rule group exists");
    await expect(o.page.getByTestId("coverage-rules")).toHaveCount(0);
    await expect(o.page.getByTestId("al-row")).toHaveCount(1);
    await testInfo.attach("p18-4-viewer.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await o.context.close();
  });

  test("X25.p12-01: the Alerts tab does not say nothing is firing while a group waits for approval or none exists", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "waiting");
    await expect(o.page.getByTestId("coverage-text")).toContainText("waits for its first approval");
    await expect(o.page.getByTestId("alerts-summary")).toContainText("Nothing is being checked yet");
    await expect(o.page.getByTestId("alerts-summary")).not.toContainText("Nothing is firing");
    await expect(o.page.getByTestId("alerts-empty")).toContainText("Nothing is being checked");
    await expect(o.page.getByTestId("alerts-empty")).not.toContainText("quiet");
    await o.page.waitForTimeout(300);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("coverage-approve").click();
    await expect.poll(() => o.page.url()).toContain(`/access/approvals?group=${seed.group.id}`);
    await o.context.close();
    // an editor is told who can approve and gets no link
    const e = await open(browser, "/alerting", { who: "editor" });
    await e.page.route(/\/v1\/alerting\/groups$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [seed.group] }) }));
    await go(e, "/alerting");
    await expect(e.page.getByTestId("coverage-text")).toContainText("Only an administrator can approve");
    await expect(e.page.getByTestId("coverage-approve")).toHaveCount(0);
    await e.context.close();
    // no group at all
    const n = await open(browser);
    await n.page.route(/\/v1\/alerting\/(groups|rules)$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }));
    await go(n, "/alerting");
    await expect(n.page.getByTestId("coverage")).toHaveAttribute("data-kind", "none");
    // X25.p16-5: one sentence and the three first steps; no filter and no second "nothing is checked" line on an empty first screen
    await expect(n.page.getByTestId("coverage")).toContainText("there is no rule group");
    await expect(n.page.getByTestId("coverage-text").locator("li")).toHaveCount(3);
    // X25.p17-7: the steps are inside the card, each with its own button, and the first step is the first button
    await expect(n.page.getByTestId("coverage").getByTestId("coverage-text")).toBeVisible();
    await expect(n.page.getByTestId("coverage").getByRole("button").first()).toHaveText("Make an identity in Access");
    await expect(n.page.getByTestId("coverage").getByRole("button")).toHaveCount(3);
    await shot(n.page, testInfo, "alerting-first-run-1440.png");
    await expect(n.page.getByTestId("alerts-filter")).toHaveCount(0);
    await expect(n.page.getByTestId("alerts-summary")).toHaveCount(0);
    await expect(n.page.getByText(/nothing is (being )?checked/i)).toHaveCount(1);
    await n.page.getByTestId("coverage-rules").click();
    await expect(n.page.getByTestId("tab-rules")).toBeVisible();
    await n.context.close();
  });

  test("alerts: firing first, acknowledge mutes nothing, labels may be hidden, history is plain", async ({ browser }, testInfo) => {
    const o = await open(browser);
    const seen = await mockStates(o.page);
    await go(o, "/alerting");
    await expect(o.page.getByTestId("nav-alerting")).toBeVisible();
    await expect(o.page.getByTestId("alerts-summary")).toContainText("1 alert is firing");
    // by default only what needs attention: firing and waiting, not the resolved one
    await expect(o.page.getByTestId("al-row")).toHaveCount(2);
    await expect(o.page.locator('[data-testid=al-row][data-state=firing]')).toContainText("Checkout is down");
    await expect(o.page.locator('[data-testid=al-row][data-state=pending]')).toContainText("not yet for the whole waiting time");
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("alerts-filter").selectOption("all");
    await expect(o.page.getByTestId("al-row")).toHaveCount(3);
    await o.page.getByTestId("alerts-filter").selectOption("attention");
    await o.page.getByTestId("ack-00000000000000a1").click();
    await expect(o.page.getByRole("dialog")).toContainText("does not mute anything");
    await o.page.getByTestId("ack-note").fill("Looking at the checkout pods");
    await o.page.getByTestId("ack-confirm").click();
    await expect.poll(() => seen.acks.length).toBe(1);
    expect(seen.acks[0]).toEqual({ note: "Looking at the checkout pods" });
    await o.page.getByTestId(`history-${seed.rule.id}`).first().click();
    await expect(o.page.getByTestId("history-row")).toHaveCount(2);
    await expect(o.page.getByTestId("history")).toContainText("Firing");
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("history-close").click();
    await o.context.close();
  });

  for (const [scheme, width] of [["light", 1440], ["dark", 1440], ["dark", 390]]) {
    test(`X25.dr-2/dr-4: a firing alert names its service with links, shows what changed just before, and says when it began (${scheme} ${width})`, async ({ browser }, testInfo) => {
      const o = await open(browser, "/alerting", { scheme, width });
      await mockStates(o.page);
      // the rule's own query over the hours before: fine until 25 minutes ago, then the condition (below 1) holds to the end
      const onset = Math.floor((Date.now() - 25 * 60000) / 60000) * 60000;
      await o.page.route(/\/v1\/query$/, (r) => { const b = r.request().postDataJSON(); if (b.language !== "promql") return r.fallback(); const t = Array.from({ length: 41 }, (_, i) => onset - 15 * 60000 + i * 60000); return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ frames: [{ fields: [{ name: "time", type: "time" }, { name: "value", type: "number" }], values: [t, t.map((x) => (x < onset ? 1 : 0))] }] }) }); });
      await go(o, "/alerting");
      await expect(o.page.getByTestId("al-row").first()).toBeVisible();
      const row = o.page.locator('[data-testid=al-row][data-state=firing]');
      await expect(row.getByTestId("al-service")).toContainText("Service checkout");
      await expect(row.getByTestId("al-traces")).toHaveAttribute("href", /^\/traces\?service=checkout/);
      await expect(row.getByTestId("al-metrics")).toHaveAttribute("href", /^\/metrics\?/);
      await expect(row.getByTestId("al-logs")).toHaveAttribute("href", /^\/explorer\?q=service%3Acheckout/);
      // when: the firing time first (never only "just now"), then how long ago, then when the condition began (the rule waits 5 minutes before it fires)
      await expect(row.getByTestId("since")).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d UTC$/);
      await expect(row.getByTestId("since-ago")).toHaveText(/^2[01] min ago$/); // the minute can tick over while a loaded run waits
      await expect(row.getByTestId("began")).toContainText("Condition true from about");
      await expect(row.getByTestId("began")).toContainText("from the rule's own query");
      await expect(row.getByTestId("began")).toContainText(new Date(onset).toISOString().slice(0, 16).replace("T", " ").replace(/^\d{4}-\d\d-\d\d /, "").replace(/^/, ""));
      // what changed: the deploy line found in the logs, with how long before the alert it was
      const strip = o.page.getByTestId("changes");
      await expect(strip).toBeVisible();
      await expect(strip.getByTestId("change")).toHaveCount(1);
      await expect(strip.getByTestId("change")).toContainText("deployed checkout v2.14.0");
      await expect(strip.getByTestId("change")).toContainText(/[23] min before/); // same: both are read against the clock
      expect(os.requests.filter((r) => r.path === "/_plugins/_ppl").some((r) => /like\(body, '%deploy%'\)/.test(String(r.body.query)) && /where service = 'checkout'/.test(String(r.body.query)))).toBe(true);
      await noSideways(o.page);
      await checkA11y(o.page, testInfo);
      await o.context.close();
    });
  }

  test("X25.p13-2: Home says how many alerts are firing and the Alerting nav entry carries the number; a person who may not read alerts sees neither", async ({ browser }, testInfo) => {
    const o = await open(browser, "/");
    await mockStates(o.page);
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId("home-firing")).toHaveText("1 alert is firing; 1 group waits for approval");
    await expect(o.page.getByTestId("home-firing")).toHaveAttribute("href", /\/access\/approvals$/);
    await expect(o.page.getByTestId("nav-alerting-firing")).toHaveText("1");
    await expect(o.page.getByTestId("nav-alerting")).toHaveAttribute("aria-label", /^Alerting 1, 1 alert is firing/);
    await checkA11y(o.page, testInfo);
    // X25.p14-1: nothing firing and the group waits for approval: no all-clear, a warning with the way to the approval
    await o.page.route(/\/v1\/alerting\/instances\?/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [], truncated: false }) }));
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId("home-firing")).toHaveText("Not checked: Checkout health waits for its first approval. Approve it in Access.");
    await expect(o.page.getByTestId("home-firing")).not.toContainText("No alerts are firing");
    await expect(o.page.getByTestId("nav-alerting-firing")).toHaveText("!");
    await expect(o.page.getByTestId("nav-alerting-firing")).toHaveAttribute("title", /waits for its first approval/);
    await checkA11y(o.page, testInfo);
    // X25.p17-8: before any group exists there is no "!" on the entry, and Getting started has an alerting step
    await o.page.route(/\/v1\/alerting\/groups(\?.*)?$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }));
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await o.page.waitForTimeout(800);
    await expect(o.page.getByTestId("nav-alerting-firing")).toHaveCount(0);
    await expect(o.page.getByText("Set up alerts").first()).toBeVisible();
    await o.page.unroute(/\/v1\/alerting\/groups(\?.*)?$/);
    await o.page.route(/\/v1\/alerting\/groups(\?.*)?$/, (r) => r.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ code: "forbidden", message: "no" }) }));
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await o.page.waitForTimeout(800);
    await expect(o.page.getByTestId("home-firing")).toHaveCount(0);
    await expect(o.page.getByTestId("nav-alerting-firing")).toHaveCount(0);
    await o.context.close();
  });

  test("X25.dr-3: at 1024 x 640 the nav is reachable from the Alerts page; an open History blocks the page behind it, shows Close in view, and Escape or a click outside gives the page back", async ({ browser }) => {
    const o = await open(browser, "/alerting", { width: 1024 });
    await o.page.setViewportSize({ width: 1024, height: 640 });
    await mockStates(o.page);
    await go(o, "/alerting");
    await expect(o.page.getByTestId("al-row").first()).toBeVisible();
    // the nav entries are on screen and receive the click (nothing covers them)
    for (const name of ["nav-home", "nav-alerting", "nav-help"]) {
      const box = await o.page.getByTestId(name).boundingBox();
      expect(box.y + box.height, `${name} is inside the 640 px viewport`).toBeLessThanOrEqual(640);
      const hit = await o.page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest("[data-testid]")?.getAttribute("data-testid"), [box.x + box.width / 2, box.y + box.height / 2]);
      expect(hit, `${name} is not covered`).toBe(name);
    }
    // History is a dialog: the page behind it is not clickable, which is why a click on the nav timed out in the drill. Close must be in view, and Escape and the outside click must work.
    await o.page.getByTestId("history-" + seed.rule.id).first().click();
    await expect(o.page.getByTestId("history")).toBeVisible();
    const close = await o.page.getByTestId("history-close").boundingBox();
    expect(close.y + close.height).toBeLessThanOrEqual(640);
    await o.page.keyboard.press("Escape");
    await expect(o.page.getByRole("dialog")).toHaveCount(0);
    await o.page.getByTestId("history-" + seed.rule.id).first().click();
    await expect(o.page.getByRole("dialog")).toBeVisible();
    await o.page.mouse.click(5, 320); // outside the dialog
    await expect(o.page.getByRole("dialog")).toHaveCount(0);
    await o.page.getByTestId("nav-home").click({ timeout: 4000 });
    await o.page.waitForURL((u) => u.pathname === "/");
    await o.context.close();
  });

  test("alerts: a person who may not query the data source sees that the labels are hidden", async ({ browser }) => {
    const o = await open(browser);
    await mockStates(o.page, { masked: true });
    await go(o, "/alerting");
    await expect(o.page.locator('[data-testid=al-row][data-state=firing]')).toContainText("Hidden: you may not query this data source");
    await o.page.getByTestId(`history-${seed.rule.id}`).first().click();
    await expect(o.page.getByTestId("history")).toContainText("Value hidden");
    await o.context.close();
  });

  test("rules: a group that waits for approval says so and sends an administrator to Access; an editor gets no link", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await go(o, "/alerting/rules");
    const g = o.page.getByTestId("group");
    await expect(g).toHaveAttribute("data-state", "pending_review");
    await expect(o.page.getByTestId("group-text")).toContainText("waits for its first approval");
    await expect(g).toContainText("Every 1m, runs as alert-eval"); // X25.p12-05: a name, not an si_ id
    expect(await g.innerText()).not.toMatch(/si_/);
    await expect(o.page.getByTestId("rule-row")).toContainText("Checkout is down");
    await expect(o.page.getByTestId("rule-row")).toContainText("Alert when the last value is below 1, held for 5m before it fires");
    await expect(o.page.getByTestId("rule-row")).toContainText("Critical".toLowerCase());
    // approving is not done here: an administrator is sent to Access, with the group in the address, and told why
    await expect(o.page.getByTestId("approve-why")).toContainText("Approving is decided in Access");
    await expect(o.page.getByTestId(`approve-${seed.group.id}`)).toContainText("Review and approve in Access");
    await o.page.waitForTimeout(300);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId(`approve-${seed.group.id}`).click();
    await expect.poll(() => o.page.url()).toContain(`/access/approvals?group=${seed.group.id}`);
    await o.context.close();
    // a person who is not an administrator is told who has to approve and gets no button
    const e = await open(browser, "/alerting/rules", { who: "editor" });
    // (the server shows an editor only the groups they may read, so the group is served to this page to look at the wording)
    await e.page.route(/\/v1\/alerting\/groups$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [seed.group] }) }));
    await go(e, "/alerting/rules");
    await expect(e.page.getByTestId(`approve-${seed.group.id}`)).toHaveCount(0);
    await expect(e.page.getByTestId("group-text")).toContainText("An administrator has to approve");
    await expect(e.page.getByTestId("approve-why")).toHaveCount(0);
    await e.context.close();
  });

  test("X25.p12-02: a group is made in the page, and New rule says why it is off when there is none", async ({ browser }, testInfo) => {
    const n = await open(browser);
    await n.page.route(/\/v1\/alerting\/(groups|rules)$/, (r) => r.request().method() === "GET" ? r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }) : r.continue());
    await go(n, "/alerting/rules");
    await expect(n.page.getByTestId("rule-new")).toBeDisabled();
    await expect(n.page.getByTestId("rule-off")).toContainText("Create a group first");
    await expect(n.page.getByTestId("rules-empty")).toContainText("Create the first one with New group");
    await n.context.close();
    const o = await open(browser);
    await go(o, "/alerting/rules");
    await o.page.getByTestId("group-new").click();
    await o.page.getByTestId("group-create").click();
    await expect(o.page.getByRole("dialog")).toContainText("3 to 80 characters");
    await o.page.getByTestId("group-name").fill("Search health");
    await o.page.getByTestId("group-interval").selectOption("5m");
    await expect(o.page.getByTestId("group-identity")).toContainText("alert-eval"); // the name, not an id
    await o.page.getByTestId("group-identity").selectOption({ label: "alert-eval" });
    await o.page.waitForTimeout(300);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("group-create").click();
    await expect(o.page.getByTestId("rule-done")).toContainText("waits for an administrator to approve");
    await expect(o.page.getByTestId("group")).toHaveCount(2);
    const made = (await api("GET", "/v1/alerting/groups")).items.find((g) => g.name === "Search health");
    expect(made.state).toBe("pending_review"); expect(made.interval).toBe("5m");
    await o.context.close();
    // no identity made for alerts: the dialog says what to do and keeps Create off
    const e = await open(browser);
    await e.page.route(/\/v1\/service-identities$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [{ id: "si_x", name: "report-bot", purposeKind: "report", state: "active" }] }) }));
    await go(e, "/alerting/rules");
    await e.page.getByTestId("group-new").click();
    await expect(e.page.getByTestId("group-no-identity")).toContainText('purpose "alert"');
    await expect(e.page.getByTestId("group-create")).toBeDisabled();
    await e.context.close();
  });

  test("rules: a rule is checked first, nothing is stored by the check, and a change needs a new check", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await go(o, "/alerting/rules");
    await o.page.getByTestId("rule-new").click();
    await expect(o.page.getByTestId("rule-create")).toBeDisabled(); // not before a check
    await expect(o.page.getByTestId("rule-routing-note")).toContainText("Who gets told is decided by the routing");
    await expect(o.page.getByTestId("rule-go-notifications")).toBeVisible();
    await o.page.getByTestId("rule-check").click();
    await expect(o.page.getByRole("dialog")).toContainText("3 to 80 characters");
    await o.page.getByTestId("rule-name").fill("Latency is high");
    await o.page.getByTestId("rule-datasource").selectOption("fake-prom");
    await o.page.getByTestId("rule-query").fill("process_cpu_usage");
    await o.page.getByTestId("rule-check").click();
    await expect(o.page.getByRole("dialog")).toContainText("has to be a number");
    await o.page.getByTestId("rule-value").fill("0.8");
    await o.page.getByTestId("rule-op").selectOption("gt");
    await o.page.getByTestId("rule-check").click();
    await expect(o.page.getByTestId("rule-checked")).toContainText("wait for that group to be approved");
    await expect(o.page.getByTestId("rule-checked")).toContainText("Nothing was saved and no query was run");
    expect((await api("GET", "/v1/alerting/rules")).items.length).toBe(1); // the check stored nothing
    await expect(o.page.getByTestId("rule-create")).toBeEnabled();
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("rule-value").fill("0.9"); // another rule is not the one that was checked
    await expect(o.page.getByTestId("rule-checked")).toHaveCount(0);
    await expect(o.page.getByTestId("rule-create")).toBeDisabled();
    await o.page.getByTestId("rule-check").click();
    await o.page.getByTestId("rule-create").click();
    await expect(o.page.getByTestId("rule-done")).toContainText("runs once its group is approved");
    await expect(o.page.getByTestId("rule-row")).toHaveCount(2);
    await expect(o.page.getByText("Waits for approval").first()).toBeVisible();
    const made = (await api("GET", "/v1/alerting/rules")).items.find((r) => r.name === "Latency is high");
    expect(made.condition).toMatchObject({ op: "gt", value: 0.9 });
    expect(made.expr.query).toBe("process_cpu_usage");
    expect(JSON.stringify(made)).not.toMatch(/recipient|channel|webhook/i); // a rule never names who is told
    await o.context.close();
  });

  test("rules: the editor opens from a query link, filled in but not sent", async ({ browser }) => {
    const o = await open(browser);
    await go(o, "/alerting/new?datasource=fake-prom&query=sample_up&name=Sample%20is%20up&group=ag_attacker");
    await expect(o.page.getByTestId("rule-form")).toBeVisible();
    await expect(o.page.getByTestId("rule-query")).toHaveValue("sample_up");
    await expect(o.page.getByTestId("rule-name")).toHaveValue("Sample is up");
    await expect(o.page.getByTestId("rule-datasource")).toHaveValue("fake-prom");
    await expect(o.page.getByTestId("rule-group")).toHaveValue(seed.group.id); // a link does not choose the group
    await expect(o.page.getByTestId("rule-create")).toBeDisabled();
    await o.context.close();
  });

  test("X25.p14-2, p14-5, p14-7: a changed group says the approved version keeps being checked, a paused job says the checks are paused with Resume, a group says when it was last checked", async ({ browser }, testInfo) => {
    const o = await open(browser);
    const grp = (extra) => ({ ...seed.group, state: "active", approvedHash: "old-hash", hash: "new-hash", schedule: { state: "scheduled", jobId: "job_x" }, ...extra });
    let groups = [grp({})];
    await o.page.route(/\/v1\/alerting\/groups$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: groups }) }));
    await o.page.route(/\/v1\/jobs\/job_x$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ id: "job_x", lastRun: { id: "r1", jobId: "job_x", state: "succeeded", finishedAt: "2026-12-29T09:41:00Z" } }) }));
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "partial");
    await expect(o.page.getByTestId("coverage-text")).toContainText("the approved version keeps being checked");
    await expect(o.page.getByTestId("coverage-text")).not.toContainText("nothing can fire");
    await go(o, "/alerting/rules");
    await expect(o.page.getByTestId("last-checked")).toContainText("Last checked 2026-12-29 09:41");
    // R101-03: a job whose last run was denied shows no "Last checked", and a new job id drops the old time at once
    await o.page.route(/\/v1\/jobs\/job_y$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ id: "job_y", lastRun: { id: "r2", jobId: "job_y", state: "denied", finishedAt: "2026-12-29T09:50:00Z" } }) }));
    groups = [grp({ schedule: { state: "scheduled", jobId: "job_y" } })];
    await go(o, "/alerting/rules");
    await expect(o.page.getByTestId("group")).toBeVisible();
    await expect(o.page.getByTestId("last-checked")).toHaveCount(0);
    await o.page.route(/\/v1\/jobs\/job_x$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ id: "job_x" }) }));
    groups = [grp({ approvedHash: "new-hash", hash: "new-hash", schedule: { state: "paused", jobId: "job_x", reasonGiven: "Maintenance <b>window</b>" } })];
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "jobpaused");
    await expect(o.page.getByTestId("coverage-text")).toContainText("Resume it on the Jobs page");
    await expect(o.page.getByTestId("coverage-text")).toContainText("Reason given: Maintenance <b>window</b>"); // R119-03: shown as plain text
    await expect(o.page.getByTestId("coverage-text")).not.toContainText("approve it again");
    await expect(o.page.getByTestId("coverage-resume")).toBeVisible();
    await expect(o.page.getByTestId("alerts-summary")).toContainText("Nothing is being checked yet.");
    await checkA11y(o.page, testInfo);
    // X25.p17-3: a change that waits while the job is paused is a paused job, not "a group waits for approval"
    await go(o, "/alerting");
    groups = [grp({ approvedHash: "old-hash", hash: "new-hash", schedule: { state: "paused", jobId: "job_x" } })];
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "jobpaused");
    await expect(o.page.getByTestId("coverage")).not.toContainText("waits for approval");
    // X25.p17-2: a person who cannot read the job is not sent to Jobs
    await o.page.route(/\/v1\/jobs\/job_h$/, (r) => r.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ code: "not_found", message: "not found" }) }));
    groups = [grp({ approvedHash: "new-hash", hash: "new-hash", schedule: { state: "paused", jobId: "job_h" } })];
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "jobpaused");
    await expect(o.page.getByTestId("coverage-text")).not.toContainText("Jobs page");
    await expect(o.page.getByTestId("coverage-resume")).toHaveCount(0);
    // R118-01: a job the person cannot see is not "nothing is checked" and sends nobody to Jobs
    groups = [grp({ approvedHash: "new-hash", hash: "new-hash", schedule: { state: "unknown", jobId: "job_x", reason: "You cannot read the job that checks this group, so it is not known here whether it runs." } })];
    await go(o, "/alerting");
    await expect(o.page.getByTestId("coverage")).toHaveAttribute("data-kind", "unknown");
    await expect(o.page.getByTestId("coverage-text")).toContainText("You cannot see whether");
    await expect(o.page.getByTestId("coverage")).not.toContainText("nothing is being checked");
    await expect(o.page.getByTestId("coverage-jobs")).toHaveCount(0);
    await expect(o.page.getByTestId("coverage-resume")).toHaveCount(0);
    await expect(o.page.getByTestId("alerts-summary")).toContainText("You cannot see whether the groups are being checked.");
    await expect(o.page.getByTestId("alerts-summary")).not.toContainText("Nothing is being checked yet");
    await checkA11y(o.page, testInfo);
    // X25.p14-9: two services firing: the strip covers every service and offers both, it does not pick one
    groups = [grp({ approvedHash: "new-hash", hash: "new-hash", rules: ["ar_x"] })];
    const t = new Date(Date.now() - 600000).toISOString();
    await o.page.route(/\/v1\/alerting\/rules\/[^/]+\/instances$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [{ fingerprint: "a1", state: "firing", since: t, labels: { service: "checkout" } }, { fingerprint: "a2", state: "firing", since: t, labels: { service: "payment" } }] }) }));
    await go(o, "/alerting");
    await expect(o.page.getByTestId("changes-coverage")).toHaveText("Changes for all services");
    await expect(o.page.getByTestId("changes-service").locator("option")).toHaveText(["All services", "checkout", "payment"]);
    // R101-05, R102-01: a cut-short or unreadable aggregate answer is never the ok all-clear, and Home asks once, not once per rule
    const perRule = [];
    o.page.on("request", (q) => { if (/\/v1\/alerting\/rules\/[^/]+\/instances$/.test(q.url())) perRule.push(q.url()); });
    await o.page.route(/\/v1\/alerting\/instances\?/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [], truncated: true }) }));
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId("home-firing")).toHaveText("Not all firing alerts could be listed");
    await expect(o.page.getByTestId("home-firing")).toHaveAttribute("data-tone", "warning");
    expect(perRule).toEqual([]);
    await o.page.route(/\/v1\/alerting\/instances\?/, (r) => r.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ code: "internal", message: "The data source is down" }) }));
    await o.page.goto(srv.url + "/");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId("home-firing")).toContainText("Could not check what is firing");
    await expect(o.page.getByTestId("home-firing")).toHaveAttribute("data-tone", "warning");
    await o.context.close();
  });

  test("rules: pause needs a reason and resume ends it (a group that already runs)", async ({ browser }, testInfo) => {
    const o = await open(browser);
    const running = { ...seed.group, state: "active", approvedHash: seed.group.hash, schedule: { state: "scheduled", jobId: "job_x" } };
    const seen = {};
    await o.page.route(/\/v1\/alerting\/groups$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [seen.paused ? { ...running, state: "paused", pausedUntil: new Date(Date.now() + 3600000).toISOString(), pauseReason: "Planned database work" } : running] }) }));
    await o.page.route(/\/v1\/alerting\/groups\/[^/]+\/pause$/, (r) => { seen.pause = r.request().postDataJSON(); seen.paused = true; return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ ...running, state: "paused" }) }); });
    await o.page.route(/\/v1\/alerting\/groups\/[^/]+\/resume$/, (r) => { seen.paused = false; seen.resumed = true; return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(running) }); });
    await go(o, "/alerting/rules");
    await expect(o.page.getByTestId(`approve-${seed.group.id}`)).toHaveCount(0);
    await o.page.getByTestId(`pause-${seed.group.id}`).click();
    await o.page.getByTestId("pause-confirm").click();
    await expect(o.page.getByTestId("pause-error")).toContainText("why");
    await o.page.getByTestId("pause-reason").fill("Planned database work");
    await o.page.getByTestId("pause-hours").selectOption("4");
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("pause-confirm").click();
    await expect(o.page.getByTestId("group")).toHaveAttribute("data-state", "paused");
    await expect(o.page.getByTestId("group-text")).toContainText("Planned database work");
    expect(seen.pause.reason).toBe("Planned database work");
    expect(Date.parse(seen.pause.until) - Date.now()).toBeGreaterThan(3.5 * 3600000);
    await o.page.getByTestId(`resume-${seed.group.id}`).click();
    await expect(o.page.getByTestId("group")).toHaveAttribute("data-state", "active");
    await o.context.close();
  });

  test("silences: the reach is shown before it is saved; a silence ends on request", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await go(o, "/alerting/silences");
    await expect(o.page.getByTestId("silences-empty")).toContainText("Nothing is muted");
    await o.page.getByTestId("silence-new").click();
    await expect(o.page.getByTestId("silence-create")).toBeDisabled();
    await o.page.getByTestId("silence-check").click();
    await expect(o.page.getByRole("dialog")).toContainText("at least 3 characters");
    await o.page.getByTestId("silence-reason").fill("Deploy in progress");
    await o.page.getByTestId("silence-check").click();
    await expect(o.page.getByRole("dialog")).toContainText("Choose a rule to mute");
    await o.page.getByTestId("silence-rule").selectOption(seed.rule.id);
    await o.page.getByTestId("silence-check").click();
    await expect(o.page.getByTestId("silence-scope")).toContainText("Checkout is down");
    await expect(o.page.getByTestId("silence-scope")).toContainText("Nothing is saved yet");
    expect((await api("GET", "/v1/alerting/silences")).items.length).toBe(0);
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("silence-hours").selectOption("1"); // a change needs a new look
    await expect(o.page.getByTestId("silence-scope")).toHaveCount(0);
    await o.page.getByTestId("silence-check").click();
    await o.page.getByTestId("silence-create").click();
    const s = o.page.getByTestId("silence");
    await expect(s).toHaveAttribute("data-active", "true");
    await expect(s).toContainText("Deploy in progress");
    await expect(s).toContainText("Muting, ends in");
    await o.page.getByTestId("tab-silences").getByRole("button", { name: /End silence/ }).click();
    await expect(o.page.getByTestId("silence")).toHaveAttribute("data-active", "false");
    await o.context.close();
  });

  test("permission variants: read only shows no way to change anything; silence only and nothing say what is missing", async ({ browser }, testInfo) => {
    for (const [grants, expectOk] of [[["alerts:read", "help:viewer"], "read"], [["alerts:silence", "help:viewer"], "none"]]) {
      const s2 = await startServer({ env: ALLOW_LOOPBACK, fixtures: [await variant(grants)] });
      try {
        const t = (await httpLogin(s2.url, "admin", "acme")).token;
        await installCoreExtensions(s2.url, t);
        await installExtension(s2.url, t, "nebula.alerting", grants);
        const o = await open(browser, "/alerting", { url: s2.url });
        await go(o, "/alerting", s2.url);
        if (expectOk === "read") {
          await expect(o.page.getByTestId("read-only")).toContainText("acknowledging, muting and editing rules are switched off for Alerting");
          await o.page.getByRole("tab", { name: "Rules" }).click();
          await expect(o.page.getByTestId("rule-new")).toHaveCount(0);
          await o.page.getByRole("tab", { name: "Silences" }).click();
          await expect(o.page.getByTestId("silence-new")).toHaveCount(0);
          await o.page.getByRole("tab", { name: /^Alerts/ }).click();
          await expect(o.page.getByText("Acknowledge")).toHaveCount(0);
        } else {
          await expect(o.page.getByTestId("no-access")).toContainText("may not read alerts");
          await expect(o.page.getByRole("tab")).toHaveCount(0);
        }
        await checkA11y(o.page, testInfo);
        await o.context.close();
      } finally { await s2.stop(); }
    }
  });

  const SHOTS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
  for (const [width, scheme] of SHOTS) {
    test(`pages at ${width} px in ${scheme}: axe, screenshot, no sideways scroll`, async ({ browser }, testInfo) => {
      const o = await open(browser, "/alerting", { width, scheme });
      await mockStates(o.page);
      await go(o, "/alerting");
      for (const [name, probe, path] of [["Alerts", "al-table", "/alerting"], ["Rules", "group", "/alerting/rules"], ["Silences", "tab-silences", "/alerting/silences"]]) {
        await go(o, path);
        await expect(o.page.getByTestId(probe).first()).toBeVisible();
        await noSideways(o.page);
        await checkA11y(o.page, testInfo);
        await shot(o.page, testInfo, `alerting-${name.toLowerCase()}-${width}-${scheme}.png`);
      }
      if (width < 600) {
        await go(o, "/alerting/rules");
        await o.page.getByTestId("rule-new").click();
        await o.page.waitForTimeout(400);
        await noSideways(o.page);
        await checkA11y(o.page, testInfo);
        await shot(o.page, testInfo, `alerting-editor-${width}-${scheme}.png`);
      }
      await o.context.close();
    });
  }

  test("a load error is plain and offers Try again", async ({ browser }) => {
    const o = await open(browser);
    await o.page.route("**/v1/alerting/groups", (r) => r.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ code: "internal", message: "boom at pkg.fn /v1/alerting" }) }));
    await go(o, "/alerting");
    await expect(o.page.getByTestId("load-error")).toContainText("Nebula had a problem answering");
    await expect(o.page.getByTestId("load-error")).not.toContainText("/v1/");
    await o.page.unroute("**/v1/alerting/groups");
    await o.page.getByTestId("retry").click();
    await expect(o.page.getByTestId("alerts-summary")).toBeVisible();
    await o.context.close();
  });
});
