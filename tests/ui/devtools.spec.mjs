// M2d.5 developer tools extension (extensions/devtools, id nebula.devtools): every panel, driven through its commands (a scripted model that
// only sees window.nebula.page.describe()), a11y, admin only, off by config, and the redaction and secrecy promises.
// Each test starts its own server so installing the extension and the config switch do not touch other suites.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installAndApprove, openPage } from "../../packages/testkit/src/index.mjs"; // the extension test kit (X20.2)
import { httpLogin } from "../harness/auth.mjs";
import { runCommand, runAgent } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b40[34]\b/] } });
const X = (name) => `ext.nebula.devtools.${name}`;

async function boot(env = {}) {
  const srv = await startServer({ env, extensions: ["devtools"] });
  await installAndApprove(srv, "nebula.devtools", { grant: ["agent:contribute"] });
  return srv;
}
// A signed-in page on this server (kit: axe preloaded before the shell freezes the built-ins, extension roots open in test mode).
const openTools = async (browser, srv, role = "admin", path = "/devtools") => {
  const { page, context } = await openPage(browser, srv, { role, path });
  return { page, context };
};
const tab = (page, p) => page.getByTestId(`tab-${p}`).click();

test.describe("developer tools", () => {
  let srv;
  test.beforeAll(async () => { srv = await boot(); });
  test.afterAll(async () => { await srv?.stop(); });

  test("extensions panel: state, policy, permissions, contributed commands, activation timing", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await expect(page.getByTestId("devtools")).toBeVisible();
    const row = page.getByTestId("ext-nebula.devtools");
    await expect(row).toContainText("enabled");
    await expect(row).toContainText("default-on");
    await expect(row).toContainText("agent:contribute"); // granted permissions (the reviewed safe actions need it, R115-02)
    await expect(page.getByTestId("ext-cmds-nebula.devtools")).toContainText("ext.nebula.devtools.requests");
    await expect(page.getByTestId("ext-timing-nebula.devtools")).toContainText(/import \d+ ms, activate \d+ ms/);
    await expect(page.getByTestId("hot-reload")).toHaveCount(0); // not a dev server
    await context.close();
  });

  test("X25.33: unsigned is said once above the table, not as a badge on every row", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    const note = page.getByTestId("ext-unsigned-note");
    await expect(note).toContainText(/All \d+ extensions are unsigned|\d+ of \d+ extensions are unsigned/);
    await expect(note.locator(".nb-badge")).toHaveCount(1);
    await expect(page.getByTestId("ext-table").locator(".nb-badge-warning", { hasText: /^unsigned$/ })).toHaveCount(0);
    await context.close();
  });

  test("commands panel: live registry, schema form, run result, history tells click from automation", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    // a real click in the shell first (theme menu), then a command from the devtools form
    await page.getByTestId("theme-menu").click();
    await page.getByTestId("theme-mode-dark").click();
    await tab(page, "commands");
    const n = Number(await page.getByTestId("cmd-count").textContent());
    expect(n).toBeGreaterThan(10);
    await page.getByTestId("cmd-filter").fill("theme.mode");
    await expect(page.getByTestId("cmd-theme.mode")).toBeVisible();
    await expect(page.getByTestId("cmd-nav.go")).toHaveCount(0);
    await page.getByTestId("pick-theme.mode").click();
    await expect(page.getByTestId("run-form")).toBeVisible();
    await page.getByTestId("in-mode").selectOption("light");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("run-result")).toBeVisible();
    // a missing required value is refused before anything runs, and shown
    await page.getByTestId("in-mode").selectOption("");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("run-error")).toContainText("mode is required");
    const rows = page.getByTestId("history-row");
    await expect(rows.filter({ hasText: "theme.mode" }).filter({ hasText: "click" })).not.toHaveCount(0);
    await expect(rows.filter({ hasText: "theme.mode" }).filter({ hasText: "automation" })).not.toHaveCount(0);
    await context.close();
  });

  test("page context panel shows the context JSON, the script block state and what was redacted", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await tab(page, "commands");
    await page.getByTestId("pick-extension.install").click(); // a run form is on the page
    await tab(page, "context");
    const json = await page.getByTestId("context-json").textContent();
    const ctx = JSON.parse(json);
    expect(ctx.schema).toBe("nebula.page/v1");
    expect(ctx.route.path).toBe("/devtools");
    await expect(page.getByTestId("block-state")).toContainText("script block present");
    await expect(page.getByTestId("redaction-summary")).toContainText(/\d+ of \d+ controls redacted/);
    await context.close();
  });

  test("requests panel: calls with status, request id and trace id, errors highlighted, curl has no secret, trace link from a template", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await tab(page, "extensions"); // makes a GET /v1/extensions through ctx.api
    await runCommand(page, "extension.install", { id: "nebula.no-such-ext" }); // a 404 from the server
    await tab(page, "requests");
    const rows = page.getByTestId("req-row");
    await expect(rows.first()).toBeVisible();
    const ext = rows.filter({ hasText: "/v1/extensions?limit" }).first();
    await expect(ext).toContainText("nebula.devtools");
    await expect(ext.getByTestId("req-id")).toHaveText(/\S{6,}/);
    await page.getByTestId("errors-only").check();
    const bad = page.getByTestId("req-row").first();
    await expect(bad).toHaveAttribute("data-status", "404");
    await expect(bad).toContainText("automation"); // the command carried X-Nebula-Source
    await bad.getByTestId("copy-curl").click();
    const curl = await page.getByTestId("curl-out").textContent();
    expect(curl).toMatch(/^curl -sS -X \w+ 'http:\/\/127\.0\.0\.1:\d+\/v1\//);
    expect(curl).toContain("$NEBULA_TOKEN");
    expect(curl).not.toMatch(/Bearer [A-Za-z0-9_-]{16,}|nebula_csrf|session/i);
    // trace link
    await page.getByTestId("trace-template").fill("http://127.0.0.1:16686/trace/{traceId}");
    await expect(bad.getByTestId("trace-link")).toHaveAttribute("href", /^http:\/\/127\.0\.0\.1:16686\/trace\/[0-9a-f]{32}$/);
    await page.getByTestId("trace-template").fill("javascript:alert({traceId})");
    await expect(bad.getByTestId("trace-link")).toHaveCount(0);
    await context.close();
  });

  test("the recorder never keeps query values, headers or bodies", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await runCommand(page, "extension.store", { q: "super-secret-search" });
    const all = await page.evaluate(() => JSON.stringify(window.nebula.diagnostics.requests()));
    expect(all).toContain("/v1/store");
    expect(all).not.toContain("super-secret-search");
    expect(all).not.toMatch(/authorization|bearer|idempotency/i);
    await context.close();
  });

  test("performance panel: boot timings, bundle sizes from resource timing, extension activation, health check", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await tab(page, "performance");
    await expect(page.getByTestId("boot-timings")).toContainText(/response end \d+ ms/);
    await expect(page.getByTestId("bundle-totals")).toContainText(/shell [\d.]+ (KB|B), extensions [\d.]+ (KB|B)/);
    await expect(page.getByTestId("bundle-table").locator("tbody tr").first()).toBeVisible();
    await expect(page.getByTestId("activation-list")).toContainText("nebula.devtools");
    await page.getByTestId("ping").click();
    await expect(page.getByTestId("ping-result")).toContainText("answered 200");
    await context.close();
  });

  test("config panel: layers, filter, secrets redacted, flags; theme panel switches themes and shows tokens", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    await tab(page, "config");
    await expect(page.getByTestId("cfg-ui.devtools.enabled")).toBeVisible();
    await expect(page.getByTestId("layer-summary")).toContainText("default");
    await page.getByTestId("cfg-filter").fill("ui.theme");
    await expect(page.getByTestId("cfg-ui.theme")).toBeVisible();
    await expect(page.getByTestId("cfg-table").locator("tbody tr")).toHaveCount(1); // the filter narrows
    await page.getByTestId("cfg-filter").fill("");
    const text = await page.getByTestId("cfg-table").textContent();
    expect(text).not.toMatch(/hunter2|-----BEGIN/);
    await expect(page.getByTestId("flag-table")).toBeVisible();
    await tab(page, "theme");
    await expect(page.getByTestId("theme-state")).toContainText("nebula");
    await expect(page.getByTestId("token-nb-primary")).toContainText(/#|rgb|hsl|oklch/);
    await page.getByTestId("theme-paper").click();
    await expect(page.getByTestId("theme-state")).toContainText("paper");
    await expect(page.locator("html")).toHaveAttribute("data-nebula-theme", "paper");
    await context.close();
  });

  test("a scripted model that sees only the page context finds out why a call failed, using only commands", async ({ browser }) => {
    const { page, context } = await openTools(browser, srv);
    const policy = (ctx, mem) => {
      const offered = ctx.commands.map((c) => c.id);
      expect(offered).toEqual(expect.arrayContaining([X("extensions"), X("requests"), X("commands"), X("config"), X("performance"), X("page-context"), X("run-history"), X("theme"), X("open-panel")]));
      if (!mem.results["extension.install"]) return { command: "extension.install", input: { id: "nebula.no-such-ext" } }; // the task: try it ...
      if (!mem.results[X("requests")] && mem.last?.ok === false) return { command: X("requests"), input: { errorsOnly: true, limit: 5 } }; // ... and find out why it failed
      if (!mem.results[X("requests")]) return { command: X("requests"), input: { errorsOnly: true, limit: 5 } };
      const bad = mem.results[X("requests")][0];
      return { done: true, answer: { status: bad.status, path: bad.path, hasRequestId: !!bad.requestId, hasTrace: /^[0-9a-f]{32}$/.test(bad.traceId), source: bad.source } };
    };
    // the failing install rejects, so the loop records it as not ok and moves on
    const r = await runAgent(page, (ctx, mem) => { if (mem.last?.command === "extension.install") mem.results["extension.install"] = mem.last; return policy(ctx, mem); });
    expect(r.answer).toMatchObject({ status: 404, hasRequestId: true, hasTrace: true, source: "automation" });
    expect(r.answer.path).toMatch(/^\/v1\/(store|extensions)/);
    // and the other read-only commands answer with data
    const ext = (await runCommand(page, X("extensions"))).result;
    expect(ext.find((e) => e.id === "nebula.devtools")).toMatchObject({ state: "enabled", policy: "default-on", granted: ["agent:contribute"] });
    expect((await runCommand(page, X("commands"), { source: "nebula.devtools" })).result.map((c) => c.id)).toContain(X("requests"));
    const cfg = (await runCommand(page, X("config"), { prefix: "ui.devtools" })).result;
    expect(cfg).toEqual([expect.objectContaining({ key: "ui.devtools.enabled", source: "default", secret: false })]);
    const perf = (await runCommand(page, X("performance"))).result;
    expect(perf.bytes.shell).toBeGreaterThan(0);
    const pc = (await runCommand(page, X("page-context"))).result;
    expect(pc.context.schema).toBe("nebula.page/v1");
    expect((await runCommand(page, X("theme"))).result.available).toContain("paper");
    // open-panel changes what the page shows, and the page publishes it
    expect((await runCommand(page, X("open-panel"), { panel: "config" })).ok).toBe(true);
    await expect(page.getByTestId("panel-config")).toBeVisible();
    // unknown panel is refused by the dispatcher
    expect((await runCommand(page, X("open-panel"), { panel: "secrets" })).code).toBe("invalid_input");
    await context.close();
  });

  test("a11y: every panel passes axe in light and dark, tabs work with the arrow keys", async ({ browser }, testInfo) => {
    const { checkA11y } = await import("../harness/a11y.mjs");
    const { page, context } = await openTools(browser, srv);
    for (const mode of ["light", "dark"]) {
      await page.evaluate((m) => window.nebula.commands.run("theme.mode", { mode: m }), mode);
      for (const p of ["extensions", "commands", "context", "requests", "performance", "config", "theme"]) {
        await tab(page, p);
        await expect(page.getByTestId(`panel-${p}`)).toBeVisible();
        await checkA11y(page, testInfo);
      }
    }
    await tab(page, "extensions");
    await page.keyboard.press("ArrowRight");
    await expect(page.getByTestId("tab-commands")).toBeFocused();
    await expect(page.getByTestId("tab-commands")).toHaveAttribute("aria-selected", "true");
    await context.close();
  });
});

