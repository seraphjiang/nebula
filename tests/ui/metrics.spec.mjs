// M8.7 Metrics extension (nebula.metrics), driven through the UI and through commands (ext.nebula.metrics.*).
//   - fake-backed suite: always runs, against a fake Prometheus (tests/harness/fakeprom.mjs)
//   - dev stack suite: NEBULA_DEVDATA=1, against the live local Prometheus with backfilled demo metrics (docs/DEVDATA.md, port 19090),
//     registered through the operator setting NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, runAgent, openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeOpenSearch, makeDocs } from "../harness/fakedata.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const X = (name) => `ext.nebula.metrics.${name}`;
const SUM = "sum by (service) (rate(http_requests_total[5m]))";

async function boot(env) {
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, ...env }, extensions: ["metrics"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.metrics", ["datasource:*", "kv", "agent:contribute"]);
  await installCoreExtensions(srv.url, token); // the required core extensions (Data sources page), as provisioning installs them
  const api = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  return { srv, api };
}
const open = async (browser, srv, path = "/metrics", role = "admin") => { const o = await openOn(browser, srv.url, role, "acme", path); if (path.startsWith("/metrics")) await o.page.getByTestId("metrics").waitFor(); return o; };
const state = async (page) => (await runCommand(page, X("get-state"))).result;
// X24.3: query A opens as the builder; typing PromQL means choosing "Edit as PromQL" first (a pasted PromQL in the builder's shape stays in the builder)
const type = async (page, id, text) => {
  const box = page.getByTestId(`query-text-${id}`);
  if (id === "A" && !(await box.count())) await page.getByTestId("edit-promql").click();
  await box.fill(text);
};
// Step, unit, chart type and the query type live under Options
const options = async (page) => { if (!(await page.getByTestId("unit-select").count())) await page.getByTestId("options").click(); };
async function drag(page, from, to) {
  const b = await page.getByTestId("plot").boundingBox();
  await page.mouse.move(b.x + b.width * from, b.y + b.height / 2);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width * ((from + to) / 2), b.y + b.height / 2, { steps: 4 });
  await page.mouse.move(b.x + b.width * to, b.y + b.height / 2, { steps: 4 });
  await page.mouse.up();
}

