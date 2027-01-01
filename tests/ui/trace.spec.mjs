// M8.8 Trace extension, driven through commands (ext.nebula.trace.*) and through the UI.
//   - fake-backed suite: always runs, against a fake OpenSearch that answers the trace queries (tests/harness/faketrace.mjs)
//   - dev stack suite: NEBULA_DEVDATA=1, against the live local stack (docs/DEVDATA.md: OpenSearch 19200, ClickHouse 18123); ClickHouse needs
//     NEBULA_DEV_CH_PASSWORD (devdata.env). Loopback is allowed through the operator setting NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runAgent, openOn } from "../harness/agent.mjs";
import { startFakeTraces, T1, T2, T3 } from "../harness/faketrace.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
async function showFilters(page) { const t = page.getByTestId("filters-toggle"); if ((await t.getAttribute("aria-expanded")) !== "true") await t.click(); }
const X = (name) => `ext.nebula.trace.${name}`;
const sid = (n) => n.toString(16).padStart(16, "0");

async function boot(env) {
  const srv = await startServer({ env: { ...ALLOW_LOOPBACK, ...env }, extensions: ["trace", "explorer"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.trace", ["datasource:*", "kv", "agent:contribute"]);
  await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
  await installCoreExtensions(srv.url, token); // the required core extensions (Data sources page), as provisioning installs them
  const api = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  return { srv, api };
}
const open = async (browser, srv, path = "/traces") => { const o = await openOn(browser, srv.url, "admin", "acme", path); await o.page.getByTestId(path.startsWith("/traces/") ? "trace-page" : "traces").waitFor(); return o; };
const state = async (page) => (await runCommand(page, X("get-state"))).result;
const rowIds = (page) => page.locator('[role="treeitem"]').evaluateAll((els) => els.map((e) => e.getAttribute("data-span")));

test.describe("Traces (fake OpenSearch)", () => {
  let env, fake, ds;
  test.beforeAll(async () => { fake = await startFakeTraces(); env = await boot(); ds = (await env.api("POST", "/v1/datasources", { name: "fake-traces", type: "opensearch", config: { baseUrl: fake.url } })).id; });
  test.afterAll(async () => { await env?.srv.stop(); await fake?.stop(); });

  test("search: list with duration bars, filters narrow it, a bad filter never reaches the server", async ({ browser, a11y }) => {
    const { page, context } = await open(browser, env.srv);
    // X24.3: the list opens on the latest traces by itself (last hour), no form to fill in first
    await expect(page.getByTestId("trace-results")).toBeVisible();
    await expect(page.getByTestId("defaults-banner")).toContainText("last hour");
    await expect(page.getByTestId("scope-bar")).toBeVisible();
    expect((await state(page)).range).toEqual({ from: "now-1h", to: "now" });
    await expect(page.getByTestId("search-status")).toContainText("3 traces");
    const rows = page.locator('[data-testid^="trace-row-"]');
    expect(await rows.evaluateAll((r) => r.map((x) => x.getAttribute("data-trace")))).toEqual([T3, T2, T1]); // newest first
    await expect(rows.nth(2)).toContainText("frontend");
    await expect(rows.nth(2)).toContainText("GET /checkout");
    await expect(rows.nth(2)).toContainText("400 ms");
    await expect(rows.nth(2).locator("svg[role=img]")).toHaveAttribute("aria-label", "Duration 400 ms");
    await expect(rows.nth(2).locator(".nb-badge-danger")).toHaveText("4".replace("4", "1")); // one error span
    // filters: service + status, then a tag, then durations
    await showFilters(page);
    await page.getByTestId("f-service").fill("payment");
    await page.getByTestId("f-status").selectOption("error");
    await page.getByTestId("search").click();
    await expect(page.getByTestId("search-status")).toContainText("1 trace ");
    await expect(page.locator('[data-testid="trace-row-0"]')).toHaveAttribute("data-trace", T1);
    await page.getByTestId("f-service").fill(""); await page.getByTestId("f-status").selectOption("any");
    await page.getByTestId("options").click(); // tags, operation, max duration and limit are under Options
    await page.getByTestId("f-tags").fill("http_route=/products");
    await page.getByTestId("search").click();
    await expect(page.locator('[data-testid="trace-row-0"]')).toHaveAttribute("data-trace", T2);
    await expect(page.getByTestId("search-status")).toContainText("1 trace ");
    await page.getByTestId("f-tags").fill("");
    await showFilters(page);
    await page.getByTestId("f-min").fill("500");
    await page.getByTestId("search").click();
    await expect(page.getByTestId("search-status")).toContainText("1 trace ");
    await expect(page.locator('[data-testid="trace-row-0"]')).toHaveAttribute("data-trace", T3);
    // validation happens before any request
    const before = fake.requests.length;
    await page.getByTestId("f-min").fill("abc");
    await page.getByTestId("search").click();
    await expect(page.getByTestId("search-error")).toContainText("Min duration");
    expect(fake.requests.length).toBe(before);
    // a hostile value is sent as one quoted literal, not as query text
    await page.getByTestId("f-min").fill("");
    await showFilters(page);
    await page.getByTestId("f-service").fill("x' | head 1 | where 'a");
    await page.getByTestId("search").click();
    await expect(page.getByText("No traces match")).toBeVisible();
    expect(fake.requests.at(-1).query).toContain("service = 'x'' | head 1 | where ''a'");
    await a11y(page);
    await context.close();
  });

  test("waterfall: tree from parent ids, errors and critical path marked, keyboard navigation, collapse, detail, events", async ({ browser, a11y }) => {
    const { page, context } = await open(browser, env.srv);
    await page.getByTestId("search").click();
    await page.getByTestId("trace-open-2").click();
    await expect(page.getByTestId("trace-page")).toBeVisible();
    await expect(page).toHaveURL(new RegExp(`/traces/${T1}\\?ds=`));
    await expect(page.getByTestId("trace-title")).toHaveText("frontend GET /checkout");
    await expect(page.getByTestId("trace-meta")).toContainText("400 ms");
    await expect(page.getByTestId("trace-meta")).toContainText("5 spans");
    await expect(page.getByTestId("trace-meta")).toContainText("1 error");
    expect(await rowIds(page)).toEqual([sid(1), sid(2), sid(3), sid(4), sid(5)]);
    const depth = (n) => page.getByTestId(`span-${sid(n)}`).getAttribute("data-depth");
    expect([await depth(1), await depth(2), await depth(3), await depth(4), await depth(5)]).toEqual(["0", "1", "1", "2", "2"]);
    // errors and the critical path (frontend -> checkout -> inventory) are marked in data and in the accessible name
    await expect(page.getByTestId(`span-${sid(4)}`)).toHaveAttribute("data-error", "true");
    await expect(page.getByTestId(`span-${sid(4)}`)).toHaveAttribute("aria-label", /payment charge 240 ms, error/);
    for (const n of [1, 3, 5]) await expect(page.getByTestId(`span-${n === 0 ? 0 : sid(n)}`)).toHaveAttribute("data-critical", "true");
    for (const n of [2, 4]) await expect(page.getByTestId(`span-${sid(n)}`)).not.toHaveAttribute("data-critical", "true");
    // keyboard: focus the selected row, move, collapse, expand, select
    await page.getByTestId(`span-${sid(1)}`).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page.getByTestId(`span-${sid(2)}`)).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page.getByTestId(`span-${sid(3)}`)).toBeFocused();
    await expect(page.getByTestId(`span-${sid(3)}`)).toHaveAttribute("aria-expanded", "true");
    await page.keyboard.press("ArrowLeft"); // collapse checkout
    expect(await rowIds(page)).toEqual([sid(1), sid(2), sid(3)]);
    await expect(page.getByTestId(`span-${sid(3)}`)).toHaveAttribute("aria-expanded", "false");
    await expect(page.getByTestId(`span-${sid(3)}`)).toHaveAttribute("aria-label", /360 ms \(\+2\), on the critical path, collapsed, 2 spans hidden/);
    await page.keyboard.press("ArrowLeft"); // already collapsed: go to the parent
    await expect(page.getByTestId(`span-${sid(1)}`)).toBeFocused();
    await page.keyboard.press("End");
    await expect(page.getByTestId(`span-${sid(3)}`)).toBeFocused();
    await page.keyboard.press("ArrowRight"); // expand
    expect(await rowIds(page)).toHaveLength(5);
    await page.keyboard.press("ArrowRight"); // first child
    await expect(page.getByTestId(`span-${sid(4)}`)).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.getByTestId(`span-${sid(4)}`)).toHaveAttribute("aria-selected", "true");
    // the detail panel follows the selection: attributes and events
    const d = page.getByTestId("span-detail");
    await expect(d).toContainText("charge");
    await expect(page.getByTestId("d-service")).toHaveText("payment");
    await expect(page.getByTestId("d-duration")).toContainText("240 ms");
    await expect(page.getByTestId("d-attrs")).toContainText("http_route");
    await expect(page.getByTestId("d-events")).toContainText("exception");
    await expect(page.getByTestId("d-events")).toContainText("card declined");
    // roving tabindex: exactly one row is tabbable
    expect(await page.locator('[role="treeitem"][tabindex="0"]').count()).toBe(1);
    // a click on the twisty collapses with the mouse
    await page.getByTestId(`toggle-${sid(3)}`).click();
    expect(await rowIds(page)).toEqual([sid(1), sid(2), sid(3)]);
    await page.getByRole("button", { name: "Expand all" }).click();
    expect(await rowIds(page)).toHaveLength(5);
    await a11y(page);
    // dark theme too. Reduced motion: the kit sets --nb-dur-1..3 to 0, so the colours never fade (X25.flake-15, R124-03).
    await page.emulateMedia({ reducedMotion: "reduce" });
    await runCommand(page, "theme.mode", { mode: "dark" });
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await a11y(page);
    await context.close();
  });

  test("linked logs: the trace's lines, only the selected span, and the Explorer link opens the same query", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, `/traces/${T1}?ds=${ds}`);
    await expect(page.getByTestId("logs-table")).toBeVisible();
    await expect(page.getByTestId("logs-table").locator("tbody tr")).toHaveCount(3);
    await expect(page.getByTestId("logs-table")).toContainText("card declined by issuer");
    await page.getByTestId(`span-${sid(4)}`).click();
    await page.getByTestId("logs-span-only").check();
    await expect(page.getByTestId("logs-table").locator("tbody tr")).toHaveCount(1);
    expect(fake.requests.at(-1).query).toBe(`source=otel-logs-demo | where trace_id = '${T1}' and span_id = '${sid(4)}' | sort @timestamp | head 200`);
    await page.getByTestId("logs-span-only").uncheck();
    await expect(page.getByTestId("logs-table").locator("tbody tr")).toHaveCount(3);
    // a span with no log lines says so
    await page.getByTestId(`span-${sid(2)}`).click();
    await page.getByTestId("logs-span-only").check();
    await expect(page.getByTestId("logs-empty")).toBeVisible();
    // the Explorer opens with this query in its editor (it does not run it)
    await page.getByTestId("logs-explorer").click();
    await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue(`source=otel-logs-demo | where trace_id = '${T1}' and span_id = '${sid(2)}' | sort @timestamp | head 200`);
    await context.close();
  });

  test("services (rate, errors, latency) and dependencies", async ({ browser, a11y }) => {
    const { page, context } = await open(browser, env.srv);
    await page.getByRole("tab", { name: "Services" }).click();
    await expect(page.getByTestId("red-table")).toBeVisible();
    await expect(page.getByTestId("red-frontend")).toContainText("3"); // three server spans
    await expect(page.getByTestId("red-payment")).toContainText("100.0%"); // its one request failed
    await expect(page.getByTestId("red-payment")).toContainText("240 ms");
    await expect(page.getByTestId("red-search")).toContainText("0%");
    await a11y(page);
    await page.getByRole("tab", { name: "Dependencies" }).click();
    await expect(page.getByTestId("deps-table")).toBeVisible();
    const edges = await page.locator('[data-testid^="dep-"]').evaluateAll((r) => r.map((x) => x.getAttribute("data-testid")).sort());
    expect(edges).toEqual(["dep-checkout-inventory", "dep-checkout-payment", "dep-frontend-auth", "dep-frontend-checkout", "dep-frontend-inventory", "dep-frontend-search"]);
    await expect(page.getByTestId("dep-checkout-payment")).toContainText("1");
    await a11y(page);
    // the service names feed the search form's suggestions
    await page.getByRole("tab", { name: "Traces" }).click();
    expect(await page.locator("#tr-services option").evaluateAll((o) => o.map((x) => x.value).sort())).toContain("payment");
    await context.close();
  });

  // G8.2: the links of a span come from the correlation records (the defaults here), expanded by the server.
  test("G8.2: a span opens the logs of its service over its time window, from the correlation records", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, `/traces/${T1}?ds=${ds}`);
    await page.getByTestId(`span-${sid(4)}`).click();
    const link = page.getByTestId("span-link-0");
    await expect(link).toHaveText("Logs for this service");
    await expect(link).toHaveAttribute("data-record", /^default-logs-/);
    const href = new URL(await link.getAttribute("href"), "http://x.invalid");
    expect(href.pathname).toBe("/explorer");
    expect(href.searchParams.get("q")).toBe('service:"payment"');
    expect(href.searchParams.get("ds")).toBe(ds);
    const [from, to] = [href.searchParams.get("from"), href.searchParams.get("to")].map((v) => Date.parse(v));
    expect(from).toBeLessThan(to);
    expect(to - from).toBeGreaterThan(120_000); // the span's own time plus a minute on each side
    await link.click();
    await page.getByTestId("explorer").waitFor();
    await expect(page.getByTestId("query-text")).toHaveValue('service:"payment"');
    await context.close();
  });

  test("G8.2: a record the server refuses is said on the span, not dropped, and a record of the workspace replaces a default", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, `/traces/${T1}?ds=${ds}`);
    await page.route(/\/v1\/correlations\/expand$/, (r) => r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ rows: [{ links: [{ name: "ours", title: "Logs in our tool", field: "service", page: "/explorer", href: "/explorer?q=x", default: false }], refused: [{ name: "default-logs-1", title: "Logs for this service", field: "service", reason: "the value of value looks like a credential, a key or an address and is not put into a link" }] }] }) }));
    await page.getByTestId(`span-${sid(2)}`).click();
    await expect(page.getByTestId("span-link-0")).toHaveText("Logs in our tool");
    await expect(page.getByTestId("span-link-refused")).toContainText("looks like a credential");
    await context.close();
  });

  test("G8.2: /traces?trace=<id>&ds=<datasource> (what the Open trace record makes) opens that trace, and anything else does not", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", `/traces?trace=${T1}&ds=${ds}`);
    await page.getByTestId("trace-page").waitFor();
    await expect(page).toHaveURL(new RegExp(`/traces/${T1}\\?ds=`));
    await expect(page.getByTestId("trace-title")).toHaveText("frontend GET /checkout");
    await page.goBack(); // the redirect replaced the address: Back does not bounce
    await expect(page).not.toHaveURL(/trace=/);
    const o = await open(browser, env.srv, "/traces?trace=not-a-trace-id");
    await expect(o.page.getByTestId("traces")).toBeVisible();
    await expect(o.page).toHaveURL(/trace=not-a-trace-id/);
    await o.context.close();
    await context.close();
  });

  test("X25.p35-3: a source that answers a trace query with no span columns is \"no spans\", in plain words, with no Try again and no developer text", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, `/traces/${T1}?ds=${ds}`);
    await page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ code: "validation_failed", message: "the result has no span columns", hint: "Map your columns with traceColumns, e.g. {\"traceId\":\"trace_id\"}, or select the span columns in the query.", details: [{ path: "shape", issue: "result has no span columns" }] }) }));
    await runCommand(page, "nav.go", { path: `/traces/ffffffffffffffff?ds=${ds}` });
    const m = page.getByTestId("trace-missing");
    await expect(m).toContainText("No spans were found for this trace in");
    await expect(m).toContainText("Go to Traces");
    await expect(page.getByText("traceColumns")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Try again" })).toHaveCount(0);
    await m.getByRole("button", { name: "Go to Traces" }).click();
    await expect(page.getByTestId("traces")).toBeVisible();
    await context.close();
  });

  test("deep links: a trace by id, a bad id, an unknown trace, an unknown datasource", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv, `/traces/${T3}?ds=${ds}`);
    await expect(page.getByTestId("trace-title")).toHaveText("frontend GET /search");
    expect(await rowIds(page)).toEqual([sid(32), sid(33)]);
    const before = fake.requests.length;
    await runCommand(page, "nav.go", { path: "/traces/not-a-trace-id%27%20OR" });
    await expect(page.getByTestId("trace-error")).toContainText("is not a trace id");
    expect(fake.requests.length).toBe(before);
    await runCommand(page, "nav.go", { path: `/traces/ffffffffffffffff?ds=${ds}` });
    await expect(page.getByTestId("trace-missing")).toContainText("No spans were found for this trace in");
    await expect(page.getByTestId("trace-missing")).toContainText("Go to Traces");
    await expect(page.getByTestId("trace-error")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Try again" })).toHaveCount(0); // an empty answer is definite: retrying cannot help
    await runCommand(page, "nav.go", { path: `/traces/${T1}?ds=nope` });
    await expect(page.getByTestId("trace-error")).toContainText("not available");
    await context.close();
  });

  test("a scripted model finds the failing trace and names the failing service using only commands", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    const cmds = (await describe(page)).commands.map((c) => c.id);
    expect(cmds).toEqual(expect.arrayContaining([X("search"), X("open-trace"), X("select-span"), X("toggle-span"), X("load-logs"), X("load-services"), X("load-dependencies"), X("get-state"), X("find_traces"), X("get_trace"), X("nebula.trace.open")]));
    const run = await runAgent(page, (ctx, mem) => {
      const offered = (id) => ctx.commands.some((c) => c.id === id);
      if (!mem.results[X("search")]) return { command: X("search"), input: { status: "error", limit: 5 } };
      const hit = mem.results[X("search")].search.top[0];
      if (!hit) return { done: true, answer: "no failing traces" };
      if (!mem.results[X("open-trace")]) return { command: X("open-trace"), input: { traceId: hit.traceId } };
      const t = mem.results[X("open-trace")];
      if (!mem.results[X("load-logs")] && offered(X("load-logs"))) return { command: X("load-logs"), input: {} };
      const bad = t.errorSpans[0];
      return { done: true, answer: { service: bad.service, operation: bad.operation, logs: mem.results[X("load-logs")].lines } };
    });
    expect(run.answer).toEqual({ service: "payment", operation: "charge", logs: 3 });
    expect(run.trace.map((s) => s.command)).toEqual([X("search"), X("open-trace"), X("load-logs")]);
    // the page followed the commands
    await expect(page.getByTestId("trace-title")).toHaveText("frontend GET /checkout");
    // selecting a span and collapsing through commands
    expect((await runCommand(page, X("select-span"), { spanId: sid(4) })).result.trace.selected.service).toBe("payment");
    expect((await runCommand(page, X("toggle-span"), { spanId: sid(3), open: false })).ok).toBe(true);
    expect(await rowIds(page)).toEqual([sid(1), sid(2), sid(3)]);
    expect((await runCommand(page, X("select-span"), { spanId: "nope" })).ok).toBe(false);
    expect((await runCommand(page, X("open-trace"), { traceId: "x' OR 1" })).ok).toBe(false);
    await context.close();
  });
  // last in the suite: it opens the page, which uses up the first-run banner of this user
  test("X25.dr-2: Traces shows the deploys and releases found in the logs near this time, and is silent when the logs have none", async ({ browser, a11y }) => {
    const o = await openOn(browser, env.srv.url, "admin", "acme", "/");
    const { page, context } = o;
    const asks = []; let lines = [[Date.now() - 25 * 60000, "payment", "deployed payment v2.14.0: gateway client timeout lowered"]];
    await page.route(/\/v1\/query$/, (r) => {
      const b = r.request().postDataJSON();
      if (!/like\(body,/.test(b.text)) return r.fallback();
      asks.push(b);
      return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ frames: [{ name: "ppl", fields: [{ name: "@timestamp", type: "time" }, { name: "service", type: "string" }, { name: "body", type: "string" }], values: [lines.map((l) => l[0]), lines.map((l) => l[1]), lines.map((l) => l[2])] }] }) });
    });
    await page.goto(env.srv.url + "/traces?service=payment");
    await page.getByTestId("traces").waitFor();
    const strip = page.getByTestId("changes");
    await expect(strip).toBeVisible();
    await expect(strip.getByTestId("change")).toContainText("deployed payment v2.14.0");
    await expect(strip.getByTestId("changes-explorer")).toHaveAttribute("href", /^\/explorer\?q=service%3Apayment/);
    await expect(strip.getByTestId("changes-coverage")).toHaveText("Changes for payment"); // X25.p13-3: the strip says what it covers
    await expect(strip.getByTestId("changes-service")).toHaveValue("payment"); // and lets a person pick another service
    // the set of questions asked, not the last one (a superseded question may be issued late under load): one with the service, all on the logs source of this page's pair, none twice
    const ask = asks.find((b) => /where service = 'payment'/.test(b.text));
    expect(ask, "a question about payment was asked").toBeTruthy();
    expect(asks.every((b) => /source=otel-logs-demo/.test(b.text))).toBe(true);
    expect(ask.timeRange.from).toBe("now-6h"); // a change comes before its effects: the hour on screen is looked at from six hours back
    const keyOf = (b) => [b.datasource, b.text, b.timeRange.from, b.timeRange.to].join("|");
    expect(new Set(asks.map(keyOf)).size, "no question is asked twice").toBe(asks.length);
    asks.length = 0;
    await strip.getByTestId("changes-service").selectOption("");
    await expect(strip.getByTestId("changes-coverage")).toHaveText("Changes for all services");
    await expect.poll(() => asks.some((b) => !/where service =/.test(b.text))).toBe(true);
    await a11y(page);
    // nothing found: no strip, no empty box
    lines = [];
    await page.goto(env.srv.url + "/traces?service=payment&x=1");
    await page.getByTestId("traces").waitFor();
    await expect(page.getByTestId("trace-results")).toBeVisible();
    await expect(page.getByTestId("changes-none")).toContainText("No deploy or release found in this range"); // an empty answer is said, never a vanished strip
    await expect(page.getByTestId("changes-none")).toContainText("otel-logs-demo");
    await context.close();
  });

  test("p21a: a query-rate refusal (429, Retry-After 3) shows Try again in Ns and enables itself; without the header it is a plain Try again", async ({ browser }) => {
    const { page, context } = await open(browser, env.srv);
    const refuse = (hdr) => page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 429, contentType: "application/json", headers: hdr, body: JSON.stringify({ code: "rate_limited", message: "Too many queries" }) }));
    await refuse({ "Retry-After": "3" });
    await page.getByTestId("search").click();
    const retry = page.getByTestId("retry");
    await expect(retry).toBeDisabled();
    await expect(page.getByTestId("retry-wait")).toContainText(/Available in [123]s/);
    await expect(retry).toBeEnabled({ timeout: 8000 });
    await expect(retry).toHaveText(/^\s*Try again\s*$/);
    await page.unroute(/\/v1\/query$/);
    await refuse({});
    await retry.click();
    const again = page.getByTestId("retry");
    await expect(page.getByTestId("search-error")).toBeVisible();
    await expect(again).toBeEnabled();
    await expect(again).toHaveText(/^\s*Try again\s*$/);
    // R125-02: a 503 that carries Retry-After is not a query-rate refusal: Try again stays on
    await page.unroute(/\/v1\/query$/);
    await page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 503, contentType: "application/json", headers: { "Retry-After": "30" }, body: JSON.stringify({ code: "unavailable", message: "down" }) }));
    await again.click();
    await expect(page.getByTestId("search-error")).toBeVisible();
    await expect(page.getByTestId("retry")).toBeEnabled();
    await expect(page.getByTestId("retry")).toHaveText(/^\s*Try again\s*$/);
    // R125-01: while the wait ticks the alert holds no live text that changes (the label is aria-hidden, the name is set once)
    await page.unroute(/\/v1\/query$/);
    await refuse({ "Retry-After": "8" });
    await page.getByTestId("retry").click();
    const rt = page.getByTestId("retry");
    await expect(rt).toHaveAttribute("aria-label", "Try again, available in about 8 seconds");
    await expect(page.getByTestId("retry-wait")).toHaveAttribute("aria-hidden", "true");
    // label in name across at least two ticks (R128-01): the visible text of the button never changes, the name starts with it, the name is set once
    const snap = () => rt.evaluate((b) => ({ name: b.getAttribute("aria-label"), text: b.textContent.trim(), tick: b.parentElement.querySelector("[data-testid=retry-wait]")?.textContent ?? "" }));
    const s1 = await snap();
    await expect.poll(async () => (await snap()).tick, { timeout: 5000 }).not.toBe(s1.tick);
    const s2 = await snap();
    await expect.poll(async () => (await snap()).tick || "gone", { timeout: 5000 }).not.toBe(s2.tick);
    for (const s of [s1, s2]) { expect(s.name, "the name exists while waiting").toBeTruthy(); expect(s.name.startsWith(s.text), `name "${s.name}" starts with the visible text "${s.text}"`).toBe(true); }
    expect(s2.name).toBe(s1.name);
    await expect(rt).toBeEnabled({ timeout: 14000 });
    await expect(rt).not.toHaveAttribute("aria-label", /.+/);
    await context.close();
  });
  // X25.p13b: an answer to an older question never replaces the answer to the newer one (a person would read another service's changes under "Changes for payment")
  test("X25.p13b: the Changes strip ignores a late answer to an older question and a superseded question asks nothing", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/");
    const asks = [];
    const reply = (rows) => ({ status: 200, contentType: "application/json", body: JSON.stringify({ frames: [{ name: "ppl", fields: [{ name: "@timestamp", type: "time" }, { name: "service", type: "string" }, { name: "body", type: "string" }], values: [rows.map(() => Date.now() - 25 * 60000), rows.map((r) => r[0]), rows.map((r) => r[1])] }] }) });
    await page.route(/\/v1\/query$/, async (r) => {
      const b = r.request().postDataJSON();
      if (!/like\(body,/.test(b.text)) return r.fallback();
      asks.push(b);
      if (/where service = 'payment'/.test(b.text)) return r.fulfill(reply([["payment", "deployed payment v2.14.0"]]));
      await new Promise((x) => setTimeout(x, 2500)); // the all-services answer is slow, so it arrives after the newer question's answer
      return r.fulfill(reply([["checkout", "deployed checkout v9.9.9"]]));
    });
    await page.goto(env.srv.url + "/traces?service=payment");
    await page.getByTestId("traces").waitFor();
    const strip = page.getByTestId("changes");
    await expect(strip.getByTestId("change")).toContainText("deployed payment v2.14.0");
    await strip.getByTestId("changes-service").selectOption(""); // question A: every service (slow)
    await expect(strip).toHaveAttribute("data-status", "loading");
    await strip.getByTestId("changes-service").selectOption("payment"); // question B: payment, answered at once
    await expect(strip.getByTestId("changes-coverage")).toHaveText("Changes for payment");
    await expect(strip.getByTestId("change")).toContainText("deployed payment v2.14.0");
    await page.waitForTimeout(3200); // A's answer has come by now
    await expect(strip.getByTestId("changes-coverage")).toHaveText("Changes for payment");
    await expect(strip.getByTestId("change")).toContainText("deployed payment v2.14.0");
    await expect(strip.getByTestId("change")).not.toContainText("checkout");
    await context.close();
  });

});

