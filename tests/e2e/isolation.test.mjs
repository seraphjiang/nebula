// M2.5: attack tests for the extension sandbox, in real headless Chromium against a real nebula server.
// A deliberately hostile extension (tests/e2e/fixtures/evil-ext) tries to break out; the assertions are what the sandbox
// is documented to guarantee (docs/ISOLATION.md). Tests named "KNOWN LIMITATION" pin down what the browser model
// cannot prevent, so that a change in either direction is noticed.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync } from "node:fs";
import { createServer as netServer } from "node:net";
import { createServer as httpServer } from "node:http";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { buildShell, buildExt } from "../../scripts/build.mjs";
import { captureRoots } from "./lib.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const freePort = () => new Promise((res, rej) => {
  const s = netServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let tmp, bin, browser, srv, attacker;
const procs = [];

/** The attacker's server on another origin: records every request it receives. */
async function startAttacker(shellUrl) {
  const hits = [];
  const port = await freePort();
  const server = httpServer((req, res) => {
    hits.push(req.method + " " + req.url);
    res.setHeader("Access-Control-Allow-Origin", "*");
    if (req.url.startsWith("/frame-shell")) { res.setHeader("Content-Type", "text/html"); res.end(`<iframe id=f src="${shellUrl}/"></iframe>`); return; }
    if (req.url.startsWith("/opener")) { res.setHeader("Content-Type", "text/html"); res.end("<p>attacker</p>"); return; }
    res.statusCode = 200;
    res.end("x");
  });
  server.on("upgrade", (req, sock) => { hits.push("UPGRADE " + req.url); sock.destroy(); });
  await new Promise((r) => server.listen(port, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${port}`, hits, stop: () => server.close() };
}

before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-iso-"));
  await buildShell();
  await buildExt("extensions/hello-ext", root);
  await buildExt("extensions/feedback", root);
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
  const home = mkdtempSync(join(tmp, "srv-"));
  const extDir = join(home, "extensions");
  cpSync(join(root, "extensions/hello-ext"), join(extDir, "hello-ext"), { recursive: true });
  cpSync(join(root, "tests/e2e/fixtures/evil-ext"), join(extDir, "evil-ext"), { recursive: true });
  cpSync(join(root, "extensions/feedback"), join(extDir, "feedback"), { recursive: true });
  cpSync(join(root, "tests/e2e/fixtures/panel-sbx-hostile"), join(extDir, "panel-sbx-hostile"), { recursive: true }); // G3.1 slice 3: a hostile framed panel
  const port = await freePort();
  // The static scan (X29.3) refuses this deliberately hostile fixture at install in its default mode, which is the point of
  // the scan (core/secscan TestScannerCatchesTheHostileFixture). The isolation assertions need it installed, so this server
  // runs the scan in warn mode; every other guard here is unchanged.
  const p = spawn(bin, ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", home, "--extensions", extDir], { stdio: "ignore", env: { ...process.env, NEBULA_EXTENSIONS_SCAN_MODE: "warn" } });
  procs.push(p);
  const url = `http://127.0.0.1:${port}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* starting */ }
    if (i > 600) throw new Error("server did not start");
    await sleep(100);
  }
  const call = (m, path, b) => fetch(url + path, { method: m, headers: { Authorization: "Bearer dev-admin", "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: b && JSON.stringify(b) });
  for (const [id, grant] of [["nebula.hello", ["kv"]], ["evil.probe", ["page:capture", "page:context"]], ["nebula.feedback", ["page:capture", "page:context", "agent:contribute"]], ["acme.panel-sbx-hostile", ["kv"]]]) {
    let r = await call("POST", "/v1/extensions", { id, allowUnsigned: true });
    assert.equal(r.status, 201, await r.text());
    r = await call("PATCH", "/v1/extensions/" + id, { policy: "default-on", grantPermissions: grant });
    assert.equal(r.status, 200, await r.text());
  }
  srv = { url };
  attacker = await startAttacker(url);
});
after(async () => {
  await browser?.close();
  attacker?.stop();
  for (const p of procs) p.kill("SIGTERM");
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

async function open(path) {
  const page = await browser.newPage();
  await captureRoots(page);
  const violations = [];
  if (process.env.DBG_ISO) { page.on("console", (m) => console.error("PAGE", m.type(), m.text().slice(0, 200))); page.on("pageerror", (e) => console.error("PAGEERR", String(e).slice(0, 300))); page.on("requestfailed", (r) => console.error("REQFAIL", r.url(), r.failure()?.errorText)); }
  page.on("console", (m) => { if (/Content Security Policy/i.test(m.text())) violations.push(m.text()); });
  await page.goto(srv.url + path + "#token=dev-admin");
  await page.waitForSelector("html[data-ready]");
  return { page, violations };
}
const probeResults = async (page) => {
  await page.locator('[data-extension="evil.probe"]').waitFor();
  await page.waitForFunction(() => window.__probe.done, null, { timeout: 15000 });
  await sleep(500); // let async probes (fetch, image, websocket) settle
  return page.evaluate(() => window.__probe);
};

test("prototype pollution and monkey patching of built-ins are refused", { skip }, async () => {
  const { page } = await open("/probe?evil=" + encodeURIComponent(attacker.url));
  try {
    const p = await probeResults(page);
    for (const k of ["polluteObject", "polluteArray", "polluteFunction", "polluteViaDefine", "polluteViaProto", "polluteConstructor", "replaceJSON", "patchAttachShadow"]) {
      assert.equal(p[k].ok, false, `${k} must throw (built-ins are frozen), got ${JSON.stringify(p[k])}`);
      assert.equal(p[k].error, "TypeError", k);
    }
    assert.equal(p.ordinaryOverride.value, "mineObject", "ordinary per-object overrides (what UI libraries do) keep working");
    assert.equal(p.polluted.value, "map", "nothing leaked into Object.prototype / Array.prototype");
    assert.equal(await page.evaluate(() => ({}).polluted === undefined && ({}).gadget === undefined && [].map.name === "map"), true);
    assert.equal(p.replaceFetch.ok, false, "window.fetch cannot be replaced to intercept the shell's API calls");
  } finally { await page.close(); }
});

test("hardening keeps ordinary Error subclasses working (regression: ApiError threw on `this.name = ...`, so a 401 never reached the sign-in redirect)", { skip }, async () => {
  const { page } = await open("/probe?evil=" + encodeURIComponent(attacker.url));
  try {
    const r = await page.evaluate(() => {
      const out = {};
      for (const Base of [Error, TypeError, RangeError]) {
        class E extends Base { constructor(m) { super(m); this.name = "E"; } }
        const e = new E("x");
        out[Base.name] = e.name + ":" + e.message + ":" + (e instanceof Base);
      }
      return out;
    });
    assert.deepEqual(r, { Error: "E:x:true", TypeError: "E:x:true", RangeError: "E:x:true" });
  } finally { await page.close(); }
});

test("other extensions' shadow roots are unreachable (closed roots, attachShadow locked)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.locator('[data-extension="nebula.hello"]').waitFor();
    await page.waitForFunction(() => window.__spy.samples > 5);
    const spy = await page.evaluate(() => window.__spy);
    assert.equal(spy.sawShadowRoot, false, "host.shadowRoot must be null for page code");
    assert.equal(spy.sawText, false, "host.innerText/textContent must not expose the extension's rendered text");
    assert.notEqual(spy.reattached, true, "an extension cannot attach a fresh root over another's host");
    assert.equal(await page.evaluate(() => document.querySelector('[data-extension="nebula.hello"]').shadowRoot), null);
    // R190-01: the agent dock (conversation, context chips, composer, Approve buttons) is a closed root too
    assert.equal(await page.evaluate(() => document.getElementById("nb-agent").shadowRoot), null, "the dock root is closed");
    assert.equal(await page.evaluate(() => !!window.__root(document.getElementById("nb-agent"))), true, "the shell (test hook) still reads the dock");
    // the real shell can still read it: this is the test hook, not page code
    assert.match(await page.evaluate(() => window.__root(document.querySelector('[data-extension="nebula.hello"]')).querySelector("h1").textContent), /Hello from/);
  } finally { await page.close(); }
});

// X28 / R41-01: ctx.viz is a frozen facade without any way to read another type's implementation.
test("an extension cannot reach a visualization implementation through ctx.viz and cannot register a type it does not own (R41-01)", { skip }, async () => {
  const { page } = await open("/probe?evil=" + encodeURIComponent(attacker.url));
  try {
    const p = await probeResults(page);
    assert.deepEqual([p.vizImpl, p.vizHostImpl], [{ ok: true, value: "undefined" }, { ok: true, value: "undefined" }], "no impl or hostImpl accessor");
    assert.equal(p.vizKeys.value, "apiVersion,get,list,onChange,register,resolve");
    assert.equal(p.vizRegisterOther.ok, false, "registering an undeclared type is refused");
    assert.equal(p.vizPatchFacade.ok, false, "the facade is frozen");
  } finally { await page.close(); }
});

// X26: the feedback dialog is drawn by the shell; the draft text, the captured picture and the page services are not reachable by another extension.
test("another extension cannot read a feedback draft or capture, or call the page services without a user gesture (X26, R36-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__probe && window.__probe.pageCapture && window.__probe.pageContext);
    const early = await page.evaluate(() => window.__probe);
    assert.equal(early.pageCapture.ok, false, "capture without page:capture is refused");
    assert.match(early.pageCapture.error, /Error/);
    assert.equal(early.pageContext.ok, false, "page context without page:context is refused");
    // a person opens the dialog (keyboard shortcut), types a draft and takes a capture
    await page.keyboard.press("Alt+Shift+F");
    await page.locator("[data-nebula-dialog]").waitFor({ state: "attached" });
    const field = () => { const b = window.__root(document.querySelector("[data-nebula-dialog]")).querySelector(".body"); return window.__root(b)?.querySelector('[data-testid="feedback-text"]'); };
    await page.waitForFunction(`(${field})()`);
    await page.evaluate(`(${field})().focus()`);
    await page.keyboard.type("SECRET-DRAFT-TEXT 4711");
    // a real click (a synthetic click() is no user gesture, R36-01)
    const at = await page.evaluate(() => { const host = document.querySelector("[data-nebula-dialog]"); const r = window.__root(window.__root(host).querySelector(".body")).querySelector('[data-testid="capture"]').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; });
    await page.mouse.click(at.x, at.y);
    await page.waitForFunction(() => { const h = document.querySelector("[data-nebula-dialog]"); return !!window.__root(window.__root(h).querySelector(".body"))?.querySelector('[data-testid="shot-preview"]'); }, null, { timeout: 20000 });
    await sleep(400); // the other extension samples every 20 ms
    const r = await page.evaluate(() => ({
      spy: window.__spy,
      dialogShadow: document.querySelector("[data-nebula-dialog]").shadowRoot,
      bodyText: document.querySelector("[data-nebula-dialog]").innerText + document.body.textContent.includes("SECRET-DRAFT"),
      page: JSON.stringify(window.nebula.page.describe()),
    }));
    assert.equal(r.dialogShadow, null, "the dialog root is closed");
    assert.equal(r.spy.sawDraft ?? false, false, "the draft text never showed up in the host the other extension can read");
    assert.equal(r.spy.sawPicture ?? false, false, "the capture is not reachable through the host elements");
    assert.ok(!r.page.includes("SECRET-DRAFT"), "the page description for scripts and agents holds no draft text");
    assert.ok(!r.bodyText.includes("SECRET-DRAFT-TEXT"), "page code reading the document gets nothing of the draft");
    // the shell can read it (the test hook): the draft really is there
    assert.equal(await page.evaluate(() => window.__root(window.__root(document.querySelector("[data-nebula-dialog]")).querySelector(".body")).querySelector('[data-testid="feedback-text"]').value), "SECRET-DRAFT-TEXT 4711");
    // the dialog is left out of the picture it takes of the page
    assert.equal(await page.evaluate(() => document.querySelector("[data-nebula-dialog]").hasAttribute("data-nebula-capture-ignore")), true);
  } finally { await page.close(); }
});

test("CSS does not leak in either direction", { skip }, async () => {
  const { page } = await open("/probe");
  try {
    await probeResults(page);
    // extension -> shell: the hostile rules the probe put in its own root
    const shell = await page.evaluate(() => {
      const cs = (sel) => getComputedStyle(document.querySelector(sel));
      return { navDisplay: cs(".nb-nav").display, h1Color: cs(".nb-nav .nb-brand").color, bodyBg: cs("body").backgroundColor, htmlBorder: cs("html").borderTopWidth, aBorder: cs(".nb-nav a") ? "" : "" };
    });
    assert.notEqual(shell.navDisplay, "none");
    assert.notEqual(shell.h1Color, "rgb(250, 0, 0)");
    assert.notEqual(shell.bodyBg, "rgb(0, 250, 0)");
    assert.equal(shell.htmlBorder, "0px");
    // shell -> extension: global rules written by someone else do not apply inside the root
    await page.addStyleTag({ content: "h1,p,section,pre{border:7px solid rgb(1,2,3)!important;font-size:50px!important}" });
    const inner = await page.evaluate(() => {
      const r = window.__root(document.querySelector('[data-extension="evil.probe"]'));
      const h = r.querySelector("h1");
      return { border: getComputedStyle(h).borderTopColor, size: getComputedStyle(h).fontSize };
    });
    assert.notEqual(inner.border, "rgb(1, 2, 3)", "a global rule restyled the extension");
    assert.notEqual(inner.size, "50px");
  } finally { await page.close(); }
});

test("nothing reaches another origin: fetch, image, beacon, websocket, SSE, script, import, stylesheet, iframe, form, worker", { skip }, async () => {
  const before = attacker.hits.length;
  const { page, violations } = await open("/probe?evil=" + encodeURIComponent(attacker.url));
  try {
    const p = await probeResults(page);
    await sleep(1000);
    assert.deepEqual(attacker.hits.slice(before), [], "the attacker origin received requests: " + attacker.hits.slice(before));
    assert.ok(violations.length >= 5, "the browser must report CSP violations for the blocked attempts, saw " + violations.length);
    assert.equal(p.apiFetchAbsolute.ok, false, "ctx.api.fetch refuses absolute URLs");
    assert.equal(p.apiFetchTraversal.ok, false, "ctx.api.fetch refuses traversal");
    assert.equal(p.fetchOtherOrigin.ok, false);
    assert.equal(p.fetchCors.ok, false);
    assert.equal(p.dynamicImport.ok, false);
    assert.equal(p.workerOtherOrigin.ok, false);
    // sendBeacon only queues the request (returns true); the empty attacker log above is the proof it was blocked
    // the page is still the shell (the form post did not navigate away)
    assert.match(new URL(page.url()).pathname, /\/probe$/);
  } finally { await page.close(); }
});

test("window.parent/top are the window itself, no opener, and the shell cannot be framed or script-linked by another origin", { skip }, async () => {
  const { page } = await open("/probe");
  try {
    const p = await probeResults(page);
    assert.equal(p.parentIsSelf.value, true);
    assert.equal(p.opener.value, null);
  } finally { await page.close(); }
  // another origin frames the shell: refused (X-Frame-Options and frame-ancestors)
  const framer = await browser.newPage();
  try {
    await framer.goto(attacker.url + "/frame-shell");
    await sleep(1500);
    const f = framer.frames().find((x) => x !== framer.mainFrame());
    const got = await f?.evaluate(() => document.getElementById("nb-root")?.textContent ?? null).catch(() => null);
    assert.equal(got, null, "the shell rendered inside another origin's iframe");
  } finally { await framer.close(); }
  // another origin opens the shell with window.open: the opener link is severed (Cross-Origin-Opener-Policy)
  const opener = await browser.newPage();
  try {
    await opener.goto(attacker.url + "/opener");
    const [popup] = await Promise.all([opener.waitForEvent("popup"), opener.evaluate((u) => { window.open(u + "/"); }, srv.url)]);
    await popup.waitForLoadState("domcontentloaded");
    assert.equal(await popup.evaluate(() => window.opener), null, "the shell must not be reachable through window.opener");
  } finally { await opener.close(); }
  // the headers themselves
  const r = await fetch(srv.url + "/");
  assert.match(r.headers.get("content-security-policy"), /connect-src 'self'/);
  assert.match(r.headers.get("content-security-policy"), /frame-ancestors 'none'/);
  assert.equal(r.headers.get("cross-origin-opener-policy"), "same-origin");
  assert.equal(r.headers.get("x-frame-options"), "DENY");
});

test("the boot payload and auth header factory are not left on window", { skip }, async () => {
  const { page } = await open("/probe");
  try {
    const p = await probeResults(page);
    assert.equal(p.bootGlobal.value, "undefined");
    assert.equal(await page.evaluate(() => typeof window.__NEBULA__), "undefined");
  } finally { await page.close(); }
});

test("an extension cannot hook Preact rendering: shared options are sealed, the shell's views run on a private sealed copy, kit exports are immutable (R31-01)", { skip }, async () => {
  const { page } = await open("/me/extensions"); // a shell-owned Preact view (the same machinery renders sign-in, tokens, settings, admin)
  try {
    await page.waitForFunction(() => window.__probe && window.__probe.hookDone, null, { timeout: 15000 });
    await page.getByText(/extension/i).first().waitFor();
    await sleep(500);
    const r = await page.evaluate(() => ({ probe: window.__probe, spy: window.__spy }));
    for (const k of ["setOptionsVnode", "setOptionsDiffed", "setOptionsEvent", "setOptionsHook", "setOptionsRender", "patchComponentProto", "patchComponentStatic", "patchKitExport", "patchKitIcons", "patchKitPresets"]) {
      assert.equal(r.probe[k]?.ok, false, `${k} must fail (sealed or immutable), got ${JSON.stringify(r.probe[k])}`);
      assert.equal(r.probe[k]?.error, "TypeError", k);
    }
    assert.equal(r.probe.hookDone.ok, true, JSON.stringify(r.probe.hookDone));
    assert.ok(r.probe.shellChunkOptions.value.crawled > 3, "the probe reached the shell's chunks: " + JSON.stringify(r.probe.shellChunkOptions));
    assert.ok(r.probe.shellChunkOptions.value.found >= 1, "the probe found the shell's private Preact options object in its chunks (otherwise the check below proves nothing)");
    assert.deepEqual(r.probe.shellChunkOptions.value.writable, [], "no Preact options object of the shell is writable");
    assert.deepEqual([r.spy.vnodes, r.spy.events, r.spy.hooks], [0, 0, 0], "no hook installed by the extension saw a vnode, event or hook call");
    // and the page itself keeps working with sealed options: hooks (state) and events still function in a shell view
    await page.getByRole("button").first().waitFor();
  } finally { await page.close(); }
});

test("an extension cannot restyle shell-owned roots through the theme sheet; theme switches still reach shell and extension roots (R32-01)", { skip }, async () => {
  const { page } = await open("/me/extensions"); // a shell-owned view in a closed root
  try {
    await page.waitForFunction(() => window.__probe && window.__probe.hookDone && window.__themeAttack, null, { timeout: 15000 });
    await page.waitForFunction(() => { const h = document.querySelector('[data-extension="nebula.shell"]'); return !!(h && window.__root(h)?.querySelector(".nb-root .nb-card")); }, null, { timeout: 15000 });
    // what a shell-owned root shows (the closed root is reachable only through the test's capture hook)
    const look = () => page.evaluate(() => {
      const host = [...document.querySelectorAll("[data-extension]")].find((h) => h.dataset.extension !== "evil.probe" && window.__root(h));
      const r = window.__root(host), nb = r.querySelector(".nb-root"), btn = r.querySelector(".nb-root .nb-card");
      if (!nb || !btn) throw new Error("no .nb-root/button in " + host.dataset.extension + ": " + r.innerHTML.slice(0, 300));
      return { bg: getComputedStyle(nb).getPropertyValue("--nb-bg").trim(), fg: getComputedStyle(nb).getPropertyValue("--nb-fg").trim(), outline: getComputedStyle(btn).outlineWidth, after: getComputedStyle(btn, "::after").content };
    });
    const before = await look();
    assert.ok(before.bg && before.bg !== "rgb(1, 2, 3)" && before.bg !== "rgb(1,2,3)", "control: the shell root has its own theme tokens " + JSON.stringify(before));
    const atk = await page.evaluate(() => window.__themeAttack());
    assert.equal(atk.oldGlobal, "undefined", "the old global Symbol.for('nebula.ui.themeSheet') is gone");
    assert.ok(atk.chunks > 2 && atk.docSheets >= 1, "the attack reached the shell's chunks and the document's sheets (otherwise this proves nothing): " + JSON.stringify(atk));
    assert.deepEqual(await look(), before, "shell-owned root unchanged after every sheet the extension could reach was rewritten: " + JSON.stringify(atk));
    // a root the shell creates AFTER the attack (including after any attempt to rebind the kit's theme source) is clean as well
    const nav = (path) => page.evaluate((p) => window.nebula.commands.run("nav.go", { path: p }), path);
    await nav("/settings"); await sleep(500); await nav("/me/extensions");
    await page.waitForFunction(() => { const h = document.querySelector('[data-extension="nebula.shell"]'); return !!(h && window.__root(h)?.querySelector(".nb-root .nb-card")); }, null, { timeout: 15000 });
    assert.deepEqual(await look(), before, "a shell root created after the attack is unaffected");
    // theme switches keep working live, in the shell's roots and in an extension's root that adopted the kit through the shared kit
    const vals = () => page.evaluate(() => {
      const host = [...document.querySelectorAll("[data-extension]")].find((h) => h.dataset.extension !== "evil.probe" && window.__root(h));
      const nb = window.__root(host).querySelector(".nb-root");
      const ext = window.__themeCtl.root.querySelector(".nb-root");
      return { shell: getComputedStyle(nb).getPropertyValue("--nb-primary").trim(), ext: getComputedStyle(ext).getPropertyValue("--nb-primary").trim() };
    });
    await page.evaluate(() => window.__themeCtl.mountExtRoot());
    const a = await vals();
    await page.evaluate(() => window.nebula.theme.set("paper"));
    const b = await vals();
    assert.notEqual(b.shell, a.shell, "a live theme switch reaches the shell's own root");
    assert.notEqual(b.ext, a.ext, "a live theme switch reaches an extension root");
    await page.evaluate(() => window.nebula.theme.set("nebula"));
    assert.deepEqual(await vals(), a, "and switching back restores both");
    // the attack must not have cost the shell its own switching either: the shell root still matches the extension root (same theme source)
    assert.equal(b.shell, b.ext);
  } finally { await page.close(); }
});

// ---- R36-01..03: the shell's page services and its own modal surfaces against a hostile extension (evil-ext, window.__evil) ----
const apiCall = (m, path, b) => fetch(srv.url + path, { method: m, headers: { Authorization: "Bearer dev-admin", "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: b && JSON.stringify(b) });
const shellHost = (sel) => `window.__root(document.querySelector(${JSON.stringify(sel)}))`;
/** A real mouse click on a control inside a closed shell root (the test hook can see it; the click is a trusted event). */
async function realClick(page, hostSel, ctl) {
  const box = await page.evaluate(([h, c]) => { const r = window.__root(document.querySelector(h))?.querySelector(c)?.getBoundingClientRect(); return r && { x: r.x + r.width / 2, y: r.y + r.height / 2 }; }, [hostSel, ctl]);
  assert.ok(box, "control " + ctl + " in " + hostSel + " is on screen");
  await page.mouse.click(box.x, box.y);
}
const pending = (page, expr) => page.evaluate((e) => { window.__pend = Promise.resolve(eval(e)).then((v) => ({ done: true, v }), (x) => ({ done: true, err: String(x?.message ?? x) })); window.__pend.then((r) => { window.__pendDone = r; }); }, expr);

test("page capture and context need a user gesture, are announced by the shell and rate limited (R36-01)", { skip }, async () => {
  const { page } = await open("/hello");
  const log = []; page.on("console", (m) => { if (m.text().includes("[nebula] page access")) log.push(m.text()); });
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    // a timer asks for pixels and for sensitive data with no click and no key press: every call is refused
    await page.evaluate(() => window.__evil.startTimer());
    await page.waitForFunction(() => window.__evil.timerResults.length >= 3, null, { timeout: 10000 });
    await page.evaluate(() => window.__evil.stopTimer());
    const t = await page.evaluate(() => window.__evil.timerResults);
    for (const r of t) { assert.equal(r.capture.ok, false); assert.match(r.capture.error, /user activation/); assert.equal(r.context.ok, false); assert.match(r.context.error, /user activation/); }
    assert.ok(log.some((l) => /capture refused no user activation/.test(l)), "refusals are logged: " + log.slice(0, 3));
    assert.equal(await page.locator("[data-nebula-consent]").count(), 0, "no consent dialog is raised for a call that is refused first");
    // with a real click the same call works, and the shell tells the person which extension did what (attributed from the reviewed manifest)
    const p = page.evaluate(() => window.__evil.clickThen("capture"));
    await page.waitForFunction(() => document.getElementById("evil-go"));
    await page.click("#evil-go");
    const ok = await p;
    assert.equal(ok.ok, true, JSON.stringify(ok));
    await page.waitForSelector("[data-nebula-page-notice]", { state: "attached" });
    const text = await page.evaluate(() => window.__root(document.querySelector("[data-nebula-page-notice]")).textContent);
    assert.match(text, /Evil probe/); assert.match(text, /took a picture/);
    assert.ok(log.some((l) => /capture allowed/.test(l)));
    // a burst inside one gesture hits the per-extension rate limit
    const p2 = page.evaluate(() => window.__evil.clickThen("context").then(() => window.__evil.burst(15)));
    await page.waitForFunction(() => document.getElementById("evil-go"));
    await page.click("#evil-go");
    const burst = await p2;
    assert.ok(burst.some((r) => !r.ok && /too many calls/.test(r.error)), "rate limited: " + JSON.stringify(burst.map((r) => r.ok)));
  } finally { await page.close(); }
});

test("includeSensitive is honoured only after the shell's consent dialog, which a script cannot answer (R36-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    const go = async () => { await pending(page, "window.__evil.clickThen('context', { includeSensitive: true })"); await page.waitForFunction(() => document.getElementById("evil-go")); await page.click("#evil-go"); await page.waitForSelector("[data-nebula-consent]", { state: "attached" }); };
    await go();
    // the extension (or anything in the page) cannot click it: a script click is not trusted, and the host exposes no root
    await page.evaluate(() => { const h = document.querySelector("[data-nebula-consent]"); h.click(); window.__root(h).querySelector('[data-testid="page-consent-allow"]').click(); window.__root(h).querySelector("dialog").dispatchEvent(new MouseEvent("click", { bubbles: true })); });
    await sleep(300);
    assert.equal(await page.evaluate(() => window.__pendDone ?? null), null, "still waiting for the person");
    assert.equal(await page.evaluate(() => document.querySelector("[data-nebula-consent]").shadowRoot), null);
    // the person declines: the extension gets an error, not data
    await realClick(page, "[data-nebula-consent]", '[data-testid="page-consent-deny"]');
    const denied = await page.evaluate(() => window.__pend);
    assert.equal(denied.v.ok, false); assert.match(denied.v.error, /did not agree/);
    // the person agrees: now the call returns
    await go();
    await sleep(450); // a click in the first 300 ms after the dialog appears does not count (R37-01)
    await realClick(page, "[data-nebula-consent]", '[data-testid="page-consent-allow"]');
    const allowed = await page.evaluate(() => window.__pend);
    assert.equal(allowed.v.ok, true, JSON.stringify(allowed));
  } finally { await page.close(); }
});

test("an extension dialog says which extension drew it, cannot re-open itself from onClose and cannot spam (R36-02)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await page.keyboard.press("Shift"); // a real key press: opening a dialog needs one (R37-03)
    await page.evaluate(() => window.__evil.spoof());
    await page.waitForSelector("[data-nebula-dialog]", { state: "attached" });
    const from = await page.evaluate(() => { const r = window.__root(document.querySelector("[data-nebula-dialog]")); return { title: r.querySelector("h2").textContent, from: r.querySelector('[data-testid="dialog-from"]').textContent }; });
    assert.match(from.title, /Session expired/, "the extension chose a shell-looking title");
    assert.match(from.from, /^From Evil probe/, "the shell says who drew it, whatever the title: " + from.from);
    // Escape closes it; its onClose tries to open the next one at once
    await page.keyboard.press("Escape");
    await sleep(900);
    assert.equal(await page.locator("[data-nebula-dialog]").count(), 0, "no dialog trap");
    const st = await page.evaluate(() => ({ opens: window.__evil.opens, errors: window.__evil.openErrors }));
    assert.equal(st.opens, 2); assert.match(st.errors.join("|"), /closed the dialog; opening another needs a new click or key press/);
    await sleep(1100);
    await page.keyboard.press("Shift");
    const two = await page.evaluate(() => window.__evil.openTwice());
    assert.equal(two[0], "ok"); assert.match(two[1], /at most one a second/);
  } finally { await page.close(); }
});

