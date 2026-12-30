// UX review pass 4 (docs/UX-REVIEW-3.md section 14, X25.34..X25.40) on Dashboards, the viz host, the install dialog and the feedback notice:
//   P4-01 the Add panel dialog opens without an error and a new panel never shows a Retry that cannot succeed
//   P4-02 switching the data source replaces the query with the new source's starter (a text field for PromQL)
//   P4-03 the fallback and the banner use human names and the right action per state
//   P4-04 a range query becomes one pie slice per series, and the heatmap draws it too
//   P4-05/07 Save only appears when there is something to save; the first chart is near the top at 390
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b50[1234]\b/, /\b42[02]\b/, /ERR_CONNECTION|Failed to load resource/] } });
const T = "2026-01-01T00:00:00Z";
// P4_SHOTS=<dir> keeps the screenshots for review
const shot = async (page, name) => (process.env.P4_SHOTS ? (await page.waitForTimeout(500), page.screenshot({ path: `${process.env.P4_SHOTS}/${name}.png` })) : undefined);

async function boot({ prom = false } = {}) {
  const fp = prom ? await startFakeProm() : null;
  const srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["dashboards"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  // the first source is a logs source that cannot answer (nothing listens): the review's first source also failed its default query
  const logs = await call("POST", "/v1/datasources", { name: "app-logs", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } });
  const metrics = fp ? await call("POST", "/v1/datasources", { name: "prom", type: "prometheus", config: { baseUrl: fp.url } }) : null;
  const put = (id, value, scope = "user") => call("PUT", `/v1/ext-storage/nebula.dashboards/${scope}/dashboards:${id}`, { value });
  const empty = (id = "empty", panels = []) => put(id, { id, name: "Empty", timeRange: { from: "now-1h", to: "now" }, panels, variables: [], requires: [], schemaVersion: 2, updatedAt: T });
  const stop = async () => { await srv.stop(); await fp?.stop(); };
  return { srv, call, put, empty, logs: logs.id, prom: metrics?.id, stop };
}

test("P4-01: Add panel opens without an error, and a rejected query offers Edit panel, not a Retry that cannot succeed", async ({ browser }) => {
  const b = await boot({ prom: true });
  try {
    await b.empty();
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/empty?edit=1");
    await page.getByTestId("db-add-panel").click();
    const prev = page.getByTestId("pd-preview");
    await expect(prev).toContainText("Write a query, then run the preview"); // the first source is a logs source that cannot answer: nothing may run by itself
    await page.waitForTimeout(1500); // longer than the preview debounce
    await expect(prev.locator("[role=alert], .nb-alert")).toHaveCount(0);
    await expect(prev).not.toContainText("Something went wrong");
    await shot(page, "p4-01-add-panel");
    // running it is the person's choice; a failure is explained inside the dialog, with its details
    await page.getByTestId("pd-run").click();
    await expect(prev.locator("[role=alert]").first()).toBeVisible({ timeout: 10000 });
    await expect(prev.getByTestId("pd-details")).toBeVisible();
    // a query the source rejects: the dialog says so, and the applied panel offers Edit panel (asking again cannot help)
    await page.getByLabel("Data source", { exact: true }).selectOption(b.prom);
    await page.getByTestId("pd-query").fill("boom(");
    await expect(prev.locator("[role=alert]").first()).toBeVisible({ timeout: 10000 });
    // X25.p19-6: a query the source refused cannot be applied
    await expect(page.getByTestId("pd-apply")).toBeDisabled();
    // the panel on the page can still be refused later (the source changed its mind): the same fix is offered there
    await page.getByTestId("pd-query").fill("up");
    await expect(page.getByTestId("pd-apply")).toBeEnabled({ timeout: 10000 });
    await page.route(/\/v1\/query$/, (r) => r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: { code: "bad_request", message: "bad_request: bad_data: 1:5: parse error: unexpected end of input" } }) }));
    await page.getByTestId("pd-apply").click();
    const panel = page.locator("[data-panel]").first();
    await expect(panel.locator(".gp-err")).toBeVisible({ timeout: 10000 });
    await expect(panel.getByTestId("retry")).toHaveCount(0);
    await expect(panel.getByTestId("gp-fix")).toContainText("Edit panel");
    await shot(page, "p4-01-after-apply");
    await context.close();
  } finally { await b.stop(); }
});

