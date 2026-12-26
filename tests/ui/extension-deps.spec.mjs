// X15 extension dependencies and extension points, through the real server and browser: an extension that depends on
// another is refused until the install plan is followed, the contribution reaches the owner's page, and removing the
// dependency needs the cascade confirmation. Own server: installing and blocking extensions changes the tenant.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { axePath } from "../harness/a11y.mjs";
import { captureRoots } from "../e2e/lib.mjs";

const OWNER = "nebula.points-owner", CONTRIB = "nebula.points-contributor";

const api = (srv, token) => async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await r.text();
  let json; try { json = JSON.parse(text); } catch { /* 204 */ }
  return { status: r.status, body: json };
};

const open = async (browser, srv, path) => {
  const { storageState, token } = await httpLogin(srv.url, "admin", "acme");
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  await page.goto(srv.url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context };
};

test.describe("extension dependencies and points", () => {
  let srv, call, token;
  test.beforeAll(async () => {
    srv = await startServer({ extensions: ["points-owner", "points-contributor"] });
    ({ token } = await httpLogin(srv.url, "admin", "acme"));
    call = api(srv, token);
  });
  test.afterAll(async () => { await srv?.stop(); });

  test("refused without its dependency, accepted through the install plan, delivered to the owner, cascade needs confirmation", async ({ browser, a11y }) => {
    // 1. installing the contributor alone is refused and says what to install
    let r = await call("POST", "/v1/extensions", { id: CONTRIB, allowUnsigned: true });
    expect(r.status).toBe(409);
    expect(r.body.code).toBe("dependencies_required");
    expect(JSON.stringify(r.body.details)).toContain(OWNER);
    expect((await call("GET", "/v1/extensions")).body.items).toHaveLength(0);

    // 2. the plan lists dependencies first, pins source and digest, and carries the token
    const plan = (await call("POST", "/v1/extensions/plan", { action: "install", id: CONTRIB })).body;
    expect(plan.ok).toBe(true);
    expect(plan.steps.map((s) => s.id)).toEqual([OWNER, CONTRIB]);
    expect(plan.steps[0]).toMatchObject({ action: "install", source: "local", trust: "builtin" });
    expect(plan.steps[0].digest).toMatch(/^manifest-sha256:/);
    expect(plan.confirm).toMatch(/^plan-/);

    // 3. a wrong token is refused, the right one installs both (blocked, no grants)
    r = await call("POST", "/v1/extensions", { id: CONTRIB, allowUnsigned: true, withDependencies: true, confirm: "plan-0000" });
    expect(r.status).toBe(409);
    r = await call("POST", "/v1/extensions", { id: CONTRIB, allowUnsigned: true, withDependencies: true, confirm: plan.confirm });
    expect(r.status).toBe(201);
    const installed = (await call("GET", "/v1/extensions")).body.items;
    expect(installed.map((e) => [e.id, e.policy])).toEqual([[CONTRIB, "blocked"], [OWNER, "blocked"]]);

    // 4. approving the contributor over a blocked dependency is refused; with withDependencies the owner is raised too
    r = await call("PATCH", "/v1/extensions/" + CONTRIB, { policy: "default-on" });
    expect(r.status).toBe(409);
    expect(r.body.code).toBe("policy_conflict");
    r = await call("PATCH", "/v1/extensions/" + CONTRIB, { policy: "default-on", withDependencies: true });
    expect(r.status).toBe(200);
    expect((await call("GET", "/v1/extensions/" + OWNER)).body.policy).toBe("default-on");

    // 5. the dependency view and the point registry
    const info = (await call("GET", `/v1/extensions/${CONTRIB}/dependencies`)).body;
    expect(info.dependencies).toMatchObject([{ id: OWNER, installed: true, satisfied: true, optional: false }]);
    expect(info.contributesTo).toEqual(["sample.greeting"]);
    const owner = (await call("GET", `/v1/extensions/${OWNER}/dependencies`)).body;
    expect(owner.dependents.map((d) => d.id)).toEqual([CONTRIB]);
    expect(owner.providesPoints.map((p) => p.id)).toEqual(["sample.greeting"]);
    const pts = (await call("GET", "/v1/extension-points")).body.items;
    expect(pts).toHaveLength(1);
    expect(pts[0].contributions.map((c) => c.data.id)).toEqual(["hello", "loud"]);

    // 6. the owner's page shows the contributions, one of them through the implementation the contributor attached at runtime
    const { page, context } = await open(browser, srv, "/points-owner");
    await expect(page.getByTestId("greeting-count")).toContainText("2 greeting(s) from 1 extension(s), point version 1.0.0");
    await expect(page.getByTestId("greeting-hello")).toContainText("Hello from the contributor (cheerful");
    await expect(page.getByTestId("greeting-loud")).toContainText("QUIET PLEASE! (loud");
    await a11y(page);
    await context.close();

    // 7. blocking the owner while the contributor needs it is refused, then needs the exact confirmation
    r = await call("PATCH", "/v1/extensions/" + OWNER, { policy: "blocked" });
    expect(r.status).toBe(409);
    expect(r.body.code).toBe("has_dependents");
    r = await call("PATCH", "/v1/extensions/" + OWNER, { policy: "blocked", cascade: true, confirm: "wrong" });
    expect(r.body.code).toBe("confirmation_required");
    const token2 = (await call("POST", "/v1/extensions/plan", { action: "disable", id: OWNER, cascade: true })).body.confirm;
    r = await call("PATCH", "/v1/extensions/" + OWNER, { policy: "blocked", cascade: true, confirm: token2 });
    expect(r.status).toBe(200);
    expect((await call("GET", "/v1/extensions/" + CONTRIB)).body.policy).toBe("blocked");
    expect((await call("GET", "/v1/extension-points")).body.items).toHaveLength(0);

    // 8. every decision above is in the audit log
    const audit = (await call("GET", "/v1/audit?limit=100")).body.items.map((e) => e.action + ":" + e.outcome);
    expect(audit).toEqual(expect.arrayContaining(["extension.install:ok", "extension.install:failed", "extension.policy:ok", "extension.policy:failed"]));
  });
});