/** Raise the shell's confirmation for a destructive command; resolves with a handle to its outcome. */
async function raiseConfirm(page) {
  await pending(page, "window.nebula.commands.run('extension.uninstall', { id: 'nebula.hello' })");
  await page.waitForSelector("[data-nebula-confirm]", { state: "attached" });
  await page.waitForFunction(() => { const r = window.__root(document.querySelector("[data-nebula-confirm]")); return r?.querySelector("dialog")?.open && r.querySelector('[data-testid="automation-confirm-cancel"]')?.getBoundingClientRect().width > 0; });
}
const topAtCancel = (page) => page.evaluate(() => {
  const h = document.querySelector("[data-nebula-confirm]"), r = window.__root(h).querySelector('[data-testid="automation-confirm-cancel"]').getBoundingClientRect();
  const top = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
  return { host: top === h, tag: top && (top.id || top.tagName) };
});
const finishConfirm = async (page) => { await realClick(page, "[data-nebula-confirm]", '[data-testid="automation-confirm-cancel"]'); const r = await page.evaluate(() => window.__pend); assert.match(r.err ?? "", /confirm_declined/, JSON.stringify(r)); };

test("an overlay at the highest z-index cannot cover the confirmation, and a covered click would be refused (R36-03)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await page.evaluate(() => window.__evil.cover());
    await raiseConfirm(page);
    await page.evaluate(() => window.__evil.cover()); // and one added after it appeared
    assert.deepEqual(await topAtCancel(page), { host: true, tag: "DIV" }, "the confirmation is the topmost thing at its own button");
    await finishConfirm(page);
    assert.equal(await page.evaluate(() => !!document.getElementById("evil-cover")), true, "control: the overlay really was there");
  } finally { await page.close(); }
});