test.describe("Metrics (fake Prometheus)", () => {
  let env, fake;
  test.beforeAll(async () => { fake = await startFakeProm(); env = await boot(); await env.api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: fake.url } }); });
  test.afterAll(async () => { await env?.srv.stop(); await fake?.stop(); });

  test("X25.dr-2: Metrics shows the deploys found in the logs near this time (from the logs data source), nothing when there is no logs source", async ({ browser, a11y }) => {
    const none = await open(browser, env.srv);
    await expect(none.page.getByTestId("metrics-chart")).toBeVisible();
    await expect(none.page.getByTestId("changes-none")).toContainText("There is no logs data source"); // only a Prometheus data source: said, not hidden
    await none.context.close();
    const docs = makeDocs();
    // no service filter: the strip asks about every service (X25.p13-3), it never takes the first series on its own
    for (const service of ["frontend", "checkout", "payment", "inventory", "auth"]) docs.push({ "@timestamp": new Date(Date.now() - 25 * 60000).toISOString().replace("T", " ").replace("Z", ""), service, severity_text: "INFO", severity_number: 9, body: "Release v2.14.0 rolled out", trace_id: null, span_id: "0000000000000001", host: service + "-1", attributes: {} });
    const os = await startFakeOpenSearch({ docs });
    try {
      await env.api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: os.url } });
      const { page, context } = await open(browser, env.srv);
      await expect(page.getByTestId("metrics-chart")).toBeVisible();
      const strip = page.getByTestId("changes");
      await expect(strip).toBeVisible();
      await expect(strip.getByTestId("changes-coverage")).toHaveText("Changes for all services");
      await expect(strip.getByTestId("change").first()).toContainText("Release v2.14.0 rolled out"); // any case: the words are matched in lower case
      await a11y(page);
      await context.close();
    } finally { await os.stop(); }
  });

  test("p21a: a query-rate refusal (429, Retry-After 3) from the query API shows Try again in Ns (the page calls the API through fetch)", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 429, contentType: "application/json", headers: { "Retry-After": "3" }, body: JSON.stringify({ code: "rate_limited", message: "Too many queries" }) }));
    await page.getByTestId("run").click();
    const retry = page.getByTestId("retry");
    await expect(retry).toBeDisabled({ timeout: 10000 });
    await expect(page.getByTestId("retry-wait")).toContainText(/Available in [123]s/);
    await expect(retry).toBeEnabled({ timeout: 8000 });
    await context.close();
  });

  test("run a range query: chart with a series per service, legend toggles, tooltip, data table, status; accessible in both themes", async ({ browser, a11y }, testInfo) => {
    const { page, context } = await open(browser, env.srv);
    // a fresh Metrics page already runs `up`
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await type(page, "A", SUM);
    await page.getByTestId("run").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await expect(page.getByTestId("status")).toContainText("3 series");
    await expect(page.locator("[data-testid=metrics-chart] .nbc-line")).toHaveCount(3);
    const legend = page.getByTestId("legend");
    for (const s of ["frontend", "checkout", "payment"]) await expect(legend).toContainText(s);
    // hide one series through the legend
    await legend.getByRole("button", { name: /checkout/ }).click();
    await expect(page.locator("[data-testid=metrics-chart] .nbc-line")).toHaveCount(2);
    await legend.getByRole("button", { name: /checkout/ }).click();
    // crosshair and tooltip
    const b = await page.getByTestId("plot").boundingBox();
    await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2);
    await expect(page.getByTestId("tooltip")).toContainText("frontend");
    await expect(page.getByTestId("crosshair")).toHaveCount(1); // a zero-width line is not "visible" to Playwright
    // the table fallback carries the numbers
    await page.getByTestId("table-toggle").click();
    expect(await page.locator("[data-testid=data-table] tbody tr").count()).toBeGreaterThan(10);
    // The kit sets its transition durations to 0 under reduced motion. Without it axe can sample colours in the middle of the 120 ms
    // theme transition after the switch to dark (intermittent color-contrast failures on the outline buttons).
    await page.emulateMedia({ reducedMotion: "reduce" });
    await a11y(page);
    await runCommand(page, "theme.mode", { mode: "dark" });
    await a11y(page);
    await runCommand(page, "theme.mode", { mode: "light" });
    await context.close();
    void testInfo;
  });

  test("diagnostics, metric and label completions, and label values for the metric in front of the brace", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await type(page, "A", "rate(http_requests_total[])");
    await expect(page.getByTestId("diagnostics-A")).toContainText("needs a duration");
    await expect(page.getByTestId("query-text-A")).toHaveAttribute("aria-invalid", "true");
    // metric names come from the datasource (labelValues of __name__) and reach the completions
    await type(page, "A", "http_");
    await expect(page.getByTestId("completions").getByRole("button", { name: "http_requests_total" })).toBeVisible();
    // label names, then values of that label for that metric, fetched from the datasource
    await page.getByTestId("query-text-A").fill('http_requests_total{service="');
    await expect(page.getByTestId("value-suggestions")).toContainText("frontend");
    await page.getByTestId("value-suggestions").getByRole("button", { name: "checkout" }).click();
    await expect(page.getByTestId("query-text-A")).toHaveValue('http_requests_total{service="checkout');
    const req = fake.requests.filter((r) => r.path === "/api/v1/label/service/values").pop();
    expect(req.match).toEqual(["http_requests_total"]);
    // the metric browser inserts a name
    await page.getByTestId("metric-browser").locator("summary").click();
    await page.getByTestId("query-text-A").fill("");
    await page.getByTestId("metric-process_cpu_usage").click();
    await expect(page.getByTestId("query-text-A")).toHaveValue("process_cpu_usage");
    await context.close();
  });

  test("instant mode shows the latest value per series with units; step and unit controls reach the query", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await type(page, "A", "process_cpu_usage");
    await options(page);
    await page.getByTestId("unit-select").selectOption("percentunit");
    await page.getByTestId("mode-instant").click();
    await page.getByTestId("run").click();
    await expect(page.getByTestId("instant")).toBeVisible();
    await expect(page.getByTestId("instant")).toContainText("%");
    expect(fake.requests.filter((r) => r.path === "/api/v1/query" && r.form.query === "process_cpu_usage").length).toBeGreaterThan(0);
    await page.getByTestId("mode-range").click();
    await options(page);
    await page.getByTestId("step-select").selectOption("1m");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    const r = fake.requests.filter((q) => q.path === "/api/v1/query_range").pop();
    expect(r.form.step).toBe("60");
    await expect(page.locator("[data-testid=metrics-chart] .nbc-tick").first()).toContainText("%");
    await context.close();
  });

  test("two queries A and B share one chart and legend; removing one renames the rest", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await type(page, "A", "up");
    await page.getByTestId("add-query").click();
    await type(page, "B", "sum(rate(http_requests_total[5m]))");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("status")).toContainText("2 series");
    await expect(page.getByTestId("legend")).toContainText("A: ");
    await expect(page.getByTestId("legend")).toContainText("B: ");
    await page.getByTestId("remove-A").click();
    await expect(page.getByTestId("query-text-A")).toHaveValue("sum(rate(http_requests_total[5m]))");
    await expect(page.getByTestId("query-B")).toHaveCount(0);
    await context.close();
  });

  test("drag on the chart zooms to that range and runs again; Reset zoom goes back; keyboard selection works too", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await type(page, "A", SUM);
    await page.getByTestId("run").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    const before = (await state(page)).range;
    expect(before).toEqual({ from: "now-1h", to: "now" });
    const n = fake.requests.length;
    await drag(page, 0.25, 0.6);
    await expect(page.getByTestId("reset-zoom")).toBeVisible();
    const z = (await state(page)).range;
    expect(Date.parse(z.to) - Date.parse(z.from)).toBeLessThan(3600000 * 0.5);
    const last = fake.requests.slice(n).filter((r) => r.path === "/api/v1/query_range").pop();
    expect(Number(last.form.end) - Number(last.form.start)).toBeLessThan(1800);
    await page.getByTestId("reset-zoom").click();
    await expect(page.getByTestId("reset-zoom")).toHaveCount(0);
    expect((await state(page)).range).toEqual(before);
    // keyboard: arrows move the crosshair, Enter twice selects a range
    await page.locator(".nbc-plot").focus();
    await page.keyboard.press("Home"); await page.keyboard.press("Enter");
    for (let i = 0; i < 20; i++) await page.keyboard.press("ArrowRight");
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("reset-zoom")).toBeVisible();
    await context.close();
  });

  test("states: error from the backend, empty result, no datasource-free crash, loading", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    await type(page, "A", "boom");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("error")).toContainText("parse error");
    await expect(page.getByTestId("query-text-A")).toHaveValue("boom"); // nothing lost
    await type(page, "A", "nothing_here");
    await page.getByTestId("run").click();
    await expect(page.getByText("No data")).toBeVisible();
    await type(page, "A", "up");
    await page.getByTestId("add-query").click();
    await type(page, "B", "boom");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("partial-error")).toContainText("B:"); // A still charts
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await context.close();
  });

  test("commands drive the page: query, mode, range, step, unit, run, zoom, copy PromQL, share link, save (confirmed), open, delete", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    const cmds = (await describe(page)).commands.map((c) => c.id);
    expect(cmds).toEqual(expect.arrayContaining([X("set-query"), X("run"), X("set-range"), X("get-state"), X("zoom"), X("share-link"), X("copy-promql"), X("save-query"), X("add-query"), X("promql_query")]));
    expect((await runCommand(page, X("set-query"), { text: SUM })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now-6h", to: "now" })).ok).toBe(true);
    expect((await runCommand(page, X("set-range"), { from: "now", to: "now-6h" })).ok).toBe(false);
    expect((await runCommand(page, X("set-step"), { step: "banana" })).ok).toBe(false);
    expect((await runCommand(page, X("set-step"), { step: "5m" })).ok).toBe(true);
    expect((await runCommand(page, X("set-unit"), { unit: "reqps" })).ok).toBe(true);
    expect((await runCommand(page, X("set-unit"), { unit: "furlongs" })).ok).toBe(false);
    expect((await runCommand(page, X("set-query"), { text: "x", id: "Z" })).ok).toBe(false); // schema: A to F
    const ran = await runCommand(page, X("run"));
    expect(ran.result.status, JSON.stringify(ran)).toBe("ok");
    expect(ran.result.series.map((s) => s.name).sort()).toEqual(["{service=\"checkout\"}", "{service=\"frontend\"}", "{service=\"payment\"}"]);
    expect(ran.result.series[0]).toMatchObject({ points: expect.any(Number), min: expect.any(Number), max: expect.any(Number), last: expect.any(Number) });
    // the page shows what the command did and keeps it when navigating inside the app
    await runCommand(page, "nav.go", { path: "/metrics" });
    await page.getByTestId("metrics").waitFor();
    await expect(page.getByTestId("compiled-promql")).toHaveText(SUM); // PromQL in the builder's shape opens as the builder
    await expect(page.getByTestId("status")).toContainText("3 series");
    // zoom by command
    const t1 = Date.now() - 3 * 3600000;
    expect((await runCommand(page, X("zoom"), { from: new Date(t1).toISOString(), to: new Date(t1 + 600000).toISOString() })).result.zoomLevel).toBe(1);
    expect((await runCommand(page, X("reset-zoom"))).result.zoomLevel).toBe(0);
    expect((await runCommand(page, X("copy-promql"))).result.promql).toBe(SUM);
    const link = (await runCommand(page, X("share-link"))).result.link;
    expect(link).toMatch(/^\/metrics\?/);
    expect(link).toContain("step=5m");
    // save needs a person; the owner is recorded and shown
    expect((await runWithPerson(page, X("save-query"), { name: "Req rate" })).ok).toBe(true);
    await expect(page.getByTestId("saved-Req_rate")).toBeVisible();
    await expect(page.getByTestId("owner-Req_rate")).toContainText("by ");
    await runCommand(page, X("set-query"), { text: "up" });
    expect((await runCommand(page, X("open-saved"), { id: "Req rate" })).result.queries[0].text).toBe(SUM);
    await page.goto(link); await page.getByTestId("metrics").waitFor();
    await expect(page.getByTestId("compiled-promql")).toHaveText(SUM);
    expect((await state(page)).step).toBe("5m");
    await page.getByRole("button", { name: "Delete Req rate" }).click();
    await expect(page.getByTestId("saved-Req_rate")).toHaveCount(0);
    await context.close();
  });

  test("X24.3 the builder and the shared range through commands; the page opens on a chart; bad input is refused in plain words", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    const first = (await runCommand(page, X("get-state"))).result;
    expect(first.queryMode).toBe("builder");
    expect(first.range).toEqual({ from: "now-1h", to: "now" });
    expect(first.rangeLinked).toBe(true);
    const t = await runCommand(page, X("set-builder"), { template: "request-rate" });
    expect(t.result.queries[0].text).toBe(SUM);
    expect((await runCommand(page, X("set-builder"), { template: "nope" })).ok).toBe(false);
    const f = await runCommand(page, X("set-builder"), { filters: [{ label: "service", value: "checkout" }], by: [] , agg: "avg" });
    expect(f.result.queries[0].text).toBe('avg (rate(http_requests_total{service="checkout"}[5m]))');
    expect(f.result.builder.plain).toBe("rate of http_requests_total, averaged across all series, where service is checkout");
    const bad = await runCommand(page, X("set-builder"), { fn: "p95" });
    expect(bad.ok).toBe(false); expect(bad.message).toContain("histogram");
    expect((await runCommand(page, X("set-builder"), { metric: "x{y}" })).ok).toBe(false);
    expect((await runCommand(page, X("set-builder"), { filters: [{ label: "a b", value: "x" }] })).ok).toBe(false);
    const r = await runCommand(page, X("run"));
    expect(r.result.status).toBe("ok");
    const own = await runCommand(page, X("set-range"), { from: "now-15m", to: "now", linked: false });
    expect(own.result).toMatchObject({ rangeLinked: false, range: { from: "now-15m", to: "now" } });
    expect((await runCommand(page, X("set-builder"), { queryMode: "promql" })).result.queryMode).toBe("promql");
    expect((await runCommand(page, X("set-builder"), { queryMode: "builder" })).ok).toBe(true); // the PromQL still has the builder's shape
    await runCommand(page, X("set-query"), { text: "up + 1" });
    expect((await runCommand(page, X("get-state"))).result.queryMode).toBe("promql");
    expect((await runCommand(page, X("set-builder"), { queryMode: "builder" })).ok).toBe(false);
    await context.close();
  });

  test("a bad share link is ignored field by field and never runs anything", async ({ browser }) => {
    const n = fake.requests.length;
    const { page, context } = await open(browser, env.srv, "/metrics?mode=sideways&from=yesterday&to=now&step=banana&unit=furlongs&kind=pie&q=up");
    await expect(page.getByTestId("compiled-promql")).toHaveText("up");
    const s = await state(page);
    expect(s).toMatchObject({ mode: "range", range: { from: "now-1h", to: "now" }, step: "auto", unit: "auto", kind: "line" });
    expect(fake.requests.slice(n).filter((r) => r.path.endsWith("/query_range"))).toEqual([]);
    await context.close();
  });

  test("a scripted model, seeing only the page context and commands, answers 'which service has the most traffic'", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    const out = await runAgent(page, (c, m) => {
      const ids = c.commands.map((x) => x.id);
      for (const need of [X("set-query"), X("run")]) if (!ids.includes(need)) throw new Error("the page did not offer " + need);
      if (!m.results[X("set-query")]) return { command: X("set-query"), input: { text: SUM } };
      if (!m.results[X("set-mode")]) return { command: X("set-mode"), input: { mode: "instant" } };
      if (!m.results[X("run")]) return { command: X("run") };
      const best = [...m.results[X("run")].series].sort((a, b) => b.last - a.last)[0];
      return { done: true, answer: best.name };
    });
    expect(out.answer).toBe('{service="payment"}');
    expect(out.trace.map((t) => t.command)).toEqual([X("set-query"), X("set-mode"), X("run")]);
    // the PromQL tool is a command too (read-only, runs by itself) and returns a summary
    const t = await runCommand(page, X("promql_query"), { expr: "up", mode: "instant" });
    expect(t.ok, JSON.stringify(t)).toBe(true);
    expect(t.result).toMatchObject({ seriesCount: 1, mode: "instant", datasource: "fake-prom" });
    expect((await runCommand(page, X("promql_query"), { expr: "boom" })).ok).toBe(false);
    expect((await runCommand(page, X("promql_query"), { expr: "up", datasource: "nope" })).ok).toBe(false);
    await context.close();
  });

  test("saved queries: 'only me' stays private (another user does not see it), workspace ones show their owner; a viewer's query is refused plainly", async ({ browser }) => {
    const a = await open(browser, env.srv);
    await type(a.page, "A", "up");
    await expect(a.page.getByTestId("save-name")).toHaveCount(0); // saved queries stay folded until there is one
    await a.page.getByTestId("saved-toggle").click();
    await a.page.getByTestId("save-name").fill("Private one");
    await a.page.getByTestId("save").click();
    await expect(a.page.getByTestId("saved-Private_one")).toBeVisible();
    await type(a.page, "A", "process_cpu_usage");
    await a.page.getByTestId("save-name").fill("Shared one");
    await a.page.locator('select[aria-label="Who can see it"]').selectOption("tenant");
    await a.page.getByTestId("save").click();
    await expect(a.page.getByTestId("saved-Shared_one")).toBeVisible();
    const v = await open(browser, env.srv, "/metrics", "viewer");
    await expect(v.page.getByTestId("saved-Shared_one")).toBeVisible();
    await expect(v.page.getByTestId("owner-Shared_one")).toContainText("by test-admin");
    await expect(v.page.getByTestId("saved-Private_one")).toHaveCount(0);
    await type(v.page, "A", "up");
    await v.page.getByTestId("run").click();
    await expect(v.page.getByTestId("error")).toBeVisible(); // viewer has no query scope
    await expect(v.page.getByTestId("query-text-A")).toHaveValue("up");
    await a.page.getByRole("button", { name: "Delete Private one" }).click();
    await a.page.getByRole("button", { name: "Delete Shared one" }).click();
    await a.context.close(); await v.context.close();
  });
});

