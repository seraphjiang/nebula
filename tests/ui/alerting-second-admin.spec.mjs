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
    await expect(o.page.locator(`[data-testid=approval][data-id="${ids.shared.id}"]`)).toBeVisible(); // the group is listed; whether this person may approve it is said by the server (R129-01, see the p18-1 test)
    await expect(o.page.getByTestId("approvals")).not.toContainText("Private health");
    await testInfo.attach("second-admin-approvals.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await checkA11y(o.page, testInfo);
    await o.context.close();
  });

  test("X25.p18-1, R129-01/03/04: a group on an identity the second administrator may not use says so before any click, and approving opens once its owner shares it; nobody else can lend it", async ({ browser }, testInfo) => {
    const idUse = `/v1/resources/core.serviceidentity/${ids.si.id}`;
    // an administrator governs identities but holds no use right of their own: they cannot hand it on, to themselves or anyone (the exact answers of the server)
    const self = await api("PUT", idUse + "/grants", { kind: "user", principal: "ada", level: "use" }, await cookieOf("ada"));
    expect(self.status, JSON.stringify(self.json)).toBe(403);
    expect(self.json.code).toBe("share_above_own_level");
    // an editor cannot even see the identity
    const erin = await api("PUT", idUse + "/grants", { kind: "user", principal: "erin", level: "use" }, await cookieOf("erin"));
    expect(erin.status, JSON.stringify(erin.json)).toBe(404);
    expect(erin.json.code).toBe("not_found");
    // not even the owner lends it to everyone
    const every = await api("PUT", idUse + "/grants", { kind: "everyone", level: "use" });
    expect(every.status, JSON.stringify(every.json)).toBe(403);
    expect(every.json.code).toBe("sharing_limited");
    // what the server says about this group to Ada: the answer the page reads (R129-01); a renamed field would make the next assertions fail
    const view = await api("GET", "/v1/alerting/groups/" + ids.shared.id, null, await cookieOf("ada"));
    expect(view.status).toBe(200);
    expect(view.json.approve).toMatchObject({ can: false, reason: "identity_use_missing", identityName: "alert-eval" });
    // before: the true cause is on the list, before any click, and no approve button is offered
    const o = await as(browser, "ada", "/access/approvals");
    await expect(o.page.locator(`[data-testid=approval][data-id="${ids.shared.id}"]`)).toBeVisible();
    const why = o.page.getByTestId(`cannot-approve-${ids.shared.id}`);
    await expect(why).toHaveText("This group runs as alert-eval, which you may not use yet. Ask its owner to share it with you.");
    await expect(o.page.getByTestId(`approve-${ids.shared.id}`)).toHaveCount(0);
    await testInfo.attach("p18-1-before-share.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await checkA11y(o.page, testInfo);
    // the identity panel of the administrator shows who can use it and no way to change it (R129-04: by the server's answer, not by the role)
    await o.page.goto(srv.url + "/access/identities");
    await o.page.waitForSelector("html[data-ready]");
    await o.page.getByTestId("open-identity-alert-eval").click();
    await expect(o.page.getByTestId("identity-use-readonly")).toHaveText("You cannot change who may use this identity: only root can lend it. As an administrator you can still disable or revoke it below.");
    await expect(o.page.getByTestId("identity-use-owner")).toContainText("root"); // X25.p19-3: the owner is named where the page already knows the person
    await expect(o.page.getByTestId("identity-use-who")).toHaveCount(0);
    await expect(o.page.getByTestId("identity-use-add")).toHaveCount(0);
    await testInfo.attach("p18-1-admin-readonly-panel.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await o.context.close();
    // the owner shares the identity in the identity panel
    const own = await as(browser, "admin", "/access/identities");
    await own.page.getByTestId("open-identity-alert-eval").click();
    const use = own.page.getByTestId("identity-use");
    await expect(use).toBeVisible();
    await expect(use.getByTestId("identity-use-owner")).toContainText("You");
    await expect(use.getByTestId("identity-use-readonly")).toHaveCount(0);
    await use.getByTestId("identity-use-who").fill("ada");
    await use.getByTestId("identity-use-add").click();
    await expect(use.getByTestId("identity-use-list")).toContainText("ada");
    // X25.p19-1: a role name is refused with the server's own sentence, not "Only an administrator can change access"
    await use.getByTestId("identity-use-kind").selectOption("group");
    await use.getByTestId("identity-use-who").fill("admin");
    await use.getByTestId("identity-use-add").click();
    const roleErr = use.getByTestId("identity-use-error");
    await expect(roleErr).toBeVisible();
    await expect(roleErr).toHaveText("This access can be lent to a person or a group, not to a role. Lend it to a person, or to a group made for it (local: or idp:).");
    await expect(roleErr).not.toContainText("Only an administrator");
    await testInfo.attach("p19-1-role-name.png", { body: await own.page.screenshot(), contentType: "image/png" });
    await testInfo.attach("p18-1-identity-use.png", { body: await own.page.screenshot(), contentType: "image/png" });
    await checkA11y(own.page, testInfo);
    await own.context.close();
    // after: Ada may approve (the dialog opens without a refusal), and a plain use grant still cannot be handed on
    const after = await as(browser, "ada", "/access/approvals");
    await expect(after.page.getByTestId(`cannot-approve-${ids.shared.id}`)).toHaveCount(0);
    await after.page.getByTestId(`approve-${ids.shared.id}`).click();
    await expect(after.page.getByTestId("approve-confirm")).toBeEnabled();
    await expect(after.page.getByTestId("approve-blocked")).toHaveCount(0);
    await testInfo.attach("p18-1-after-share.png", { body: await after.page.screenshot(), contentType: "image/png" });
    await after.page.goto(srv.url + "/access/identities");
    await after.page.waitForSelector("html[data-ready]");
    await after.page.getByTestId("open-identity-alert-eval").click();
    // Ada is an administrator (share) who now also holds use, so the server lets her hand it on and the panel shows the form: the form follows the server's answer, not the role
    await expect(after.page.getByTestId("identity-use-who")).toBeVisible();
    await expect(after.page.getByTestId("identity-use-readonly")).toHaveCount(0);
    await after.context.close();
    // a plain use grant (no share) cannot be handed on
    const lend = await api("PUT", idUse + "/grants", { kind: "user", principal: "erin", level: "use" });
    expect(lend.status, JSON.stringify(lend.json)).toBe(200);
    const plain = await api("PUT", idUse + "/grants", { kind: "user", principal: "ada", level: "use" }, await cookieOf("erin"));
    expect(plain.status, JSON.stringify(plain.json)).toBe(403);
    expect(plain.json.code).toBe("forbidden_resource");
  });

  test("X25.p19-1: adding a person to the group that holds use is refused with the server's sentence, not 'Only an administrator can change access'", async ({ browser }, testInfo) => {
    const g = await api("POST", "/v1/access/groups", { name: "lenders" });
    expect(g.status, JSON.stringify(g.json)).toBeLessThan(300);
    const grant = await api("PUT", `/v1/resources/core.serviceidentity/${ids.si.id}/grants`, { kind: "group", principal: "lenders", level: "use" });
    expect(grant.status, JSON.stringify(grant.json)).toBe(200);
    const o = await as(browser, "ada", "/access/groups");
    await o.page.getByTestId("group-lenders").getByRole("button").first().click();
    const panel = o.page.getByTestId("group-panel");
    await panel.getByTestId("member-select").selectOption({ label: "erin" });
    await panel.getByTestId("member-add").click();
    const err = panel.locator('[role="alert"]').first();
    await expect(err).toBeVisible();
    await expect(err).toHaveText("Only the owner can lend this access to others or take it back. Ask the owner of the item. Access that was lent to you is yours alone.");
    await expect(err).not.toContainText("Only an administrator");
    await testInfo.attach("p19-1-member-add.png", { body: await o.page.screenshot(), contentType: "image/png" });
    await o.context.close();
  });

  // from here on Ada holds the use right of alert-eval (the p18-1 test above lent it), so the checks below reach the rules and the group's own rights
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

  test("X25.p18-6, p18-3: the Rules card says who it is shared with; the banner stacks its button under the text at 390", async ({ browser }, testInfo) => {
    const o = await as(browser, "admin", "/alerting/rules", { width: 390 });
    const team = o.page.getByRole("region", { name: "Group Team health" });
    await expect(team.getByTestId("group-scope")).toHaveText("Shared with every administrator");
    await expect(o.page.getByRole("region", { name: "Group Private health" }).getByTestId("group-scope")).toHaveText("Private to you");
    await testInfo.attach("p18-6-rules-390.png", { body: await o.page.screenshot({ fullPage: true }), contentType: "image/png" });
    await o.page.goto(srv.url + "/alerting");
    await o.page.waitForSelector("html[data-ready]");
    const alert = o.page.getByTestId("coverage").locator(".nb-alert");
    if (await alert.count()) {
      const m = await alert.evaluate((el) => { const b = el.querySelector(".nb-alert-body").getBoundingClientRect(), btn = el.querySelector("button")?.getBoundingClientRect(); return { bodyW: b.width, bodyBottom: b.bottom, btnTop: btn ? btn.top : null, boxW: el.getBoundingClientRect().width }; });
      expect(m.bodyW, "the text is not squeezed into a narrow column").toBeGreaterThan(m.boxW * 0.6);
      if (m.btnTop !== null) expect(m.btnTop, "the button sits under the text").toBeGreaterThanOrEqual(m.bodyBottom - 1);
      await testInfo.attach("p18-3-banner-390.png", { body: await o.page.screenshot(), contentType: "image/png" });
    }
    await o.context.close();
  });
});
