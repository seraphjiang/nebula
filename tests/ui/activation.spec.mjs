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

test.beforeAll(async () => {
  dir = mkdtempSync(join(tmpdir(), "nebula-activation-"));
  const fx = [];
  for (let i = 0; i < N; i++) {
    const d = join(dir, id(i)); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify(manifest(i), null, 2));
    writeFileSync(join(d, "web/index.js"), entry(i));
    fx.push(d);
  }
  srv = await startServer({ extensions: [], fixtures: fx });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  for (let i = 0; i < N; i++) await installExtension(srv.url, token, id(i), []);
});
test.afterAll(async () => { await srv?.stop(); if (dir) rmSync(dir, { recursive: true, force: true }); });

const open = async (browser, path) => { // the requests are counted from the first one
  const loaded = new Set();
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", path, (pg) => pg.on("request", (r) => { const m = /\/ext\/(acme\.lazy\d\d)\//.exec(r.url()); if (m && /\.js(\?|$)/.test(r.url())) loaded.add(m[1]); }));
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
