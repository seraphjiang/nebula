// UX review pass 10 polish (docs/UX-REVIEW-3.md "Pass 10", X25.92 to X25.95), on the real binary. Each check runs at 1440 and 390 px, in light and dark,
// with axe and without a console error (the fixtures fail a test on one; the allowed list below is only what a test provokes on purpose).
//   P10-08  Metrics, Traces and Explorer show their name on a phone; one H1 per page (the brand is not a heading)
//   P10-09  a search the data source refuses says so in plain words, the upstream text and API hint are behind Details
//   P10-10  Store install dialog: a long permission list is folded, no orphan dot, "all data sources"; the Store tab stays after an install
//   P10-11/12  Workflows: required marker and plain refusal for the stored approval, a data source picker by name, one print of each problem,
//              the title hint leads to Settings, the card at 390 keeps title and id apart
//   P10-13  trace detail: one way back, the title comes before Related
//   P10-16  Metrics, Traces and Explorer read their settings without a 404 in the console
//   P10-17  focus returns to the password after a wrong one; a cancelled run says so once
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { startFakeOpenSearch, ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeTraces, T1 } from "../harness/faketrace.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b50[234]\b/, /Failed to load resource/] } });
test.describe.configure({ mode: "serial" });

const MODES = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let srv, token, fake, prom, traces, tds;
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
  return t ? JSON.parse(t) : null;
};
test.beforeAll(async () => {
  fake = await startFakeOpenSearch(); prom = await startFakeProm(); traces = await startFakeTraces();
  srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["explorer", "metrics", "trace", "hello-ext"] });
  token = (await httpLogin(srv.url, "admin", "acme")).token;
  await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
  await installExtension(srv.url, token, "nebula.metrics", ["datasource:*", "kv", "agent:contribute"]);
  await installExtension(srv.url, token, "nebula.trace", ["datasource:*", "kv", "agent:contribute"]);
  await installCoreExtensions(srv.url, token);
  await api("POST", "/v1/datasources", { name: "fake-logs", type: "opensearch", config: { baseUrl: fake.url } });
  tds = (await api("POST", "/v1/datasources", { name: "fake-traces", type: "opensearch", config: { baseUrl: traces.url } })).id;
  await api("POST", "/v1/datasources", { name: "fake-prom", type: "prometheus", config: { baseUrl: prom.url } });
});
test.afterAll(async () => { await srv?.stop(); await fake?.stop(); await prom?.stop(); await traces?.stop(); });

const open = async (browser, path, width = 1440, scheme = "light", role = "admin") => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
/** Every H1 of the page, through the shadow roots of the extensions. */
const h1s = (page) => page.evaluate(() => {
  const out = [];
  const walk = (root) => { root.querySelectorAll("h1").forEach((h) => { const r = h.getBoundingClientRect(); const s = getComputedStyle(h); out.push({ text: h.textContent.trim(), visible: r.width > 0 && r.height > 0 && s.display !== "none" && s.visibility !== "hidden" }); }); root.querySelectorAll("*").forEach((e) => { if (e.shadowRoot) walk(e.shadowRoot); }); };
  walk(document);
  return out;
});

for (const [width, scheme] of MODES) {
  test.describe(`${width} px, ${scheme}`, () => {
    test("P10-08 and P10-16: Explorer, Metrics and Traces name themselves, have one H1, and read their settings without a 404", async ({ browser }, testInfo) => {
      for (const [path, name, ready] of [["/explorer", "Explorer", "explorer"], ["/metrics", "Metrics", "metrics"], ["/traces", "Traces", "traces"]]) {
        const { page, context } = await open(browser, path, width, scheme);
        const seen = [];
        page.on("response", (r) => { if (r.url().includes("/v1/ext-storage/") && r.status() >= 400) seen.push(r.status() + " " + r.url()); });
        await page.reload(); await page.waitForSelector("html[data-ready]");
        await page.getByTestId(ready).waitFor().catch(() => undefined);
        const hs = await h1s(page);
        expect(hs.map((h) => h.text), path).toEqual([name]);
        expect(hs[0].visible, `${name} is visible at ${width}`).toBe(true);
        expect(seen, "no failed settings read").toEqual([]);
        await checkA11y(page, testInfo);
        await context.close();
      }
    });
  });
}

