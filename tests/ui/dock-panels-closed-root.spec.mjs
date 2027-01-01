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
    writeFileSync(join(d, "web/index.js"), `export default { activate(ctx) { const reg = (text) => ctx.agent.registerSidePanelView({ id: "notes", title: ${JSON.stringify(name)}, mount({ root }) { const p = document.createElement("p"); p.setAttribute("data-testid", "cr-body"); p.textContent = text; const b = document.createElement("button"); b.textContent = "in panel"; b.setAttribute("data-testid", "cr-btn"); root.append(p, b); window.__focusInPanel = () => b.focus(); return { dispose: () => p.remove() }; } }); reg(${JSON.stringify("body of " + name)}); window["__re_" + ${JSON.stringify(id.replace(/\W/g, "_"))}] = () => reg(${JSON.stringify("second body of " + name)}); } };\n`);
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
// entries are in extension activation order, which is not fixed: find an entry by the extension id in its key
const order = (page) => page.evaluate(() => [...window.__root(document.getElementById("nb-agent")).querySelectorAll('[data-testid="agent-panel-item"]')].map((e) => e.getAttribute("data-panel")));
const indexOf = async (page, ext) => (await order(page)).findIndex((k) => k.startsWith(ext + "."));
// the dock slides in and lists re-flow: press only once the target has held the same place for two reads
async function still(page, testid, n) { let a = await centre(page, testid, n); for (let i = 0; i < 40; i++) { await page.waitForTimeout(120); const b = await centre(page, testid, n); if (a && b && Math.abs(a.x - b.x) < 1 && Math.abs(a.y - b.y) < 1) return b; a = b; } return a; }
async function press(page, testid, n = 0) { const c = await still(page, testid, n); expect(c, testid + " is on screen").not.toBeNull(); await page.mouse.move(c.x, c.y); await page.mouse.down(); await page.mouse.up(); }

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
    for (const [ext, name] of [["acme.cr-b", "Notes B"], ["acme.cr-a", "Notes A"]]) {
      await press(page, "agent-panels");
      await expect.poll(() => state(page).then((s) => s.list && s.items)).toBe(2);
      await press(page, "agent-panel-item", await indexOf(page, ext));
      await expect.poll(() => state(page)).toMatchObject({ list: false, panel: name, body: "body of " + name });
    }
    // a press in the dock outside the menu, and a press on the page outside the dock, both close it
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(true);
    await page.waitForTimeout(250); // the outside-press listeners attach in an effect after the list paints
    await page.mouse.click(10, 400);
    await expect.poll(() => state(page).then((s) => s.list)).toBe(false);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(true);
    const h = await page.evaluate(() => { const r = window.__root(document.getElementById("nb-agent")).querySelector(".nb-panel-title, h3").getBoundingClientRect(); return { x: r.x + 4, y: r.y + r.height / 2 }; });
    await page.waitForTimeout(250);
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
    await press(page, "agent-panel-item", await indexOf(page, "acme.cr-a"));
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

