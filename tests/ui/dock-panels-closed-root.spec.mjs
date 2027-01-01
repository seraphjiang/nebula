// R193-01/02: the same dock checks as dock-panels-r192.spec.mjs, but on CLOSED roots, exactly as in production (no forceOpen, see viz-isolation.spec.mjs).
// Playwright locators cannot pierce a closed root, so the test finds the Panels button and its entries through the window.__root test hook (reading rectangles only)
// and presses them with a real mouse at those coordinates. A document-level listener sees the dock host as the target and composedPath() leaves out nodes inside
// a closed root, so a test that forces roots open cannot see a handler that relies on either (R193-01).
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { captureRoots } from "../e2e/lib.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /Failed to load resource/] } });
expect.configure({ timeout: 15000 }); // a cold server under load mounts the dock slowly

function fixtures() {
  const dir = mkdtempSync(join(tmpdir(), "nebula-r193-"));
  const out = [];
  for (const [id, name] of [["acme.cr-a", "Notes A"], ["acme.cr-b", "Notes B"]]) {
    const d = join(dir, id); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify({ id, name, version: "0.0.1", description: "TEST FIXTURE ONLY. R193.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js", isolation: "shadow" },
      contributes: { agent: { views: [{ id: "notes", title: name }] } }, permissions: ["agent:contribute"] }, null, 2));
    // window.__re_<id> registers the same view id again with a new body (an extension that re-registers while its panel is open)
    writeFileSync(join(d, "web/index.js"), `export default { activate(ctx) { const reg = (text) => ctx.agent.registerSidePanelView({ id: "notes", title: ${JSON.stringify(name)}, mount({ root }) { const p = document.createElement("p"); p.setAttribute("data-testid", "cr-body"); p.textContent = text; root.append(p); return { dispose: () => p.remove() }; } }); reg(${JSON.stringify("body of " + name)}); window["__re_" + ${JSON.stringify(id.replace(/\W/g, "_"))}] = () => reg(${JSON.stringify("second body of " + name)}); } };\n`);
    out.push(d);
  }
  return out;
}

const DOCK = () => window.__root(document.getElementById("nb-agent"));
const centre = (page, testid, n = 0) => page.evaluate(([t, i]) => { const e = window.__root(document.getElementById("nb-agent"))?.querySelectorAll(`[data-testid="${t}"]`)[i]; if (!e) return null; const r = e.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; }, [testid, n]);
const state = (page) => page.evaluate(() => {
  const r = window.__root(document.getElementById("nb-agent"));
  const sec = r?.querySelector(".nb-agent-ext"); const inner = sec && [...sec.querySelectorAll("div")].map((d) => window.__root(d)).find(Boolean);
  return { list: !!r?.querySelector('[data-testid="agent-panels-list"]'), items: r?.querySelectorAll('[data-testid="agent-panel-item"]').length ?? 0, panel: sec?.getAttribute("aria-label") ?? null, body: inner?.querySelector('[data-testid="cr-body"]')?.textContent ?? null, dock: !!r?.querySelector("#nb-agent-dock") };
});
async function press(page, testid, n = 0) { const c = await centre(page, testid, n); expect(c, testid + " is on screen").not.toBeNull(); await page.mouse.move(c.x, c.y); await page.mouse.down(); await page.mouse.up(); }

async function boot(browser, srv, errors) {
  const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
  await installCoreExtensions(srv.url, token);
  for (const id of ["acme.cr-a", "acme.cr-b"]) await installExtension(srv.url, token, id, ["agent:contribute"]);
  const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
  await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  const page = await context.newPage();
  await captureRoots(page); // records roots for window.__root, keeps them closed
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(srv.url + "/me/extensions");
  await page.waitForSelector("html[data-ready]");
  await page.locator('[data-testid="agent-toggle"]').click();
  await expect.poll(() => centre(page, "agent-panels")).not.toBeNull();
  return { page, context };
}

test("closed roots: a real mouse press on a Panels entry opens that extension's panel; a press outside closes the menu", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    expect(await page.evaluate(() => document.getElementById("nb-agent").shadowRoot)).toBeNull(); // really closed
    for (const [i, name] of [[1, "Notes B"], [0, "Notes A"]]) {
      await press(page, "agent-panels");
      await expect.poll(() => state(page).then((s) => s.list && s.items)).toBe(2);
      await press(page, "agent-panel-item", i);
      await expect.poll(() => state(page)).toMatchObject({ list: false, panel: name, body: "body of " + name });
    }
    // a press in the dock outside the menu, and a press on the page outside the dock, both close it
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(true);
    await page.mouse.click(10, 400);
    await expect.poll(() => state(page).then((s) => s.list)).toBe(false);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(true);
    const h = await page.evaluate(() => { const r = window.__root(document.getElementById("nb-agent")).querySelector(".nb-panel-title, h3").getBoundingClientRect(); return { x: r.x + 4, y: r.y + r.height / 2 }; });
    await page.mouse.click(h.x, h.y);
    await expect.poll(() => state(page).then((s) => s.list)).toBe(false);
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

test("closed roots: an extension that registers its open panel's id again does not break the panel (R193-02)", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.items)).toBe(2);
    await press(page, "agent-panel-item", 0);
    await expect.poll(() => state(page).then((s) => s.body)).toBe("body of Notes A");
    await page.evaluate(() => window.__re_acme_cr_a());
    await expect.poll(() => state(page).then((s) => s.body)).toBe("second body of Notes A");
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

test("closed roots: Escape closes the menu only, and one Escape that declines a confirm leaves the dock open", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(true);
    await page.keyboard.press("Escape");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(false);
    expect((await state(page)).dock).toBe(true);
    const pending = page.evaluate(() => window.nebula.commands.run("ext.nebula.datasources.create", { name: "esc-a", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }).then(() => "ran", (e) => "refused:" + (e.code ?? e.message)));
    await expect.poll(() => page.evaluate(() => !!document.querySelector("[data-nebula-confirm]")), { timeout: 10000 }).toBe(true);
    await page.keyboard.press("Escape");
    expect(await pending).toMatch(/^refused/);
    await page.waitForTimeout(300);
    expect((await state(page)).dock).toBe(true);
    await page.keyboard.press("Escape");
    await expect.poll(() => state(page).then((s) => s.dock)).toBe(false);
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

// R193-01 audit: the dock keyboard spec (dock-keyboard-p43) runs on forced-open roots. Focus and Escape cross the closed root through retargeting, so pin them here too.
test("closed roots: opening the dock puts focus in the message box, Escape closes it and returns focus to the opener", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await expect.poll(() => page.evaluate(() => { const r = window.__root(document.getElementById("nb-agent")); return r?.activeElement?.tagName + "." + (r?.activeElement?.getAttribute("aria-label") ?? ""); })).toMatch(/^TEXTAREA/);
    await page.keyboard.press("Escape");
    await expect.poll(() => state(page).then((s) => s.dock)).toBe(false);
    await expect.poll(() => page.evaluate(() => document.activeElement?.getAttribute("data-testid") ?? document.activeElement?.getAttribute("data-nebula-command"))).toMatch(/agent/);
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});