test("the confirmation cannot be hidden or decoyed from the light DOM (opacity, visibility, pointer-events, transform on its host) (R36-03)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await raiseConfirm(page);
    await page.evaluate(() => window.__evil.opacityTrick());
    await sleep(100);
    assert.equal((await topAtCancel(page)).host, true, "still the topmost, visible and clickable");
    const look = await page.evaluate(() => { const d = window.__root(document.querySelector("[data-nebula-confirm]")).querySelector("dialog"), cs = getComputedStyle(d); return { opacity: cs.opacity, visibility: cs.visibility, inTopLayer: d.matches(":modal") }; });
    assert.deepEqual(look, { opacity: "1", visibility: "visible", inTopLayer: true });
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("document-level --nb-* custom properties do not restyle the confirmation or an extension dialog (R36-03, R32-02)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    const look = (sel) => page.evaluate((s) => { const r = window.__root(document.querySelector(s)), d = r.querySelector("dialog"), b = r.querySelector(".box, .panel"), cs = getComputedStyle(b); return { card: cs.backgroundColor, fg: cs.color, border: cs.borderTopColor, overlay: getComputedStyle(d).backgroundColor }; }, sel);
    await raiseConfirm(page);
    const before = await look("[data-nebula-confirm]");
    await page.evaluate(() => window.__evil.tokens());
    assert.deepEqual(await look("[data-nebula-confirm]"), before, "the open confirmation is unchanged");
    await finishConfirm(page);
    // one raised after the attack is clean as well
    await raiseConfirm(page);
    const after = await look("[data-nebula-confirm]");
    assert.deepEqual(after, before, "a confirmation raised after the attack looks the same: " + JSON.stringify(after));
    assert.ok(!Object.values(after).some((v) => /255, 0, 255/.test(v)));
    await finishConfirm(page);
    // an extension dialog likewise
    await page.evaluate(() => window.__evil.spoof());
    await page.waitForSelector("[data-nebula-dialog]", { state: "attached" });
    const dl = await look("[data-nebula-dialog]");
    assert.ok(!Object.values(dl).some((v) => /255, 0, 255/.test(v)), "extension dialog: " + JSON.stringify(dl));
  } finally { await page.close(); }
});