// R193-01 without any test hook: no captureRoots, no window.__root, no forceOpen. Chrome DevTools' DOM domain pierces closed roots, so it finds the Panels button and its
// entries (pierced querySelector + box model) and a real mouse presses them; the result is read the same way. This is what a person with a mouse does on the live build.
async function cdp(page) {
  const c = await page.context().newCDPSession(page);
  const find = async (css, n = 0) => {
    const { root } = await c.send("DOM.getDocument", { depth: -1, pierce: true });
    // walk the pierced tree for the data-testid attribute (querySelectorAll does not enter shadow roots)
    const hits = [];
    const walk = (n0) => { const a = n0.attributes ?? []; if (css.startsWith("[data-testid=") && a.includes(css.slice(14, -2)) && a[a.indexOf(css.slice(14, -2)) - 1] === "data-testid") hits.push(n0); for (const k of [...(n0.children ?? []), ...(n0.shadowRoots ?? [])]) walk(k); };
    walk(root);
    return hits[n] ? hits[n] : null;
  };
  const centre = async (testid, n = 0) => { const node = await find(`[data-testid="${testid}"]`, n); if (!node) return null; const { model } = await c.send("DOM.getBoxModel", { backendNodeId: node.backendNodeId }); const q = model.border; return { x: (q[0] + q[4]) / 2, y: (q[1] + q[5]) / 2 }; };
  const count = async (testid) => { let k = 0; while (await find(`[data-testid="${testid}"]`, k)) k++; return k; };
  const label = async () => { const { root } = await c.send("DOM.getDocument", { depth: -1, pierce: true }); let out = null; const walk = (n0) => { const a = n0.attributes ?? []; const i = a.indexOf("nb-agent-ext"); if (n0.nodeName === "SECTION" && a[a.indexOf("class") + 1] === "nb-agent-ext") out = a[a.indexOf("aria-label") + 1]; for (const k of [...(n0.children ?? []), ...(n0.shadowRoots ?? [])]) walk(k); void i; }; walk(root); return out; };
  const left = async (testid) => { const node = await find(`[data-testid="${testid}"]`, 0); const { model } = await c.send("DOM.getBoxModel", { backendNodeId: node.backendNodeId }); return model.content[0]; };
  return { centre, count, label, left };
}
test("closed roots, no test hook: a real mouse click on a Panels entry opens the panel", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    for (const id of ["acme.cr-a", "acme.cr-b"]) await installExtension(srv.url, token, id, ["agent:contribute"]);
    const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
    await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
    const page = await context.newPage();
    await page.goto(srv.url + "/me/extensions");
    await page.waitForSelector("html[data-ready]");
    await page.locator('[data-testid="agent-toggle"]').click();
    const d = await cdp(page);
    expect(await page.evaluate(() => typeof window.__root)).toBe("undefined"); // no hook
    await expect.poll(() => d.centre("agent-panels")).not.toBeNull();
    const b = await d.centre("agent-panels");
    await page.mouse.click(b.x, b.y);
    await expect.poll(() => d.count("agent-panel-item")).toBe(2);
    const e = await d.centre("agent-panel-item", 1);
    await page.mouse.click(e.x, e.y);
    await expect.poll(() => d.label()).toMatch(/^Notes [AB]$/);
    const first = await d.label();
    await expect.poll(() => d.count("agent-panel-item")).toBe(0);
    await page.waitForTimeout(300);
    const b2 = await d.centre("agent-panels");
    await page.mouse.click(b2.x, b2.y); // the other entry: a different panel opens (entry order is the extensions' activation order, so no fixed name here)
    await expect.poll(() => d.count("agent-panel-item")).toBe(2);
    const e0 = await d.centre("agent-panel-item", 0);
    await page.mouse.click(e0.x, e0.y);
    await expect.poll(async () => { const l = await d.label(); return l !== first && /^Notes [AB]$/.test(l ?? ""); }).toBe(true);
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p45-1: keys pressed with no pause between them each act on the entry the previous key chose
test("closed roots: Arrow keys pressed back to back all count; Home and End too", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    const focused = () => page.evaluate(() => window.__root(document.getElementById("nb-agent")).activeElement?.getAttribute("data-panel") ?? "");
    await press(page, "agent-panels"); // open it once to learn the entry order, then close it with Escape (focus returns to the button)
    await expect.poll(() => order(page).then((o) => o.length)).toBe(2);
    const [first, last] = await order(page);
    await page.keyboard.press("Escape");
    await expect.poll(() => state(page).then((s) => s.list)).toBe(false);
    await Promise.all(Array.from({ length: 5 }, () => page.keyboard.press("ArrowDown"))); // opens on the first entry, then second, first, second, first (no wait between keys)
    await expect.poll(focused).toBe(first);
    await Promise.all([page.keyboard.press("End"), page.keyboard.press("Home"), page.keyboard.press("End")]);
    await expect.poll(focused).toBe(last);
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p45-2: after Escape declines a confirm, focus is back where it was in the dock (the message box), not on the body
test("closed roots: focus returns to the dock's message box after a declined confirm", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    const active = () => page.evaluate(() => { const r = window.__root(document.getElementById("nb-agent")); return document.activeElement === document.body ? "body" : (r?.activeElement?.tagName ?? "?"); });
    await expect.poll(active).toBe("TEXTAREA");
    const pending = page.evaluate(() => window.nebula.commands.run("ext.nebula.datasources.create", { name: "esc-b", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }).then(() => "ran", () => "refused"));
    await expect.poll(() => page.evaluate(() => !!document.querySelector("[data-nebula-confirm]"))).toBe(true);
    await page.keyboard.press("Escape");
    expect(await pending).toBe("refused");
    await expect.poll(active).toBe("TEXTAREA");
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p45-3: a panel's own content is inset like the line above it
test("closed roots: the panel body has the same side inset as the dock header line", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.items)).toBe(2);
    await press(page, "agent-panel-item", 0);
    await expect.poll(() => state(page).then((s) => s.body)).not.toBeNull();
    const inset = await page.evaluate(() => { const sec = window.__root(document.getElementById("nb-agent")).querySelector(".nb-agent-ext"); return { head: parseFloat(getComputedStyle(sec.querySelector(".nb-panel-head")).paddingLeft), body: parseFloat(getComputedStyle(sec.lastElementChild).paddingLeft) }; });
    expect(inset.body).toBeGreaterThanOrEqual(12);
    expect(inset.body).toBeGreaterThanOrEqual(inset.head);
    await context.close();
  } finally { await srv.stop(); }
});

