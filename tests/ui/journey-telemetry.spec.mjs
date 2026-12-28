// X33.2 journey telemetry (docs/TRACE.md, docs/REPLAY.md): the shell and the Trace extension record steps (route, search, open a trace) with what
// they expected and what happened.
//   local  (the test mode default): steps are kept in this tab only, readable through window.nebula.diagnostics.journeys(), and nothing is sent
//   off    (production default):    nothing is recorded, the lazy chunk is never loaded, no request goes to /v1/journeys
//   server (operator choice):       redacted steps reach POST /v1/journeys and are stored per person; canary values never reach the store
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeTraces, T1 } from "../harness/faketrace.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });

async function boot(env) {
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, ...env }, extensions: ["trace"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.trace", ["datasource:*", "kv", "agent:contribute"]);
  await installCoreExtensions(srv.url, token);
  const api = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  return { srv, api, token };
}
const journeys = (page) => page.evaluate(() => window.nebula.diagnostics.journeys());
const posts = (page) => { const seen = []; page.on("request", (r) => { if (r.url().includes("/v1/journeys") && r.method() === "POST") seen.push(r.url()); }); return seen; };
async function useTraces(page) {
  await page.getByTestId("search").click();
  await expect(page.getByTestId("search-status")).toContainText("3 traces");
  await page.getByTestId("trace-open-2").click();
  await expect(page.getByTestId("trace-page")).toBeVisible();
}

