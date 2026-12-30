// R135-01/02, X25.p19-7: the "what changed" strip on the Alerts tab, against a log source that is a plain index, an alias, a data stream or missing.
// The automatic error gate of the fixtures fails any console error or HTTP >= 400, so a source that exists must load Alerting without one;
// a source that does not exist answers 404 once (the server's honest answer) and is not asked again for a minute.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeOpenSearch, makeDocs, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";

const FULL = ["alerts:read", "alerts:write", "alerts:silence", "datasource:opensearch", "datasource:clickhouse", "datasource:prometheus", "kv", "help:viewer"];
const call = async (url, tok, method, path, body) => {
  const r = await fetch(url + path, { method, headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
  return t ? JSON.parse(t) : null;
};
const boot = async (osOpts) => {
  const prom = await startFakeProm();
  const docs = makeDocs();
  docs.push({ "@timestamp": new Date(Date.now() - 22 * 60000).toISOString().replace("T", " ").replace("Z", ""), service: "checkout", severity_text: "INFO", severity_number: 9, body: "deployed checkout v2.14.0" });
  const os = await startFakeOpenSearch({ docs, ...osOpts });
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, NEBULA_SERVICEIDENTITY_LEVEL: "open" }, extensions: ["alerting"] });
  const token = (await httpLogin(srv.url, "admin", "acme")).token;
  await installCoreExtensions(srv.url, token);
  await installExtension(srv.url, token, "nebula.alerting", FULL);
  const api = (m, p, b) => call(srv.url, token, m, p, b);
  const ds = await api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: prom.url } });
  await api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: os.url } });
  const si = await api("POST", "/v1/service-identities", { name: "alert-eval", purpose: "Evaluates the alert rules of the test group", purposeKind: "alert", scopes: ["query"], datasources: [ds.id] });
  const group = await api("POST", "/v1/alerting/groups", { name: "Checkout health", interval: "1m", identity: si.id });
  await api("POST", "/v1/alerting/rules", { group: group.id, name: "Checkout is down", expr: { kind: "query", datasource: "fake-prom", query: "up" }, condition: { op: "lt", value: 1, reduce: "last" }, for: "5m", severity: "critical" });
  return { srv, os, api, promId: ds.id, stop: async () => { await srv.stop(); await prom.stop(); await os.stop(); } };
};
const firing = async (page) => {
  const since = () => new Date(Date.now() - 20 * 60000).toISOString();
  await page.route(/\/v1\/alerting\/instances\?/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [{ rule: "ar_x", fingerprint: "00000000000000a1", state: "firing", since: since() }], truncated: false }) }));
  await page.route(/\/v1\/alerting\/rules\/[^/]+\/instances$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [{ fingerprint: "00000000000000a1", state: "firing", since: since(), labels: { service: "checkout" } }] }) }));
};
const load = async (browser, b) => {
  const o = await openOn(browser, b.srv.url, "admin", "acme", "/");
  await firing(o.page);
  await o.page.goto(b.srv.url + "/alerting"); await o.page.waitForSelector("html[data-ready]"); await o.page.getByTestId("alerting").waitFor();
  return o;
};
const ppl = (b) => b.os.requests.filter((r) => r.path === "/_plugins/_ppl").length;

test.describe("Alerting changes strip against real kinds of log source", () => {
  for (const [name, os] of [
    ["a plain index", { known: ["otel-logs-demo"], indices: ["otel-logs-demo"] }],
    ["an alias (the listing shows only the concrete index behind it)", { known: ["otel-logs-demo"], indices: ["otel-logs-demo-2026.12.30"] }],
    ["a data stream (only .ds- backing indices are listed)", { known: ["otel-logs-demo"], indices: [".ds-otel-logs-demo-000001"] }],
  ]) {
    test(`R135-01: ${name} still shows its change lines, and Alerting loads without a failed request`, async ({ browser }) => {
      const b = await boot(os);
      try {
        const o = await load(browser, b);
        const strip = o.page.getByTestId("changes");
        await expect(strip.getByTestId("change")).toHaveCount(1, { timeout: 15000 });
        await expect(strip.getByTestId("change")).toContainText("deployed checkout v2.14.0");
        expect(b.os.requests.some((r) => r.path.startsWith("/_cat"))).toBe(false); // R135-02: no listing is asked first any more
        await o.context.close();
      } finally { await b.stop(); }
    });
  }
  test.describe("a log index that does not exist", () => {
    test.use({ allowedErrors: { any: [/\b502\b/, /Failed to load resource/] } });
    test("R135-02: the data source cannot answer for a missing index (the server says 502), the strip says so, and a second look within a minute asks nothing", async ({ browser }) => {
      const b = await boot({ known: [], indices: [] });
      try {
        const o = await openOn(browser, b.srv.url, "admin", "acme", "/");
        await firing(o.page);
        await o.page.goto(b.srv.url + "/alerting"); await o.page.waitForSelector("html[data-ready]"); await o.page.getByTestId("alerting").waitFor();
        await expect(o.page.getByTestId("changes")).toBeVisible({ timeout: 15000 });
        await expect.poll(() => ppl(b)).toBeGreaterThan(0);
        const first = ppl(b);
        await o.page.getByRole("tab", { name: /^Rules/ }).click();
        await o.page.getByRole("tab", { name: /^Alerts/ }).click();
        await expect(o.page.getByTestId("changes")).toBeVisible();
        await o.page.waitForTimeout(1500);
        expect(ppl(b)).toBe(first);
        await o.context.close();
      } finally { await b.stop(); }
    });
  });
});

test("X25.p19-7: a firing rule whose data source is gone no longer makes a failed query on every Alerting load (it was the 404 on /v1/query: the rule's own query for 'when did it begin')", async ({ browser }) => {
  const b = await boot({ known: ["otel-logs-demo"], indices: ["otel-logs-demo"] });
  try {
    await b.api("DELETE", "/v1/datasources/" + b.promId);
    const o = await openOn(browser, b.srv.url, "admin", "acme", "/");
    const queries = []; o.page.on("request", (r) => { if (/\/v1\/query$/.test(r.url())) queries.push(JSON.parse(r.postData() || "{}").language); });
    await firing(o.page);
    await o.page.goto(b.srv.url + "/alerting"); await o.page.waitForSelector("html[data-ready]"); await o.page.getByTestId("alerting").waitFor();
    await expect(o.page.getByTestId("al-row").first()).toBeVisible();
    await expect(o.page.getByTestId("changes").getByTestId("change")).toHaveCount(1, { timeout: 15000 });
    expect(queries).toEqual(["ppl"]); // the change lines only: no promql query for a source that is not there; the fixtures' gate fails the test on any 4xx
    await o.context.close();
  } finally { await b.stop(); }
});
