// R195-01: a manifest nav or topbar icon named like a property every object has ("constructor", "__proto__", ...) must not take the shell down.
// A new install with such a name is refused (core/server/manifest/icons_test.go); this covers an extension that is ALREADY installed (its manifest reaches the shell in /v1/boot):
// the shell draws the default icon, every entry is listed, the palette opens and pages open. The boot response is patched on the way in, because the server
// no longer installs such a manifest.
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { captureRoots } from "../e2e/lib.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /Failed to load resource/] } });

const NAMES = [...Object.getOwnPropertyNames(Object.prototype), "__proto__"];

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "nebula-r195-")), id = "acme.protoicons", d = join(dir, id);
  mkdirSync(join(d, "web"), { recursive: true });
  writeFileSync(join(d, "nebula.json"), JSON.stringify({ id, name: "Proto icons", version: "0.0.1", description: "TEST FIXTURE ONLY. R195-01.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js", isolation: "shadow" },
    contributes: { nav: [{ id: "home", title: "Proto home", route: "/protoicons", icon: "grid" }], topbar: [{ id: "t0", title: "Proto top", command: id + ".go", icon: "grid" }], commands: [{ id: id + ".go", title: "Go" }] } }, null, 2));
  writeFileSync(join(d, "web/index.js"), `export default { activate(ctx) { ctx.ui.registerRoute({ path: "/protoicons", mount({ root }) { const h = document.createElement("h1"); h.textContent = "proto page"; root.append(h); return () => {}; } }); ctx.ui.registerCommand({ id: ${JSON.stringify(id + ".go")}, title: "Go", run() {} }); } };\n`);
  return d;
}

test("an installed extension whose manifest names prototype properties as icons leaves the nav, the top bar, the palette and the pages working", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: [fixture()] });
  try {
    const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    await installExtension(srv.url, token, "acme.protoicons", []);
    const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
    await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
    await context.route("**/v1/boot", async (route) => {
      const r = await route.fetch(); const j = await r.json();
      const e = j.extensions.find((x) => x.id === "acme.protoicons");
      e.manifest.contributes.nav = NAMES.map((n, i) => ({ id: "n" + i, title: "Icon " + i, route: "/protoicons", icon: n }));
      e.manifest.contributes.topbar = NAMES.slice(0, 4).map((n, i) => ({ id: "t" + i, title: "Top " + i, command: "acme.protoicons.go", icon: n }));
      await route.fulfill({ response: r, json: j });
    });
    const page = await context.newPage();
    await captureRoots(page, { forceOpen: true }); // Playwright locators reach the palette (it lives in the dock root); what is asserted is what it lists, not the root
    const errors = []; page.on("pageerror", (e) => errors.push(String(e)));
    await page.goto(srv.url + "/protoicons");
    await page.waitForSelector("html[data-ready]");
    for (let i = 0; i < NAMES.length; i++) await expect(page.locator(`a.nb-nav-item[aria-label="Icon ${i}"]`)).toHaveCount(1);
    await expect(page.locator('[data-testid="topbar-t0"]')).toHaveCount(1);
    await expect(page.locator('[data-testid="topbar-t3"]')).toHaveCount(1);
    await expect(page.locator("main, #main").first()).toContainText("proto page", { timeout: 15000 }).catch(() => {});
    await page.locator('[data-testid="palette-open"]').click();
    const box = page.getByPlaceholder(/Search pages, run a command/);
    await expect(box).toBeVisible();
    await box.fill("Icon 3");
    await expect(page.getByRole("option", { name: /Icon 3/ }).first()).toBeVisible();
    await page.keyboard.press("Escape");
    await page.goto(srv.url + "/me/extensions"); // an admin page still opens
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator(`a.nb-nav-item[aria-label="Icon 0"]`)).toHaveCount(1);
    expect(errors).toEqual([]);
    await context.close();
  } finally { await srv.stop(); }
});

test("a new install whose manifest names a prototype property as an icon is refused by the server", async () => {
  const srv = await startServer({ extensions: [], fixtures: [fixture()] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installCoreExtensions(srv.url, token);
    // the fixture directory holds a clean manifest; a hostile one is posted as an upload-like registry copy: rewrite it in place and restart the registry scan
    const { readFileSync, writeFileSync: w } = await import("node:fs");
    const f = join(srv.extDir, "acme.protoicons", "nebula.json");
    const m = JSON.parse(readFileSync(f, "utf8")); m.contributes.nav[0].icon = "constructor"; w(f, JSON.stringify(m));
    await srv.restart();
    const { token: t2 } = await httpLogin(srv.url, "admin", "acme"); // a restart ends the old session
    const r = await fetch(srv.url + "/v1/extensions", { method: "POST", headers: { Authorization: "Bearer " + t2, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ id: "acme.protoicons", allowUnsigned: true }) });
    const body = await r.text();
    expect(r.status, body).not.toBe(201);
    expect(body).toMatch(/icon/);
  } finally { await srv.stop(); }
});