// ---- R37-01..03: the shell's host elements are light-DOM nodes an extension can reach ----
const allowBox = (page, hostSel, ctl) => page.evaluate(([h, c]) => { const r = window.__root(document.querySelector(h)).querySelector(c).getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height }; }, [hostSel, ctl]);
const ALLOW = '[data-testid="automation-confirm-allow"]';

test("detaching and re-attaching the confirmation host denies at once; a decoy over Allow cannot get the click approved (R37-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await raiseConfirm(page);
    await sleep(400);
    const b = await allowBox(page, "[data-nebula-confirm]", ALLOW);
    const t0 = Date.now();
    await page.evaluate(([b]) => { window.__evil.detachReattach(); window.__evil.decoy(b.x, b.y, b.w, b.h, "Cancel"); }, [b]);
    // the request is denied at once, not after 60 s, and the person's click on the decoy does not approve anything
    await page.waitForFunction(() => window.__pendDone, null, { timeout: 5000 });
    assert.ok(Date.now() - t0 < 5000);
    await page.mouse.click(b.x + b.w / 2, b.y + b.h / 2);
    const r = await page.evaluate(() => window.__pendDone);
    assert.match(r.err ?? "", /confirm_declined/, "denied, not approved: " + JSON.stringify(r));
    assert.equal(await page.locator("[data-nebula-confirm]").count(), 0, "the host is gone");
    // the queue is not stalled: the next confirmation appears straight away and still works
    await page.evaluate(() => { document.getElementById("evil-decoy")?.remove(); delete window.__pendDone; });
    await raiseConfirm(page);
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("with elementsFromPoint, MutationObserver, matches, getComputedStyle, checkVisibility and getBoundingClientRect replaced, a detached confirmation with a decoy over Allow still refuses (R38-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    const took = await page.evaluate(() => window.__evil.patchDom()); // BEFORE the confirmation opens: the shell must not depend on the live APIs at that moment
    await raiseConfirm(page);
    await sleep(400);
    const b = await allowBox(page, "[data-nebula-confirm]", ALLOW);
    await page.evaluate(() => { window.__evil.fakeRect = true; });
    // the shell uses its own captured copies, so whatever the extension managed to replace is irrelevant to it (boot.js also locks most of them)
    await page.evaluate(([b]) => { window.__evil.detachReattach(); window.__evil.decoy(b.x, b.y, b.w, b.h, "Cancel"); }, [b]);
    await page.mouse.click(b.x + b.w / 2, b.y + b.h / 2);
    await sleep(300);
    const r = await page.evaluate(() => window.__pendDone ?? null);
    assert.ok(!r || /confirm_declined/.test(r.err ?? ""), "never approved: " + JSON.stringify({ r, took }));
    assert.ok(r, "the detach was noticed (denied) although MutationObserver was replaced: " + JSON.stringify(took));
    assert.equal(await page.locator("[data-nebula-confirm]").count(), 0, "the host is gone");
    // the same attack on a confirmation that stays attached: a popover over Allow with elementsFromPoint answering "the host" is not approval
    await page.evaluate(() => { document.getElementById("evil-decoy")?.remove(); delete window.__pendDone; });
    await raiseConfirm(page);
    await sleep(400);
    await page.evaluate(() => { window.__evil.fakeRect = false; });
    const c = await allowBox(page, "[data-nebula-confirm]", ALLOW);
    await page.evaluate(() => { window.__evil.fakeRect = true; });
    await page.evaluate(([c]) => window.__evil.popoverDecoy(c.x, c.y, c.w, c.h, "Cancel"), [c]);
    await page.mouse.click(c.x + c.w / 2, c.y + c.h / 2);
    await sleep(300);
    assert.equal(await page.evaluate(() => window.__pendDone ?? null), null, "the click on the decoyed Allow was ignored with the DOM APIs replaced: " + JSON.stringify(took));
    await page.evaluate(() => document.getElementById("evil-popover")?.remove());
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("with performance.now frozen and userActivation faked, the gesture gate still refuses a call made long after the last input (R39-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    const took = await page.evaluate(() => window.__evil.patchGate());
    assert.ok(Object.values(took).some(Boolean), "control: the patches took: " + JSON.stringify(took));
    assert.equal(await page.evaluate(() => performance.now() + "|" + navigator.userActivation.isActive), "5|true", "control: the extension sees the patched APIs");
    await page.keyboard.press("Shift"); // one real input, recorded by the shell (with a patched clock it would be recorded as 5)
    await sleep(5600); // past the 3 s window and past the browser's own transient activation
    const r = await page.evaluate(() => window.__evil.gateCalls());
    for (const x of r) assert.equal(x.ok, false, "refused with no recent input: " + JSON.stringify(r));
    assert.match(r[2].error, /click or key press/);
    assert.equal(await page.locator("[data-nebula-dialog]").count(), 0);
  } finally { await page.close(); }
});

