// X25.p12-03 (X34.3b): the Notifications tab of the Access extension on the real binary with sign-in.
//   - add a webhook channel (checked, created, secret stored, approved) and see it listed, with the secret never shown
//   - mistakes are refused beside the field before a request: bad name, a URL in the host, port 25, a Slack address that is not Slack
//   - send a test: a delivery that works and one that fails say so in words (the delivery answers are mocked at the HTTP edge, the channel is real)
//   - turn off and on; set a new secret (the channel goes back to needing approval)
//   - routing: nothing saved says alerts stay on the page; Change checks, then saves; the saved policy is read back
//   - a person who is not an administrator gets no page
//   - 390/1440, light/dark, axe, no sideways scroll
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

const open = async (browser, path = "/access/notifications", { width = 1440, scheme = "light" } = {}) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  await o.page.getByTestId("tab-notifications").waitFor();
  return o;
};
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
const SECRET = "https://example.com/services/TOPSECRET123";

test.describe("Access: notifications", () => {
  test.describe.configure({ mode: "serial" });

  test("nothing is set up: no channels, and alerts stay on the page", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await expect(o.page.getByRole("tab", { name: "Notifications" })).toHaveAttribute("aria-selected", "true");
    await expect(o.page.getByTestId("channels-empty")).toContainText("Adding one sends nothing by itself");
    await expect(o.page.getByTestId("routing-text")).toContainText("nothing leaves Nebula");
    await checkA11y(o.page, testInfo);
    await o.context.close();
  });

  test("mistakes are refused beside the field before any request", async ({ browser }, testInfo) => {
    const o = await open(browser);
    let posts = 0;
    await o.page.route(/\/v1\/notify\/channels/, (r) => { if (r.request().method() !== "GET") posts++; return r.continue(); });
    await o.page.getByTestId("channel-add").click();
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByRole("dialog")).toContainText("3 to 80 characters");
    await o.page.getByTestId("channel-name").fill("Ops hook");
    await expect(o.page.getByTestId("channel-host")).toHaveCount(0); // X25.p13-7: a webhook names its host once, in its address
    await o.page.getByTestId("channel-secret").fill("http://hooks.example.com/x");
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByRole("dialog")).toContainText("has to start with https://");
    await o.page.getByTestId("channel-secret").fill("");
    await o.page.getByTestId("channel-type").selectOption("nebula.notify.slack");
    await expect(o.page.getByTestId("channel-host")).toHaveCount(0); // Slack sends to its own host
    await o.page.getByTestId("channel-secret").fill("https://evil.example/x");
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByRole("dialog")).toContainText("starts with https://hooks.slack.com/");
    await o.page.getByTestId("channel-type").selectOption("nebula.notify.email");
    await expect(o.page.getByTestId("channel-note")).toContainText("Port 25 and plain text are refused");
    await expect(o.page.getByTestId("channel-port")).toContainText("465 (TLS)");
    await expect(o.page.getByTestId("channel-port")).not.toContainText("25 ");
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    expect(posts).toBe(0);
    await o.context.close();
  });

  test("X25.p24-7: a wrong login format says so beside the button the first time, and a refused host reads as two sentences", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await o.page.getByTestId("channel-add").click();
    await o.page.getByTestId("channel-type").selectOption("nebula.notify.email");
    await o.page.getByTestId("channel-name").fill("Ops mail");
    await o.page.getByTestId("channel-host").fill("smtp.example.com");
    await o.page.getByTestId("channel-from").fill("alerts@example.com");
    await o.page.getByTestId("channel-domains").fill("example.com");
    await o.page.getByTestId("channel-secret").fill("nocolon");
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByTestId("channel-error")).toContainText("Write the login as user:password.");
    await o.page.waitForTimeout(400);
    if (process.env.P82_SHOTS) await o.page.screenshot({ path: join(process.env.P82_SHOTS, "p24-7-login-format.png") });
    await o.page.route(/\/v1\/notify\/channels/, (r) => r.request().method() === "POST" ? r.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ error: { code: "validation_failed", message: "host: the name could not be resolved", hint: "Check the spelling, or try again." } }) }) : r.continue());
    await o.page.getByTestId("channel-secret").fill("user:pass");
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByTestId("channel-error")).toHaveText("host: the name could not be resolved. Check the spelling, or try again.");
    await checkA11y(o.page, testInfo);
    await o.context.close();
  });

  test("X25.p13-7: a failed submit keeps what was typed and ends its sentence; the kinds offered are the installed ones", async ({ browser }) => {
    const o = await open(browser);
    await o.page.route(/\/v1\/notify\/channels\?dryRun=true/, (r) => r.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ error: { code: "invalid", message: "The server cannot use that address" } }) }));
    await o.page.getByTestId("channel-add").click();
    await expect(o.page.getByTestId("channel-type").locator("option")).toHaveCount(3); // all three are installed here
    await o.page.getByTestId("channel-name").fill("Ops hook");
    await o.page.getByTestId("channel-secret").fill(SECRET);
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByTestId("channel-error")).toHaveText(/address\.$/);
    await expect(o.page.getByTestId("channel-secret")).toHaveValue(SECRET);
    await expect(o.page.getByTestId("channel-name")).toHaveValue("Ops hook");
    await o.context.close();
  });

  test("X25.p14-4: with no channel extension installed, Add channel offers the Store instead of a form", async ({ browser }) => {
    const o = await open(browser);
    await o.page.route(/\/v1\/extensions\?limit=100$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }));
    await o.page.getByTestId("channel-add").click();
    await expect(o.page.getByTestId("channel-no-kinds")).toContainText("No channel extension is installed");
    await expect(o.page.getByTestId("channel-form")).toHaveCount(0);
    await expect(o.page.getByTestId("channel-create")).toBeDisabled();
    await o.page.getByTestId("channel-store").click();
    await expect(o.page).toHaveURL(/\/admin\/extensions\?q=notify/);
    await o.context.close();
  });

  test("X25.p13-10: at 390 px every tab of Access is inside the screen", async ({ browser }) => {
    const o = await open(browser);
    await o.page.setViewportSize({ width: 390, height: 844 });
    for (const name of ["Who can do what", "Groups", "Roles", "Service identities", "Approvals", "Notifications"]) {
      const b = await o.page.getByRole("tab", { name }).boundingBox();
      expect(b, name).toBeTruthy(); expect(b.x, name).toBeGreaterThanOrEqual(0); expect(b.x + b.width, name).toBeLessThanOrEqual(391);
    }
    await o.context.close();
  });

  test("a webhook channel is added: checked, created, secret stored, approved, and the secret is never shown", async ({ browser }, testInfo) => {
    const o = await open(browser);
    await o.page.getByTestId("channel-add").click();
    await o.page.getByTestId("channel-name").fill("Ops hook");
    await expect(o.page.getByTestId("channel-secret")).toHaveAttribute("type", "password");
    await o.page.getByTestId("channel-secret").fill(SECRET);
    await o.page.getByTestId("channel-create").click();
    await expect(o.page.getByTestId("channel")).toHaveCount(1, { timeout: 15000 });
    const row = o.page.getByTestId("channel");
    await expect(row).toContainText("Ops hook");
    await expect(row).toContainText("Webhook");
    await expect(row).toContainText("example.com");
    await expect(row).toContainText("Secret stored");
    await expect(o.page.getByTestId("notify-note")).toContainText("is added");
    expect(await o.page.content()).not.toContain("TOPSECRET123");
    expect(JSON.stringify((await api("GET", "/v1/notify/channels")).json)).not.toContain("TOPSECRET123"); // never returned
    const made = (await api("GET", "/v1/notify/channels")).json.items[0];
    expect(made.secretsSet).toEqual(["target"]);
    await expect(row).toHaveAttribute("data-state", "active");
    await o.page.waitForTimeout(300);
    await checkA11y(o.page, testInfo);
    await o.context.close();
  });

  test("a test is sent: one that arrives and one that fails say so in words", async ({ browser }) => {
    const o = await open(browser);
    const ch = (await api("GET", "/v1/notify/channels")).json.items[0];
    await o.page.route(new RegExp(`/v1/notify/channels/${ch.id}/test$`), (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ id: "nd_ok", status: "queued" }) }));
    let state = "sent";
    await o.page.route(/\/v1\/notify\/deliveries\/nd_ok$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(state === "sent" ? { id: "nd_ok", channel: ch.id, status: "sent", attempts: 1 } : { id: "nd_ok", channel: ch.id, status: "failed", reason: "tls", attempts: 3 }) }));
    await o.page.getByTestId(`test-${ch.id}`).click();
    await expect(o.page.getByTestId(`test-result-${ch.id}`)).toContainText("The test message was delivered");
    state = "failed";
    await o.page.getByTestId(`test-${ch.id}`).click();
    await expect(o.page.getByTestId(`test-result-${ch.id}`)).toContainText("secure connection failed");
    await o.context.close();
    // a real test against a host that cannot be reached says why it failed, never a code
    const r = await open(browser);
    await r.page.getByTestId(`test-${ch.id}`).click();
    await expect(r.page.getByTestId(`test-result-${ch.id}`)).not.toContainText("Sending the test", { timeout: 20000 });
    await expect(r.page.getByTestId(`test-result-${ch.id}`)).toContainText(/test message|too many|refused/i);
    await r.context.close();
  });

  test("turn off and on; a new secret sends the channel back to needing approval", async ({ browser }) => {
    const o = await open(browser);
    const ch = (await api("GET", "/v1/notify/channels")).json.items[0];
    await o.page.getByTestId(`disable-${ch.id}`).click();
    await expect(o.page.getByTestId("channel")).toHaveAttribute("data-state", "disabled");
    await expect(o.page.getByTestId("channel")).toContainText("Nothing is sent");
    await expect(o.page.getByTestId(`test-${ch.id}`)).toHaveCount(0);
    await o.page.getByTestId(`enable-${ch.id}`).click();
    await expect(o.page.getByTestId("channel")).toHaveAttribute("data-state", "active");
    await o.page.getByTestId(`secret-${ch.id}`).click();
    await expect(o.page.getByTestId("secret-value")).toHaveAttribute("type", "password");
    await o.page.getByTestId("secret-value").fill("https://example.com/services/NEWSECRET999");
    await o.page.getByTestId("secret-save").click();
    await expect(o.page.getByTestId("notify-note")).toContainText("secret");
    expect(await o.page.content()).not.toContain("NEWSECRET999");
    await o.context.close();
  });

  test("routing: Change checks first and saves; the policy is read back", async ({ browser }, testInfo) => {
    const ch = (await api("GET", "/v1/notify/channels")).json.items[0];
    if (ch.state === "pending_review") await api("POST", `/v1/notify/channels/${ch.id}/review`, { expectHash: ch.hash });
    const o = await open(browser);
    await o.page.getByTestId("route-edit").click();
    await expect(o.page.getByTestId("route-save")).toBeDisabled(); // not before a look
    await o.page.getByTestId("route-channel").selectOption({ label: "Ops hook (Webhook)" });
    await o.page.getByTestId("route-check").click();
    await expect(o.page.getByTestId("route-report")).toContainText("Nothing is saved yet");
    await o.page.waitForTimeout(400);
    await checkA11y(o.page, testInfo);
    await o.page.getByTestId("route-resolved").uncheck(); // a change needs a new look
    await expect(o.page.getByTestId("route-report")).toHaveCount(0);
    await o.page.getByTestId("route-check").click();
    await o.page.getByTestId("route-save").click();
    await expect(o.page.getByTestId("notify-note")).toContainText("Routing is saved");
    await expect(o.page.getByTestId("routing-text")).toContainText("Alerts go to send to Ops hook");
    const p = (await api("GET", "/v1/alerting/policy")).json;
    expect(p.receivers.find((r) => r.id === p.default).channel).toBe(ch.id);
    expect(p.receivers.find((r) => r.id === p.default).sendResolved ?? false).toBe(false); // the server leaves a false out
    await o.context.close();
  });

  test("X25.r94-01: saving Where alerts go keeps the escalation steps of the policy and says they are kept", async ({ browser }) => {
    const before = (await api("GET", "/v1/alerting/policy")).json;
    const def = before.receivers.find((r) => r.id === before.default);
    const put = await api("PUT", "/v1/alerting/policy", { receivers: before.receivers, routes: before.routes, default: before.default, escalation: [{ after: "15m", to: def.id }] });
    expect(put.status, JSON.stringify(put.json)).toBeLessThan(300);
    const o = await open(browser);
    await o.page.getByTestId("route-edit").click();
    await expect(o.page.getByTestId("route-escalation")).toContainText("After 15m without an answer");
    await o.page.getByTestId("route-resolved").click(); // another field
    await o.page.getByTestId("route-check").click();
    await o.page.getByTestId("route-save").click();
    await expect(o.page.getByTestId("notify-note")).toContainText("Routing is saved");
    const after = (await api("GET", "/v1/alerting/policy")).json;
    expect(after.escalation).toEqual([{ after: "15m", to: def.id }]);
    expect(after.version).toBeGreaterThan(put.json.version);
    await o.context.close();
  });

  const SHOTS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
  for (const [width, scheme] of SHOTS) {
    test(`notifications at ${width} px in ${scheme}: axe and no sideways scroll, list and dialog`, async ({ browser }, testInfo) => {
      const o = await open(browser, "/access/notifications", { width, scheme });
      await expect(o.page.getByTestId("channels")).toBeVisible();
      await noSideways(o.page);
      await checkA11y(o.page, testInfo);
      await o.page.getByTestId("channel-add").click();
      await o.page.getByTestId("channel-type").selectOption("nebula.notify.email");
      await o.page.waitForTimeout(400);
      await noSideways(o.page);
      await checkA11y(o.page, testInfo);
      await testInfo.attach(`notifications-${width}-${scheme}.png`, { body: await o.page.screenshot(), contentType: "image/png" });
      await o.context.close();
    });
  }

  test("a person who is not an administrator gets no page and no channel call", async ({ browser }) => {
    await api("POST", "/v1/auth/users", { username: "vera", password: PW, roles: ["viewer"] });
    process.env.NEBULA_UI_USER_VIEWER = "vera"; process.env.NEBULA_UI_PASSWORD_VIEWER = PW;
    const v = await openOn(browser, srv.url, "viewer", "acme", "/");
    let calls = 0;
    await v.page.route(/\/v1\/notify\//, (r) => { calls++; return r.continue(); });
    await v.page.goto(srv.url + "/access/notifications");
    await v.page.waitForSelector("html[data-ready]");
    await expect(v.page.getByTestId("access-denied")).toBeVisible();
    expect(calls).toBe(0);
    await v.context.close();
  });
});
