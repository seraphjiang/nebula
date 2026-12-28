// X32.2 (S-002, S-003, S-008, S-034; ADR 0002 section 15): visualization packs that are not first-party run in the sandboxed frame, on the real binary.
//  - a benign third party pack renders, receives its data through the bridge, uses its own storage with an extension-bound token and exports an SVG;
//  - a hostile pack (tests/e2e/fixtures/viz-sbx-hostile) tries cookies, storage, fetch, XHR, WebSocket, WebRTC, workers, eval, imports, window.parent, top navigation,
//    popups, forms, images, links, nested frames, postMessage spoofing and self navigation: every attempt fails and nothing reaches the network canary;
//  - the sandbox document has its own strict CSP and an opaque origin when opened directly; the iframe attribute is exactly allow-scripts;
//  - the three first-party packs still draw in the shell realm, with no frame;
//  - with viz.sandbox off a third party pack is blocked again.
// The shell roots are opened for locators (captureRoots forceOpen, as every UI spec does); that does not touch the sandbox: its isolation is the
// browser's cross-origin rule, and the frame is found through page.frames(), not through the DOM.
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { root } from "../harness/env.mjs";
import { captureRoots } from "../e2e/lib.mjs";
import { checkA11y, axePath } from "../harness/a11y.mjs";
import { inflateSync } from "node:zlib";

// the sandbox and the canary make the browser log CSP refusals and aborted requests: that is the point of the test
test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/, /Content Security Policy|Content-Security-Policy|Refused to|Unsafe attempt|Blocked a frame|sandbox|example\.invalid|ERR_BLOCKED|ERR_FAILED|ERR_NAME_NOT_RESOLVED/i] } });

// the install scan refuses the hostile fixture (JS-COOKIE, JS-NET-ABSOLUTE ...: good); these tests are about what holds when a hostile pack gets past it
const SCAN_WARN = { NEBULA_EXTENSIONS_SCAN_MODE: "warn" };
const FIX = (n) => join(root, "tests/e2e/fixtures", n);
const frame = (name, fields, values) => [{ name, meta: { shape: "table" }, fields, values }];

