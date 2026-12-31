// X18 sample data extension (extensions/sample-data, id nebula.sample-data). Always runs against a fake OpenSearch that accepts writes
// (tests/harness/fakesink.mjs); the live dev stack is covered by the Go test core/server/sampledata (NEBULA_DEVDATA=1).
//   - a scripted model that sees only window.nebula.page.describe() and runs commands: install, refresh in both modes, remove
//   - the same page used by hand: preview, collision refusal, progress, destructive confirm
//   - determinism: two deterministic installs write the same documents, random installs differ and replay from the reported seed
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, runAgent } from "../harness/agent.mjs";
import { captureRoots } from "../e2e/lib.mjs";
import { startFakeSink } from "../harness/fakesink.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/, /\b42[02]\b/, /\b50[234]\b/] } });
const X = (name) => `ext.nebula.sample-data.${name}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function boot() {
  const srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["sample-data"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.sample-data", ["datasource:*", "agent:contribute"]);
  const api = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  return { srv, api };
}
// A signed-in page; axe is preloaded before the shell freezes the built-ins, and extension roots are open so locators can see inside.
async function openOn(browser, url, role = "admin", tenant = "acme", path = "/") {
  const { storageState, token } = await httpLogin(url, role, tenant);
  const context = await browser.newContext({ baseURL: url, storageState, viewport: { width: 1280, height: 800 } });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  await page.goto(url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context };
}
/** The page has finished its first load (the skeleton carries data-loading). */
const loaded = (page) => page.locator('[data-testid="sample-data"]:not([data-loading])').waitFor({ timeout: 15000 });
const docsOf = (fake) => Object.fromEntries([...fake.indices].map(([n, ix]) => [n, [...ix.docs.entries()].sort(([a], [b]) => (a < b ? -1 : 1))]));
/** The same data apart from the time base: timestamps are stripped. */
const stripTime = (docs) => JSON.stringify(docs, (k, v) => (k === "@timestamp" || k === "end_time" ? undefined : v));

test.describe("Sample data extension", () => {
  let env, fake;
  test.beforeAll(async () => {
    fake = await startFakeSink();
    env = await boot();
    await env.api("POST", "/v1/datasources", { name: "demo-logs", type: "opensearch", config: { baseUrl: fake.url } });
  });
  test.afterAll(async () => { await env?.srv.stop(); await fake?.stop(); });
  test.beforeEach(() => { fake.indices.clear(); });

  test("a scripted model installs, refreshes and removes through commands only", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/sample-data");
    await loaded(page);
    // The model only knows what the page offers: every step is a command from describe().
    const offered = (await describe(page)).commands.map((c) => c.id);
    for (const n of ["get-state", "select-datasource", "configure", "preview", "install", "status", "remove"]) expect(offered).toContain(X(n));
    const finished = async () => { for (let i = 0; i < 100; i++) { const it = (await runCommand(page, X("status"))).result.installs[0]; if (it && !["installing", "removing"].includes(it.state)) return it; await sleep(100); } throw new Error("job did not finish"); };
    let first, seed1;
    // install is not safe: the shell asks the person, who clicks Allow. Then the model goes on by polling the status command.
    const install = async () => { expect((await runWithPerson(page, X("install"), {})).ok).toBe(true); return { command: X("status") }; };
    const steps = [
      () => ({ command: X("get-state") }),
      (m) => { expect(m.last.result.datasources.map((d) => d.name)).toContain("demo-logs"); return { command: X("select-datasource"), input: { datasource: "demo-logs" } }; },
      () => ({ command: X("configure"), input: { datasets: ["logs", "traces", "metrics"], preset: "small", mode: "deterministic" } }),
      () => ({ command: X("preview") }),
      (m) => {
        const plan = m.last.result.plan;
        expect(plan.blocked).toBe(false);
        expect(plan.targets.map((t) => t.name).sort()).toEqual(["otel-logs-nebula-sample", "otel-metrics-nebula-sample", "otel-traces-nebula-sample"]);
        expect(fake.indices.size).toBe(0); // the preview wrote nothing
        return install(); // the person approves in the shell dialog
      },
      async () => { const it = await finished(); expect(it).toMatchObject({ state: "installed", mode: "deterministic", seed: 42 }); first = stripTime(docsOf(fake)); return install(); }, // refresh
      async () => { const it = await finished(); expect(it.seed).toBe(42); expect(stripTime(docsOf(fake))).toBe(first); return { command: X("configure"), input: { mode: "random" } }; },
      () => install(),
      async () => { const it = await finished(); expect(it.mode).toBe("random"); seed1 = it.seed; expect(seed1).not.toBe(42); expect(stripTime(docsOf(fake))).not.toBe(first); return { done: true }; },
    ];
    let n = 0;
    await runAgent(page, async (ctx, m) => { const f = steps[n++]; return f ? f(m) : { done: true }; }, { maxSteps: 30 });
    expect(n).toBe(steps.length);
    // a person who declines stops the removal: nothing is deleted
    expect(await runWithPerson(page, X("remove"), { datasource: "demo-logs" }, "cancel")).toMatchObject({ ok: false, code: "confirm_declined" });
    expect(fake.indices.size).toBe(3);
    // remove, confirmed by a person in the shell dialog; exactly the three sample indices go
    fake.indices.set("otel-logs-prod", { marker: null, mapping: {}, docs: new Map() });
    expect((await runWithPerson(page, X("remove"), { datasource: "demo-logs" })).ok).toBe(true);
    for (let i = 0; i < 100 && fake.indices.size > 1; i++) await sleep(100);
    expect([...fake.indices.keys()]).toEqual(["otel-logs-prod"]);
    expect((await runCommand(page, X("status"))).result.installs).toEqual([]);
    await context.close();
  });

  test("random mode replays from the reported seed, deterministic mode is stable across runs", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/sample-data");
    await loaded(page);
    const run = async (cfg) => {
      await runCommand(page, X("select-datasource"), { datasource: "demo-logs" });
      await runCommand(page, X("configure"), { datasets: ["logs", "traces"], preset: "small", seed: "", ...cfg });
      const r = await runWithPerson(page, X("install"), {});
      expect(r.ok, JSON.stringify(r)).toBe(true);
      let it;
      for (let i = 0; i < 100; i++) { it = (await runCommand(page, X("status"))).result.installs[0]; if (it.state !== "installing") break; await sleep(100); }
      expect(it.state).toBe("installed");
      return { it, data: stripTime(docsOf(fake)) };
    };
    const a = await run({ mode: "deterministic" });
    const b = await run({ mode: "deterministic" });
    expect(b.data).toBe(a.data);
    expect(a.it.seed).toBe(42);
    const r1 = await run({ mode: "random" });
    const r2 = await run({ mode: "random" });
    expect(r2.it.seed).not.toBe(r1.it.seed);
    expect(r2.data).not.toBe(r1.data);
    const replay = await run({ mode: "random", seed: String(r1.it.seed) });
    expect(replay.it.seed).toBe(r1.it.seed);
    expect(replay.data).toBe(r1.data);
    await runWithPerson(page, X("remove"), { datasource: "demo-logs" });
    await context.close();
  });

  test("the page: preview, a collision is refused and nothing is written, install with progress, status, destructive remove", async ({ browser }) => {
    fake.indices.set("otel-traces-nebula-sample", { marker: null, mapping: {}, docs: new Map([["x", { keep: true }]]) });
    const { page, context } = await openOn(browser, env.srv.url, "admin", "acme", "/sample-data");
    await loaded(page);
    // X25.p25-4: an OpenSearch source starts with logs and traces (no page reads metrics from OpenSearch); metrics can still be ticked
    await expect(page.getByTestId("dataset-logs")).toBeChecked();
    await expect(page.getByTestId("dataset-traces")).toBeChecked();
    await expect(page.getByTestId("dataset-metrics")).not.toBeChecked();
    await page.getByTestId("dataset-metrics").check();
    await expect(page.getByTestId("mode-deterministic")).toBeChecked();
    await expect(page.getByTestId("mode-note")).toContainText("same documents");
    await page.getByTestId("mode-random").check();
    await expect(page.getByTestId("mode-note")).toContainText("new random seed");
    await page.getByTestId("mode-deterministic").check();
    await page.getByTestId("preview").click();
    await expect(page.getByTestId("plan")).toHaveAttribute("data-blocked", "true");
    await expect(page.getByTestId("plan-otel-traces-nebula-sample")).toContainText("refuse");
    await expect(page.getByTestId("install")).toBeDisabled();
    expect(fake.indices.get("otel-traces-nebula-sample").docs.size).toBe(1);
    // choose another namespace: now it is clean
    await page.getByTestId("opt-namespace").fill("page-sample");
    await page.getByTestId("preview").click();
    await expect(page.getByTestId("plan")).toHaveAttribute("data-blocked", "false");
    await expect(page.getByTestId("plan-otel-logs-page-sample")).toContainText("create");
    await checkA11y(page, test.info());
    await page.getByTestId("install").click();
    await expect(page.getByTestId("notice")).toContainText("Install started");
    const card = page.getByTestId("install-" + (await page.getByTestId("ds-select").inputValue()));
    await expect(card).toHaveAttribute("data-state", "installed", { timeout: 15000 });
    await expect(card).toContainText("deterministic");
    await expect(card).toContainText("otel-metrics-page-sample");
    expect(fake.indices.get("otel-logs-page-sample").marker).toBeTruthy();
    expect(fake.indices.get("otel-traces-nebula-sample").docs.size).toBe(1); // still untouched
    await expect(page.getByTestId("install")).toContainText("Refresh sample data");
    await expect(page.getByTestId("install")).toBeEnabled();
    await checkA11y(page, test.info());
    const selected = await page.getByTestId("ds-select").inputValue();
    // remove needs the typed datasource name
    await card.getByRole("button", { name: "Remove" }).click();
    await expect(page.getByRole("dialog")).toContainText("otel-logs-page-sample");
    await expect(page.getByTestId("remove-confirm")).toBeDisabled();
    await page.getByTestId("remove-type").fill("demo-logs");
    await expect(page.getByTestId("remove-confirm")).toBeEnabled();
    // color-contrast is off only while the modal is open: axe measures every element against the translucent backdrop, which flags the whole page;
    // the same elements pass in the scans before and after, and the kit tokens are checked by packages/ui/scripts/contrast.mjs.
    await checkA11y(page, test.info(), { disable: ["color-contrast"] });
    await page.getByTestId("remove-confirm").click();
    await expect(page.getByTestId("status")).toHaveCount(0, { timeout: 15000 });
    expect([...fake.indices.keys()]).toEqual(["otel-traces-nebula-sample"]); // only the foreign index is left
    // X25.p27-3: the status line says it is finished, and the data source picker keeps what was chosen
    await expect(page.getByTestId("notice")).toHaveText(/Removed \d+ objects?\./);
    await expect(page.getByTestId("ds-select")).toHaveValue(selected);
    // dark theme
    await page.evaluate(() => window.nebula.commands.run("theme.mode", { mode: "dark" }));
    await page.getByTestId("preview").click();
    await expect(page.getByTestId("plan")).toBeVisible();
    await expect(page.getByTestId("preview")).toBeEnabled(); // not mid load: the button shows a spinner while the preview runs
    await checkA11y(page, test.info());
    await context.close();
  });

  test("only administrators can use the page, and the API refuses without confirmation", async ({ browser }) => {
    const { page, context } = await openOn(browser, env.srv.url, "viewer", "acme", "/sample-data");
    await expect(page.getByText("Administrators only")).toBeVisible();
    await context.close();
    const bad = await fetch(env.srv.url + "/v1/sampledata/install", { method: "POST", headers: { Authorization: "Bearer " + (await httpLogin(env.srv.url, "admin", "acme")).token, "Content-Type": "application/json" }, body: JSON.stringify({ datasourceId: "x", datasets: ["logs"] }) });
    expect([404, 422]).toContain(bad.status);
  });
});
