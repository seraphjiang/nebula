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
  const port = await freePort();
  const p = spawn(bin, ["serve", "--dev", "--addr", `127.0.0.1:${port}`, "--home", home, "--extensions", extDir], { stdio: "ignore" });
  procs.push(p);
  const url = `http://127.0.0.1:${port}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* starting */ }
    if (i > 100) throw new Error("server did not start");
    await sleep(100);
  }
  const call = (m, path, b) => fetch(url + path, { method: m, headers: { Authorization: "Bearer dev-admin", "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: b && JSON.stringify(b) });
  for (const [id, grant] of [["nebula.hello", ["kv"]], ["evil.probe", []], ["nebula.feedback", ["page:capture", "page:context", "agent:contribute"]]]) {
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
    // the real shell can still read it: this is the test hook, not page code
    assert.match(await page.evaluate(() => window.__root(document.querySelector('[data-extension="nebula.hello"]')).querySelector("h1").textContent), /Hello from/);
  } finally { await page.close(); }
});

// X26: the feedback dialog is drawn by the shell; the draft text, the captured picture and the page services are not reachable by another extension.
test("another extension cannot read a feedback draft or capture, or call the page services without the permission (X26)", { skip }, async () => {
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
    await page.evaluate(() => {
      const host = document.querySelector("[data-nebula-dialog]");
      const body = window.__root(window.__root(host).querySelector(".body"));
      body.querySelector('[data-testid="capture"]').click();
    });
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
      return { navDisplay: cs(".nb-nav").display, h1Color: cs(".nb-nav h1").color, bodyBg: cs("body").backgroundColor, htmlBorder: cs("html").borderTopWidth, aBorder: cs(".nb-nav a") ? "" : "" };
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
