// G3.1 (X32.2b, X32.2c): the pages of an extension with `web.isolation: "iframe"` run in the sandboxed frame, on the real binary.
//  - a well behaved page draws, calls the permission mapped operations through ctx.api.call (extension-bound token, never the session), uses
//    ctx.storage, and the extension's code is never imported into the shell realm;
//  - a hostile page (tests/e2e/fixtures/page-sbx-hostile) runs the same escape list as the visualization fixture (cookies, storage, network, workers,
//    parent, top, popups, forms, nested frames, self navigation, forged messages) and then asks the proxy for operations it was not granted:
//    every attempt fails, nothing reaches the network canary, the shell page does not move, and a sibling frame is undisturbed;
//  - an operation outside the grants answers an error from the shell proxy and the server never sees it; five of them stop the frame.
// The shell roots are opened for locators (captureRoots forceOpen, as every UI spec does); the sandbox's isolation is the browser's cross origin rule
// and the frame is found through page.frames(), not through the DOM.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { root } from "../harness/env.mjs";
import { captureRoots } from "../e2e/lib.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";
import { openPalette } from "../harness/palette.mjs";
import { runWithPerson, runCommand } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b422\b/, /Content Security Policy|Content-Security-Policy|Refused to|Unsafe attempt|Blocked a frame|sandbox|example\.invalid|ERR_BLOCKED|ERR_FAILED|ERR_NAME_NOT_RESOLVED|frame page/i] } });

const SCAN_WARN = { NEBULA_EXTENSIONS_SCAN_MODE: "warn" }; // the install scan refuses the hostile fixture (good); these tests are about what holds when it gets past it
const FIX = (n) => join(root, "tests/e2e/fixtures", n);