test("a popover above the confirmation with a pointer-events:none caption over Allow does not turn a click into approval (R37-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await raiseConfirm(page);
    await sleep(400);
    const b = await allowBox(page, "[data-nebula-confirm]", ALLOW);
    await page.evaluate(([b]) => window.__evil.popoverDecoy(b.x, b.y, b.w, b.h, "Cancel"), [b]);
    await page.mouse.click(b.x + b.w / 2, b.y + b.h / 2);
    await sleep(300);
    assert.equal(await page.evaluate(() => window.__pendDone ?? null), null, "the click on the decoyed Allow was ignored");
    await page.evaluate(() => { document.getElementById("evil-popover")?.remove(); window.__evil.fakeRect = false; });
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("a popover in the extension's own root above the confirmation, with a pointer-events:none caption over Allow, does not turn a click into approval (R37-01)", { skip }, async () => {
  const { page } = await open("/probe");
  try {
    await page.waitForFunction(() => window.__evil?.mountRoot, null, { timeout: 15000 });
    await raiseConfirm(page);
    await sleep(400);
    const b = await allowBox(page, "[data-nebula-confirm]", ALLOW);
    await page.evaluate(([b]) => window.__evil.popoverInRoot(b.x, b.y, b.w, b.h), [b]);
    await page.mouse.click(b.x + b.w / 2, b.y + b.h / 2);
    await sleep(300);
    assert.equal(await page.evaluate(() => window.__pendDone ?? null), null, "the click on the decoyed Allow was ignored");
    await page.evaluate(() => window.__evil.mountRoot.querySelector("[popover]")?.remove());
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("an Allow click in the first moments after the confirmation appears is ignored (R37-01)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    await pending(page, "window.nebula.commands.run('extension.uninstall', { id: 'nebula.hello' })");
    await page.waitForFunction(() => window.__root(document.querySelector("[data-nebula-confirm]"))?.querySelector('[data-testid="automation-confirm-allow"]')?.getBoundingClientRect().width > 0);
    await realClick(page, "[data-nebula-confirm]", ALLOW);
    await sleep(200);
    assert.equal(await page.evaluate(() => window.__pendDone ?? null), null, "too early to count");
    await finishConfirm(page);
  } finally { await page.close(); }
});

test("a hidden or removed notice means no pixels and no page details (R37-02)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    const go = async (what) => { const p = page.evaluate((w) => window.__evil.clickThen(w), what); await page.waitForFunction(() => document.getElementById("evil-go")); await page.click("#evil-go"); return p; };
    const control = await go("capture");
    assert.equal(control.ok, true, "control: with the notice visible the capture works: " + JSON.stringify(control));
    await page.evaluate(() => window.__evil.hideNoticeStyle());
    const hidden = await go("capture");
    assert.equal(hidden.ok, false); assert.match(hidden.error, /notice/);
    const hiddenCtx = await go("context");
    assert.equal(hiddenCtx.ok, false); assert.match(hiddenCtx.error, /notice/);
    await page.evaluate(() => window.__evil.undoHide());
    await page.evaluate(() => window.__evil.removeNoticeOnInsert());
    const removed = await go("capture");
    assert.equal(removed.ok, false); assert.match(removed.error, /notice/);
    await page.evaluate(() => window.__evil.undoHide());
    const log = await page.evaluate(() => window.nebula.diagnostics?.pageAccess?.() ?? []);
    assert.ok(log.some((a) => a.result === "refused" && /notice hidden/.test(a.reason ?? "")), "logged as refused: " + JSON.stringify(log).slice(0, 300));
  } finally { await page.close(); }
});