test("X25.p19-2: an OpenSearch panel offers PPL and SQL as its Language and the query is sent in the chosen one", async ({ browser }, testInfo) => {
  const b = await boot();
  try {
    await b.empty();
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/empty?edit=1");
    await page.getByTestId("db-add-panel").click();
    const lang = page.getByTestId("pd-language");
    await expect(lang).toBeVisible();
    const labels = await lang.locator("option").allInnerTexts();
    expect(labels).toEqual(expect.arrayContaining(["PPL", "SQL"]));
    let sent = "";
    await page.route(/\/v1\/query/, (r) => { sent = r.request().postData() ?? ""; return r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ code: "validation", message: "the query does not match the datasource's query schema", hint: "GET /v1/datasource-types/opensearch has the query schema." }) }); });
    await lang.selectOption("ppl");
    await page.getByTestId("pd-query").fill("source=logs | head 5");
    const prev = page.getByTestId("pd-preview");
    await expect(prev.locator("[role=alert]").first()).toBeVisible({ timeout: 10000 });
    await expect(prev.locator("[role=alert]").first()).toContainText("cannot read this query");
    await expect(prev).not.toContainText("/v1/");
    expect(sent).toContain('"language":"ppl"');
    await testInfo.attach("p19-2-panel-os.png", { body: await page.screenshot(), contentType: "image/png" });
    await context.close();
  } finally { await b.stop(); }
});

