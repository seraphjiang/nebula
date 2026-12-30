// X25.p17-1, p17-2, p17-5 (UI): a second administrator on a real server (test mode OFF, sign-in with a password, only roles) sees what the first one made as a workspace
// group, its approval and its job words; a group that is private stays private; a rule the second administrator cannot read stops the approval with a plain sentence.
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
let srv, prom, root, ids = {};
const api = async (method, path, body, c = root) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: c, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(c)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random().toString(36).slice(2) }, body: body ? JSON.stringify(body) : undefined });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
const cookieOf = async (user, password = PW) => (await httpLogin(srv.url, user, "acme")).storageState.cookies.map((x) => `${x.name}=${x.value}`).join("; ");
const rule = (group, name, extra = {}) => ({ group, name, expr: { kind: "query", datasource: "fake-prom", query: "up" }, condition: { op: "lt", value: 1, reduce: "last" }, for: "5m", severity: "critical", ...extra });

test.beforeAll(async () => {
  prom = await startFakeProm();
  srv = await startServer({ testMode: false, extensions: ["alerting"], env: ENV, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  root = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((x) => `${x.name}=${x.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  await installExtension(srv.url, tok.json.token, "nebula.alerting", ["alerts:read", "alerts:write", "alerts:silence", "datasource:opensearch", "datasource:clickhouse", "datasource:prometheus", "kv", "help:viewer"]);
  await api("POST", "/v1/auth/users", { username: "ada", password: PW, roles: ["admin"] });
  await api("POST", "/v1/auth/users", { username: "erin", password: PW, roles: ["editor"] });
  for (const u of ["ada", "erin"]) { process.env["NEBULA_UI_USER_" + u.toUpperCase()] = u; process.env["NEBULA_UI_PASSWORD_" + u.toUpperCase()] = PW; }
  const ds = await api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: prom.url } });
  const si = await api("POST", "/v1/service-identities", { name: "alert-eval", purpose: "Evaluates the alert rules", purposeKind: "alert", scopes: ["query"], datasources: [ds.json.id] });
  const shared = await api("POST", "/v1/alerting/groups", { name: "Team health", interval: "1m", identity: si.json.id, shared: true });
  const own = await api("POST", "/v1/alerting/groups", { name: "Private health", interval: "1m", identity: si.json.id });
  ids = { shared: shared.json, own: own.json, ds: ds.json, si: si.json, shareStatus: shared.status };
  await api("POST", "/v1/alerting/rules", rule(shared.json.id, "Team is down"));
  await api("POST", "/v1/alerting/rules", rule(own.json.id, "Private is down"));
});
test.afterAll(async () => { await srv?.stop(); await prom?.stop(); });

const as = async (browser, who, path, { width = 1440 } = {}) => {
  const o = await openOn(browser, srv.url, who, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};

test.describe("a second administrator", () => {
  test.describe.configure({ mode: "serial" });

  test("X25.p17-1: sees the workspace group on Rules and Approvals, never a private one, and is not told there is no group", async ({ browser }, testInfo) => {
    expect(ids.shareStatus).toBeLessThan(300);
    expect(ids.shared.access?.workspace).toBe(true);
    const o = await as(browser, "ada", "/alerting/rules");
    await o.page.getByTestId("group").first().waitFor();
    await expect(o.page.getByRole("region", { name: "Group Team health" })).toBeVisible();
    await expect(o.page.getByText("Private health")).toHaveCount(0);
    await expect(o.page.getByTestId("rules-empty")).toHaveCount(0);
    await testInfo.attach("second-admin-rules.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await checkA11y(o.page, testInfo);
    await o.page.goto(srv.url + "/alerting");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId("coverage")).not.toContainText("No rule group exists");
    await o.page.goto(srv.url + "/access/approvals");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByTestId(`approve-${ids.shared.id}`)).toBeVisible();
    await expect(o.page.getByTestId("approvals")).not.toContainText("Private health");
    await testInfo.attach("second-admin-approvals.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await checkA11y(o.page, testInfo);
    await o.context.close();
  });

  test("X25.p17-5: a rule the second administrator cannot read stops the approval with a plain sentence, the card counts every rule; read only access says so", async ({ browser }, testInfo) => {
    const mk = async (name, level, withRule) => {
      const g = await api("POST", "/v1/alerting/groups", { name, interval: "1m", identity: ids.si.id });
      if (withRule) await api("POST", "/v1/alerting/rules", rule(g.json.id, name + " rule"));
      const r = await api("PUT", `/v1/resources/nebula.alerting.group/${g.json.id}/grants`, { kind: "user", principal: "ada", level });
      expect(r.status, JSON.stringify(r.json)).toBe(200);
      return g.json;
    };
    const hidden = await mk("Granted with a private rule", "write", true), readOnly = await mk("Granted read only", "read", false);
    const g = await api("GET", "/v1/alerting/groups/" + hidden.id, null, await cookieOf("ada"));
    expect(g.json.hiddenRules).toBe(1);
    expect(g.json.access.mine).toContain("write");
    const o = await as(browser, "ada", "/access/approvals");
    await expect(o.page.getByTestId(`cannot-approve-${hidden.id}`)).toContainText("1 of its 1 rule is not shared with you");
    await expect(o.page.getByTestId(`approve-${hidden.id}`)).toHaveCount(0);
    await expect(o.page.locator(`[data-testid=approval][data-id="${hidden.id}"]`)).toContainText("1 rule."); // the card counts the rule the person cannot read too
    await expect(o.page.getByTestId(`cannot-approve-${readOnly.id}`)).toContainText("You can look at this group but not change it");
    await expect(o.page.getByTestId(`approve-${readOnly.id}`)).toHaveCount(0);
    await testInfo.attach("second-admin-hidden-rule.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await checkA11y(o.page, testInfo);
    await o.page.goto(srv.url + "/alerting/rules");
    await o.page.waitForSelector("html[data-ready]");
    await expect(o.page.getByRole("region", { name: "Group Granted with a private rule" }).getByTestId("group-text")).toContainText("1 of its 1 rule is not shared with you");
    await expect(o.page.getByTestId(`approve-${hidden.id}`)).toHaveCount(0);
    await expect(o.page.getByTestId(`pause-${readOnly.id}`)).toHaveCount(0);
    await testInfo.attach("second-admin-rules-read-only.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await o.context.close();
  });
});
