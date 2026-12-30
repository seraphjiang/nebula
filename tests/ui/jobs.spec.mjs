// X35.4b: the Jobs extension (extensions/jobs, nebula.jobs) on the real binary.
//   - menu entry, empty state, plain load error with Try again
//   - the list: state, when, next run, last run; the provider banner
//   - one job: Run now (history gains a run), Pause needs a reason (focus goes to it), Pause then Resume
//   - the "Needs a person" queue and the approve dialog (the hash shown is the one sent; a conflict is explained)
//   - axe in light and dark at 1440 and 390 px, no console errors, no sideways page scroll, touch targets on the phone
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b422\b/, /\b500\b/, /Failed to load resource/] } });

let srv, tok;
const call = async (who, method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + tok[who], "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
const hb = (name, extra = {}) => ({ name, kind: "heartbeat", schedules: [{ type: "interval", everySec: 3600 }], ...extra });

test.beforeAll(async () => {
  srv = await startServer({});
  tok = { admin: (await httpLogin(srv.url, "admin", "acme")).token, editor: (await httpLogin(srv.url, "editor", "acme")).token };
  await installCoreExtensions(srv.url, tok.admin);
});
test.afterAll(async () => { await srv?.stop(); });

const open = async (browser, path = "/jobs", width = 1440, scheme = "light") => {
  const o = await openOn(browser, srv.url, "editor", "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);

test.describe("Jobs extension", () => {
  test.describe.configure({ mode: "serial" });
  let id;

  test("the menu entry, and an empty list that says what a job is", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser);
    await expect(page.getByTestId("nav-jobs")).toBeVisible();
    await expect(page.getByTestId("empty")).toContainText("No jobs you can see yet");
    await expect(page.getByTestId("empty")).not.toContainText(/X35|ADR|SCHEDULER\.md/);
    await checkA11y(page, testInfo);
    await context.close();
  });

  for (const [width, scheme] of [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]]) {
    test(`X25 first-run bar: the empty Jobs page is one card with three steps, the main action first (${width} px, ${scheme})`, async ({ browser }, testInfo) => {
      const { page, context } = await open(browser, "/jobs", width, scheme);
      const card = page.getByTestId("empty");
      await expect(card.locator("ol > li")).toHaveCount(3);
      await expect(card.getByRole("button").first()).toHaveText("Open Workflows"); // the primary action is on step 1
      await expect(card.getByTestId("first-counts")).toContainText("You can see 0 jobs now");
      const box = await card.boundingBox(); // the card fills the width and holds the steps inside it
      expect(box.width).toBeGreaterThan(width * 0.5);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await testInfo.attach(`jobs-first-run-${width}-${scheme}.png`, { body: await page.screenshot(), contentType: "image/png" });
      await checkA11y(page, testInfo);
      await context.close();
    });
  }

  test("X25.p14-3: a replaced job says it ended and links to the live one, shows its identity by name, and keeps the kind on its own line at 390", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, "/", 390);
    const base = { name: "Alert checks: Checkout health", kind: "alert_eval", hash: "h", schedules: [{ type: "interval", everySec: 60 }], identity: { type: "service_identity", id: "si_abcdefghijklmnopqrstuvwxyz" } };
    const old = { ...base, id: "job_old", state: "disabled", stateReason: "replaced by a new job" }, live = { ...base, id: "job_live", state: "active", nextRun: new Date(Date.now() + 60000).toISOString() };
    await page.route(/\/v1\/jobs$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [old, live], health: { state: "ok" } }) }));
    await page.route(/\/v1\/jobs\/job_old$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(old) }));
    await page.route(/\/v1\/jobs\/job_old\/runs/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }));
    await page.route(/\/v1\/service-identities\/si_/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ id: "si_abcdefghijklmnopqrstuvwxyz", name: "alert-eval" }) }));
    await page.goto(srv.url + "/jobs");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("jb-ended-job_old")).toContainText("Ended: replaced by the job below");
    const row = page.locator('[data-testid=jb-row][data-id=job_old]');
    const a = await row.locator(".jb-name a").boundingBox(), k = await row.locator(".jb-kind").boundingBox();
    expect(k.y, "the kind is under the title, not beside it").toBeGreaterThanOrEqual(a.y + a.height - 1);
    await checkA11y(page, testInfo);
    await page.goto(srv.url + "/jobs/job_old");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("state-reason")).toContainText("Ended: replaced by the job below");
    await expect(page.getByTestId("open-live-job")).toBeVisible();
    await expect(page.getByTestId("job")).toContainText("Service identity alert-eval");
    await expect(page.getByTestId("job")).not.toContainText("si_abc");
    await context.close();
  });

  test("R101-04: a slow identity name for job A never shows on job B", async ({ browser }) => {
    const { page, context } = await open(browser, "/", 1440);
    const mk = (id, si) => ({ id, name: "Job " + id, kind: "alert_eval", state: "active", hash: "h", schedules: [{ type: "interval", everySec: 60 }], identity: { type: "service_identity", id: si } });
    const A = mk("job_a", "si_aaaaaaaaaaaaaaaaaaaaaaaaaa"), B = mk("job_b", "si_bbbbbbbbbbbbbbbbbbbbbbbbbb");
    await page.route(/\/v1\/jobs$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [A, B], health: { state: "ok" } }) }));
    await page.route(/\/v1\/jobs\/job_[ab]$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(r.request().url().endsWith("job_a") ? A : B) }));
    await page.route(/\/v1\/jobs\/job_[ab]\/runs/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [] }) }));
    await page.route(/\/v1\/service-identities\/si_a/, async (r) => { await new Promise((x) => setTimeout(x, 2500)); await r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ name: "alpha-bot" }) }); });
    await page.route(/\/v1\/service-identities\/si_b/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ name: "beta-bot" }) }));
    await page.goto(srv.url + "/jobs/job_a");
    await page.waitForSelector("html[data-ready]");
    await page.getByRole("button", { name: /All jobs/ }).click();
    await page.getByTestId("jb-open-job_b").click();
    await expect(page.getByTestId("job")).toContainText("beta-bot");
    await page.waitForTimeout(3000); // the answer for A has come by now
    await expect(page.getByTestId("job")).toContainText("beta-bot");
    await expect(page.getByTestId("job")).not.toContainText("alpha-bot");
    await context.close();
  });

  test("a load error is plain and offers Try again", async ({ browser }) => {
    const { page, context } = await open(browser, "/");
    await page.route("**/v1/jobs", (r) => r.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ code: "internal", message: "boom at pkg.fn /v1/jobs" }) }));
    await page.goto(srv.url + "/jobs");
    await expect(page.getByTestId("load-error")).toContainText("Nebula had a problem answering");
    await expect(page.getByTestId("load-error")).not.toContainText("/v1/");
    await page.unroute("**/v1/jobs");
    await page.getByTestId("retry").click();
    await expect(page.getByTestId("empty")).toBeVisible();
    await context.close();
  });

  test("the list shows state, schedule and next run; the job page runs, pauses and resumes it", async ({ browser }, testInfo) => {
    const c = await call("editor", "POST", "/v1/jobs", hb("Nightly heartbeat"));
    expect(c.status).toBe(200);
    id = c.json.id;
    const { page, context } = await open(browser);
    const row = page.locator(`[data-testid=jb-row][data-id="${id}"]`);
    await expect(row).toContainText("Nightly heartbeat");
    await expect(row).toContainText("Every hour");
    await expect(page.getByTestId(`jb-last-${id}`)).toContainText("Not run yet");
    await checkA11y(page, testInfo);
    await page.getByTestId(`jb-open-${id}`).click();
    await expect(page.getByTestId("no-runs")).toBeVisible();
    await page.getByTestId("run-now").click();
    await expect(page.getByTestId("run-item").first()).toBeVisible();
    await expect(page.getByTestId("run-item").first()).toHaveAttribute("data-state", /queued|running|succeeded/);
    await expect(page.getByTestId("action-note")).toContainText("run history"); // P11-08: Run now says something
    await expect(page.getByTestId("run-item").first()).not.toContainText("0001"); // P11-03
    await expect(page.getByTestId("run-item").first()).toContainText(/\d{4}-\d\d-\d\d \d\d:\d\d UTC/);
    await expect(page.locator(".jb-facts")).toContainText("it only checks the clock"); // P11-08: a heartbeat has no identity
    await expect(page.locator(".jb-facts")).not.toContainText("0001");
    await page.getByTestId("pause-open").click();
    await page.getByTestId("pause-confirm").click();
    await expect(page.getByTestId("pause-error")).toContainText("Say why you pause it");
    await expect(page.getByTestId("pause-reason")).toBeFocused();
    await page.getByTestId("pause-reason").fill("deploy freeze");
    await page.getByTestId("pause-24").click();
    await page.getByTestId("pause-confirm").click();
    await expect(page.getByTestId("resume")).toBeVisible();
    await expect(page.getByTestId("state-reason")).toBeVisible();
    await checkA11y(page, testInfo);
    await page.getByTestId("resume").click();
    await expect(page.getByTestId("pause-open")).toBeVisible();
    await context.close();
  });

  test("the provider banner appears when the clock is unhealthy", async ({ browser }) => {
    const { page, context } = await open(browser, "/");
    await page.route("**/v1/jobs", async (r) => { const res = await r.fetch(); const j = await res.json(); await r.fulfill({ response: res, json: { ...j, health: { state: "degraded", detail: "The clock is slow." } } }); });
    await page.goto(srv.url + "/jobs");
    await expect(page.getByTestId("provider-banner")).toContainText("not lost");
    await context.close();
  });

  test("a job that waits for approval is in the queue; approving shows what is approved and explains a conflict", async ({ browser }, testInfo) => {
    const pending = { id: "wait1", name: "Waiting job", kind: "heartbeat", state: "pending_review", stateReason: "binding_not_approved", hash: "h1", workflowChanged: true, schedules: [{ type: "interval", everySec: 86400 }], policy: { retryMax: 2, timeoutMs: 600000 } };
    const { page, context } = await open(browser, "/");
    let posted = null;
    await page.route("**/v1/jobs", async (r) => { if (r.request().method() !== "GET") return r.continue(); const res = await r.fetch(); const j = await res.json(); await r.fulfill({ response: res, json: { ...j, items: [...j.items, pending] } }); });
    await page.route("**/v1/jobs/wait1/approve", (r) => { posted = r.request().postDataJSON(); return r.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ code: "version_conflict", message: "changed" }) }); });
    await page.goto(srv.url + "/jobs");
    await expect(page.getByTestId("needs-person")).toContainText("Waiting job");
    await checkA11y(page, testInfo);
    await page.getByTestId("approve-wait1").click();
    await expect(page.getByTestId("approve-facts")).toContainText("Every day");
    await expect(page.getByTestId("approve-facts")).toContainText("10 min");
    await expect(page.getByTestId("workflow-changed")).toContainText("current version"); // R85-02
    await page.getByTestId("approve-confirm").click();
    await expect(page.getByTestId("approve-error")).toContainText("changed this job after you opened it");
    expect(posted).toEqual({ hash: "h1" });
    await context.close();
  });

  test("P11-03: a job without an end date says so, never year 0001", async ({ browser }) => {
    const zero = "0001-01-01T00:00:00Z";
    const pend = { id: "zero1", name: "Unlimited", kind: "heartbeat", state: "pending_review", hash: "h3", expiresAt: zero, schedules: [{ type: "interval", everySec: 3600 }] };
    const { page, context } = await open(browser, "/");
    await page.route("**/v1/jobs/zero1", (r) => r.fulfill({ json: pend }));
    await page.route("**/v1/jobs/zero1/runs?*", (r) => r.fulfill({ json: { items: [{ id: "r1", state: "succeeded", scheduledFor: zero, startedAt: "2026-12-28T10:05:00Z", createdAt: zero, triggerSource: "manual" }] } }));
    await page.goto(srv.url + "/jobs/zero1");
    await expect(page.getByTestId("job")).toContainText("No end date");
    await expect(page.getByTestId("job")).not.toContainText("0001");
    await expect(page.getByTestId("run-item")).toContainText("2026-12-28 10:05 UTC");
    await context.close();
  });

  test("P11-05: when approving cannot work here, the button is off with the reason before any click", async ({ browser }) => {
    const pending = { id: "wait2", name: "Blocked job", kind: "heartbeat", state: "pending_review", stateReason: "binding_not_approved", hash: "h2", schedules: [{ type: "interval", everySec: 3600 }] };
    const { page, context } = await open(browser, "/");
    let asked = "";
    await page.route("**/v1/jobs", async (r) => { if (r.request().method() !== "GET") return r.continue(); const res = await r.fetch(); const j = await res.json(); await r.fulfill({ response: res, json: { ...j, items: [...j.items, pending] } }); });
    await page.route("**/v1/jobs/wait2/approve?dryRun=true", (r) => { asked = r.request().url(); return r.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ code: "step_up_required", message: "confirm" }) }); });
    await page.goto(srv.url + "/jobs");
    await page.getByTestId("approve-wait2").click();
    await expect(page.getByTestId("approve-blocked")).toContainText("cannot ask for that yet");
    await expect(page.getByTestId("approve-blocked")).not.toContainText("security level");
    await expect(page.getByTestId("approve-confirm")).toBeDisabled();
    expect(asked).toContain("dryRun=true");
    await context.close();
  });

  for (const [width, scheme] of [[1440, "dark"], [390, "light"], [390, "dark"]]) {
    test(`the list and a job page at ${width} px in ${scheme}: axe, no sideways scroll, touch targets`, async ({ browser }, testInfo) => {
      const { page, context } = await open(browser, "/jobs", width, scheme);
      await expect(page.getByTestId("jb-table")).toBeVisible();
      await noSideways(page);
      await checkA11y(page, testInfo);
      await page.goto(srv.url + "/jobs/" + encodeURIComponent(id));
      await expect(page.getByTestId("job")).toBeVisible();
      await noSideways(page);
      await checkA11y(page, testInfo);
      if (width < 600) for (const b of await page.locator("[data-testid=run-now], [data-testid=pause-open]").all()) expect((await b.boundingBox()).height).toBeGreaterThanOrEqual(36);
      await context.close();
    });
  }
});