test("P4-02: switching the data source replaces the query with the new source's starter, shown as text", async ({ browser }) => {
  const b = await boot({ prom: true });
  try {
    await b.empty();
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/empty?edit=1");
    await page.getByTestId("db-add-panel").click();
    await expect(page.getByTestId("pd-preview")).toContainText("Write a query");
    await page.getByLabel("Data source", { exact: true }).selectOption(b.prom);
    const q = page.getByTestId("pd-query");
    await expect(q).toBeVisible();
    await expect(q).not.toHaveValue(/pattern|pagination|\{/); // not the logs JSON
    await expect(page.getByTestId("query-field")).toContainText("PromQL");
    await expect(page.getByTestId("pd-preview")).toContainText(/\w/, { timeout: 8000 });
    await expect(page.getByTestId("pd-preview").locator("[role=alert]")).toHaveCount(0);
    // a hand-typed query for the first source is not thrown away silently: back to the logs source gives the logs starter again
    await page.getByLabel("Data source", { exact: true }).selectOption(b.logs);
    await expect(page.getByTestId("query-field")).not.toContainText("PromQL");
    await shot(page, "p4-02-switch");
    await context.close();
  } finally { await b.stop(); }
});

test("P4-03: fallback and banner name the type, the pack and its state, with the action for the role", async ({ browser }) => {
  const b = await boot();
  try {
    const panel = (id, type, x) => ({ id, title: "Panel " + id, viz: { type, options: {} }, queries: [], x, y: 0, w: 6, h: 4 });
    await b.put("fb", { id: "fb", name: "Fallbacks", timeRange: { from: "now-1h", to: "now" }, panels: [panel("md", "nebula.viz.markdown", 0), panel("sk", "sankey", 6)], variables: [], requires: [], schemaVersion: 2, updatedAt: T }, "tenant"); // shared, so the viewer sees it too
    await b.call("PATCH", "/v1/visualization-packs/nebula.viz-text", { enabled: false });
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/fb");
    const md = page.locator('[data-panel="md"]').getByTestId("viz-fallback"), sk = page.locator('[data-panel="sk"]').getByTestId("viz-fallback");
    await expect(md).toBeVisible({ timeout: 20000 });
    await expect(md).toContainText("Markdown");
    await expect(md).toContainText("Text visualizations");
    await expect(md).toContainText("turned off");
    await expect(md).not.toContainText("nebula.viz");
    await expect(md.getByTestId("viz-fallback-enable")).toContainText("Turn on");
    await expect(md.getByTestId("viz-fallback-install")).toHaveCount(0); // it is installed
    await expect(sk).toContainText("Sankey");
    await expect(sk.getByTestId("viz-fallback-install")).toBeVisible(); // only this one is missing
    const banner = page.getByTestId("db-needs");
    await expect(banner).toContainText("Markdown");
    await expect(banner).not.toContainText("nebula.viz");
    await shot(page, "p4-03-admin");
    await context.close();
    // a person without the admin scope: no Install or Turn on, a sentence that says who to ask
    const v = await openOn(browser, b.srv.url, "viewer", "acme", "/dashboards/fb");
    const vmd = v.page.locator('[data-panel="md"]').getByTestId("viz-fallback");
    await expect(vmd).toContainText("Ask your admin", { timeout: 20000 });
    await expect(vmd.getByRole("button", { name: /Install|Turn on/ })).toHaveCount(0);
    await v.context.close();
  } finally { await b.stop(); }
});

test("P4-04: a range query is one pie slice per series and the heatmap draws it", async ({ browser }) => {
  const b = await boot({ prom: true });
  try {
    const q = { type: "range", expr: "process_cpu_usage" };
    const p = (id, type, x) => ({ id, title: type, viz: { type, options: {} }, queries: [{ ref: "A", datasourceId: b.prom, query: q }], x, y: 0, w: 6, h: 5 });
    await b.put("rng", { id: "rng", name: "Range", timeRange: { from: "now-1h", to: "now" }, panels: [p("pie", "nebula.viz.pie", 0), p("hm", "nebula.viz.heatmap", 6), { ...p("st", "nebula.viz.stat", 0), y: 5 }], variables: [], requires: [], schemaVersion: 2, updatedAt: T });
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/rng");
    // Playwright locators pierce the open shadow roots the types draw into
    const pie = page.locator('[data-panel="pie"]');
    await expect(pie.getByTestId("slice")).toHaveCount(3, { timeout: 20000 }); // frontend, checkout, payment
    await expect(page.locator('[data-panel="hm"]').getByTestId("cell").first()).toBeVisible({ timeout: 20000 });
    expect(await page.locator('[data-panel="hm"]').getByTestId("cell").count()).toBeGreaterThan(10);
    const legend = await pie.getByTestId("legend").innerText();
    expect(legend).toMatch(/checkout/);
    expect(legend).not.toMatch(/20\d\d-\d\d-\d\d/); // no timestamps as names
    await expect(page.locator('[data-panel="st"]')).not.toContainText("__name__");
    await shot(page, "p4-04");
    await context.close();
  } finally { await b.stop(); }
});

test("P4-05/07: Save appears only with something to save, and at 390 the first chart starts near the top", async ({ browser }) => {
  const b = await boot({ prom: true });
  try {
    const q = { type: "range", expr: "process_cpu_usage" };
    await b.put("sv", { id: "sv", name: "Save", timeRange: { from: "now-1h", to: "now" }, panels: [{ id: "a", title: "CPU", viz: { type: "nebula.viz.timeseries", options: {} }, queries: [{ ref: "A", datasourceId: b.prom, query: q }], x: 0, y: 0, w: 12, h: 4 }, { id: "sk", title: "Flows", viz: { type: "sankey", options: {} }, queries: [], x: 0, y: 4, w: 12, h: 4 }], variables: [], requires: [], schemaVersion: 2, updatedAt: T });
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/sv");
    await expect(page.getByTestId("dashboard")).toBeVisible();
    await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0);
    await page.getByRole("button", { name: "Edit", exact: true }).click();
    await page.getByLabel("Dashboard name").fill("Save 2");
    await expect(page.getByRole("button", { name: "Save", exact: true })).toBeEnabled();
    await context.close();
    const m = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/sv");
    await m.page.setViewportSize({ width: 390, height: 800 });
    await m.page.reload(); await m.page.waitForSelector("html[data-ready]");
    await expect(m.page.locator('[data-panel="a"]')).toBeVisible();
    await shot(m.page, "p4-07-390");
    const top = await m.page.locator('[data-panel="a"]').evaluate((e) => e.getBoundingClientRect().top);
    expect(top, "first panel y at 390 (a missing type banner is above it)").toBeLessThan(460);
    await expect.poll(() => m.page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), { message: "no sideways scroll once the chart has sized" }).toBe(true);
    await m.context.close();
  } finally { await b.stop(); }
});