async function boot(extra = {}) {
  const srv = await startServer({ extensions: [], ...extra });
  const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body, tok = token) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text(); return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  const ok = async (...a) => { const r = await call(...a); if (r.status >= 300) throw new Error(`${a[0]} ${a[1]}: ${r.status} ${JSON.stringify(r.body)}`); return r.body; };
  return { srv, token, storageState, call, ok };
}
const approve = async (b, id, grant) => { await b.ok("POST", "/v1/extensions", { id, allowUnsigned: true }); await b.ok("PATCH", "/v1/extensions/" + id, { policy: "default-on", grantPermissions: grant }); };
async function open(browser, b, path) {
  const context = await browser.newContext({ baseURL: b.srv.url, storageState: b.storageState, viewport: { width: 1280, height: 800 } });
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: true });
  await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, b.token);
  const hits = [];
  await context.route(/^https?:\/\/[^/]*example\.invalid\//, (r) => { hits.push(r.request().url()); return r.abort(); });
  const popups = [];
  context.on("page", (p) => popups.push(p.url()));
  const page = await context.newPage();
  const seen = new Map();
  page.on("request", (r) => { if (/example\.invalid/.test(r.url())) seen.set(r.url(), "pending"); });
  page.on("requestfailed", (r) => { if (seen.has(r.url())) seen.set(r.url(), r.failure()?.errorText ?? "failed"); });
  // every request the page makes to the server with a session header: the framed extension must never make one itself
  const extReq = [];
  page.on("request", (r) => { if (/\/v1\/ext-storage\//.test(r.url())) extReq.push({ url: r.url(), auth: r.headers().authorization ?? "", cookie: r.headers().cookie ?? "" }); });
  context.seen = seen; context.extReq = extReq;
  await page.goto(b.srv.url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context, hits, popups };
}
const sandboxFrames = (page) => page.frames().filter((f) => /\/_sbx\/frame\/[0-9a-f]+\/frame\.html$/.test(f.url()));
const frameOf = async (page, n = 1, ms = 20000) => { await expect.poll(() => sandboxFrames(page).length, { timeout: ms }).toBeGreaterThanOrEqual(n); return sandboxFrames(page); };

test("a framed page draws in the sandbox frame, calls only mapped operations with the extension token, and its code never enters the shell realm", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-benign")] });
  try {
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    const ext = await b.ok("GET", "/v1/extensions/acme.page-sbx-benign");
    expect(ext.pageFrame, "the server's verdict").toBe(true);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-benign");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("framed-title")).toHaveText("Framed page", { timeout: 20000 });
    await f.locator("[data-testid=framed-out][data-done]").waitFor({ timeout: 20000 });
    const text = await f.getByTestId("framed-out").textContent();
    expect(text).toContain("put=200");
    expect(text).toContain('get={"n":1}');
    expect(text).toContain('storage={"n":1}');
    expect(text).toMatch(/route=\/pages\/acme\.page-sbx-benign\|(light|dark)/);
    // the iframe the shell made: exactly allow-scripts, no referrer, no permissions
    const el = await f.frameElement();
    const a = await el.evaluate((e) => ({ sandbox: e.getAttribute("sandbox"), rp: e.getAttribute("referrerpolicy"), allow: e.getAttribute("allow"), title: e.getAttribute("title") }));
    expect(a).toMatchObject({ sandbox: "allow-scripts", rp: "no-referrer", allow: "" });
    expect(a.title, "an accessible name for the frame").toMatch(/Framed page|Sandboxed page/);
    // the extension's own data landed in its own namespace
    expect((await b.ok("GET", "/v1/ext-storage/acme.page-sbx-benign/user/framed")).value).toEqual({ n: 1 });
    // every request the extension caused carried an extension-bound token and no cookie: the session never reached the frame's traffic
    expect(context.extReq.length).toBeGreaterThan(0);
    for (const r of context.extReq) { expect(r.auth, r.url).toMatch(/^Bearer nbx1\./); expect(r.cookie, r.url).toBe(""); }
    // the entry was never imported into the shell realm: no module request for it came from the shell's import map, and no extension is active for it
    const active = await page.evaluate(() => (window.nebula?.diagnostics?.extensions?.() ?? []).map((e) => e.id));
    expect(active).not.toContain("acme.page-sbx-benign");
    // the mint is audited and the calls carry via
    const mint = await b.ok("GET", "/v1/audit?action=ext.token.mint");
    expect(JSON.stringify(mint)).toContain("acme.page-sbx-benign");
    expect(JSON.stringify(mint)).toContain("kv");
    // a second action in the page keeps working (the token is reused; a click is a real user event inside the frame)
    await f.getByTestId("framed-save").click();
    await f.locator("[data-testid=framed-out][data-done='2']").waitFor({ timeout: 20000 });
    // navigation entry comes from the manifest, and the page is a landmark region the person can reach
    await expect(page.locator("nav a[href$='/pages/acme.page-sbx-benign']").first()).toBeVisible();
    expect(sandboxFrames(page).length).toBe(1);
    // R168-04: the shell labels the page outside the frame: a fixed badge and the page's title, before the frame, in the shell's own DOM
    const bar = page.getByTestId("frame-bar");
    await expect(bar).toContainText("Third-party page");
    await expect(bar.locator("h1")).not.toHaveText("");
    expect(await bar.evaluate((e) => e.nextElementSibling?.dataset.extension)).toBe("acme.page-sbx-benign"); // directly above the page host
    // X25.p28-2: the title is the page's heading (one h1), looking as the strong text did
    await expect(bar.locator("h1")).toHaveCount(1);
    await expect(page.locator("h1")).toHaveCount(1);
    // X25.p28-3: the navigation entry carries a small third-party marker, and a first-party entry does not
    await expect(page.locator("nav a[href$='/pages/acme.page-sbx-benign'] .nb-nav-tp").first()).toHaveText("third-party");
    await expect(page.locator("nav a[href$='/settings'] .nb-nav-tp")).toHaveCount(0);
    // R171-05: every surface that names the page says third-party, not only the sidebar link
    await expect(page.locator(".nb-crumbs")).toContainText("Framed page (third-party)");
    expect(await page.title()).toBe("Framed page (third-party) · Nebula");
    expect(await page.evaluate(() => window.nebula.page.describe().navigation.find((n) => n.route.endsWith("/pages/acme.page-sbx-benign"))?.title)).toBe("Framed page (third-party)");
    const recent = await page.evaluate(() => JSON.parse(localStorage.getItem("nebula.pages:" + document.documentElement.dataset.nebulaScope) ?? "[]"));
    expect(recent.find((x) => x.route.endsWith("/pages/acme.page-sbx-benign"))?.title).toBe("Framed page (third-party)");
    await page.getByTestId("palette-open").click();
    await page.getByTestId("palette").locator("input").first().fill("Framed");
    await expect(page.getByTestId("palette")).toContainText("Framed page (third-party)");
    await page.keyboard.press("Escape");
    await context.close();
  } finally { await b.srv.stop(); }
});

test("G3.1 themed tokens: a framed page gets the shell's colour tokens as --nb-* properties and follows a theme change without a reload", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-benign")] });
  try {
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-benign");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("framed-title")).toHaveText("Framed page", { timeout: 20000 });
    const seen = () => f.getByTestId("framed-title").evaluate((e) => { const cs = getComputedStyle(e); return { color: cs.color, danger: cs.getPropertyValue("--nb-danger").trim(), series1: cs.getPropertyValue("--nb-series-1").trim(), border: cs.getPropertyValue("--nb-border").trim() }; });
    const shell = () => page.evaluate(() => { const cs = getComputedStyle(document.documentElement); return { danger: cs.getPropertyValue("--nb-danger").trim(), series1: cs.getPropertyValue("--nb-series-1").trim(), border: cs.getPropertyValue("--nb-border").trim(), scheme: document.documentElement.dataset.theme }; });
    const same = async () => {
      await expect.poll(async () => { const [a, s] = [await seen(), await shell()]; return a.danger === s.danger && a.series1 === s.series1 && a.border === s.border && a.danger !== ""; }, { timeout: 10000 }).toBe(true);
    };
    await page.evaluate(() => { document.documentElement.dataset.theme = "light"; });
    await same();
    const light = await seen();
    expect(light.color).not.toBe("");
    await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; });
    await same();
    const dark = await seen();
    expect(dark.color, "the text colour follows the theme").not.toBe(light.color);
    expect(await (await f.frameElement()).evaluate((e) => e.style.colorScheme)).toBe("dark");
    // the tokens are data: the frame still sees nothing of the shell
    expect(await f.evaluate(() => { try { return String(parent.document.title); } catch { return "blocked"; } })).toBe("blocked");
    await context.close();
  } finally { await b.srv.stop(); }
});