test.describe("journey telemetry", () => {
  let fake;
  test.beforeAll(async () => { fake = await startFakeTraces(); });
  test.afterAll(async () => { await fake?.stop(); });

  test("local mode (the default in test mode): steps are recorded in the tab and nothing is sent", async ({ browser }) => {
    const env = await boot({});
    try {
      await env.api("POST", "/v1/datasources", { name: "fake-traces", type: "opensearch", config: { baseUrl: fake.url } });
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/traces");
      const sent = posts(page);
      await page.getByTestId("traces").waitFor();
      await useTraces(page);
      const js = await journeys(page);
      expect(js.length).toBe(1);
      const steps = js[0].steps;
      const by = (f) => steps.filter(f);
      // the shell's own steps: the first page load, then the navigation to the trace
      expect(by((s) => s.action.kind === "load")[0]).toMatchObject({ route: "/traces", action: { target: "nav:nebula.trace" }, outcome: "ok", expected: { kind: "route", value: "/traces" }, observed: { kind: "route", value: "/traces" } });
      expect(by((s) => s.action.kind === "navigate").at(-1)).toMatchObject({ route: "/traces/:id", params: { id: "id-hash" } });
      // the extension's own steps, with what it expected and what it saw
      const search = by((s) => s.action.target === "search")[0];
      expect(search).toMatchObject({ action: { kind: "click", classHint: "read" }, expected: { kind: "count", value: "some" }, observed: { kind: "count", value: "some" }, outcome: "ok", ext: { id: "nebula.trace" } });
      expect(by((s) => s.action.target === "trace-open")).toHaveLength(1);
      // steps never carry the trace id, a title or a value
      expect(JSON.stringify(js)).not.toContain(T1);
      expect(sent).toEqual([]);
      await expect(page.getByTestId("journey-indicator")).toBeHidden(); // nothing leaves the tab in local mode, so no indicator
      await context.close();
    } finally { await env.srv.stop(); }
  });

  test("off mode (the production default): nothing is recorded, nothing is sent, the server refuses a batch", async ({ browser }) => {
    const env = await boot({ NEBULA_JOURNEY_MODE: "off" });
    try {
      await env.api("POST", "/v1/datasources", { name: "fake-traces", type: "opensearch", config: { baseUrl: fake.url } });
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/traces");
      const sent = posts(page);
      const requested = [];
      page.on("request", (r) => requested.push(r.url()));
      await page.getByTestId("traces").waitFor();
      await useTraces(page);
      expect(await journeys(page)).toEqual([]);
      expect(sent).toEqual([]);
      expect(requested.filter((u) => u.includes("/v1/journeys"))).toEqual([]);
      const boot = await page.evaluate(async () => (await (await fetch("/v1/boot")).json()).ui.journey);
      expect(boot).toEqual({ mode: "off" });
      // the server refuses a batch by itself, even from a hand made client
      const r = await env.api("POST", "/v1/journeys", { schema: "1", journey: { id: "01JGZ4M6Q8X3W5N7P9R2T4V6AB", startedAt: new Date().toISOString(), session: "abcdefghijklmnop12" }, steps: [] });
      expect([403, 404]).toContain(r.status);
      await context.close();
    } finally { await env.srv.stop(); }
  });

  test("server mode: redacted steps are stored for the person, canaries never appear, the person can pause", async ({ browser }) => {
    const env = await boot({ NEBULA_JOURNEY_MODE: "server" });
    try {
      await env.api("POST", "/v1/datasources", { name: "fake-traces", type: "opensearch", config: { baseUrl: fake.url } });
      const CANARY = "CANARYSECRETVALUE";
      // canaries in a query parameter, in a parameter with a banned name and in the fragment
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", `/traces?q=${CANARY}&from=now-1h&to=now&token=${CANARY}TOKEN#access_token=${CANARY}FRAG`);
      await page.getByTestId("traces").waitFor();
      await expect(page.getByTestId("journey-indicator")).toBeVisible();
      await expect(page.getByTestId("journey-indicator")).toHaveText("Activity recording on");
      const t = page.getByTestId("filters-toggle");
      if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
      await page.getByTestId("f-service").fill(CANARY + "TYPED");
      await page.getByTestId("search").click(); // matches nothing: the typed text must still never be recorded
      await page.getByTestId("f-service").fill("");
      await useTraces(page);
      await page.evaluate(() => window.dispatchEvent(new Event("pagehide")));
      // the batches reach the server (the shell flushes on a timer, on pagehide and when 20 steps are queued)
      let list;
      await expect.poll(async () => { list = (await page.evaluate(async () => (await fetch("/v1/journeys")).json())).items; return list.length; }, { timeout: 15000 }).toBeGreaterThan(0);
      const one = await page.evaluate(async (id) => (await fetch("/v1/journeys/" + id)).json(), list[0].id);
      expect(one.user).toBeTruthy();
      expect(one.mode).toBe("server");
      expect(one.steps.length).toBeGreaterThan(2);
      expect(one.trust).toBe("client-claimed"); // R48-01: nothing is labelled shell until extension bound tokens exist
      expect(one.steps.every((s) => s.source === "client-claimed")).toBe(true);
      expect(one.steps.some((s) => s.ext?.id === "nebula.trace")).toBe(true);
      expect(one.steps.find((s) => s.action.kind === "load").action.target).toBe("nav:nebula.trace");
      // the registered range parameters are kept, the unregistered ones are only named
      const load = one.steps.find((s) => s.action.kind === "load");
      expect(load.params).toMatchObject({ from: "now-1h", to: "now" });
      expect(load.paramsDropped).toEqual(expect.arrayContaining(["q", "token"]));
      // no canary anywhere in what the server holds
      expect(JSON.stringify(one)).not.toContain(CANARY);
      expect(JSON.stringify(list)).not.toContain(CANARY);
      expect(JSON.stringify(one)).not.toContain(T1);
      // another person cannot read it; an admin of the tenant can, through the API
      const other = await httpLogin(env.srv.url, "viewer", "acme");
      const r = await fetch(env.srv.url + "/v1/journeys/" + list[0].id, { headers: { Authorization: "Bearer " + other.token } });
      expect(r.status).toBe(404);
      // pause: the badge changes, the server drops further batches
      await page.getByTestId("journey-indicator").click();
      await expect(page.getByTestId("journey-indicator")).toHaveText("Recording paused");
      const before = (await page.evaluate(async (id) => (await fetch("/v1/journeys/" + id)).json(), list[0].id)).steps.length;
      await page.goBack(); // a navigation and a search while paused
      await page.getByTestId("search").click();
      await expect(page.getByTestId("search-status")).toContainText("3 traces");
      await page.waitForTimeout(2500);
      const after = (await page.evaluate(async (id) => (await fetch("/v1/journeys/" + id)).json(), list[0].id)).steps.length;
      expect(after).toBe(before);
      await context.close();
    } finally { await env.srv.stop(); }
  });
});
