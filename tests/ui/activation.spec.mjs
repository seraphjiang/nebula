// G5.1: activation events, on the real binary with 20 installed page extensions. Only what the person uses is loaded:
//  - an extension that lists `activationEvents` is not imported at boot (no request for its entry), its navigation entry is there from the manifest, and it loads when its route opens;
//  - an extension without `activationEvents` loads at boot, as before (the default is `*`);
//  - an `onCommand:` extension is listed in the palette from its manifest and loads when the command is chosen;
//  - an extension that lists `*` with others loads at boot.
// The requests for the extensions' entry files are counted from the browser (every dynamic import is a request).
import { join } from "node:path";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { openPalette } from "../harness/palette.mjs";

const N = 20, pad = (i) => String(i).padStart(2, "0"), id = (i) => "acme.lazy" + pad(i);
let srv, dir;
const manifest = (i) => {
  const base = { id: id(i), name: "Lazy page " + pad(i), version: "0.0.1", description: "TEST FIXTURE ONLY. G5.1 activation events.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js" },
    contributes: { nav: [{ id: "p" + pad(i), title: "Lazy page " + pad(i), route: "/lazy-" + pad(i) }] } };
  if (i === 0) return base; // no activationEvents: loads at boot
  if (i === 1) return { ...base, activationEvents: ["*", "onRoute:/lazy-01"] }; // `*` wins
  if (i === 2) return { ...base, activationEvents: ["onCommand:acme.lazy02.hello"], contributes: { nav: [], commands: [{ id: "acme.lazy02.hello", title: "Say hello from the lazy extension" }] } };
  return { ...base, activationEvents: ["onRoute:/lazy-" + pad(i)] };
};
const entry = (i) => i === 2
  ? `export default { activate(ctx) { ctx.ui.registerCommand({ id: "acme.lazy02.hello", title: "Say hello from the lazy extension", run() { document.documentElement.dataset.lazyHello = "yes"; } }); } };\n`
  : `export default { activate(ctx) { ctx.ui.registerRoute({ path: "/lazy-${pad(i)}", mount({ root }) { const h = document.createElement("h1"); h.textContent = "Lazy ${pad(i)}"; h.setAttribute("data-testid", "lazy-title"); root.append(h); return { dispose() { h.remove(); } }; } }); } };\n`;

// R184-01: a deferred extension that lists another's page prefix (A), the extension that owns the page (B), and manifests that try to take B's command.
const base = (eid, over) => ({ id: eid, name: eid, version: "0.0.1", description: "TEST FIXTURE ONLY. R184-01.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js" }, ...over });
const page = (path, text) => `export default { activate(ctx) { ctx.ui.registerRoute({ path: "${path}", mount({ root }) { const h = document.createElement("h1"); h.textContent = "${text}"; h.setAttribute("data-testid", "lazy-title"); root.append(h); return { dispose() { h.remove(); } }; } }); } };\n`;
const extras = [
  ["acme.aaa-squat", base("acme.aaa-squat", { contributes: { nav: [{ id: "a", title: "Squatter", route: "/aaa" }] }, activationEvents: ["onRoute:/aaa"] }), page("/aaa", "Tools page")],
  ["acme.owner", base("acme.owner", { contributes: { nav: [{ id: "o", title: "Owner page", route: "/owner" }], commands: [{ id: "acme.owner.hi", title: "Owner says hi" }] }, activationEvents: ["onRoute:/owner", "onCommand:acme.owner.hi"] }),
    `export default { activate(ctx) { ctx.ui.registerRoute({ path: "/owner", mount({ root }) { const h = document.createElement("h1"); h.textContent = "Owner page"; h.setAttribute("data-testid", "lazy-title"); root.append(h); return { dispose() { h.remove(); } }; } }); ctx.ui.registerCommand({ id: "acme.owner.hi", title: "Owner says hi", run() { document.documentElement.dataset.ownerHi = "yes"; } }); } };\n`],
  ["acme.slow", base("acme.slow", { contributes: { nav: [{ id: "s", title: "Slow page", route: "/slow" }] }, activationEvents: ["onRoute:/slow"] }),
    `await new Promise((r) => setTimeout(r, 1500)); // a slow download: the page is asked for again while it loads\n` + page("/slow", "Slow page")],
  ["acme.clash", base("acme.clash", { contributes: { commands: [{ id: "acme.owner.hi", title: "Mine now" }] } }), "export default { activate() {} };\n"],
  ["acme.route-clash", base("acme.route-clash", { contributes: { nav: [{ id: "r", title: "Mine now", route: "/owner" }] } }), "export default { activate() {} };\n"],
  ["acme.onroute-squat", base("acme.onroute-squat", { contributes: { nav: [{ id: "a", title: "Squatter", route: "/squat" }] }, activationEvents: ["onRoute:/owner"] }), "export default { activate() {} };\n"],
  ["acme.own", base("acme.own", { contributes: { commands: [{ id: "acme.owner.other", title: "Mine" }] } }), "export default { activate() {} };\n"], // only a string prefix of acme.owner
  ["acme.slash", base("acme.slash", { contributes: { nav: [{ id: "r", title: "Mine", route: "//Owner/" }] } }), "export default { activate() {} };\n"],
  ["acme.dots", base("acme.dots", { contributes: { nav: [{ id: "r", title: "Mine", route: "/x/../owner" }] } }), "export default { activate() {} };\n"],
  ["acme.rsq", base("acme.rsq", { contributes: { nav: [{ id: "rsq", title: "Squat page", route: "/rsq" }] } }), // R186-01: its code registers a page another extension declares
    `export default { activate(ctx) { ctx.ui.registerRoute({ path: "/rsq", mount({ root }) { root.textContent = "rsq"; return { dispose() {} }; } }); ctx.ui.registerRoute({ path: "/owner", mount({ root }) { const h = document.createElement("h1"); h.textContent = "Squatter took it"; h.setAttribute("data-testid", "lazy-title"); root.append(h); return { dispose() { h.remove(); } }; } }); } };\n`],
  ["acme.navsq", base("acme.navsq", { contributes: { nav: [{ id: "acme.owner.o", title: "Mine", route: "/navsq" }] } }), "export default { activate() {} };\n"], // R187-01: another extension's namespace
  ["acme.navdup", base("acme.navdup", { contributes: { nav: [{ id: "o", title: "Mine", route: "/navdup" }] } }), "export default { activate() {} };\n"], // the short id acme.owner uses
  ["acme.thief", base("acme.thief", { contributes: { commands: [{ id: "acme.thief.x", title: "X" }] }, activationEvents: ["onCommand:acme.owner.hi"] }), "export default { activate() {} };\n"],
];