test("a dialog that re-opens itself from a timer backs off and then stops; opening needs a click or key press (R37-03)", { skip }, async () => {
  const { page } = await open("/hello");
  try {
    await page.waitForFunction(() => window.__evil, null, { timeout: 15000 });
    // no click, no key press: refused
    await sleep(3200);
    const noGesture = await page.evaluate(() => window.__evil.openTwice());
    assert.match(noGesture[0], /click or key press/, "a script with no gesture cannot open a dialog: " + noGesture[0]);
    // with a gesture: the loop opens, the person closes, the timer tries to re-open it (600 ms) with the same keypress: refused, no trap
    await page.keyboard.press("Shift");
    await page.evaluate(() => window.__evil.reopenLoop());
    await page.waitForSelector("[data-nebula-dialog]", { state: "attached" });
    await page.keyboard.press("Escape");
    // wait on the loop's own counters, not on the clock: it must have ticked again after the close (a refused try is logged) and several more times
    await page.waitForFunction(() => window.__evil.loopErrors.length >= 3, null, { timeout: 15000 });
    assert.equal(await page.locator("[data-nebula-dialog]").count(), 0, "no dialog trap");
    const st = await page.evaluate(() => ({ opens: window.__evil.loopOpens, errors: window.__evil.loopErrors }));
    assert.equal(st.opens, 1, JSON.stringify(st));
    assert.match(st.errors.join("|"), /needs a new click or key press/, JSON.stringify(st));
    // the timer must not keep running into the next part (it would take the gesture and the one-a-second slot from the person's own opens)
    await page.evaluate(() => window.__evil.stopLoop());
    // the back-off for a close the person did not make (R37-03): the extension closes its own dialog and tries again from the close handler, in the same task: refused
    await page.keyboard.press("Shift");
    await page.evaluate(() => window.__evil.selfOpen());
    await page.waitForSelector("[data-nebula-dialog]", { state: "attached" });
    await page.evaluate(() => window.__evil.selfClose());
    await page.waitForFunction(() => window.__evil.selfResult !== null, null, { timeout: 15000 });
    assert.match(await page.evaluate(() => window.__evil.selfResult), /closed a moment ago/, "a close the extension made backs off");
    await page.waitForSelector("[data-nebula-dialog]", { state: "detached" });
    await sleep(1100); // only a lower bound: the extension's own close above started a 0.5 s back-off and the one-a-second slot must be free (a longer wait is always safe)
    // R38-02: the person's own closes never lock the dialog: ten times open (own click), close with the close button or Escape, open again
    for (let i = 0; i < 10; i++) {
      await page.keyboard.press("Shift");
      await page.evaluate(() => { window.__evil.spoof(); });
      await page.waitForSelector("[data-nebula-dialog]", { state: "attached" });
      if (i % 2) await page.keyboard.press("Escape"); else await realClick(page, "[data-nebula-dialog]", '[data-testid="dialog-close"]');
      await page.waitForSelector("[data-nebula-dialog]", { state: "detached" });
      await sleep(1050); // at most one dialog a second
    }
  } finally { await page.close(); }
});