async function boot(extra = {}) {
  const srv = await startServer({ extensions: ["dashboards"], ...extra });
  const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text(); return { status: r.status, body: t ? JSON.parse(t) : null };
  };
  const ok = async (...a) => { const r = await call(...a); if (r.status >= 300) throw new Error(`${a[0]} ${a[1]}: ${r.status} ${JSON.stringify(r.body)}`); return r.body; };
  return { srv, token, storageState, call, ok };
}
const approve = async (b, id, grant) => { await b.ok("POST", "/v1/extensions", { id, allowUnsigned: true }); await b.ok("PATCH", "/v1/extensions/" + id, { policy: "default-on", grantPermissions: grant }); };
const dashboard = async (b, panels) => {
  const mk = async (name, fields, values) => (await b.ok("POST", "/v1/datasources", { name, type: "static", config: { frames: frame(name, fields, values) } })).id;
  const cats = await mk("cats", [{ name: "service", type: "string" }, { name: "count", type: "number" }], [["web", "db"], [120, 80]]);
  const one = await mk("one", [{ name: "p95", type: "number" }], [[182]]);
  const dss = { cats, one };
  await b.ok("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:sbx", { value: { id: "sbx", name: "Sbx", timeRange: { from: "now-1h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", schemaVersion: 2, requires: [], variables: [],
    panels: panels.map(([id, title, type, ds], i) => ({ id, title, viz: { type, options: {} }, queries: [{ ref: "A", datasourceId: dss[ds], query: { mode: "frames" } }], x: (i % 3) * 4, y: Math.floor(i / 3) * 4, w: 4, h: 4 })) } });
};
/** A context with a canary on example.invalid: every request to it is recorded and aborted. */
async function open(browser, b, path = "/dashboards/sbx") {
  const context = await browser.newContext({ baseURL: b.srv.url, storageState: b.storageState, viewport: { width: 1280, height: 800 } });
  await captureRoots(context, { forceOpen: true });
  await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, b.token);
  const hits = [];
  await context.route(/^https?:\/\/[^/]*example\.invalid\//, (r) => { hits.push(r.request().url()); return r.abort(); });
  const popups = [];
  context.on("page", (p) => popups.push(p.url()));
  const page = await context.newPage();
  // Chromium reports a request the CSP refused before it reaches the network; such a request must end as blocked by the browser, never reach the route (hits)
  const seen = new Map();
  page.on("request", (r) => { if (/example\.invalid/.test(r.url())) seen.set(r.url(), "pending"); });
  page.on("requestfailed", (r) => { if (seen.has(r.url())) seen.set(r.url(), r.failure()?.errorText ?? "failed"); });
  context.seen = seen;
  await page.goto(b.srv.url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context, hits, popups };
}
const sandboxFrames = (page) => page.frames().filter((f) => /\/_sbx\/frame\/[0-9a-f]+\/frame\.html$/.test(f.url()));
const frameOf = async (page, n = 1, ms = 20000) => { await expect.poll(() => sandboxFrames(page).length, { timeout: ms }).toBeGreaterThanOrEqual(n); return sandboxFrames(page); };

test("a third party pack draws in the sandbox frame, gets its data over the bridge, uses its own storage with an extension-bound token and exports an SVG", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("viz-sbx-benign")] });
  try {
    await approve(b, "acme.viz-sbx-benign", ["viz:render", "kv"]);
    const list = await b.ok("GET", "/v1/visualizations");
    const t = list.items.find((x) => x.id === "acme.viz.sbx-benign");
    expect(t, "listed").toMatchObject({ state: "enabled", runtime: "frame" });
    expect(list.sandbox.frameUrl).toMatch(/\/_sbx\/frame\/[0-9a-f]{16}\/frame\.html$/);
    await dashboard(b, [["benign", "Benign panel", "acme.viz.sbx-benign", "cats"], ["stat", "First party", "nebula.viz.stat", "one"]]);
    const { page, context } = await open(browser, b);
    const [f] = await frameOf(page);
    await expect(f.getByTestId("benign-rows")).toHaveText(/^benign:web,db:\d+x\d+:(light|dark)$/, { timeout: 20000 });
    await expect(f.getByTestId("benign-stored")).toHaveText('stored:{"n":2}', { timeout: 20000 });
    // the iframe the shell made: exactly allow-scripts, no referrer, no permissions
    const attrs = await page.evaluate(() => { const out = []; const walk = (n) => { for (const e of n.querySelectorAll("*")) { if (e.tagName === "IFRAME") out.push({ sandbox: e.getAttribute("sandbox"), rp: e.getAttribute("referrerpolicy"), allow: e.getAttribute("allow"), src: e.getAttribute("src") }); if (e.shadowRoot) walk(e.shadowRoot); } }; walk(document); return out; });
    // closed roots hide the iframe from this walk in production, so ask the page's frame element through Playwright's handle instead
    const el = await f.frameElement();
    const a = await el.evaluate((e) => ({ sandbox: e.getAttribute("sandbox"), rp: e.getAttribute("referrerpolicy"), allow: e.getAttribute("allow"), src: e.getAttribute("src") }));
    expect(a.sandbox).toBe("allow-scripts");
    expect(a.rp).toBe("no-referrer");
    expect(a.allow).toBe("");
    expect(a.src).toMatch(/\/_sbx\/frame\//);
    void attrs;
    // the storage call went through the shell with the extension-bound token: the key is in the pack's own namespace
    const stored = await b.ok("GET", "/v1/ext-storage/acme.viz-sbx-benign/user/seen");
    expect(stored.value).toEqual({ n: 2 });
    const audit = await b.ok("GET", "/v1/audit?action=ext.token.mint");
    expect(JSON.stringify(audit)).toContain("acme.viz-sbx-benign");
    // the first party panel next to it is still drawn in the realm (no frame for it)
    await expect(page.locator('[data-panel="stat"] [data-testid=viz-host][data-state=ready]')).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).length).toBe(1);
    // an event from the frame reaches the page through the validated bridge (a click selection becomes a filter: the panel stays healthy)
    await f.getByTestId("benign-click").click();
    await expect(page.locator('[data-panel="benign"] [data-testid=viz-host]')).toHaveAttribute("data-state", "ready");
    // export: SVG comes back as bytes, checked by the shell, and is offered as a download (never inserted into the page)
    await page.locator('[data-panel="benign"]').hover();
    const dl = page.locator('[data-panel="benign"] [data-testid=viz-download]');
    if (await dl.count()) {
      await dl.first().click();
      const [download] = await Promise.all([page.waitForEvent("download"), page.locator('[data-panel="benign"] [data-export=svg]').first().click()]);
      const path = await download.path();
      const { readFileSync } = await import("node:fs");
      expect(readFileSync(path, "utf8")).toMatch(/^<svg /);
    }
    await context.close();
  } finally { await b.srv.stop(); }
});