test.describe("no datasource", () => {
  test("without a trace datasource the page explains what to do", async ({ browser }) => {
    const env = await boot();
    try {
      const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/traces");
      await expect(page.getByText("No data source with traces")).toBeVisible({ timeout: 45_000 }); // X25.flake-6: still on the loading skeleton at 16 s when the box is saturated
      await page.getByTestId("no-datasource-link").click(); // the hint links to the Data sources page
      await expect(page).toHaveURL(/\/settings\/datasources$/);
      await expect(page.getByRole("heading", { name: "Data sources", exact: true })).toBeVisible();
      await context.close();
    } finally { await env.srv.stop(); }
  });
});

// ---------------- live local dev stack ----------------
const devEnv = () => {
  const file = process.env.NEBULA_DEVDATA_ENV || join(homedir(), ".config/nebula/devdata.env");
  const m = existsSync(file) ? /^NEBULA_DEV_CH_PASSWORD=(.*)$/m.exec(readFileSync(file, "utf8")) : null;
  return { chPassword: m?.[1]?.trim() };
};
test.describe("Traces on the live dev data stack", () => {
  test.skip(process.env.NEBULA_DEVDATA !== "1", "set NEBULA_DEVDATA=1 with the dev stack up (npm run devdata:up)");
  let env;
  test.beforeAll(async () => {
    env = await boot();
    const os = process.env.NEBULA_DEV_OS_PORT ?? "19200", ch = process.env.NEBULA_DEV_CH_HTTP_PORT ?? "18123";
    await env.api("POST", "/v1/datasources", { name: "dev-opensearch", type: "opensearch", config: { baseUrl: `http://127.0.0.1:${os}` } });
    const pw = devEnv().chPassword;
    if (pw) await env.api("POST", "/v1/datasources", { name: "dev-clickhouse", type: "clickhouse", config: { url: `http://127.0.0.1:${ch}`, database: "otel", username: "nebula" }, secrets: { password: pw } });
  });
  test.afterAll(async () => { await env?.srv.stop(); });

  for (const [label, dsName, needsPw] of [["OpenSearch", "dev-opensearch (opensearch)", false], ["ClickHouse", "dev-clickhouse (clickhouse)", true]]) {
    test(`${label}: search, filters, waterfall of a real trace, linked logs, RED and dependencies`, async ({ browser, a11y }) => {
      test.skip(needsPw && !devEnv().chPassword, "no NEBULA_DEV_CH_PASSWORD in the devdata env file");
      const { page, context } = await open(browser, env.srv);
      await page.getByTestId("ds-select").selectOption({ label: dsName });
      expect((await runCommand(page, X("set-range"), { from: "now-7d", to: "now" })).ok).toBe(true); // the demo data was seeded some hours ago
      await page.getByTestId("f-limit").fill("10");
      await showFilters(page);
      await page.getByTestId("f-service").fill("frontend");
      await page.getByTestId("search").click();
      await expect(page.getByTestId("trace-results")).toBeVisible({ timeout: 30000 });
      expect(await page.locator('[data-testid^="trace-row-"]').count()).toBeGreaterThan(1);
      // status error: only traces that have an error span
      await page.getByTestId("f-status").selectOption("error");
      await page.getByTestId("search").click();
      await expect(page.getByTestId("search-status")).toBeVisible({ timeout: 30000 });
      const errCells = page.locator('[data-testid^="trace-row-"] td:nth-child(5)'); // the Errors column; the old rows stay until the new result arrives
      await expect.poll(async () => { const t = await errCells.allTextContents(); return t.length > 0 && t.every((x) => Number(x) > 0); }, { timeout: 30000 }).toBe(true);
      // the waterfall of the first one
      await page.getByTestId("trace-open-0").click();
      await expect(page.getByTestId("waterfall")).toBeVisible({ timeout: 30000 });
      expect((await rowIds(page)).length).toBeGreaterThan(1);
      await expect(page.locator('[role="treeitem"][data-depth="0"]')).toHaveCount(1);
      await expect(page.locator('[data-error="true"]').first()).toBeVisible();
      expect(await page.locator('[data-critical="true"]').count()).toBeGreaterThan(1);
      await expect(page.getByTestId("span-detail")).toBeVisible();
      await expect(page.getByTestId("logs-table")).toBeVisible({ timeout: 30000 });
      await a11y(page);
      // RED and dependencies of the demo services
      await page.getByTestId("back").click();
      await page.getByTestId("traces").waitFor();
      await page.getByRole("tab", { name: "Services" }).click();
      await expect(page.getByTestId("red-table")).toBeVisible({ timeout: 30000 });
      for (const s of ["frontend", "checkout", "payment"]) await expect(page.getByTestId(`red-${s}`)).toBeVisible();
      await page.getByRole("tab", { name: "Dependencies" }).click();
      await expect(page.getByTestId("deps-table")).toBeVisible({ timeout: 30000 });
      await expect(page.getByTestId("dep-frontend-checkout")).toBeVisible();
      await context.close();
    });
  }
});