test.describe("no datasource", () => {
  test("without a Prometheus datasource the page explains what to do", async ({ browser }) => {
    const env = await boot();
    try {
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/metrics");
      await expect(page.getByText("No Prometheus data source")).toBeVisible();
      await page.getByTestId("no-datasource-link").click(); // the hint links to the Data sources page
      await expect(page).toHaveURL(/\/settings\/datasources$/);
      await expect(page.getByRole("heading", { name: "Data sources", exact: true })).toBeVisible();
      await context.close();
    } finally { await env.srv.stop(); }
  });
});

// ---------------- live local dev stack ----------------
test.describe("Metrics on the live dev data stack (Prometheus with backfilled demo metrics)", () => {
  test.skip(process.env.NEBULA_DEVDATA !== "1", "set NEBULA_DEVDATA=1 with the dev stack up (npm run devdata:up)");
  let env;
  test.beforeAll(async () => {
    env = await boot();
    await env.api("POST", "/v1/datasources", { name: "dev-prometheus", type: "prometheus", config: { baseUrl: `http://127.0.0.1:${process.env.NEBULA_DEV_PROM_PORT ?? "19090"}` } });
  });
  test.afterAll(async () => { await env?.srv.stop(); });
  // The demo data ends when it was seeded (docs/DEVDATA.md), so "now" may be empty: use the three hours before the newest sample.
  const dataRange = async () => {
    const port = process.env.NEBULA_DEV_PROM_PORT ?? "19090";
    const j = await (await fetch(`http://127.0.0.1:${port}/api/v1/query?` + new URLSearchParams({ query: "max(timestamp(last_over_time(http_server_requests_total[3d])))" }))).json();
    const end = Number(j.data.result[0].value[1]) * 1000;
    return { from: new Date(end - 3 * 3600000).toISOString(), to: new Date(end).toISOString() };
  };

  test("rate by service over the demo traffic: chart with the five services, metric names and label values from the real API, drag zoom", async ({ browser, a11y }) => {
    const { page, context } = await open(browser, env.srv);
    await runCommand(page, X("set-range"), await dataRange());
    await type(page, "A", "sum by (service) (rate(http_server_requests_total[5m]))");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible({ timeout: 30000 });
    for (const s of ["frontend", "checkout", "payment", "inventory", "auth"]) await expect(page.getByTestId("legend")).toContainText(s);
    await expect(page.getByTestId("metric-browser").locator("summary")).toContainText("Metrics (");
    await page.getByTestId("metric-browser").locator("summary").click();
    await page.getByLabel("Filter metrics").fill("http_server_requests");
    await expect(page.getByTestId("metric-http_server_requests_total")).toBeVisible();
    await page.getByTestId("query-text-A").fill('http_server_requests_total{service="');
    await expect(page.getByTestId("value-suggestions")).toContainText("checkout");
    await type(page, "A", "histogram_quantile(0.95, sum by (le, service) (rate(http_server_request_duration_seconds_bucket[5m])))");
    await page.getByTestId("unit-select").selectOption("s");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible({ timeout: 30000 });
    await a11y(page);
    await drag(page, 0.3, 0.7);
    await expect(page.getByTestId("reset-zoom")).toBeVisible({ timeout: 30000 });
    await context.close();
  });

  test("instant, two queries, errors and commands on the real Prometheus", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, "/");
    await runCommand(page, X("set-range"), await dataRange());
    await runCommand(page, X("set-query"), { text: "up" });
    await runCommand(page, X("add-query"), { text: "process_resident_memory_bytes" });
    await runCommand(page, X("set-mode"), { mode: "instant" });
    const r = await runCommand(page, X("run"));
    expect(r.result.status, JSON.stringify(r)).toBe("ok");
    expect(r.result.series.length).toBeGreaterThan(1);
    await runCommand(page, X("set-query"), { text: "rate(up[" });
    const bad = await runCommand(page, X("run"));
    expect(bad.result.error ?? "").not.toBe("");
    const tool = await runCommand(page, X("promql_query"), { expr: "sum by (service) (rate(http_server_requests_total[5m]))", ...(await dataRange()) });
    expect(tool.result.seriesCount).toBe(5);
    await context.close();
  });
});
