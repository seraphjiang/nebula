// R27-01b: Home reads the server's stored connection health and never probes a backend on load.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { Home, toHealth } from "../../shell/views/home";
import { fakeApi, mountShadow, click, settle } from "./harness";

const ds = [{ id: "ds_1", name: "logs", type: "opensearch", default: true }, { id: "ds_2", name: "billed", type: "cloudwatch" }];
const healthBody = { intervalSeconds: 300, items: [
  { id: "ds_1", type: "opensearch", status: "ok", checkedAt: new Date(Date.now() - 120000).toISOString() },
  { id: "ds_2", type: "cloudwatch", status: "skipped", reason: "metered" }] };

test("loading Home reads GET /v1/datasources/health and makes no POST (no probe, no test call), for every user", async () => {
  for (const isAdmin of [true, false]) {
    const api = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": healthBody, "GET /v1/extensions": { items: [] } });
    const m = await mountShadow(<Home items={[]} name="Una" navigate={() => {}} api={api} isAdmin={isAdmin} hasQuery />);
    await settle();
    assert.deepEqual(api.calls.filter((c) => c.method !== "GET"), [], "a page load must not start backend work");
    assert.equal(api.calls.filter((c) => c.path === "/v1/datasources/health").length, 1);
    assert.match(m.q('[data-testid="ds-logs"]').textContent!, /Connected · checked 2 min ago/);
    assert.match(m.q('[data-testid="ds-billed"]').textContent!, /billed per call/);
    m.unmount();
  }
});

test("a user without the query scope does not even read the health record", async () => {
  const api = fakeApi({ "GET /v1/datasources": { items: ds } });
  const m = await mountShadow(<Home items={[]} name="Una" navigate={() => {}} api={api} isAdmin={false} hasQuery={false} />);
  await settle();
  assert.equal(api.calls.some((c) => c.path === "/v1/datasources/health"), false);
  m.unmount();
});

test("Check connections is an admin's explicit refresh: one POST per click, a 429 shows the stored results", async () => {
  let n = 0;
  const api = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": healthBody, "GET /v1/extensions": { items: [] },
    "POST /v1/datasources/health/refresh": () => { if (++n > 1) throw new ApiError(429, "rate_limited", "connections were checked a moment ago"); return { items: [], intervalSeconds: 300, refreshing: true }; } });
  const m = await mountShadow(<Home items={[]} name="Una" navigate={() => {}} api={api} isAdmin hasQuery />);
  const btn = () => m.q<HTMLButtonElement>('[data-testid="home-check-connections"]');
  assert.equal(api.calls.filter((c) => c.method === "POST").length, 0);
  await click(btn());
  assert.equal(api.calls.filter((c) => c.method === "POST").length, 1);
  assert.equal(api.calls.some((c) => c.path.endsWith("/test")), false, "no per datasource test call");
  m.unmount();
  const api2 = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": healthBody, "GET /v1/extensions": { items: [] },
    "POST /v1/datasources/health/refresh": () => { throw new ApiError(429, "rate_limited", "connections were checked a moment ago"); } });
  const m2 = await mountShadow(<Home items={[]} name="Una" navigate={() => {}} api={api2} isAdmin hasQuery />);
  await click(m2.q('[data-testid="home-check-connections"]'));
  assert.match(m2.q('[data-testid="home-refresh-note"]').textContent!, /Checked a moment ago/);
  m2.unmount();
});

test("toHealth maps the API statuses", () => {
  assert.deepEqual(toHealth({ id: "a", status: "error", message: "boom" }), { state: "fail", message: "boom", at: undefined });
  assert.deepEqual(toHealth({ id: "a", status: "unknown" }), { state: "unknown" });
});