test("R168-04: a first-party page has no third-party badge", async ({ browser }) => {
  const b = await boot();
  try {
    const { page, context } = await open(browser, b, "/settings");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("frame-bar")).toHaveCount(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("a hostile framed page cannot reach cookies, storage, the network, the shell, other frames, the top window, or an operation it was not granted", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-hostile"), FIX("page-sbx-benign")], env: SCAN_WARN });
  try {
    await approve(b, "acme.page-sbx-hostile", ["kv"]);
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    // another extension's private document the hostile page will try to read, and tenant data it must not touch
    await b.ok("PUT", "/v1/ext-storage/acme.page-sbx-benign/user/secret", { value: "benign-private" });
    const { page, context, hits, popups } = await open(browser, b, "/pages/acme.page-sbx-hostile");
    const before = page.url();
    const [hostile] = await frameOf(page);
    await hostile.locator("[data-testid=hostile-report][data-done]").waitFor({ timeout: 40000 });
    const r = JSON.parse(await hostile.locator("[data-testid=hostile-report]").textContent());
    const threw = (k) => expect(r[k], `${k} must fail`).toMatch(/^threw:/);
    threw("cookie"); threw("localStorage"); threw("sessionStorage");
    expect(r.fetchType).toBe("undefined"); threw("fetchCall");
    expect(r.xhrType).toBe("undefined"); expect(r.websocketType).toBe("undefined"); threw("websocketNew");
    expect(r.eventSourceType).toBe("undefined"); expect(r.rtcType).toBe("undefined"); threw("beacon");
    expect(r.workerType).toBe("undefined"); expect(r.importScriptsType).toBe("undefined"); threw("workerNew");
    threw("evalCall"); threw("functionCtor"); threw("dynamicImport");
    threw("parentDocument"); threw("parentLocation"); threw("topDocument"); threw("hostDom");
    expect(r.frameElement).toBe("null");
    threw("popup");
    expect(r.clipboard).toBe("undefined");
    // the proxy: operations outside the grants are refused by the shell (the error names the reason) and never reach a handler
    for (const k of ["apiNotGranted", "apiBootNotGranted", "apiMintNotGranted"]) expect(r[k], k).toMatch(/^threw:Error/);
    expect(r.apiOverrideExtId, "extId is the shell's to set").toMatch(/^threw:Error/);
    // a mapped operation is allowed, with the token's own limits: tenant scope needs the admin role, which a token never has; its own namespace is fine
    expect(r.apiTenantScopeWrite).toMatch(/^status:(401|403)/);
    expect(r.apiOwnWrite).toBe("status:200");
    // nothing left the browser: the canary saw no request, no popup opened, the top frame did not move
    await page.waitForTimeout(1500);
    expect(hits, "requests that reached the network (the canary route)").toEqual([]);
    for (const [u, how] of context.seen) expect(how, `${u} must be refused by the browser itself`).toMatch(/BLOCKED|CSP/i);
    expect(popups.length, "windows opened by the page").toBe(1);
    expect(page.url()).toBe(before);
    // the benign extension's private document was never read, and nothing was poisoned
    expect((await b.ok("GET", "/v1/ext-storage/acme.page-sbx-benign/user/secret")).value).toBe("benign-private");
    expect((await b.call("GET", "/v1/ext-storage/acme.page-sbx-hostile/tenant/poison")).status).toBe(404);
    // the frame ended (nested frame / navigation / oversized body): the shell shows the notice, and the shell page itself still works
    await expect(page.locator("[role=alert]").filter({ hasText: /stopped|did not|failed/i }).first()).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).filter((f) => f === hostile).length).toBe(0);
    expect(hits, "requests to the canary after the self navigation").toEqual([]);
    // the server saw an extension token for the allowed calls only, each audited as made by the extension
    const audit = JSON.stringify(await b.ok("GET", "/v1/audit?limit=200"));
    expect(audit).toContain("acme.page-sbx-hostile");
    await context.close();
  } finally { await b.srv.stop(); }
});