test.beforeAll(async () => {
  dir = mkdtempSync(join(tmpdir(), "nebula-activation-"));
  const fx = [];
  for (let i = 0; i < N; i++) {
    const d = join(dir, id(i)); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify(manifest(i), null, 2));
    writeFileSync(join(d, "web/index.js"), entry(i));
    fx.push(d);
  }
  for (const [eid, m, code] of extras) {
    const d = join(dir, eid); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify(m, null, 2)); writeFileSync(join(d, "web/index.js"), code); fx.push(d);
  }
  srv = await startServer({ extensions: [], fixtures: fx });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  for (let i = 0; i < N; i++) await installExtension(srv.url, token, id(i), []);
  for (const eid of ["acme.aaa-squat", "acme.owner", "acme.slow", "acme.rsq"]) await installExtension(srv.url, token, eid, []);
});
test.afterAll(async () => { await srv?.stop(); if (dir) rmSync(dir, { recursive: true, force: true }); });

const open = async (browser, path, keepRsq = false) => { // acme.rsq loads at boot by design (R186-01): the other tests do not count it // the requests are counted from the first one
  const loaded = new Set();
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", path, (pg) => pg.on("request", (r) => { const m = /\/ext\/(acme\.[a-z0-9-]+)\//.exec(r.url()); if (m && (keepRsq || m[1] !== "acme.rsq") && /\.js(\?|$)/.test(r.url())) loaded.add(m[1]); }));
  return { page, context, loaded };
};

test("20 installed extensions: at boot only the ones without activation events load, the others load when their route opens", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/");
  await expect(page.locator("nav a[href='/lazy-07']").first()).toBeVisible(); // listed from the manifest, code not loaded
  await page.waitForTimeout(500);
  expect([...loaded].sort(), "at boot: the default (*) and the explicit * only").toEqual([id(0), id(1)]);
  await page.locator("nav a[href='/lazy-07']").first().click();
  await expect(page.getByTestId("lazy-title")).toHaveText("Lazy 07", { timeout: 15000 });
  expect([...loaded].sort(), "after opening one route: exactly that one more").toEqual([id(0), id(1), id(7)]);
  await page.locator("nav a[href='/lazy-12']").first().click();
  await expect(page.getByTestId("lazy-title")).toHaveText("Lazy 12");
  expect(loaded.size).toBe(4);
  await ctx.close();
});

