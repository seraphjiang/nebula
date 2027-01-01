// End to end for the agent experience: real nebula binary with `--agent-provider fake` (dev echo model, `/tool name {json}`
// triggers a tool call), real headless Chromium. Covers streaming, a tool call, approval with dryRun diff, cancel,
// generative UI + frontend actions, SSE resume after a dropped connection, and the command palette.
// Run: npm run test:e2e   (skipped without Chromium unless NEBULA_REQUIRE_BROWSER=1)
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { buildShell } from "../../scripts/build.mjs";
import { captureRoots } from "./lib.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});

let tmp, bin, browser, srv;
const procs = [];

async function startServer(extra = []) {
  const dir = mkdtempSync(join(tmp, "srv-"));
  const extDir = join(dir, "extensions");
  cpSync(join(root, "extensions/hello-ext"), join(extDir, "hello-ext"), { recursive: true });
  const port = await freePort();
  const p = spawn(bin, ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--agent-provider", "fake", ...extra], { stdio: ["ignore", "ignore", "pipe"] });
  procs.push(p);
  let log = "";
  p.stderr.on("data", (d) => (log += d));
  const url = `http://127.0.0.1:${port}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
    if (i > 600 || p.exitCode !== null) throw new Error("server did not start: " + log);
    await new Promise((r) => setTimeout(r, 100));
  }
  return { url, stop: () => p.kill("SIGTERM") };
}
const api = (path) => fetch(srv.url + path, { headers: { Authorization: "Bearer dev-admin" } }).then((r) => r.json());

before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-e2e-agent-"));
  await buildShell();
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
  srv = await startServer();
});
after(async () => {
  await browser?.close();
  for (const p of procs) p.kill("SIGTERM");
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

async function open(path = "/") {
  const page = await browser.newPage();
  await captureRoots(page, { forceOpen: true }); // Playwright locators cannot pierce the closed dock root (R190-01); isolation.test.mjs asserts it is closed
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  await page.goto(srv.url + path + "#token=dev-admin");
  await page.waitForSelector("html[data-ready]");
  // generous on purpose: the first page of the first test also pays for a cold browser and a busy host
  await page.getByRole("button", { name: "Open agent panel" }).click({ timeout: 90000 });
  await page.getByLabel("Message").waitFor({ timeout: 90000 });
  return { page, errors };
}
const send = async (page, text) => { await page.getByLabel("Message").fill(text); await page.getByRole("button", { name: "Send", exact: true }).click(); };
const idle = (page) => page.locator('aside[aria-label="Agent"][data-status="idle"]').waitFor();

test("streaming reply is rendered as text", { skip }, async () => {
  const { page, errors } = await open();
  try {
    await send(page, "hello <b>there</b>");
    await page.locator(".nb-msg-agent", { hasText: "You said: hello <b>there</b>" }).waitFor();
    await idle(page);
    assert.equal(await page.locator(".nb-msg-agent b").count(), 0, "model text must not become HTML");
    assert.equal(await page.locator("[data-testid=caret]").count(), 0, "caret gone after the stream ends");
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test("tool call (read only) shows a card with its result and needs no approval", { skip }, async () => {
  const { page } = await open();
  try {
    await send(page, "/tool listExtensions {}");
    const card = page.locator(".nb-tool", { hasText: "listExtensions" });
    await card.waitFor();
    await page.locator('.nb-tool[data-status="ok"]', { hasText: "listExtensions" }).waitFor();
    await page.locator(".nb-msg-agent", { hasText: "Tool listExtensions finished." }).waitFor();
    assert.equal(await page.locator("[data-approval]").count(), 0);
  } finally { await page.close(); }
});

test("approval: dryRun diff shown, approve runs the tool; deny does not", { skip }, async () => {
  const { page } = await open();
  try {
    await send(page, '/tool installExtension {"id":"nebula.hello","allowUnsigned":true}');
    const ap = page.locator("[data-approval]");
    await ap.waitFor();
    assert.match(await ap.innerText(), /installExtension/);
    assert.ok(await ap.getByRole("button", { name: "Approve for session" }).isVisible(), "session scope is offered");
    assert.match(await ap.locator("pre[aria-label='Proposed change']").innerText(), /"id": "nebula\.hello"[\s\S]*"state": "installed"/, "dryRun preview is shown before anything runs");
    await ap.getByRole("button", { name: "Deny" }).click();
    await ap.locator(".nb-badge", { hasText: "denied" }).waitFor();
    await idle(page);
    assert.ok(!(JSON.stringify(await api("/v1/extensions")).includes('"nebula.hello"')), "denied: nothing installed");

    await send(page, '/tool installExtension {"id":"nebula.hello","allowUnsigned":true}');
    const ap2 = page.locator("[data-approval]").nth(1);
    await ap2.waitFor();
    await ap2.getByRole("button", { name: "Approve", exact: true }).click();
    await ap2.locator(".nb-badge", { hasText: "approved" }).waitFor();
    await idle(page);
    await page.locator('.nb-tool[data-status="ok"]', { hasText: "installExtension" }).waitFor();
    assert.ok(JSON.stringify(await api("/v1/extensions")).includes('"nebula.hello"'), "approved: installed");
  } finally { await page.close(); }
});

test("cancel while waiting for approval ends the run and re-enables sending", { skip }, async () => {
  const { page } = await open();
  try {
    await send(page, '/tool uninstallExtension {"id":"nebula.hello"}');
    await page.locator("[data-approval]").waitFor();
    await page.getByTestId("stop").click();
    await idle(page);
    await page.getByTestId("stop").waitFor({ state: "detached" });
    await send(page, "after cancel");
    await page.locator(".nb-msg-agent", { hasText: "You said: after cancel" }).waitFor();
    assert.ok(JSON.stringify(await api("/v1/extensions")).includes("nebula.hello"), "cancelled uninstall did not run");
  } finally { await page.close(); }
});

test("generative UI: table renders text only, unknown component falls back to JSON, javascript: links blocked", { skip }, async () => {
  const { page } = await open();
  try {
    const evil = '<img src=x onerror=window.__pwned=1>';
    await send(page, "/tool render_ui " + JSON.stringify({ component: "table", props: { columns: ["a"], rows: [[evil]] } }));
    await page.locator(".nb-block table td", { hasText: evil }).waitFor();
    await idle(page);
    await send(page, "/tool render_ui " + JSON.stringify({ component: "link_list", props: { links: [{ title: "bad", url: "javascript:window.__pwned=1" }, { title: "good", url: "https://example.com/" }] } }));
    await page.locator(".nb-block a", { hasText: "good" }).waitFor();
    await idle(page);
    await send(page, "/tool render_ui " + JSON.stringify({ component: "mystery", props: { x: 1 } }));
    await page.locator(".nb-tool", { hasText: "ui:mystery" }).waitFor();
    await idle(page);
    assert.equal(await page.locator(".nb-block a[href^=javascript]").count(), 0);
    assert.equal(await page.locator("aside img").count(), 0);
    assert.equal(await page.evaluate(() => window.__pwned), undefined);
  } finally { await page.close(); }
});

test("frontend action: needs a click, runs only allowlisted actions", { skip }, async () => {
  const { page } = await open();
  try {
    await send(page, "/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "core.navigate", input: { path: "/hello" }, reason: "see the hello page" } }));
    const card = page.locator('[data-frontend-action="pending"]');
    await card.waitFor();
    await idle(page);
    assert.equal(new URL(page.url()).pathname, "/", "not navigated before the user confirms");
    await card.getByRole("button", { name: "Run" }).click();
    await page.locator('[data-frontend-action="done"]').waitFor();
    assert.equal(new URL(page.url()).pathname, "/hello");

    await send(page, "/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "shell.exec", input: {} } }));
    await page.locator('[data-frontend-action="blocked"]').waitFor();
    await idle(page);
    await send(page, "/tool render_ui " + JSON.stringify({ component: "frontend_action", props: { actionId: "core.navigate", input: { path: "//evil.example" } } }));
    const bad = page.locator('[data-frontend-action="pending"]').last();
    await bad.getByRole("button", { name: "Run" }).click();
    await page.locator('[data-frontend-action="error"]').waitFor();
    assert.equal(new URL(page.url()).hostname, "127.0.0.1");
  } finally { await page.close(); }
});

test("view context reaches the gateway (route and available actions)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    const bodies = [];
    page.on("request", (r) => r.method() === "POST" && r.url().endsWith("/messages") && bodies.push(r.postDataJSON()));
    await send(page, "where am I");
    await idle(page);
    assert.equal(bodies.length, 1);
    assert.equal(bodies[0].context.route.path, "/hello");
    assert.ok(bodies[0].context.frontendActions.some((a) => a.id === "core.navigate"));
  } finally { await page.close(); }
});

test("a dropped SSE connection resumes from the session history", { skip }, async () => {
  const { page } = await open();
  try {
    await page.route("**/v1/agent/sessions/*/messages", async (route) => {
      const r = await route.fetch();
      await r.text(); // let the server finish the run
      await route.fulfill({ status: 200, headers: { "content-type": "text/event-stream" }, body: 'event: message\ndata: {"type":"message","text":"You sa"}\n\n' }); // truncated, no done
    });
    await send(page, "resume me");
    await page.locator(".nb-msg-agent", { hasText: "You said: resume me" }).waitFor();
    await idle(page);
  } finally { await page.close(); }
});

test("command palette: Ctrl+K lists navigation and agent commands, filters, runs, Esc closes", { skip }, async () => {
  const { page } = await open();
  try {
    await page.keyboard.press("Control+k");
    const dlg = page.getByRole("dialog", { name: "Command palette" });
    await dlg.waitFor();
    const labels = await dlg.getByRole("option").allInnerTexts();
    assert.ok(labels.some((l) => /^Home\b/.test(l)), labels.join("|"));
    assert.ok(labels.some((l) => l.includes("New agent conversation")));
    await dlg.getByRole("combobox").fill("new agent conv");
    assert.match(await dlg.getByRole("option").first().innerText(), /New agent conversation/);
    await page.keyboard.press("Escape");
    await dlg.waitFor({ state: "detached" });
    await page.keyboard.press("Control+k");
    await dlg.waitFor();
    await dlg.getByRole("combobox").fill("new agent conv");
    await page.keyboard.press("Enter");
    await dlg.waitFor({ state: "detached" });
    await page.getByLabel("Message").waitFor();
    await page.keyboard.press("Meta+k");
    await dlg.waitFor();
  } finally { await page.close(); }
});