test.describe("secrets and who may use it", () => {
  test("a secret config value never reaches the config table, the command result or the page", async ({ browser }) => {
    const secret = Buffer.from("SENTINEL-SENTINEL-SENTINEL-12345").toString("base64");
    const srv = await boot({ NEBULA_VAULT_MASTER_KEY: secret });
    try {
      const { page, context } = await openTools(browser, srv);
      await tab(page, "config");
      await expect(page.getByTestId("cfg-vault.master_key")).toContainText("[redacted]");
      expect(await page.locator("html").evaluate((h) => h.outerHTML + [...document.querySelectorAll("*")].map((e) => e.shadowRoot?.innerHTML ?? "").join(""))).not.toContain(secret);
      const r = await runCommand(page, X("config"), { prefix: "vault" });
      expect(JSON.stringify(r)).not.toContain(secret);
      expect(r.result.find((c) => c.key === "vault.master_key")).toMatchObject({ secret: true, value: "[redacted]" });
      await context.close();
    } finally { await srv.stop(); }
  });

  test("the server enforces admin on the data behind the panels, whatever the UI does", async () => {
    const srv = await boot();
    try {
      const { token } = await httpLogin(srv.url, "viewer", "acme");
      for (const path of ["/v1/config", "/v1/flags"]) {
        const r = await fetch(srv.url + path, { headers: { Authorization: "Bearer " + token } });
        expect(r.status, path).toBe(403);
      }
    } finally { await srv.stop(); }
  });

  test("a non-admin sees no nav entry, no commands, no recorded calls, and the page says why", async ({ browser }) => {
    const srv = await boot();
    try {
      const { page, context } = await openTools(browser, srv, "viewer");
      await expect(page.getByTestId("devtools-off")).toBeVisible({ timeout: 20_000 });
      await expect(page.getByTestId("devtools-off")).toContainText("need an administrator");
      await expect(page.locator(".nb-crumbs [aria-current=page]")).toHaveText("Developer tools"); // X25.p50-2
      await expect(page.getByTestId("nav-devtools")).toHaveCount(0);
      const ids = await page.evaluate(() => window.nebula.commands.listAll().map((c) => c.id));
      expect(ids.filter((i) => i.startsWith("ext.nebula.devtools"))).toEqual([]);
      const diag = await page.evaluate(async () => { try { return { enabled: window.nebula.diagnostics.enabled, r: window.nebula.diagnostics.requests() }; } catch (e) { return { enabled: false, error: String(e.message) }; } });
      expect(diag.enabled).toBe(false); expect(diag.error).toMatch(/forbidden/);
      expect((await runCommand(page, X("requests"))).ok).toBe(false);
      await context.close();
    } finally { await srv.stop(); }
  });

  test("switched off by config ui.devtools.enabled=false: nothing is recorded even for an admin", async ({ browser }) => {
    const srv = await boot({ NEBULA_UI_DEVTOOLS: "false" });
    try {
      const { page, context } = await openTools(browser, srv);
      await expect(page.getByTestId("devtools-off")).toBeVisible({ timeout: 20_000 });
      await expect(page.getByTestId("nav-devtools")).toHaveCount(0);
      expect(await page.evaluate(() => window.nebula.diagnostics.enabled)).toBe(false);
      await context.close();
    } finally { await srv.stop(); }
  });
});
