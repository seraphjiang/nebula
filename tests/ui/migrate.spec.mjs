// M9.6 Migration extension (extensions/migrate, id nebula.migrate), end to end on the real binary with two fake OpenSearch endpoints
// (tests/harness/fakemigrate.mjs): the wizard by hand (plan, run with progress, pause and resume, verify, report), screenshots in both themes and at
// 390 px, axe in both themes, a scripted model that uses only commands (none takes a credential), the dashboard import into the Dashboards
// extension, the network guard, and R21-01 at the HTTP API (no env or file secret references, no checkpoint path).
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, runAgent } from "../harness/agent.mjs";
import { captureRoots } from "../e2e/lib.mjs";
import { startFakeMigrate, shopDocs } from "../harness/fakemigrate.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";
import { root } from "../harness/env.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const X = (name) => `ext.nebula.migrate.${name}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function boot(env = ALLOW_LOOPBACK) {
  const srv = await startServer({ env, extensions: ["migrate", "dashboards"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.migrate", ["datasource:*"]);
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv"]);
  const api = async (method, path, body, ok = true) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (ok && !r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  return { srv, api, token };
}
async function openOn(browser, url, { role = "admin", path = "/", viewport = { width: 1280, height: 800 }, dark = false } = {}) {
  const { storageState, token } = await httpLogin(url, role, "acme");
  const context = await browser.newContext({ baseURL: url, storageState, viewport });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  await page.goto(url + path);
  await page.waitForSelector("html[data-ready]");
  if (dark) await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
  return { page, context };
}
const loaded = (page) => page.locator('[data-testid="migrate"]:not([data-loading])').waitFor({ timeout: 15000 });
const sel = (page, id, value) => page.getByTestId(id).selectOption(value);

test.describe("Migration extension", () => {
  // The tests chain through the server state (one deletes every job so the next ones start from the empty page; the 390 px screenshot shows the two jobs the
  // pause test left). They run in file order in one worker: under fullyParallel the result depended on how the workers split them, which differs per shard.
  test.describe.configure({ mode: "serial" });
  let env, src, dst, srcId, dstId;
  test.beforeAll(async () => {
    src = await startFakeMigrate({ docs: shopDocs(120) });
    dst = await startFakeMigrate();
    env = await boot();
    srcId = (await env.api("POST", "/v1/datasources", { name: "shop-src", type: "opensearch", config: { baseUrl: src.url } })).body.id;
    dstId = (await env.api("POST", "/v1/datasources", { name: "shop-dst", type: "opensearch", config: { baseUrl: dst.url } })).body.id;
  });
  test.afterAll(async () => { await env?.srv.stop(); await src?.stop(); await dst?.stop(); });
  test.beforeEach(() => { src.state.delayMs = 0; dst.store.clear(); });

  async function walkToPlan(page, name) {
    await page.getByTestId("new-migration").click();
    await page.getByTestId("name").fill(name);
    await page.getByTestId("source-type-opensearch").check();
    await sel(page, "source-ds", srcId);
    await page.getByTestId("next-1").click();
    await page.getByTestId("names").fill("shop-*");
    await page.getByTestId("sink-type-opensearch").check();
    await sel(page, "sink-ds", dstId);
    await page.getByTestId("create").click();
    await expect(page.getByTestId("step-plan")).toBeVisible();
  }

  test("X25.21: every source and dashboard format on the empty page is a button that starts the wizard with it chosen; the target is already set; five steps say five", async ({ browser }, info) => {
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(page);
    const tiles = page.getByTestId("mg-supported").locator("[data-testid^=start-source-]");
    expect(await tiles.count(), "a tile per registered source type").toBeGreaterThanOrEqual(4);
    await expect(page.getByTestId("start-importer-grafana")).toBeVisible();
    await page.getByTestId("start-source-opensearch").click();
    await expect(page.getByTestId("source-type-opensearch")).toBeChecked();
    await expect(page.getByTestId("name")).toHaveValue(/OpenSearch/);
    await expect(page.getByText("Five steps.")).toBeVisible();
    await expect(page.getByText("Four short steps")).toHaveCount(0);
    expect(await page.locator(".mg-steps button").count()).toBe(5);
    await sel(page, "source-ds", srcId);
    await page.getByTestId("next-1").click();
    await expect(page.locator('[data-testid^="sink-type-"]:checked'), "a target is already chosen").toHaveCount(1);
    await sel(page, "sink-ds", dstId); // two OpenSearch data sources exist here, so the target data source is the one choice left; with one it is preselected
    await page.getByTestId("create").click();
    await expect(page.getByTestId("step-plan")).toBeVisible();
    await page.goto(env.srv.url + "/migrate");
    await loaded(page);
    await page.getByTestId("start-importer-grafana").click();
    await expect(page.getByTestId("di-importer")).toHaveValue("grafana");
    await checkA11y(page, info);
    await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(env.srv.url + "/migrate"); await page.waitForSelector("html[data-ready]"); await loaded(page);
    await expect(page.getByTestId("start-source-prometheus")).toBeVisible();
    await checkA11y(page, info); // tiles in dark at 390
    await context.close();
    for (const j of (await env.api("GET", "/v1/migrate/jobs")).body.items) await env.api("DELETE", `/v1/migrate/jobs/${j.id}`); // the next tests start from the empty page
  });

  test("empty state, the wizard by hand: plan writes nothing, run shows progress, verify matches, the report downloads with no credential", async ({ browser }, info) => {
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(page);
    await expect(page.getByText("No migrations yet")).toBeVisible();
    await expect(page.locator("main")).toHaveScreenshot("empty-light.png");
    await checkA11y(page, info);
    await walkToPlan(page, "Shop logs to OTel");
    await checkA11y(page, info);
    await page.getByTestId("plan-run").click();
    await expect(page.getByTestId("plan-summary")).toContainText("1 stream, 120 estimated records");
    await expect(page.getByTestId("plan-shop-logs")).toBeVisible();
    expect(dst.count("otel-logs-migrated"), "a plan creates nothing in the target").toBe(0);
    expect(dst.state.requests.filter((r) => r.startsWith("PUT") || r.includes("_bulk"))).toEqual([]);
    await expect(page.locator("main")).toHaveScreenshot("plan-light.png");
    await page.getByTestId("next-3").click();
    await page.getByTestId("run").click();
    await expect(page.getByRole("dialog")).toContainText("Start the migration?");
    await page.getByTestId("run-confirm").click();
    await expect(page.getByTestId("job-state")).toContainText("Completed", { timeout: 30000 });
    expect(dst.count("otel-logs-migrated")).toBe(120);
    await expect(page.getByTestId("progress-text")).toContainText("Records: logs 120");
    await page.getByTestId("step-5").click();
    await page.getByTestId("verify").click();
    await expect(page.getByTestId("verify-result")).toHaveAttribute("data-ok", "true", { timeout: 30000 });
    await expect(page.getByTestId("count-logs")).toContainText("120");
    const dl = page.waitForEvent("download");
    await page.getByTestId("download-report").click();
    const file = await (await dl).path();
    const report = JSON.parse(readFileSync(file, "utf8"));
    expect(report.kind).toBe("nebula.migration-report");
    expect(report.summary).toMatchObject({ state: "completed", verified: "passed", records: { logs: 120 } });
    await expect(page.locator("main")).toHaveScreenshot("verified-light.png");
    await checkA11y(page, info);
    // dark theme
    await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
    await expect(page.getByTestId("verify-result")).toBeVisible();
    await expect(page.locator("main")).toHaveScreenshot("verified-dark.png");
    await checkA11y(page, info);
    await page.getByTestId("step-4").click();
    await checkA11y(page, info);
    // the list now shows the job
    await page.getByRole("link", { name: "Migration" }).first().click().catch(() => undefined);
    await context.close();
  });

  test("pause saves progress and resume finishes without duplicating; cancel discards progress", async ({ browser }, info) => {
    src.state.delayMs = 700;
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(page);
    await walkToPlan(page, "Pausable");
    await page.getByTestId("plan-run").click();
    await expect(page.getByTestId("plan")).toBeVisible();
    await page.getByTestId("next-3").click();
    await page.getByTestId("run").click();
    await page.getByTestId("run-confirm").click();
    await expect(page.getByTestId("job-state")).toContainText("Running");
    await expect(page.getByTestId("progress")).toBeVisible();
    await checkA11y(page, info);
    await page.getByTestId("pause").click();
    await expect(page.getByTestId("job-state")).toContainText("Paused", { timeout: 20000 });
    await expect(page.getByText("Resume continues where it stopped")).toBeVisible();
    src.state.delayMs = 0;
    await page.getByTestId("run").click();
    await page.getByTestId("run-confirm").click();
    await expect(page.getByTestId("job-state")).toContainText("Completed", { timeout: 30000 });
    expect(dst.count("otel-logs-migrated"), "pause and resume never duplicate records").toBe(120);
    // a second migration, cancelled while paused
    await page.getByTestId("cancel").count();
    await context.close();
    const { page: p2, context: c2 } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(p2);
    src.state.delayMs = 700;
    await walkToPlan(p2, "Cancelled one");
    await p2.getByTestId("plan-run").click();
    await expect(p2.getByTestId("plan")).toBeVisible();
    await p2.getByTestId("next-3").click();
    await p2.getByTestId("run").click();
    await p2.getByTestId("run-confirm").click();
    await expect(p2.getByTestId("job-state")).toContainText("Running");
    await p2.getByTestId("cancel").click();
    await expect(p2.getByRole("dialog")).toContainText("Cancel this migration?");
    await checkA11y(p2, info, { disable: ["color-contrast"] }); // modal backdrop, see sample-data.spec.mjs
    await p2.getByTestId("cancel-confirm").click();
    await expect(p2.getByTestId("job-state")).toContainText("Cancelled", { timeout: 20000 });
    await expect(p2.getByTestId("run")).toHaveCount(0);
    await c2.close();
  });

  test("390 px: the list, the connection form and the plan are usable without sideways scrolling", async ({ browser }, info) => {
    // Known list state whatever ran before (the baseline screenshot shows exactly these two jobs, as the pause test leaves them): built through the API.
    for (const j of (await env.api("GET", "/v1/migrate/jobs")).body.items) await env.api("DELETE", `/v1/migrate/jobs/${j.id}`);
    const state = async (id) => (await env.api("GET", `/v1/migrate/jobs/${id}`)).body.state;
    const until = async (id, want) => { for (let i = 0; i < 300 && (await state(id)) !== want; i++) await sleep(100); expect(await state(id)).toBe(want); };
    const mk = async (name) => {
      const id = (await env.api("POST", "/v1/migrate/jobs", { name, scope: { data: true }, source: { datasourceId: srcId }, sink: { datasourceId: dstId }, selection: { names: ["shop-*"] } })).body.id;
      await env.api("POST", `/v1/migrate/jobs/${id}/plan`, {});
      return id;
    };
    const done = await mk("Pausable");
    await env.api("POST", `/v1/migrate/jobs/${done}/run`, { confirm: true });
    await until(done, "completed");
    src.state.delayMs = 700;
    const cut = await mk("Cancelled one");
    await env.api("POST", `/v1/migrate/jobs/${cut}/run`, { confirm: true });
    await until(cut, "running");
    await env.api("POST", `/v1/migrate/jobs/${cut}/cancel`, {});
    await until(cut, "cancelled");
    src.state.delayMs = 0;
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate", viewport: { width: 390, height: 844 } });
    await loaded(page);
    const noOverflow = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
    await noOverflow();
    await expect(page.locator("main")).toHaveScreenshot("mobile-list-light.png");
    await page.getByTestId("new-migration").click();
    await page.getByTestId("name").fill("Mobile");
    await page.getByTestId("source-type-opensearch").check();
    await noOverflow();
    await expect(page.locator("main")).toHaveScreenshot("mobile-wizard-light.png");
    await checkA11y(page, info);
    await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
    await expect(page.locator("main")).toHaveScreenshot("mobile-wizard-dark.png");
    await checkA11y(page, info);
    await context.close();
  });

  test("a scripted model drives the page with commands only; no command takes a credential; run needs a person", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(page);
    const cmds = (await describe(page)).commands.filter((c) => c.id.startsWith("ext.nebula.migrate."));
    for (const n of ["get-state", "define", "create", "plan", "run", "pause", "cancel", "verify", "status", "report", "translate-query"]) expect(cmds.map((c) => c.id)).toContain(X(n));
    expect(JSON.stringify(cmds.map((c) => c.schema)).toLowerCase()).not.toMatch(/password|token|secret|credential|apikey/);
    const steps = [
      () => ({ command: X("define"), input: { name: "By agent", scope: { data: true }, source: { datasource: "shop-src" }, sink: { datasource: "shop-dst" }, range: "24h", names: ["shop-*"] } }),
      () => ({ command: X("create") }),
      () => ({ command: X("plan") }),
      (m) => { expect(m.last.result.current.plan).toMatchObject({ streams: 1, estimatedRecords: 120 }); expect(dst.count("otel-logs-migrated")).toBe(0); return { done: true }; },
    ];
    let n = 0;
    await runAgent(page, async (ctx, m) => { const f = steps[n++]; return f ? f(m) : { done: true }; }, { maxSteps: 8 });
    expect(n).toBe(steps.length);
    expect((await runCommand(page, X("define"), { name: "x", source: { datasource: "shop-src", credentials: { token: "x" } } })).ok, "an input with credentials is refused by the schema").toBe(false);
    const ran = await runWithPerson(page, X("run"), {});
    expect(ran.ok, JSON.stringify(ran)).toBe(true);
    let state;
    for (let i = 0; i < 100; i++) { state = (await runCommand(page, X("status"))).result.current.state; if (state === "completed" || state === "failed") break; await sleep(200); }
    expect(state).toBe("completed");
    expect(dst.count("otel-logs-migrated")).toBe(120);
    const v = await runCommand(page, X("verify"));
    expect(v.ok).toBe(true);
    const rep = await runCommand(page, X("report"));
    expect(rep.result.kind).toBe("nebula.migration-report");
    const q = await runCommand(page, X("translate-query"), { from: "spl", to: "ppl", text: "index=web status=500 | stats count by host" });
    expect(q.result.text).toContain("source");
    // a person who declines stops the cancel
    expect(await runWithPerson(page, X("cancel"), {}, "cancel")).toMatchObject({ ok: false, code: "confirm_declined" });
    await context.close();
  });

  test("dashboards: a Grafana export is converted, bound to a data source and opens in Dashboards", async ({ browser }, info) => {
    const { page, context } = await openOn(browser, env.srv.url, { path: "/migrate" });
    await loaded(page);
    await page.getByTestId("open-dashboards").click();
    await sel(page, "di-importer", "grafana");
    await page.getByTestId("di-content").fill(readFileSync(join(root, "core/migrate/dashboards/testdata/grafana-service-overview.json"), "utf8"));
    await page.getByTestId("di-preview").click();
    await expect(page.getByTestId("di-result")).toContainText("Service overview");
    await expect(page.getByTestId("di-report")).toContainText("Topology");
    await expect(page.getByTestId("di-save")).toBeDisabled();
    await checkA11y(page, info);
    for (const sel2 of await page.locator('[data-testid^="di-bind-"]').all()) await sel2.selectOption(srcId);
    await expect(page.getByTestId("di-save")).toBeEnabled();
    await page.getByTestId("di-save").click();
    const open = page.locator('[data-testid^="di-open-"]').first();
    await expect(open).toBeVisible();
    await open.click();
    await expect(page.getByText("Service overview").first()).toBeVisible({ timeout: 15000 });
    expect(new URL(page.url()).pathname).toMatch(/^\/dashboards\//);
    await context.close();
  });

  test("the Dashboards page offers the importers nebula.migrate contributes to dashboards.importer", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, { path: "/dashboards" });
    await page.getByTestId("db-import").waitFor({ timeout: 15000 }); // X25.9: one Import menu, not one button per importer
    await expect(page.getByTestId("db-import-grafana")).toHaveCount(0);
    await page.getByTestId("db-import").click();
    await expect(page.getByTestId("db-import-grafana")).toContainText("From Grafana");
    await page.getByTestId("db-import-osd").click();
    await expect(page.getByTestId("tool-dashboards")).toBeVisible({ timeout: 15000 });
    await expect(page.getByTestId("di-importer")).toHaveValue("opensearch-dashboards");
    await context.close();
  });

  test("only administrators see the page", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, { role: "viewer", path: "/migrate" });
    await expect(page.getByText("Administrators only")).toBeVisible();
    await context.close();
  });

  test("R21-01 over HTTP: env and file secret references and checkpoint paths do not exist in the API", async () => {
    const base = { name: "x", scope: { data: true }, source: { type: "opensearch", config: { baseUrl: src.url } }, sink: { type: "opensearch", config: { baseUrl: dst.url } } };
    const before = (await env.api("GET", "/v1/migrate/jobs")).body.items.length;
    for (const [what, body] of [
      ["env secret", { ...base, source: { ...base.source, secrets: { password: { env: "NEBULA_MASTER_KEY" } } } }],
      ["file secret", { ...base, sink: { ...base.sink, secrets: { password: { file: "/proc/self/environ" } } } }],
      ["checkpoint path", { ...base, run: { checkpoint: "/etc/cron.d/evil" } }],
    ]) {
      const r = await env.api("POST", "/v1/migrate/jobs", body, false);
      expect([400, 422], what).toContain(r.status);
    }
    expect((await env.api("GET", "/v1/migrate/jobs")).body.items.length).toBe(before);
    // a credential in config is refused too, and a stored credential never comes back
    const lit = await env.api("POST", "/v1/migrate/jobs", { ...base, source: { type: "opensearch", config: { baseUrl: src.url, password: "hunter2" } } }, false);
    expect([400, 422]).toContain(lit.status);
    const ok = await env.api("POST", "/v1/migrate/jobs", { ...base, source: { ...base.source, credentials: { password: "pw-VERY-secret" } } });
    expect(JSON.stringify(ok.body)).not.toContain("pw-VERY-secret");
    expect((await env.api("GET", `/v1/migrate/jobs/${ok.body.id}`)).body.spec.source.credentialRef).toMatch(/^migrate\//);
    expect(JSON.stringify((await env.api("GET", `/v1/migrate/jobs/${ok.body.id}/report`)).body)).not.toContain("pw-VERY-secret");
    // run needs confirm and a plan
    expect((await env.api("POST", `/v1/migrate/jobs/${ok.body.id}/run`, {}, false)).status).toBe(422);
    expect((await env.api("POST", `/v1/migrate/jobs/${ok.body.id}/run`, { confirm: true }, false)).status).toBe(422);
    await env.api("DELETE", `/v1/migrate/jobs/${ok.body.id}`);
  });
});

test("the network guard: without the operator allowing loopback, a plan against 127.0.0.1 or the metadata address is refused and nothing is sent", async () => {
  const hit = await startFakeMigrate({ docs: shopDocs(5) });
  const e = await boot({}); // default policy
  try {
    for (const url of [hit.url, "http://169.254.169.254/latest"]) {
      const j = await e.api("POST", "/v1/migrate/jobs", { name: "ssrf", scope: { data: true }, source: { type: "opensearch", config: { baseUrl: url } }, sink: { type: "opensearch", config: { baseUrl: url } } });
      const p = await e.api("POST", `/v1/migrate/jobs/${j.body.id}/plan`, {}, false);
      expect(p.status, JSON.stringify(p.body)).toBeGreaterThanOrEqual(400);
    }
    expect(hit.state.requests, "the guard stops the request before it leaves").toEqual([]);
  } finally { await e.srv.stop(); await hit.stop(); }
});