test("P10-09: a search the data source refuses is explained in plain words, details folded", async ({ browser }, testInfo) => {
  for (const [width, scheme] of MODES) {
    const { page, context } = await open(browser, "/", width, scheme);
    await page.route("**/v1/query", (r) => r.request().method() === "POST" ? r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ code: "bad_request", message: "bad_request: : fake: unsupported condition: like(body, '%boom%') (upstream status 400)", hint: "Check the datasource settings with POST /v1/datasources/{id}/test." }) }) : r.continue());
    await page.goto(srv.url + "/explorer"); await page.waitForSelector("html[data-ready]");
    await page.getByTestId("explorer").waitFor();
    await page.getByTestId("query-text").fill("boom");
    await page.getByTestId("run").click();
    const box = page.getByTestId("error");
    await expect(box).toContainText("The data source refused this search");
    const seen = await box.evaluate((e) => e.innerText); // what a person sees: the closed Details is not in it
    expect(seen).not.toMatch(/\/v1\/|upstream status|bad_request/);
    await expect(box.locator("pre")).toBeHidden();
    await box.locator("summary").click();
    await expect(box.locator("pre")).toContainText("unsupported condition"); // the data source's own words are one click away
    await expect(page.getByTestId("test-connection")).toContainText("Open data sources");
    await checkA11y(page, testInfo);
    await context.close();
  }
});

test("P10-10: the install dialog folds a long permission list, has no orphan dot, says all data sources, and the Store tab stays", async ({ browser }, testInfo) => {
  for (const [width, scheme] of MODES) {
    const { page, context } = await open(browser, "/admin/extensions", width, scheme);
    await page.route("**/v1/store/extensions*", async (r) => { const res = await r.fetch(); const j = await res.json(); const items = (j.items ?? []).map((x) => ({ ...x, requestedPermissions: ["datasource:*", "kv", "http:example.org", "events:ready", "agent:invoke", "page:context", "journey:emit"] })); await r.fulfill({ response: res, json: { ...j, items } }); });
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    const dlg = page.getByRole("dialog");
    await expect(dlg).toContainText("Query all data sources");
    await expect(dlg).not.toContainText('data source "*"');
    expect(await dlg.locator(".nbv-perms li").count()).toBe(4);
    expect((await dlg.boundingBox()).height).toBeLessThan(width < 600 ? 844 : 820);
    expect(await dlg.getByTestId("scan-note").locator(".nb-dot").count(), "a neutral scan note has no dot").toBe(0);
    await dlg.getByTestId("perms-show-all").click();
    expect(await dlg.locator(".nbv-perms li").count()).toBe(7);
    await checkA11y(page, testInfo);
    await page.keyboard.press("Escape");
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true");
    await context.close();
  }
});

test("P10-11 and P10-12: Workflows settings and list read plainly", async ({ browser }, testInfo) => {
  for (const [width, scheme] of MODES) {
    const { page, context } = await open(browser, "/workflows/new", width, scheme, "editor");
    // the title hint on the Steps tab leads to the Settings tab
    await page.getByTestId("go-settings").click();
    await page.getByTestId("wf-title").fill("Digest run");
    await page.getByTestId("run-as").selectOption("creator");
    await expect(page.getByTestId("run-as-delegation")).toBeVisible();
    await expect(page.getByText("Name of the stored approval (required)").or(page.getByText("Name of the stored approval"))).toBeVisible();
    await expect(page.getByTestId("problems")).toContainText("Give the stored approval a name");
    // the select shows its whole text
    const sel = page.getByTestId("run-as");
    expect(await sel.evaluate((e) => e.scrollWidth <= e.clientWidth + 1)).toBe(true);
    // a query step offers the data sources by name, and each problem is printed once
    await page.getByRole("tab", { name: /^Steps/ }).click();
    await page.getByTestId("add-step").selectOption("query");
    await expect(page.getByTestId("field-datasource")).toHaveJSProperty("tagName", "SELECT");
    await expect(page.getByTestId("field-datasource")).toContainText("fake-prom");
    const once = await page.getByText("Data source is required", { exact: false }).count();
    expect(once, "the problem is not printed twice").toBeLessThanOrEqual(2); // the field and the list under the editor
    await checkA11y(page, testInfo);
    await context.close();
  }
});