test("P4-08: the install dialog and the approve dialog say what the security scan found", async ({ browser }) => {
  const srv = await startServer({ extensions: ["hello-ext"] });
  try {
    await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await page.waitForSelector("html[data-ready]");
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    const dlg = page.getByRole("dialog");
    // before the install there is nothing to show yet: the sentence says when the scan runs and that a serious finding stops the install
    await expect(dlg.getByTestId("scan-note")).toContainText("scans this extension when you install it");
    await expect(dlg.getByTestId("scan-note")).toContainText("not proof");
    await shot(page, "p4-08-install");
    await page.getByTestId("install-unsigned-ack").check();
    await page.getByTestId("install-only").click();
    await page.getByRole("tab", { name: "Installed" }).click(); // the Store tab stays after an install (P10-10); approving is on Installed
    await page.getByTestId("approve-nebula.hello").click();
    const ap = page.getByRole("dialog");
    await expect(ap.getByTestId("scan-note")).toContainText(/scan/i); // clean, warnings or blocked, and when nothing is stored it says so
    await expect(ap.getByTestId("scan-note")).toContainText(/nothing found|points? to review|serious|no scan result|turned off/i);
    await shot(page, "p4-08-approve");
    await context.close();
  } finally { await srv.stop(); }
});

test("R8: the new feedback notice goes away on its own, even under a resting pointer, and names the sidebar, not an Admin section", async ({ browser }) => {
  const srv = await startServer({});
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    const editor = await httpLogin(srv.url, "editor", "acme");
    const r = await fetch(srv.url + "/v1/feedback", { method: "POST", headers: { Authorization: "Bearer " + editor.token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ category: "idea", text: "a note for the inbox", route: "/" }) });
    expect(r.status, await r.clone().text()).toBeLessThan(300);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    await page.setViewportSize({ width: 390, height: 844 }); // the notice is for a phone only (X25.63)
    await page.mouse.move(200, 800); // the pointer rests where the toast appears: hovering must not keep it up for ever
    const toast = page.locator(".nb-toast", { hasText: "new feedback" });
    await expect(toast).toBeVisible({ timeout: 15000 });
    await expect(toast).not.toContainText("Admin section");
    await expect(toast).toContainText("sidebar");
    await shot(page, "r8-toast");
    await expect(toast).toHaveCount(0, { timeout: 20000 });
    await context.close();
  } finally { await srv.stop(); }
});