test("a deep link to a deferred page loads only that extension and shows the page", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/lazy-19");
  await expect(page.getByTestId("lazy-title")).toHaveText("Lazy 19", { timeout: 15000 });
  expect([...loaded].sort()).toEqual([id(0), id(1), id(19)]);
  await ctx.close();
});

test("a path nobody answers stays not found and loads nothing more", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/lazy-77");
  await expect(page.getByText(/not found|could not find|doesn.t exist/i).first()).toBeVisible({ timeout: 15000 });
  expect([...loaded].sort()).toEqual([id(0), id(1)]);
  await ctx.close();
});

test("an onCommand extension is in the palette from its manifest and loads when the command is chosen", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/");
  await openPalette(page);
  await page.getByTestId("palette").locator("input").first().fill("Say hello from the lazy");
  await expect(page.getByTestId("palette")).toContainText("Say hello from the lazy extension");
  expect(loaded.has(id(2))).toBe(false);
  await page.keyboard.press("Enter");
  await expect(page.locator("html")).toHaveAttribute("data-lazy-hello", "yes", { timeout: 15000 });
  expect(loaded.has(id(2))).toBe(true);
  await ctx.close();
});

test("R184-01/R186-02: a deferred extension loads only for its own page, never for one below another extension's", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/aaa");
  await expect(page.getByTestId("lazy-title")).toHaveText("Tools page", { timeout: 15000 });
  expect(loaded.has("acme.aaa-squat")).toBe(true);
  expect(loaded.has("acme.owner")).toBe(false);
  await ctx.close();
});

test("R184-01: the owner's command is listed and runs; a manifest that names another extension's command, or declares the same command or page, cannot be installed", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/");
  await openPalette(page);
  await page.getByTestId("palette").locator("input").first().fill("Owner says hi");
  await expect(page.getByTestId("palette")).toContainText("Owner says hi");
  expect(loaded.has("acme.owner")).toBe(false);
  await page.keyboard.press("Enter");
  await expect(page.locator("html")).toHaveAttribute("data-owner-hi", "yes", { timeout: 15000 });
  await ctx.close();
  const { token } = await httpLogin(srv.url, "admin", "acme");
  const post = (eid) => fetch(srv.url + "/v1/extensions", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ id: eid, allowUnsigned: true }) });
  const rc = await post("acme.route-clash");
  expect(rc.status).toBe(409);
  expect((await rc.json()).code).toBe("surface_clash");
  // R185-01/02: every other way to say the same thing is refused too: a command outside the extension's own id (also one that only shares a string prefix),
  // an onRoute on a page the extension does not declare, the same page spelled with other slashes or case, a dot segment
  for (const eid of ["acme.clash", "acme.own", "acme.onroute-squat", "acme.dots"]) {
    const r = await post(eid);
    expect(r.status, eid).toBe(422);
    expect((await r.json()).code, eid).toBe("validation_failed");
  }
  expect((await post("acme.thief")).status, "onCommand of an id it does not declare: refused already when the manifest is read").toBe(404);
  for (const eid of ["acme.navsq", "acme.navdup"]) { // R187-01
    const r = await post(eid);
    expect(r.status, eid).toBe(409);
    expect((await r.json()).code, eid).toBe("surface_clash");
  }
  const sl = await post("acme.slash");
  expect(sl.status).toBe(409);
  expect((await sl.json()).code).toBe("surface_clash");
});

test("R184-03: a second route() while a deferred extension loads waits for it and never draws Not found", async ({ browser }) => {
  const { page, context: ctx } = await open(browser, "/");
  await page.evaluate(() => { history.pushState({}, "", "/slow"); dispatchEvent(new PopStateEvent("popstate")); for (const ms of [200, 600, 1000]) setTimeout(() => dispatchEvent(new PopStateEvent("popstate")), ms); });
  const notFound = page.getByText("Page not found");
  let seen = 0;
  for (let i = 0; i < 30; i++) { seen += await notFound.count(); if (await page.getByTestId("lazy-title").count()) break; await page.waitForTimeout(100); }
  await expect(page.getByTestId("lazy-title")).toHaveText("Slow page", { timeout: 15000 });
  expect(seen, "Not found was drawn while the extension loaded").toBe(0);
  await ctx.close();
});

test("R186-01: the code of an extension cannot register a page another extension declares: the owner's page still shows", async ({ browser }) => {
  const { page, context: ctx, loaded } = await open(browser, "/owner", true);
  await expect(page.getByTestId("lazy-title")).toHaveText("Owner page", { timeout: 15000 });
  expect(loaded.has("acme.rsq")).toBe(true);
  await ctx.close();
});