// R194-02: an element that throws from focus() must not leave the confirm queue stuck
test("closed roots: a focus() that throws does not wedge later confirms", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await page.evaluate(() => { const b = document.createElement("button"); b.id = "hostile-focus"; b.textContent = "x"; document.body.append(b); HTMLElement.prototype.focus.call(b); b.focus = () => { throw new Error("no focus for you"); }; });
    const run = (name) => page.evaluate((n) => window.nebula.commands.run("ext.nebula.datasources.create", { name: n, type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }).then(() => "ran", () => "refused"), name);
    for (const n of ["hf-1", "hf-2"]) {
      const pending = run(n);
      await expect.poll(() => page.evaluate(() => !!document.querySelector("[data-nebula-confirm]"))).toBe(true);
      await page.keyboard.press("Escape");
      expect(await pending).toBe("refused"); // the second round proves the queue moved on
      await expect.poll(() => page.evaluate(() => !document.querySelector("[data-nebula-confirm]"))).toBe(true);
      await page.evaluate(() => { const b = document.getElementById("hostile-focus"); HTMLElement.prototype.focus.call(b); });
    }
    await context.close();
  } finally { await srv.stop(); }
});

// R194-03: focus inside an extension's panel goes back to the dock (nearest focusable ancestor or the message box), not to the body
test("closed roots: focus that was inside an extension panel returns to the dock after a declined confirm", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    await press(page, "agent-panels");
    await expect.poll(() => state(page).then((s) => s.items)).toBe(2);
    await press(page, "agent-panel-item", await indexOf(page, "acme.cr-a"));
    await expect.poll(() => state(page).then((s) => s.body)).toBe("body of Notes A");
    await page.evaluate(() => window.__focusInPanel());
    const pending = page.evaluate(() => window.nebula.commands.run("ext.nebula.datasources.create", { name: "pf", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }).then(() => "ran", () => "refused"));
    await expect.poll(() => page.evaluate(() => !!document.querySelector("[data-nebula-confirm]"))).toBe(true);
    await page.keyboard.press("Escape");
    expect(await pending).toBe("refused");
    await expect.poll(() => page.evaluate(() => document.activeElement === document.body ? "body" : (window.__root(document.getElementById("nb-agent"))?.activeElement?.tagName ?? "?"))).toBe("TEXTAREA");
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p45-2-reopen: the dock was the last focus owner, then the palette took focus and went away; the confirm opens with focus on the body. Declining it gives focus back to the dock message box.
test("closed roots: focus returns to the dock message box after a declined confirm when the palette had taken focus", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: fixtures() });
  try {
    const errors = [];
    const { page, context } = await boot(browser, srv, errors);
    const active = () => page.evaluate(() => document.activeElement === document.body ? "body" : (window.__root(document.getElementById("nb-agent"))?.activeElement?.tagName ?? document.activeElement?.tagName ?? "?"));
    await expect.poll(active).toBe("TEXTAREA");
    await page.keyboard.press("Control+k");
    await page.waitForTimeout(300);
    await page.keyboard.press("Escape"); // the palette closes; its input is gone
    await page.waitForTimeout(300);
    await page.evaluate(() => { const a = document.activeElement; if (a && a !== document.body) a.blur?.(); document.body.focus?.(); }); // focus is nowhere, as after the palette input is removed
    expect(await active()).toBe("body");
    const pending = page.evaluate(() => window.nebula.commands.run("ext.nebula.datasources.create", { name: "pal", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }).then(() => "ran", () => "refused"));
    await expect.poll(() => page.evaluate(() => !!document.querySelector("[data-nebula-confirm]"))).toBe(true);
    await page.keyboard.press("Escape");
    expect(await pending).toBe("refused");
    await expect.poll(active).toBe("TEXTAREA");
    expect((await state(page)).dock).toBe(true);
    await context.close();
  } finally { await srv.stop(); }
});

// X25.p46-1: the "Third-party panel from ..." line and the framed content start at the same left edge (one inset, given by the panel wrapper)
test("closed roots: the third-party line of a framed panel lines up with the frame and the panel heading", async ({ browser }) => {
  const { root } = await import("../harness/env.mjs");
  const srv = await startServer({ extensions: [], fixtures: [join(root, "tests/e2e/fixtures/panel-sbx-hostile")] });
  try {
    const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    await installExtension(srv.url, token, "acme.panel-sbx-hostile", ["kv"]);
    const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
    await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
    const page = await context.newPage();
    await page.goto(srv.url + "/me/extensions");
    await page.waitForSelector("html[data-ready]");
    await page.locator('[data-testid="agent-toggle"]').click();
    const d = await cdp(page);
    await expect.poll(() => d.centre("agent-panels")).not.toBeNull();
    const b = await d.centre("agent-panels");
    await page.mouse.click(b.x, b.y);
    await expect.poll(() => d.count("agent-panel-item")).toBe(1);
    const e = await d.centre("agent-panel-item", 0);
    await page.mouse.click(e.x, e.y);
    await expect.poll(() => d.count("panel-frame-bar")).toBe(1);
    const left = await d.left("panel-frame-bar"), head = await d.left("agent-ext-heading");
    expect(Math.abs(left - head), "bar text starts at the same place as the heading text (within a pixel or two: sub-pixel layout and a scrollbar)").toBeLessThanOrEqual(2);
    await context.close();
  } finally { await srv.stop(); }
});