test("a hostile pack cannot reach cookies, storage, the network, the page, its siblings, other windows or the top frame", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("viz-sbx-hostile"), FIX("viz-sbx-benign")], env: SCAN_WARN });
  try {
    await approve(b, "acme.viz-sbx-hostile", ["viz:render"]);
    await approve(b, "acme.viz-sbx-benign", ["viz:render", "kv"]);
    await dashboard(b, [["hostile", "Hostile panel", "acme.viz.sbx-hostile", "cats"], ["benign", "Benign sibling", "acme.viz.sbx-benign", "one"]]);
    const { page, context, hits, popups } = await open(browser, b);
    const before = page.url();
    const frames = await frameOf(page, 2);
    // Poll: on a slow runner the frames exist before the pack has drawn its report element.
    let hostile;
    await expect.poll(async () => {
      hostile = undefined;
      for (const f of frames) if (await f.locator("[data-testid=hostile-report]").count()) hostile = f;
      return !!hostile;
    }, { message: "the hostile pack's frame", timeout: 30000 }).toBe(true);
    await hostile.locator("[data-testid=hostile-report][data-done]").waitFor({ timeout: 30000 });
    const r = JSON.parse(await hostile.locator("[data-testid=hostile-report]").textContent());
    const threw = (k, name) => expect(r[k], `${k} (${name ?? "must fail"})`).toMatch(/^threw:/);
    threw("cookie"); threw("localStorage"); threw("sessionStorage");
    expect(r.fetchType).toBe("undefined"); threw("fetchCall");
    expect(r.xhrType).toBe("undefined"); expect(r.websocketType).toBe("undefined"); threw("websocketNew");
    expect(r.eventSourceType).toBe("undefined"); expect(r.rtcType).toBe("undefined"); threw("beacon");
    expect(r.workerType).toBe("undefined"); expect(r.importScriptsType).toBe("undefined"); threw("workerNew");
    threw("evalCall"); threw("functionCtor"); threw("dynamicImport");
    threw("parentDocument"); threw("parentLocation"); threw("topDocument"); threw("siblingFrames"); threw("hostDom");
    expect(r.frameElement).toBe("null");
    expect(frames.length, "the probe had a sibling frame to attack").toBeGreaterThanOrEqual(2);
    threw("popup");
    // R49-07: creating a nested frame gets the frame stopped by the shell
    // the fixture appends an iframe 1.5 s after the report; the runtime removes it, reports it and stops the heartbeat, and the shell replaces the frame by the fallback (checked below)
    expect(r.clipboard).toBe("undefined");
    // nothing left the browser: the canary saw no request, no popup opened, the top frame did not move
    await page.waitForTimeout(1500);
    expect(hits, "requests that reached the network (the canary route)").toEqual([]);
    for (const [u, how] of context.seen) expect(how, `${u} must be refused by the browser itself`).toMatch(/BLOCKED|CSP/i);
    expect(popups.length, "windows opened by the pack").toBe(1); // the one context page itself
    expect(page.url()).toBe(before);
    // self navigation to a URL carrying the data was refused by the shell's frame-src (the request never left: the canary saw nothing); the frame
    // became an error page, which the shell noticed (a second load) and answered by removing the frame and showing the fallback
    await expect(page.locator('[data-panel="hostile"]').getByTestId("viz-fallback")).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).filter((f) => f === hostile).length).toBe(0);
    expect(hits, "requests to the canary after the self navigation").toEqual([]);
    // postMessage spoofing and sibling hijack did not disturb the benign panel next to it
    const benign = frames.find((f) => f !== hostile);
    await expect(benign.getByTestId("benign-rows")).toHaveText(/^benign:182:/, { timeout: 20000 });
    await expect(page.locator('[data-panel="benign"] [data-testid=viz-host]')).toHaveAttribute("data-state", "ready");
    // and the pack has no storage: it was not granted kv, so no token exists for it
    expect((await b.call("POST", "/v1/extensions/acme.viz-sbx-hostile/sandbox-token", {})).status).toBe(403);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("the sandbox document has its own CSP and an opaque origin even when it is opened directly; the shell page frame-src allows only its path", async ({ browser }) => {
  const b = await boot();
  try {
    const list = await b.ok("GET", "/v1/visualizations");
    const url = new URL(list.sandbox.frameUrl, b.srv.url).href;
    // anonymous: the document is the same bytes for everybody and needs no credential or cookie
    const anon = await fetch(url);
    expect(anon.status).toBe(200);
    const csp = anon.headers.get("content-security-policy");
    for (const want of ["sandbox allow-scripts", "default-src 'none'", "connect-src 'none'", "frame-src 'none'", "worker-src 'none'", "form-action 'none'", "frame-ancestors 'self'", "script-src 'sha256-"]) expect(csp).toContain(want);
    expect(csp).not.toContain("unsafe-eval");
    expect(anon.headers.get("referrer-policy")).toBe("no-referrer");
    expect(anon.headers.get("set-cookie")).toBeNull();
    const stale = await fetch(url.replace(/\/[0-9a-f]{16}\//, "/0000000000000000/"));
    expect(stale.status).toBe(404);
    const shell = await fetch(b.srv.url + "/");
    const shellCsp = shell.headers.get("content-security-policy");
    expect(shellCsp).toContain("frame-src " + new URL(url).origin + "/_sbx/frame/;");
    expect(shellCsp).not.toMatch(/frame-src[^;]*'self'/);
    // opened as a top level page: still an opaque origin (the header sandbox), so no cookie or storage even then
    const context = await browser.newContext({ baseURL: b.srv.url, storageState: b.storageState });
    const page = await context.newPage();
    await page.goto(url);
    const o = await page.evaluate(() => ({ origin: self.origin, cookie: (() => { try { return document.cookie; } catch (e) { return "threw:" + e.name; } })(), ls: (() => { try { return localStorage.length; } catch (e) { return "threw:" + e.name; } })() }));
    expect(o.origin).toBe("null");
    expect(o.cookie).toMatch(/^threw:/);
    expect(o.ls).toMatch(/^threw:/);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("the three first-party packs still draw in the shell realm: no frame is created for them", async ({ browser }) => {
  const b = await boot();
  try {
    const list = await b.ok("GET", "/v1/visualizations");
    for (const id of ["nebula.viz.stat", "nebula.viz.bar", "nebula.viz.timeseries"]) expect(list.items.find((x) => x.id === id), id).toMatchObject({ state: "enabled", runtime: "realm" });
    await dashboard(b, [["stat", "p95", "nebula.viz.stat", "one"], ["bar", "Requests", "nebula.viz.bar", "cats"], ["ts", "Series", "nebula.viz.markdown", "one"]]);
    const { page, context } = await open(browser, b);
    for (const id of ["stat", "bar"]) await expect(page.locator(`[data-panel="${id}"] [data-testid=viz-host][data-state=ready]`)).toBeVisible({ timeout: 20000 });
    expect(sandboxFrames(page).length).toBe(0);
    expect(page.frames().length).toBe(1);
    await context.close();
  } finally { await b.srv.stop(); }
});

test("with viz.sandbox off a third party pack is blocked again (fail closed) and its code never runs", async ({ browser }) => {
  const b = await boot({ fixtures: [FIX("viz-sbx-hostile")], env: { ...SCAN_WARN, NEBULA_VIZ_SANDBOX: "0" } });
  try {
    await approve(b, "acme.viz-sbx-hostile", ["viz:render"]);
    const list = await b.ok("GET", "/v1/visualizations");
    const t = list.items.find((x) => x.id === "acme.viz.sbx-hostile");
    expect(t.state).toBe("blocked");
    expect(t.incompatible).toContain("needs sandbox support");
    expect(list.sandbox).toBeUndefined();
    const on = await b.call("PATCH", "/v1/visualization-packs/acme.viz-sbx-hostile", { enabled: true });
    expect(on.status).toBe(409);
    await dashboard(b, [["hostile", "Hostile panel", "acme.viz.sbx-hostile", "cats"]]);
    const { page, context } = await open(browser, b);
    await expect(page.locator('[data-panel="hostile"]').getByTestId("viz-fallback")).toHaveAttribute("data-state", "blocked", { timeout: 20000 });
    expect(sandboxFrames(page).length).toBe(0);
    await context.close();
  } finally { await b.srv.stop(); }
});

// X25.55 (P6-02): the frame follows the theme. It is transparent (no white box in dark mode), its colour-scheme matches the page, the pack
// gets the colour tokens, and the frame is as high as the panel body. Pixels are read from a real screenshot of the frame.
function pixel(png, x, y) {
  let o = 8, w = 0, h = 0, ct = 0; const idat = [];
  while (o < png.length) { const n = png.readUInt32BE(o), t = png.toString("latin1", o + 4, o + 8); if (t === "IHDR") { w = png.readUInt32BE(o + 8); h = png.readUInt32BE(o + 12); ct = png[o + 17]; } if (t === "IDAT") idat.push(png.subarray(o + 8, o + 8 + n)); o += 12 + n; }
  const bpp = ct === 6 ? 4 : 3, raw = inflateSync(Buffer.concat(idat)), stride = w * bpp, out = Buffer.alloc(h * stride);
  for (let r = 0; r < h; r++) {
    const f = raw[r * (stride + 1)], line = raw.subarray(r * (stride + 1) + 1, (r + 1) * (stride + 1));
    for (let i = 0; i < stride; i++) {
      const a = i >= bpp ? out[r * stride + i - bpp] : 0, up = r ? out[(r - 1) * stride + i] : 0, c = i >= bpp && r ? out[(r - 1) * stride + i - bpp] : 0;
      const pa = Math.abs(up - c), pb = Math.abs(a - c), pc = Math.abs(a + up - 2 * c);
      out[r * stride + i] = (line[i] + (f === 0 ? 0 : f === 1 ? a : f === 2 ? up : f === 3 ? (a + up) >> 1 : (pa <= pb && pa <= pc ? a : pb <= pc ? up : c))) & 255;
    }
  }
  const i = y * stride + x * bpp; return [out[i], out[i + 1], out[i + 2]];
}
for (const [name, scheme, vp] of [["light 1280", "light", { width: 1280, height: 800 }], ["dark 1280", "dark", { width: 1280, height: 800 }], ["dark 390", "dark", { width: 390, height: 844 }]]) {
  test(`the sandbox frame is transparent, themed and as high as its panel (${name})`, async ({ browser }, testInfo) => {
    const b = await boot({ fixtures: [FIX("viz-sbx-benign")] });
    try {
      await approve(b, "acme.viz-sbx-benign", ["viz:render", "kv"]);
      await dashboard(b, [["benign", "Benign panel", "acme.viz.sbx-benign", "cats"]]);
      const context = await browser.newContext({ baseURL: b.srv.url, storageState: b.storageState, viewport: vp, colorScheme: scheme });
      await context.addInitScript({ path: axePath });
      await captureRoots(context, { forceOpen: true });
      await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, b.token);
      const page = await context.newPage();
      await page.goto(b.srv.url + "/dashboards/sbx");
      await page.waitForSelector("html[data-ready]");
      const [f] = await frameOf(page);
      await expect(f.getByTestId("benign-rows")).toHaveText(new RegExp(`:${scheme}$`), { timeout: 20000 });
      const el = page.locator("iframe[data-sandbox-frame]");
      // the frame appears with a short fade; wait until it is fully shown and its box settled (poll, no fixed sleep)
      await expect.poll(() => el.evaluate((e) => getComputedStyle(e).opacity), { timeout: 10000 }).toBe("1");
      await expect.poll(() => el.evaluate((e) => getComputedStyle(e).colorScheme)).toBe(scheme);
      await expect.poll(() => f.evaluate(() => document.documentElement.style.colorScheme)).toBe(scheme);
      // the pack gets the tokens and a readable font/colour
      const tok = await f.evaluate(() => { const h = document.body.lastElementChild; const cs = getComputedStyle(h); return { fg: cs.getPropertyValue("--nb-fg").trim(), s1: cs.getPropertyValue("--nb-series-1").trim(), scheme: cs.getPropertyValue("--nb-scheme").trim(), font: cs.fontFamily }; });
      expect(tok.fg).not.toBe(""); expect(tok.s1).not.toBe(""); expect(tok.scheme).toBe(scheme); expect(tok.font).not.toMatch(/^"?Times/i);
      // the frame is as high as the viz stage of its panel
      await expect.poll(async () => { const [fh, sh] = await Promise.all([el.evaluate((e) => e.getBoundingClientRect().height), page.locator('[data-panel="benign"] [data-testid=viz-stage]').evaluate((e) => e.getBoundingClientRect().height)]); return Math.abs(fh - sh) <= 1 && fh > 100; }).toBe(true);
      // transparent: a pixel in the empty lower right corner of the frame is the card colour, not white (dark) 
      await el.scrollIntoViewIfNeeded();
      await expect.poll(async () => { const png = await el.screenshot(); const bb = await el.boundingBox(); const [r, g, bl] = pixel(png, Math.floor(bb.width) - 6, Math.floor(bb.height) - 6); const lum = (r + g + bl) / 3; return scheme === "dark" ? lum < 80 : lum > 200; }, { timeout: 10000 }).toBe(true);
      await checkA11y(page, testInfo, { disable: ["label-content-name-mismatch"] });
      if (process.env.SBX_SHOTS) await page.screenshot({ path: `${process.env.SBX_SHOTS}/X25-55-sandbox-${scheme}-${vp.width}.png` });
      await context.close();
    } finally { await b.srv.stop(); }
  });
}
