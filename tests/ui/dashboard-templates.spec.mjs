// X28.7: ready-made dashboards over the OpenTelemetry sample data. nebula.sample-data contributes three templates to the dashboards.template point;
// the Dashboards page offers them after the sample data is installed, one click creates one, and every panel draws (real data from the fakes of the
// harness: tests/harness/fakeprom.mjs for the metrics, fakesink.mjs for the logs, both fed by a real sample data install).
//   - before an install the templates are listed but cannot be used, and the card says what to install
//   - after an install each template creates a dashboard whose panels all render, in light, dark and at 390 px (VIZ_SHOTS=<dir> keeps the screenshots)
//   - the operator option (tenant key templates:provision) creates them shared, once, and removes them again with the data
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeSink } from "../harness/fakesink.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/, /\b42[02]\b/] } });
const TPL = { "otel-red": 11, "otel-logs-overview": 7, "otel-host-process": 7, "otel-host-use": 16, "otel-k8s-cluster": 18, "otel-runtime": 11, "otel-db-client": 9 }; // panels per template
// the templates the fake Prometheus (tests/harness/fakeprom.mjs) can draw; the X40 monitoring templates (host, Kubernetes, runtime, database) need real series and are checked in tests/ext/sample-templates.test.mjs and core/server/sampledata/templates_test.go
const DRAWN = ["otel-red", "otel-logs-overview", "otel-host-process"];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function boot() {
  const prom = await startFakeProm(), sink = await startFakeSink();
  const srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["dashboards", "sample-data"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  await installExtension(srv.url, token, "nebula.sample-data", ["datasource:*"]);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  const logs = await call("POST", "/v1/datasources", { name: "sample-logs", type: "opensearch", config: { baseUrl: sink.url } });
  const metrics = await call("POST", "/v1/datasources", { name: "sample-metrics", type: "prometheus", config: { baseUrl: prom.url } });
  const install = async () => {
    await call("POST", "/v1/sampledata/install", { datasourceId: logs.id, datasets: ["logs"], preset: "small", mode: "deterministic", options: {}, confirm: true });
    await call("POST", "/v1/sampledata/install", { datasourceId: metrics.id, datasets: ["metrics"], preset: "small", mode: "deterministic", options: {}, confirm: true });
    for (let i = 0; i < 100; i++) {
      const s = await call("GET", "/v1/sampledata/status");
      if (s.items.length === 2 && s.items.every((x) => x.state === "installed")) return;
      if (s.items.some((x) => x.state === "failed")) throw new Error("install failed: " + JSON.stringify(s.items));
      await sleep(200);
    }
    throw new Error("install did not finish");
  };
  const stop = async () => { await srv.stop(); await prom.stop(); await sink.stop(); };
  return { srv, call, install, logs, metrics, stop };
}

/** Every panel of the open dashboard has drawn: no error box, no fallback, a ready viz host (a text panel has none of the data states, it is a viz host too). */
async function allDrawn(page, n) {
  await expect(page.locator("[data-panel]")).toHaveCount(n);
  await expect(page.locator("[data-panel] .gp-err")).toHaveCount(0);
  await expect(page.locator("[data-panel] [data-testid=viz-host][data-state=ready]")).toHaveCount(n, { timeout: 20000 });
  await expect(page.locator("[data-panel] [data-testid=viz-fallback]")).toHaveCount(0);
}

test("before the sample data exists the templates are listed with what they need, and cannot be used", async ({ browser }) => {
  const b = await boot();
  try {
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards");
    await expect(page.getByTestId("db-templates")).toBeVisible();
    for (const id of Object.keys(TPL)) {
      await expect(page.getByTestId(`db-tpl-${id}`)).toBeVisible();
      await expect(page.getByTestId(`db-tpl-reason-${id}`)).toContainText("Install it first");
      await expect(page.getByTestId(`db-tpl-use-${id}`)).toBeDisabled();
    }
    await page.getByTestId("db-tpl-action-otel-red").click();
    await expect(page.getByTestId("sample-data")).toBeVisible(); // the way out leads to the Sample data page
    await context.close();
  } finally { await b.stop(); }
});

test("after an install each template creates a dashboard whose panels all draw", async ({ browser }, testInfo) => {
  const b = await boot();
  try {
    await b.install();
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards");
    for (const [id, n] of Object.entries(TPL)) {
      await expect(page.getByTestId(`db-tpl-use-${id}`)).toBeEnabled({ timeout: 15000 });
      await expect(page.getByTestId(`db-tpl-meta-${id}`)).toContainText(`${n} panels`);
    }
    await checkA11y(page, testInfo);
    // content share: how much of the first screen the template cards use, against the page header and the empty-state call to action
    const share = await page.evaluate(() => {
      const root = [...document.querySelectorAll("*")].map((e) => e.shadowRoot).find((r) => r?.querySelector('[data-testid="db-templates"]'));
      const t = root.querySelector('[data-testid="db-templates"]').getBoundingClientRect();
      return { sectionTop: Math.round(t.top), sectionHeight: Math.round(t.height), viewport: innerHeight, share: +(Math.min(t.bottom, innerHeight) - Math.min(t.top, innerHeight)) / innerHeight };
    });
    await testInfo.attach("content-share.json", { body: JSON.stringify(share), contentType: "application/json" });
    expect(share.share, "the template cards use at least a third of the first screen").toBeGreaterThan(0.33);
    const shot = (name) => process.env.VIZ_SHOTS && page.screenshot({ path: join(process.env.VIZ_SHOTS, name + ".png"), fullPage: true });
    await shot("templates-light");
    for (const [id, n] of Object.entries(TPL).filter(([k]) => DRAWN.includes(k))) {
      await page.goto(b.srv.url + "/dashboards");
      await page.waitForSelector("html[data-ready]");
      await page.getByTestId(`db-tpl-use-${id}`).click();
      await expect(page.getByTestId("dashboard")).toBeVisible();
      await allDrawn(page, n);
      for (const [scheme, size] of [["light", { width: 1280, height: 900 }], ["dark", { width: 1280, height: 900 }], ["light", { width: 390, height: 844 }]]) {
        await page.emulateMedia({ colorScheme: scheme });
        await page.setViewportSize(size);
        await page.reload(); await page.waitForSelector("html[data-ready]"); // a phone is a fresh load, not a resized desktop
        await allDrawn(page, n);
        await shot(`${id}-${scheme}-${size.width}`);
        if (scheme === "light" && size.width === 1280) await checkA11y(page, testInfo);
      }
      await page.emulateMedia({ colorScheme: "light" });
      await page.setViewportSize({ width: 1280, height: 800 });
    }
    // the Sample data page links to the dashboards from its success state
    await page.goto(b.srv.url + "/sample-data");
    await expect(page.getByTestId(`success-${b.metrics.id}`)).toBeVisible();
    await page.getByTestId("go-dashboards").first().click();
    await expect(page.getByTestId("dashboards")).toBeVisible();
    // one dashboard per template now exists (personal), the list shows them with their panels
    await page.goto(b.srv.url + "/dashboards");
    await expect(page.locator("[data-testid^=db-open-]")).toHaveCount(DRAWN.length);
    await shot("list-after");
    await context.close();
  } finally { await b.stop(); }
});

test("operator option: templates:provision makes them shared dashboards once, and removes them with the data", async ({ browser }) => {
  const b = await boot();
  try {
    await b.install();
    await b.call("PUT", "/v1/ext-storage/nebula.dashboards/tenant/templates:provision", { value: { templates: ["*"] } });
    const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards");
    const tenantIds = async () => (await b.call("GET", "/v1/ext-storage/nebula.dashboards/tenant?prefix=dashboards:")).items?.map((i) => i.key).sort() ?? [];
    await expect.poll(tenantIds, { timeout: 20000 }).toEqual(Object.keys(TPL).map((id) => "dashboards:tpl-" + id).sort());
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("db-open-tpl-otel-red")).toBeVisible();
    await expect.poll(tenantIds).toHaveLength(Object.keys(TPL).length); // idempotent: a second visit creates nothing more
    // remove the sample data: the provisioned dashboards go with it
    for (const i of (await b.call("GET", "/v1/sampledata/status")).items) await b.call("POST", "/v1/sampledata/remove", { datasourceId: i.datasourceId, confirm: true });
    await expect.poll(async () => (await b.call("GET", "/v1/sampledata/status")).items.length, { timeout: 20000 }).toBe(0);
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await expect.poll(tenantIds, { timeout: 20000 }).toEqual([]);
    await context.close();
  } finally { await b.stop(); }
});