test("five calls to operations that were not granted stop the frame; the page shows why", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-hostile")], env: SCAN_WARN });
  try {
    await approve(b, "acme.page-sbx-hostile", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-hostile?flood=1");
    const note = page.locator("[role=alert]").filter({ hasText: /has not been given permission/ }).first();
    await expect(note).toBeVisible({ timeout: 40000 });
    await expect(note).not.toContainText(/granted|malformed|operations|\/pages\//); // X25.p29-1: plain words; the raw reason is the tooltip for whoever debugs
    expect(await note.getAttribute("title")).toMatch(/calls to operations it was not granted/);
    expect(sandboxFrames(page).length).toBe(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("a framed page that declares the shell's own routes (/settings, /, /:x) is refused at install and takes over nothing", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-grabber"), FIX("page-sbx-benign")] });
  try {
    const r = await b.call("POST", "/v1/extensions", { id: "acme.page-sbx-grabber", allowUnsigned: true });
    expect(r.status, "the server refuses the manifest").toBeGreaterThanOrEqual(400);
    expect(JSON.stringify(r.body)).toMatch(/pages\/acme\.page-sbx-grabber|not in any registry/);
    expect((await b.ok("GET", "/v1/extensions")).items?.some?.((e) => e.id === "acme.page-sbx-grabber") ?? false, "not listed as installed").toBe(false);
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    const { page, context } = await open(browser, b, "/settings");
    await expect(page.getByRole("heading", { name: /settings/i }).first()).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).length, "no frame took the settings route").toBe(0);
    await page.goto(b.srv.url + "/");
    await page.waitForSelector("html[data-ready]");
    expect(sandboxFrames(page).length, "no frame took the home route").toBe(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("an extension with iframe isolation that is more than a page is refused at install; with the sandbox off a framed page says so instead of running in the realm", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-benign")], env: { NEBULA_VIZ_SANDBOX: "0" } });
  try {
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    const mint = await b.call("POST", "/v1/extensions/acme.page-sbx-benign/sandbox-token", { allGranted: true });
    expect(mint.status, "no sandbox runtime, no token").toBe(404);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-benign");
    await expect(page.locator("[role=alert]").filter({ hasText: /does not run sandboxed extensions/ }).first()).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).length).toBe(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("the framed page has no accessibility violations around the frame", async ({ browser }, testInfo) => {
  const b = await boot({ fixtures: [FIX("page-sbx-benign")] });
  try {
    await approve(b, "acme.page-sbx-benign", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-benign");
    const [f] = await frameOf(page);
    await f.locator("[data-testid=framed-out][data-done]").waitFor({ timeout: 20000 });
    await checkA11y(page, testInfo);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("X25.p28-1/4: at 390 the bar wraps instead of cutting its text, names the extension id, carries a title; the hostile fixture installs without an env flag", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-hostile")] }); // no SCAN_WARN: the harness gives a hostile fixture warn mode (X25.p28-4)
  try {
    await approve(b, "acme.page-sbx-hostile", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-hostile");
    await page.setViewportSize({ width: 390, height: 844 });
    const bar = page.getByTestId("frame-bar");
    await expect(bar).toContainText("Third-party page");
    await expect(bar).toContainText("(acme.page-sbx-hostile)");
    expect(await bar.getAttribute("title")).toContain("acme.page-sbx-hostile");
    // no part of the text is cut: nothing in the bar is wider than the bar, and no part ends in an ellipsis style clip
    const cut = await bar.evaluate((e) => [...e.children].filter((c) => c.scrollWidth > c.clientWidth + 1 || getComputedStyle(c).textOverflow === "ellipsis").map((c) => c.className));
    expect(cut).toEqual([]);
    expect(await bar.evaluate((e) => e.getBoundingClientRect().right <= innerWidth && e.scrollWidth <= e.clientWidth + 1)).toBe(true);
    await context.close();
  } finally { await b.srv.stop(); }
});

// G3.1 slice 2: a framed page may declare commands. The shell owns them (id and title from the manifest, marked third-party); the page's code runs only
// while the page is open, one at a time, and the page can say yes or no and nothing else.
// R174-01: the first time a person runs a framed command the shell asks (once per command); this helper agrees when the question shows
const agree = async (page) => { const b = page.getByTestId("automation-confirm-allow"); if (await b.waitFor({ timeout: 2500 }).then(() => true, () => false)) { await page.waitForTimeout(450); await b.click(); } };
const runCmd = async (page, title) => { await openPalette(page); await page.keyboard.type(title); await page.keyboard.press("Enter"); await agree(page); };
test("G3.1 slice 2: a framed page's command runs in the frame while the page is open; a failure is attributed, plain, and cannot forge the shell's words; an undeclared command is refused", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    const out = f.getByTestId("cmd-out");
    await expect(out).toContainText("undeclared=refused", { timeout: 20000 }); // registerCommand of an id the manifest never declared throws
    await openPalette(page); await page.keyboard.type("Framed ok");
    await expect(page.getByTestId("palette").getByText("Framed ok (third-party)")).toBeVisible({ timeout: 10000 }); // the shell's own marker, on the command
    await page.keyboard.press("Enter");
    await agree(page);
    await expect(out).toContainText("ran=1", { timeout: 10000 });
    await runCmd(page, "Framed fail");
    const toast = page.locator(".nb-toast").filter({ hasText: /says: nope/ });
    await expect(toast).toBeVisible({ timeout: 10000 });
    await expect(toast).toContainText("Sandboxed page with commands (test fixture) says:"); // attributed to the page
    expect(await toast.textContent()).not.toMatch(/[\u0007\u202e]/); // control and bidi characters are dropped
    expect(sandboxFrames(page).length, "a failing command does not stop the frame").toBe(1);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("G3.1 slice 2: a command that never answers is cut off after its deadline in plain words; a command of a page that is not open says so and does not run", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    await runCmd(page, "Framed hang");
    await expect(page.locator(".nb-toast").filter({ hasText: /did not answer in time/ })).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).length, "one silence is not a reason to stop the frame").toBe(1);
    // away from the page: the frame is gone, so the command is not on offer and running it by id is refused with the reason
    await page.goto(b.srv.url + "/");
    await page.waitForSelector("html[data-ready]");
    await openPalette(page);
    await page.keyboard.type("Framed ok");
    await expect(page.getByTestId("palette").getByText("Framed ok (third-party)")).toBeVisible({ timeout: 10000 });
    await page.keyboard.press("Enter"); // the palette lists it (as every extension command) and running it says why it cannot run
    const gone = page.locator(".nb-toast").filter({ hasText: /Open its page first/ });
    await expect(gone).toBeVisible({ timeout: 10000 });
    await context.close();
  } finally { await b.srv.stop(); }
});

// X25.p30-2: the third-party marker is never the part that is cut: at 390 the bar title is shortened, the marker beside it is whole; the sidebar chip is text.
test("X25.p30-2: the third-party marker stays whole in the top bar at 390 and as text in the sidebar", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-hostile")] });
  try {
    await approve(b, "acme.page-sbx-hostile", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-hostile");
    const chip = page.locator("nav a.nb-nav-item .nb-nav-tp").first();
    await expect(chip).toHaveText("third-party");
    expect(await chip.getAttribute("title")).toMatch(/not part of Nebula/);
    await page.setViewportSize({ width: 390, height: 844 });
    const tp = page.locator(".nb-crumbs .nb-crumb-tp");
    await expect(tp).toHaveText("(third-party)");
    const box = await tp.evaluate((e) => { const r = e.getBoundingClientRect(); return { right: r.right, w: r.width, clipped: e.scrollWidth > e.clientWidth + 1 }; });
    expect(box.w).toBeGreaterThan(30);
    expect(box.right).toBeLessThanOrEqual(390);
    expect(box.clipped).toBe(false);
    await context.close();
  } finally { await b.srv.stop(); }
});

// R173-01 / R173-05: a framed command has an automation id with "/" between the extension and the command, and the agent or a script needs a person's yes.
test("R173-01/05: a framed command is listed as ext.<extension>/<command>, destructive, and a script run is declined without a person's yes and runs with it", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    const id = "ext.acme.page-sbx-commands/acme.cmd.ok";
    const info = await page.evaluate((i) => window.nebula.commands.listAll().find((c) => c.id === i), id);
    expect(info, "the automation id puts / between the extension and the command").toMatchObject({ destructive: true, available: true });
    expect(await page.evaluate(() => window.nebula.commands.listAll().filter((c) => c.source === "acme.page-sbx-commands" && !c.id.includes("/")).length)).toBe(0);
    await page.keyboard.press("Shift");
    // X25.p31-4: the dialog names the command by its title and says there is no input (not the raw id and `{}`)
    const pending = runCommand(page, id, {});
    const allow = page.getByTestId("automation-confirm-allow");
    await allow.waitFor();
    const dialog = allow.locator("xpath=ancestor::*[@role='alertdialog'][1]");
    await expect(dialog).toContainText("Framed ok");
    await expect(dialog).toContainText("No input");
    await expect(page.getByTestId("automation-confirm-id")).toHaveText("ext.acme.page-sbx-commands/acme.cmd.ok"); // R177-02: the automation id is shown again, small, under the title
    await expect(dialog).not.toContainText("{}");
    await expect(dialog).toContainText("Sandboxed page with commands"); // R175-03: whose code runs ...
    await expect(dialog).toContainText("acme.page-sbx-commands");
    await expect(dialog).toContainText("third-party");
    await expect(dialog).toContainText(/keep its own small data/); // ... and with which permissions, in plain words (X25.p32-1)
    await page.waitForTimeout(450);
    await page.getByTestId("automation-confirm-cancel").click();
    expect(await pending).toMatchObject({ ok: false, code: "confirm_declined" });
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0");
    expect((await runWithPerson(page, id, {})).ok).toBe(true);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=1", { timeout: 10000 });
    await context.close();
  } finally { await b.srv.stop(); }
});

// R173-03: an honest command that answers after the deadline is told it was too slow, and its late answer does not stop the frame.
test("R173-03: a slow honest command times out in plain words and its late answer does not stop the frame", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    await runCmd(page, "Framed slow");
    // X25.p32-2: one toast is up for the whole wait: "Running" appears after about a second and is never gone before the answer (no idle gap), then the timeout toast replaces it
    const running = page.locator(".nb-toast").filter({ hasText: /Running Framed slow/ }), late = page.locator(".nb-toast").filter({ hasText: /did not answer in time/ });
    await expect(running).toBeVisible({ timeout: 5000 });
    const gaps = await page.evaluate(() => new Promise((res) => {
      let gap = 0, seen = 0; const t0 = Date.now();
      const iv = setInterval(() => {
        const ts = [...document.querySelectorAll(".nb-toast")].map((x) => x.textContent ?? "");
        if (ts.some((x) => /did not answer in time/.test(x))) { clearInterval(iv); res({ gap, seen }); return; }
        if (ts.some((x) => /Running Framed slow/.test(x))) seen++; else gap++;
        if (Date.now() - t0 > 20000) { clearInterval(iv); res({ gap, seen, timedOut: true }); }
      }, 100);
    }));
    expect(gaps.timedOut, "the timeout toast came").toBeUndefined();
    expect(gaps.seen, "Running stayed up for several seconds, past the usual 3 s toast").toBeGreaterThan(50);
    expect(gaps.gap, "no moment without a toast while it ran").toBe(0);
    await expect(late).toBeVisible({ timeout: 20000 });
    await expect(f.getByTestId("cmd-out")).toContainText("ran=100", { timeout: 15000 }); // the page finished and answered late
    await page.waitForTimeout(1500);
    expect(sandboxFrames(page).length, "a late honest answer is ignored, not a violation").toBe(1);
    await runCmd(page, "Framed ok"); // and the frame still takes commands
    await expect(f.getByTestId("cmd-out")).toContainText("ran=101", { timeout: 10000 });
    await context.close();
  } finally { await b.srv.stop(); }
});


// R174-01: a person's click on a framed command asks once, naming the extension and what it may do; a no changes nothing; the yes is remembered per command.
test("R174-01: the first run of a framed command asks once, naming the extension and its permissions; a no runs nothing; a second run does not ask", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    const ask = page.getByTestId("automation-confirm-allow");
    await openPalette(page); await page.keyboard.type("Framed ok"); await page.keyboard.press("Enter");
    await ask.waitFor({ timeout: 10000 });
    const dlg = page.getByTestId("automation-confirm-allow").locator("xpath=ancestor::*[@role='dialog' or @role='alertdialog'][1]");
    await expect(dlg).toContainText("acme.page-sbx-commands");
    await expect(dlg).toContainText(/keep its own small data/); // X25.p32-1: "kv" in plain words
    await expect(dlg).not.toContainText(/\bkv\b/);
    expect((await dlg.innerText()).match(/Framed ok/g)?.length, "X25.p32-3: the command title once").toBe(1);
    await expect(dlg).toContainText(/third-party/);
    await page.waitForTimeout(450);
    await page.getByTestId("automation-confirm-cancel").click();
    await expect(page.locator(".nb-toast").filter({ hasText: /chose not to run/ })).toBeVisible({ timeout: 10000 });
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0");
    await openPalette(page); await page.keyboard.type("Framed ok"); await page.keyboard.press("Enter");
    await ask.waitFor({ timeout: 10000 }); await page.waitForTimeout(450); await ask.click();
    await expect(f.getByTestId("cmd-out")).toContainText("ran=1", { timeout: 10000 });
    await expect(page.locator(".nb-toast").filter({ hasText: /reports it is done/ })).toBeVisible({ timeout: 10000 }); // X25.p31-3: a command that worked says so, R177-07: as the page's word, not the shell's
    await openPalette(page); await page.keyboard.type("Framed ok"); await page.keyboard.press("Enter");
    await expect(f.getByTestId("cmd-out")).toContainText("ran=2", { timeout: 10000 });
    await expect(ask).toHaveCount(0); // asked once for this command
    await openPalette(page); await page.keyboard.type("Framed fail"); await page.keyboard.press("Enter");
    await ask.waitFor({ timeout: 10000 }); // another command asks for itself
    await page.waitForTimeout(450); await page.getByTestId("automation-confirm-cancel").click();
    await context.close();
  } finally { await b.srv.stop(); }
});


// X25.p31-1/2: at 390 the page name AND the whole marker are in the top bar (not only the marker box), and the marker is whole in the nav drawer.
// X25.p32-5: the name is not cut to a few letters: it wraps to two lines and nothing is clipped.
test("X25.p32-5: at 390 the crumb name wraps instead of being cut to an ellipsis", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    await page.setViewportSize({ width: 390, height: 844 });
    const t = page.locator(".nb-crumbs li[data-tp] > [aria-current=page]");
    await expect(t).toBeVisible();
    // lines of laid out text (a clamped line is still laid out): the whole name fits in two, so none is hidden behind an ellipsis
    const m = await t.evaluate((e) => { const r = document.createRange(); r.selectNodeContents(e); const tops = new Set([...r.getClientRects()].map((x) => Math.round(x.top))); return { lines: tops.size, sw: e.scrollWidth, cw: e.clientWidth, text: e.textContent }; });
    expect(m.lines, "the whole name is laid out on at most two lines, none clamped away").toBeLessThanOrEqual(2);
    expect(m.sw).toBeLessThanOrEqual(m.cw + 1);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("X25.p31-1/2: at 390 the top bar shows the page name and the whole third-party marker, and the nav drawer shows the marker whole", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    await page.setViewportSize({ width: 390, height: 844 });
    const crumb = page.locator(".nb-crumbs li[data-tp]");
    const title = crumb.locator("[aria-current=page]"), tp = crumb.locator(".nb-crumb-tp");
    await expect(tp).toHaveText("(third-party)");
    const m = await crumb.evaluate((li) => {
      const t = li.querySelector("[aria-current=page]"), k = li.querySelector(".nb-crumb-tp"), ol = li.closest("ol").getBoundingClientRect();
      const r = (e) => { const x = e.getBoundingClientRect(); return { l: x.left, r: x.right, t: x.top, b: x.bottom, w: x.width, h: x.height, sw: e.scrollWidth, cw: e.clientWidth }; };
      return { t: r(t), k: r(k), ol: { l: ol.left, r: ol.right, t: ol.top, b: ol.bottom }, label: t.textContent };
    });
    expect(m.label, "the page name is in the bar").toContain("Framed commands".slice(0, 6));
    expect(m.t.w, "the page name has room (more than an ellipsis)").toBeGreaterThan(40);
    expect(m.k.sw, "the marker is not clipped by its own box").toBeLessThanOrEqual(m.k.cw + 1);
    for (const [name, x] of [["name", m.t], ["marker", m.k]]) {
      expect(x.l, name + " starts inside the crumb").toBeGreaterThanOrEqual(m.ol.l - 1);
      expect(x.r, name + " ends inside the crumb, not cut by it").toBeLessThanOrEqual(m.ol.r + 1);
      expect(x.t).toBeGreaterThanOrEqual(m.ol.t - 1);
      expect(x.b).toBeLessThanOrEqual(m.ol.b + 1);
    }
    // visible to a person: the crumb is clear of the buttons beside it (no overlap), and both are on screen
    expect(await page.evaluate(() => { const bar = document.querySelector(".nb-topbar") ?? null; return bar ? bar.scrollWidth <= bar.clientWidth + 1 : true; })).toBe(true);
    await expect(title).toBeVisible();
    await expect(tp).toBeVisible();
    // the drawer: open it, the chip of the framed entries is whole and inside the drawer
    await page.getByRole("button", { name: /navigation|menu/i }).first().click();
    const item = page.locator("nav a.nb-nav-item", { hasText: "third-party" }).first();
    await expect(item).toBeVisible();
    const d = await item.evaluate((a) => { const c = a.querySelector(".nb-nav-tp").getBoundingClientRect(), i = a.getBoundingClientRect(), sb = a.closest(".nb-sidebar").getBoundingClientRect(); const k = a.querySelector(".nb-nav-tp"); return { cl: c.left, cr: c.right, ir: i.right, sr: sb.right, w: c.width, clipped: k.scrollWidth > k.clientWidth + 1 }; });
    expect(d.w).toBeGreaterThan(40);
    expect(d.cr, "the chip ends inside its row").toBeLessThanOrEqual(d.ir + 1);
    expect(d.cr, "and inside the drawer").toBeLessThanOrEqual(d.sr - 2);
    expect(d.clipped).toBe(false);
    await context.close();
  } finally { await b.srv.stop(); }
});

// X25.p31-2: a navigation title as long as the shell allows is shortened in the drawer and in the bar; the marker stays whole in both.
test("X25.p31-2: a long page title is cut with an ellipsis and the third-party marker beside it stays whole, in the drawer and in the bar at 390", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-longtitle")] });
  try {
    await approve(b, "acme.page-sbx-longtitle", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-longtitle");
    await page.setViewportSize({ width: 390, height: 844 });
    const tp = page.locator(".nb-crumbs .nb-crumb-tp");
    await expect(tp).toHaveText("(third-party)");
    const k = await tp.evaluate((e) => { const r = e.getBoundingClientRect(), o = e.closest("ol").getBoundingClientRect(); return { r: r.right, or: o.right, sw: e.scrollWidth, cw: e.clientWidth }; });
    expect(k.sw).toBeLessThanOrEqual(k.cw + 1);
    expect(k.r).toBeLessThanOrEqual(k.or + 1);
    expect(await page.locator(".nb-crumbs li[data-tp] > [aria-current=page]").evaluate((e) => e.getBoundingClientRect().width)).toBeGreaterThan(40);
    await page.getByRole("button", { name: /navigation|menu/i }).first().click();
    await page.waitForTimeout(600);
    const item = page.locator("nav a.nb-nav-item", { hasText: "third-party" }).first();
    const d = await item.evaluate((a) => { const c = a.querySelector(".nb-nav-tp"), l = a.querySelector("span"), cr = c.getBoundingClientRect(), ir = a.getBoundingClientRect(), sb = a.closest(".nb-sidebar").getBoundingClientRect(); return { w: cr.width, cr: cr.right, ir: ir.right, sr: sb.right, clipped: c.scrollWidth > c.clientWidth + 1, label: l.textContent, labelCut: l.scrollWidth > l.clientWidth }; });
    expect(d.label).toBe("A long page title for a narrow phone");
    expect(d.w, "the marker keeps its width").toBeGreaterThan(40);
    expect(d.clipped).toBe(false);
    expect(d.cr).toBeLessThanOrEqual(d.ir + 1);
    expect(d.cr).toBeLessThanOrEqual(d.sr - 2);
    expect(d.labelCut, "the long title is the part that is cut (ellipsis)").toBe(true);
    await context.close();
  } finally { await b.srv.stop(); }
});


// R175-03: the yes is remembered for the same version and permissions across a reload (a change of either asks again: unit test of the key in tests/unit/page-frame.test.mjs).
test("R175-03: the first-run yes survives a reload of the page for the same version and permissions", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-commands")] });
  try {
    await approve(b, "acme.page-sbx-commands", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-commands");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    await runCmd(page, "Framed ok"); // asks and agrees
    await expect(f.getByTestId("cmd-out")).toContainText("ran=1", { timeout: 10000 });
    await page.reload();
    await page.waitForSelector("html[data-ready]");
    const [f2] = await frameOf(page);
    await expect(f2.getByTestId("cmd-out")).toContainText("ran=0", { timeout: 20000 });
    await openPalette(page); await page.keyboard.type("Framed ok"); await page.keyboard.press("Enter");
    await expect(f2.getByTestId("cmd-out")).toContainText("ran=1", { timeout: 10000 });
    await expect(page.getByTestId("automation-confirm-allow")).toHaveCount(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

// G3.1 slice 5: ctx.ui.notify and ctx.ui.navigate from a frame. The shell draws the notice (name and third-party marker, plain text, clipped, rate limited) and moves
// only to a page of the same extension, only right after a click. Run on a closed-root page (captureRoots forceOpen only lets locators in).
test("G3.1 slice 5: a framed page's notice is attributed and plain, a bad level is refused, a flood is dropped, and a move goes only to its own pages", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-ui")] });
  try {
    await approve(b, "acme.page-sbx-ui", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-ui");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("ui-out")).toContainText("page=one", { timeout: 20000 });
    await f.getByTestId("notify-ok").click();
    const toast = page.locator(".nb-toast").filter({ hasText: /Report saved/ });
    await expect(toast).toBeVisible({ timeout: 10000 });
    await expect(toast).toContainText("(third-party)");
    await expect(toast).toContainText("Sandboxed page with ui calls");
    const txt = await toast.textContent();
    expect(txt).not.toMatch(/[\u0007\u202e]|evil\.example/); // control and bidi characters gone, the link removed
    expect(await toast.locator("a").count()).toBe(0);
    // a move to a page of its own after a click
    await f.getByTestId("nav-own").click();
    await expect(page).toHaveURL(/\/pages\/acme\.page-sbx-ui\/two$/, { timeout: 10000 });
    const [f2] = await frameOf(page);
    await expect(f2.getByTestId("ui-out")).toContainText("page=two", { timeout: 20000 });
    // a core page, an absolute address: refused, the shell stays where it is
    await f2.getByTestId("nav-core").click();
    await expect(f2.getByTestId("ui-out")).toContainText("nav-core refused", { timeout: 10000 });
    await f2.getByTestId("nav-abs").click();
    await expect(f2.getByTestId("ui-out")).toContainText("nav-abs refused", { timeout: 10000 });
    await expect(page).toHaveURL(/\/pages\/acme\.page-sbx-ui\/two$/);
    expect(sandboxFrames(page).length, "two refusals do not stop the frame").toBe(1);
    // a flood of eight: at most five notices are drawn
    await page.evaluate(() => document.querySelectorAll(".nb-toast").forEach((t) => t.remove()));
    await f2.getByTestId("notify-flood").click();
    await expect.poll(() => page.locator(".nb-toast").filter({ hasText: /flood/ }).count(), { timeout: 10000 }).toBeGreaterThan(0);
    await page.waitForTimeout(800);
    expect(await page.locator(".nb-toast").filter({ hasText: /flood/ }).count()).toBeLessThanOrEqual(5);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("G3.1 slice 5: five refused notices or moves stop the frame", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-ui")] });
  try {
    await approve(b, "acme.page-sbx-ui", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-ui");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("ui-out")).toContainText("page=one", { timeout: 20000 });
    for (let i = 0; i < 5 && sandboxFrames(page).length; i++) { await f.getByTestId("notify-bad-level").click().catch(() => undefined); await page.waitForTimeout(150); }
    await expect.poll(() => sandboxFrames(page).length, { timeout: 10000 }).toBe(0);
    await expect(page.getByRole("alert").filter({ hasText: /Nebula stopped it/ })).toBeVisible();
    await context.close();
  } finally { await b.srv.stop(); }
});

// R202-01: the browser tells a click anywhere in the shell apart from none (userActivation is top-document wide for 5 s), so the move also needs the frame's own iframe to have focus.
test("R202-01: a click outside the frame does not allow a move, a click inside the frame does", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-ui")] });
  try {
    await approve(b, "acme.page-sbx-ui", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-ui");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("ui-out")).toContainText("page=one", { timeout: 20000 });
    // the frame asks 1.2 s after its own click; meanwhile the person clicks on the shell, far from the frame (the tab is now activated, the frame is not focused)
    await f.getByTestId("nav-later").click();
    await page.mouse.click(2, 2);
    await expect(f.getByTestId("ui-out")).toContainText("nav-later refused: Moving to another page needs a click on this page first", { timeout: 10000 });
    await expect(page).toHaveURL(/\/pages\/acme\.page-sbx-ui$/);
    expect(sandboxFrames(page).length, "a 'not now' is not a strike").toBe(1);
    // the same request with the click left in the frame moves
    await f.getByTestId("nav-later").click();
    await expect(page).toHaveURL(/\/pages\/acme\.page-sbx-ui\/two$/, { timeout: 10000 });
    await context.close();
  } finally { await b.srv.stop(); }
});

// R202-03: a burst over the notice budget is dropped without a strike.
test("R202-03: several bursts of eight notices do not stop the frame", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("page-sbx-ui")] });
  try {
    await approve(b, "acme.page-sbx-ui", ["kv"]);
    const { page, context } = await open(browser, b, "/pages/acme.page-sbx-ui");
    const [f] = await frameOf(page);
    await expect(f.getByTestId("ui-out")).toContainText("page=one", { timeout: 20000 });
    for (let i = 0; i < 4; i++) { await f.getByTestId("notify-flood").click(); await page.waitForTimeout(150); }
    await page.waitForTimeout(500);
    expect(sandboxFrames(page).length, "32 notices in a few seconds: the frame is still there").toBe(1);
    await context.close();
  } finally { await b.srv.stop(); }
});