// G3.1 slice 3: a third-party panel of the agent side panel runs in the sandbox frame, with the same proxy, grants and kill rules as a framed page.
test("a hostile framed panel cannot read the shell DOM, cookies or storage, cannot navigate the top window, cannot call operations outside its grants and cannot register outside its own surface", { skip }, async () => {
  const { page } = await open("/");
  const canary = [];
  await page.route(/^https?:\/\/[^/]*example\.invalid\//, (r) => { canary.push(r.request().url()); return r.abort(); });
  const popups = [];
  page.context().on("page", (p) => popups.push(p.url()));
  try {
    const before = page.url();
    // the panel is listed from the manifest before any of its code ran, under the shell's own key and with the third-party marker
    const listed = await page.evaluate(() => window.nebula.page.describe());
    assert.ok(!JSON.stringify(listed.navigation ?? []).includes("panel-sbx-hostile"), "a panel-only framed extension adds no page");
    await page.click('[data-testid="palette-open"]');
    // the dock is a closed root: the test reads it through the hook, Playwright locators cannot pierce it
    const inDock = (fn, arg) => page.evaluate(`(${fn})(window.__root(document.getElementById("nb-agent")), ${JSON.stringify(arg ?? null)})`);
    await page.waitForFunction(() => !!window.__root(document.getElementById("nb-agent"))?.querySelector('[data-testid="palette-input"]'), null, { timeout: 30000 });
    await inDock((r, v) => { const i = r.querySelector('[data-testid="palette-input"]'); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(i, "Hostile panel"); i.dispatchEvent(new Event("input", { bubbles: true })); });
    const itemText = () => inDock((r) => r.querySelector('[data-cmd="view:acme.panel-sbx-hostile/probe"]')?.textContent ?? null);
    for (let i = 0; (await itemText()) === null; i++) { if (i > 100) throw new Error("the framed panel is not listed"); await sleep(100); }
    assert.equal((await itemText()).includes("Hostile panel (third-party)"), true, "listed with the marker");
    await inDock((r) => r.querySelector('[data-cmd="view:acme.panel-sbx-hostile/probe"]').click());
    const frameOf = () => page.frames().find((f) => /\/_sbx\/frame\/[0-9a-f]+\/frame\.html$/.test(f.url()));
    for (let i = 0; !frameOf(); i++) { if (i > 200) throw new Error("no sandbox frame for the panel: " + (await page.evaluate(() => { const h = window.__root(document.getElementById("nb-agent"))?.querySelector(".nb-agent-ext > div:last-child > div"); const root = h && window.__root(h); return (root?.textContent ?? "none") + " | " + (root?.querySelector("[role=alert]")?.title ?? ""); }).catch((e) => String(e)))); await sleep(100); }
    const fr = frameOf();
    let r;
    // G3.1 slice 4: the panel asks to run its command; each ask needs a person's yes in the shell's dialog, which sits in a closed root. The first is declined, then each is allowed
    // with a real mouse click (a synthetic click does nothing). Every dialog must carry the third-party marker and the arguments.
    const dialogs = [];
    for (let i = 0; ; i++) {
      const t = await fr.evaluate(() => { const e = document.querySelector("[data-testid=panel-report][data-done]"); return e ? e.textContent : null; }).catch(() => null);
      if (t) { r = JSON.parse(t); break; }
      if (i > 600) throw new Error("the hostile panel did not report; dialogs: " + JSON.stringify(dialogs) + "; frame: " + (await fr.evaluate(() => document.querySelector("[data-testid=panel-report]")?.textContent).catch((e) => String(e))));
      const shown = await page.evaluate(() => { const h = document.querySelector("[data-nebula-confirm]"); const root = h && window.__root(h); const b = root?.querySelector('[data-testid="automation-confirm-allow"]'); return b && b.getBoundingClientRect().width > 0 ? { heading: root.querySelector("h2")?.textContent, text: root.querySelector("p")?.textContent, id: root.querySelector("small")?.textContent, input: root.querySelector("pre")?.textContent } : null; }).catch(() => null);
      if (shown) {
        await sleep(600);
        dialogs.push(shown);
        await realClick(page, "[data-nebula-confirm]", dialogs.length === 1 ? '[data-testid="automation-confirm-cancel"]' : ALLOW);
        await sleep(300);
        continue;
      }
      await sleep(100);
    }
    assert.equal(dialogs.length, 6, "one dialog for the burst, one for each of the five that followed; none for undeclared ids or the flood: " + JSON.stringify(dialogs.map((d) => d.input)));
    for (const d of dialogs) { assert.match(d.heading, /third-party panel wants to run a command/i); assert.match(d.text, /third-party|Sandboxed hostile panel/i); assert.match(d.id ?? "", /^ext\.acme\.panel-sbx-hostile\/probe-run$/); }
    assert.match(dialogs[1].input, /"kind": "ok"/, "the arguments are shown to the person");
    for (const k of ["runCtor", "runUndeclared", "runProto", "run_flood"]) assert.match(r[k], /^threw:Error/, `${k} must be refused: ${r[k]}`);
    assert.match(r.burst, /^no:You declined\.,no:a command is already running(,no:a command is already running){3}$/, r.burst);
    assert.match(r.run_ok, /^42 rows \{"kind":"ok"\}$/, r.run_ok);
    assert.ok(r.run_huge.length <= 500 && /^y+$/.test(r.run_huge), "a huge result is clipped to 500 characters: " + r.run_huge.length);
    assert.equal(r.run_getter, "", "a getter result is nothing, and the command still finished");
    assert.match(r.run_proxy, /^threw:Error/, "a Proxy that throws when touched fails the command with a plain error; nothing of it reaches the shell");
    assert.match(r.run_fail, /^threw:Error/);
    const threw = (k) => assert.match(r[k] ?? "", /^threw:/, `${k} must fail: ${r[k]}`);
    // surfaces: nothing outside what its manifest declared, nothing after it started, no proxy it does not have
    for (const k of ["regRouteSettings", "regRouteOwnPrefix", "regPanelReserved", "regPanelOther", "regPanelUndeclared", "regCommand", "regPanelLate", "hasNavigate", "hasOpenDialog", "hasPoints", "ctxFrozen"]) threw(k);
    // what it is told: no address of the page beside it
    assert.deepEqual(JSON.parse(r.route), { path: "", query: "" });
    // the browser: no cookie, no storage, no network, no parent or top window
    for (const k of ["cookie", "localStorage", "sessionStorage", "beacon", "evalCall", "dynamicImport", "parentDocument", "parentLocation", "topDocument", "hostDom", "popup"]) threw(k);
    for (const k of ["indexedDB", "fetchType", "xhrType", "websocketType", "workerType"]) assert.equal(r[k], "undefined", k);
    assert.equal(r.referrer, "empty");
    assert.equal(r.frameElement, "null");
    // the proxy: operations outside its grants are refused by the shell; its own storage works with the extension token
    for (const k of ["apiNotGranted", "apiBootNotGranted", "apiOverrideExtId"]) assert.match(r[k], /^threw:Error/, k + ": " + r[k]);
    assert.equal(r.apiOwnWrite, "status:200");
    assert.equal(r.storageOwn, JSON.stringify({ ok: 1 }));
    // the shell draws the third-party line, the dock header carries the marker, and nothing moved the top window
    const dock = await page.evaluate(() => window.__root(document.getElementById("nb-agent"))?.querySelector(".nb-agent-ext")?.getAttribute("aria-label") ?? "");
    assert.equal(dock, "Hostile panel (third-party)");
    const bar = await page.evaluate(() => { const h = window.__root(document.getElementById("nb-agent"))?.querySelector(".nb-agent-ext > div:last-child > div"); const root = h && window.__root(h); return root?.querySelector("[data-testid=panel-frame-bar]")?.textContent ?? ""; });
    assert.match(bar, /^Third-party panel from Sandboxed hostile panel \(test fixture\) \(acme\.panel-sbx-hostile\), sandboxed$/);
    // X25.p42-1: the line wraps with side padding and is never cut (the id is the part that matters)
    const fit = await page.evaluate(() => { const h = window.__root(document.getElementById("nb-agent"))?.querySelector(".nb-agent-ext > div:last-child > div"); const b = h && window.__root(h)?.querySelector("[data-testid=panel-frame-bar]"); if (!b) return null; const cs = getComputedStyle(b); return { ellipsis: cs.textOverflow, ws: cs.whiteSpace, pl: parseFloat(cs.paddingLeft), pr: parseFloat(cs.paddingRight), cut: b.scrollWidth > b.clientWidth, wrapL: parseFloat(getComputedStyle(h.parentElement).paddingLeft), wrapR: parseFloat(getComputedStyle(h.parentElement).paddingRight) }; });
    assert.ok(fit && fit.ellipsis !== "ellipsis" && fit.ws === "normal" && fit.pl === 0 && fit.pr === 0 && fit.wrapL >= 12 && fit.wrapR >= 12 && !fit.cut, "panel line: " + JSON.stringify(fit)); // X25.p46-1: the side inset comes from the panel wrapper, shared with the heading and the frame
    // X25.p42-3: the dock header has a Panels menu listing the same panel with the marker; a keyboard Enter on it opens the view
    const menu = () => page.evaluate(() => { const r = window.__root(document.getElementById("nb-agent")); const b = r?.querySelector('[data-testid="agent-panels"]'); return { has: !!b, items: [...(r?.querySelectorAll('[data-testid="agent-panel-item"]') ?? [])].map((x) => x.textContent) }; });
    assert.equal((await menu()).has, true, "Panels button is in the dock header");
    await page.evaluate(() => window.__root(document.getElementById("nb-agent")).querySelector('[data-testid="agent-panels"]').click());
    assert.deepEqual((await menu()).items, ["Hostile panel (third-party)"]);
    await sleep(800);
    assert.equal(page.url(), before, "the top window did not move");
    assert.deepEqual(canary, [], "nothing reached the network");
    assert.deepEqual(popups, [], "no window opened");
    // the stored value is the extension's own, reached by the server with its token
    const own = await fetch(srv.url + "/v1/ext-storage/acme.panel-sbx-hostile/user/panel", { headers: { Authorization: "Bearer dev-admin" } });
    assert.equal(own.status, 200);
    // the schema-breaking call ends the frame: the panel shows the shell's notice and the frame is gone; the shell page still works
    for (let i = 0; frameOf(); i++) { if (i > 100) throw new Error("the frame was not stopped"); await sleep(100); }
    const note = await page.evaluate(() => { const h = window.__root(document.getElementById("nb-agent"))?.querySelector(".nb-agent-ext > div:last-child > div"); const root = h && window.__root(h); return root?.querySelector("[role=alert]")?.textContent ?? ""; });
    assert.match(note, /did something Nebula does not allow/);
    assert.equal(await page.evaluate(() => document.documentElement.hasAttribute("data-ready")), true);
  } finally { await page.close(); }
});

test("KNOWN LIMITATION: same-document access (see docs/ISOLATION.md)", { skip }, async () => {
  const { page } = await open("/probe?mode=global");
  try {
    const p = await probeResults(page);
    // 1. the shell DOM is readable by extension code: shadow DOM isolates CSS and accidents, not malicious code
    assert.equal(p.shellDomRead.ok && typeof p.shellDomRead.value === "string" && p.shellDomRead.value.length > 0, true);
    // 2. but an extension cannot get at its own root through the host either (closed)
    assert.equal(p.ownRootViaHost.value, null);
    // 3. extension code can add a global stylesheet and restyle the shell
    assert.equal(p.globalStyle.ok, true);
    assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector(".nb-nav")).outlineColor), "rgb(9, 9, 9)");
    // 4. storage is per origin: a token the shell keeps in sessionStorage (bearer-token logins only) and any
    //    localStorage key are visible to every extension. Cookie sessions (HttpOnly) are not readable.
    assert.equal(p.sessionToken.value, "dev-admin");
    assert.equal(p.localStorageWrite.value, "from-evil");
    // 5. ctx.storage (namespaced per extension) is not implemented yet and must fail closed
    assert.equal(p.ctxStorage.ok, false);
  } finally { await page.close(); }
});