test("p21a: a panel refused for query rate (429, Retry-After 3) counts down on its Retry button; without the header the Retry is plain", async ({ browser }) => {
  const b = await boot({ prom: true });
  try {
    await b.put("rate", { id: "rate", name: "Rate", timeRange: { from: "now-1h", to: "now" }, panels: [{ id: "p", title: "Cpu", viz: { type: "nebula.viz.stat", options: {} }, queries: [{ ref: "A", datasourceId: b.prom, query: { type: "range", expr: "process_cpu_usage" } }], x: 0, y: 0, w: 6, h: 5 }], variables: [], requires: [], schemaVersion: 2, updatedAt: T });
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/rate");
    const refuse = (headers) => page.route(/\/v1\/(query|datasources\/[^/]+\/query)$/, (r) => r.fulfill({ status: 429, contentType: "application/json", headers, body: JSON.stringify({ code: "rate_limited", message: "Too many queries" }) }));
    // R126-01: watch the panel's Retry button from the first frame it exists in: it must never be enabled at that moment (no one-render flash)
    await page.addInitScript(() => {
      window.__retrySeen = [];
      const deep = (root, out) => { root.querySelectorAll("*").forEach((e) => { if (e.matches("[data-testid=retry]")) out.push(e); if (e.shadowRoot) deep(e.shadowRoot, out); }); return out; };
      const look = () => deep(document, []).forEach((b) => { if (!b.__seen) { b.__seen = true; window.__retrySeen.push({ disabled: b.disabled, name: b.getAttribute("aria-label"), text: b.textContent }); } });
      const watch = (root) => { new MutationObserver(() => { look(); root.querySelectorAll("*").forEach((e) => { if (e.shadowRoot && !e.shadowRoot.__w) { e.shadowRoot.__w = true; watch(e.shadowRoot); } }); }).observe(root, { childList: true, subtree: true }); };
      watch(document);
    });
    await refuse({ "Retry-After": "3" });
    await page.reload();
    const retry = page.locator('[data-panel="p"]').getByTestId("retry");
    await expect(retry).toBeDisabled({ timeout: 20000 });
        const first = await page.evaluate(() => window.__retrySeen[0]);
    expect(first.disabled, "disabled on the first render after the error").toBe(true);
    // label in name across at least two ticks (R127-01/02, R128-01): the visible text of the button is "Retry" for the whole wait, the name starts with it and is set once;
    // the countdown is a separate aria-hidden note beside it. Name, text and note are read in one evaluate each time, so a tick cannot fall between them.
    const read = () => retry.evaluate((b) => ({ name: b.getAttribute("aria-label"), text: b.textContent.trim(), tick: b.parentElement.querySelector("[data-testid=retry-wait]")?.textContent ?? "" }));
    const r1 = await read();
    expect(r1.name, "the name exists while waiting").toBeTruthy();
    expect(r1.tick).toMatch(/^Available in \d+s$/);
    await expect.poll(async () => (await read()).tick, { timeout: 5000 }).not.toBe(r1.tick);
    const r2 = await read();
    for (const r of [r1, r2]) { expect(r.text).toBe("Retry"); expect(r.name.startsWith(r.text), `name "${r.name}" starts with "${r.text}"`).toBe(true); expect(r.name).toMatch(/^Retry, Cpu, available in about \d+ seconds$/); }
    expect(r2.name, "the name did not change with the tick").toBe(r1.name);
    await expect.poll(async () => (await read()).tick || "gone", { timeout: 5000 }).not.toBe(r2.tick);
    await expect(retry).toBeEnabled({ timeout: 8000 });
    await expect(retry).toContainText("Retry");
    const idle = await retry.evaluate((b) => ({ name: b.getAttribute("aria-label"), text: b.textContent.trim() }));
    expect(idle.name, "the idle name exists").toBeTruthy();
    expect(idle.text).toBe("Retry");
    expect(idle.name.startsWith(idle.text)).toBe(true); // label in name: "Retry, Cpu"
    expect(idle.name).toMatch(/, Cpu$/);
    await page.unroute(/\/v1\/(query|datasources\/[^/]+\/query)$/);
    await refuse({});
    await retry.click();
    await expect(retry).toBeEnabled({ timeout: 10000 });
    await expect(retry).toHaveText(/^\s*Retry\s*$/);
    await context.close();
  } finally { await b.stop(); }
});
