// Browser helpers. Extension roots are closed shadow roots in production. These helpers open them for locators
// (Playwright pierces open roots) ONLY against a server in test mode; the isolation guarantees themselves are
// asserted by the conformance probe, which does not need open roots to find leaks.
import { createRequire } from "node:module";
import { existsSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { loginAs } from "./auth.mjs";

export const axePath = createRequire(import.meta.url).resolve("axe-core/axe.min.js");

/** Records every attachShadow root (window.__root(host)); forceOpen makes them open. Runs before page scripts. */
export async function captureRoots(target, { forceOpen = false } = {}) {
  await target.addInitScript((forceOpen) => {
    const attach = Element.prototype.attachShadow;
    const roots = new WeakMap();
    Element.prototype.attachShadow = function (init) {
      const r = attach.call(this, forceOpen ? { ...init, mode: "open" } : init);
      roots.set(this, r);
      return r;
    };
    window.__root = (host) => roots.get(host) ?? null;
  }, forceOpen);
}

/** Launch headless Chromium with playwright-core. NEBULA_CHROMIUM, else the newest build in the Playwright cache. */
export async function launchBrowser() {
  const { chromium } = await import("playwright-core");
  let executablePath = process.env.NEBULA_CHROMIUM;
  if (!executablePath) {
    const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
    const dirs = existsSync(cache) ? readdirSync(cache).filter((d) => /^chromium-\d+$/.test(d)).sort() : [];
    const p = dirs.length && join(cache, dirs[dirs.length - 1], "chrome-linux64/chrome");
    if (p && existsSync(p)) executablePath = p;
  }
  return chromium.launch({ executablePath, args: ["--no-sandbox"] });
}

/**
 * A signed-in page of a server. Returns { page, context, close() }. axe is preloaded before the shell freezes built-ins.
 * Roots are opened only when the server runs in test mode (otherwise they stay closed and locators cannot look inside).
 */
export async function openPage(browser, server, { role = "admin", tenant = "acme", path = "/", viewport = { width: 1280, height: 800 }, who } = {}) {
  who ??= await loginAs(server, role, tenant);
  const context = await browser.newContext({ baseURL: server.url, storageState: who.storageState, viewport });
  await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, who.token);
  await context.addInitScript({ path: axePath });
  await captureRoots(context, { forceOpen: !!server.testMode });
  const page = await context.newPage();
  const problems = [];
  page.on("pageerror", (e) => problems.push("pageerror: " + (e?.message ?? e)));
  page.on("console", (m) => { if (m.type() === "error") problems.push(`console.error: ${m.text()}`); });
  await page.goto(server.url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context, who, problems, close: () => context.close() };
}

/** The first route an extension contributes to the nav, from its manifest as the API reports it. */
async function routeOf(server, who, id) {
  const r = await who.call("GET", "/v1/extensions/" + id);
  const ext = await r.json();
  const nav = ext.manifest?.contributes?.nav ?? ext.contributes?.nav ?? [];
  return nav[0]?.route;
}

/**
 * Open an extension's page. Returns { page, host, route, locator(sel), root(fn), ... } where `host` is the Locator
 * of its mount element and `locator` searches inside its (test-mode open) shadow root.
 */
export async function openExtension(browser, server, id, { role = "admin", tenant = "acme", route } = {}) {
  if (!server.testMode) throw new Error("testkit: openExtension pierces closed roots and is for servers in test mode only");
  const who = await loginAs(server, role, tenant);
  route ??= await routeOf(server, who, id);
  if (!route) throw new Error(`testkit: ${id} contributes no nav route; pass { route }`);
  const o = await openPage(browser, server, { role, tenant, who, path: route });
  const host = o.page.locator(`main [data-extension="${id}"]`);
  await host.waitFor();
  return { ...o, id, route, host, locator: (sel) => host.locator(sel) };
}