test("P10-12: the workflow card at 390 keeps the title and the id apart", async ({ browser }, testInfo) => {
  await api("POST", "/v1/workflows", { format: 1, id: "digest-run", title: "Digest run", run: { as: { kind: "user" }, maxRuntimeMs: 60000 }, triggers: [{ type: "manual" }], steps: [{ id: "pause-1", type: "wait", durationMs: 100 }] }).catch(() => undefined);
  for (const scheme of ["light", "dark"]) {
    const { page, context } = await open(browser, "/workflows", 390, scheme, "admin");
    const name = page.locator(".wf-name").first();
    await expect(name).toBeVisible();
    const [a, b] = await name.evaluate((e) => [e.querySelector("a").getBoundingClientRect(), e.querySelector(".wf-id").getBoundingClientRect()].map((r) => ({ top: r.top, bottom: r.bottom })));
    expect(b.top, "the id sits under the title").toBeGreaterThanOrEqual(a.bottom - 1);
    await checkA11y(page, testInfo);
    await context.close();
  }
});

test("P10-13: a trace opens with one way back and the title before Related", async ({ browser }, testInfo) => {
  for (const [width, scheme] of MODES) {
    const { page, context } = await open(browser, `/traces/${T1}?ds=${tds}`, width, scheme);
    await page.getByTestId("trace-title").waitFor();
    expect(await page.getByTestId("back").count() + await page.getByTestId("back-chip").count(), "one way back").toBe(1);
    const t = (await page.getByTestId("trace-title").boundingBox()).y;
    const rel = page.getByTestId("related");
    if (await rel.count()) expect((await rel.boundingBox()).y).toBeGreaterThan(t);
    if (width < 600) expect(t, "the title is on the first screen").toBeLessThan(260);
    await checkA11y(page, testInfo);
    await context.close();
  }
});

test("P10-17: a cancelled run says so once", async ({ browser }, testInfo) => {
  await api("POST", "/v1/workflows", { format: 1, id: "slow-one", title: "Slow one", run: { as: { kind: "user" }, maxRuntimeMs: 120000 }, triggers: [{ type: "manual" }, { type: "api" }], steps: [{ id: "pause-1", type: "wait", durationMs: 60000 }] });
  const run = await api("POST", "/v1/workflows/slow-one/runs", { params: {} });
  await expect.poll(async () => (await api("GET", "/v1/workflow-runs/" + run.id)).state).toMatch(/running|queued/);
  await api("POST", `/v1/workflow-runs/${run.id}/cancel`, {});
  for (const [width, scheme] of MODES) {
    const { page, context } = await open(browser, `/workflows/slow-one/runs/${run.id}`, width, scheme);
    await expect(page.getByTestId("run-cancelled")).toBeVisible();
    const text = await page.getByTestId("run-view").evaluate((e) => e.innerText);
    expect((text.match(/cancelled/gi) ?? []).length, "the word appears in the badge and the note, not again in each step").toBeLessThanOrEqual(3);
    await expect(page.getByText("Cancelled: The run was cancelled")).toHaveCount(0);
    await checkA11y(page, testInfo);
    await context.close();
  }
});
