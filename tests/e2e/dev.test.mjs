// End to end for `nebula dev` (M1a.3): a real dev supervisor on a scratch copy of the repository and real headless
// Chromium. Proves the in-page build-error overlay, the in-place extension hot swap (no page reload), the shell reload
// reaction, and that a production server (nebula serve) carries no dev client.
// Run: node --test tests/e2e/dev.test.mjs   (needs go, node_modules and Chromium; otherwise skipped)
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync, readFileSync, writeFileSync, symlinkSync, realpathSync } from "node:fs";
import { startOnFreePort, waitHealthy } from "../harness/ports.mjs";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { buildShell } from "../../scripts/build.mjs";
import { captureRoots } from "./lib.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const skipDirs = new Set(["node_modules", ".git", ".claude", "dist", "bin", ".nebula", "reports", "test-results"]); // reports/ is written by the other test groups while this copy runs (docs/TEST-RUNNER.md)

let tmp, scratch, bin, browser, dev, devUrl, devLog = "";
const procs = [];

function copyRepo(dest) {
  cpSync(root, dest, {
    recursive: true,
    filter: (src) => {
      const rel = src.slice(root.length + 1);
      if (!rel) return true;
      if (skipDirs.has(rel.split("/")[0])) return false;
      if (/^extensions\/[^/]+\/web\/index\.js$/.test(rel)) return false;
      if (rel.startsWith("core/server/shellassets/dist/") && !rel.endsWith(".gitkeep")) return false;
      return true;
    },
  });
  symlinkSync(realpathSync(join(root, "node_modules")), join(dest, "node_modules"));
}

async function until(fn, what, ms = 60000) {
  const t0 = Date.now();
  let last;
  for (;;) {
    try { const v = await fn(); if (v) return v; } catch (e) { last = e; }
    if (Date.now() - t0 > ms) throw new Error("timed out waiting for " + what + (last ? ": " + last : "") + "\n--- dev log ---\n" + devLog.slice(-3000));
    await sleep(100);
  }
}

before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-devtest-"));
  scratch = join(tmp, "repo");
  await buildShell(); // the production server below embeds it
  copyRepo(scratch);
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
  await startOnFreePort(async (port) => { // a port taken between the pick and the bind fails fast with "address already in use": pick again (flake-b216)
    devLog = "";
    devUrl = `http://127.0.0.1:${port}`;
    dev = spawn(bin, ["dev", "--root", scratch, "--addr", `127.0.0.1:${port}`, "--poll", "50ms", "--debounce", "50ms"], { stdio: ["ignore", "ignore", "pipe"], cwd: scratch });
    procs.push(dev);
    dev.stderr.on("data", (d) => (devLog += d));
    await waitHealthy(devUrl, dev, () => devLog, { tries: 2400 }); // 240 s: the dev server builds first
  });
  // the hello extension is built by the dev loop; install and enable it
  await until(() => existsSync(join(scratch, "extensions/hello-ext/web/index.js")), "hello-ext build", 120000);
  const call = (m, p, b) => fetch(devUrl + p, { method: m, headers: { Authorization: "Bearer dev-admin", "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: b && JSON.stringify(b) });
  let r = await call("POST", "/v1/extensions", { id: "nebula.hello", allowUnsigned: true });
  assert.ok([201, 409].includes(r.status), await r.text());
  r = await call("PATCH", "/v1/extensions/nebula.hello", { policy: "default-on", grantPermissions: ["kv"] });
  assert.equal(r.status, 200, await r.text());
  // X19.1: the dev server installs the required core extensions default-on by itself (what `nebula provision` does on a deployment)
  // wait for the final state, not the first answer: the dev server installs the core extension in steps and the policy reads `blocked` until it is done (X25.flake-5)
  const core = await until(async () => { const x = await call("GET", "/v1/extensions/nebula.datasources"); const j = x.ok ? await x.json() : null; return j?.policy === "default-on" ? j : null; }, "the required core extension nebula.datasources with policy default-on", 120000);
  assert.equal(core.policy, "default-on");
}, { timeout: 600000 });

after(async () => {
  await browser?.close();
  for (const p of procs) p.kill("SIGTERM");
  await sleep(500);
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

const extSrc = () => join(scratch, "extensions/hello-ext/web/src/index.ts");

async function openHello() {
  const page = await browser.newPage();
  await captureRoots(page);
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(devUrl + "/hello#token=dev-admin");
  await page.waitForSelector("html[data-ready]");
  await page.locator('[data-extension="nebula.hello"]').waitFor();
  await page.waitForSelector("#nb-dev-overlay", { state: "attached" });
  return { page, errors };
}
const h1 = (page) => page.locator('[data-extension="nebula.hello"]').evaluate((h) => window.__root(h)?.querySelector("h1")?.textContent);

test("a broken extension build shows the overlay, a fix hot-swaps it in place without a page reload", { skip, timeout: 240000 }, async () => {
  const { page, errors } = await openHello();
  try {
    assert.equal(await h1(page), "Hello from nebula.hello");
    await page.evaluate(() => { window.__survivor = "same page"; });
    const original = readFileSync(extSrc(), "utf8");

    // 1. a syntax error: overlay appears with the compiler's message, the running extension is untouched
    writeFileSync(extSrc(), original.replace('"Hello from "', '"Hello from " + ;'));
    await page.waitForFunction(() => {
      const o = document.getElementById("nb-dev-overlay")?.shadowRoot?.querySelector(".ov");
      return o && !o.hidden && /Build failed/.test(o.textContent) && /ext:hello-ext:web/.test(o.textContent);
    }, null, { timeout: 60000 });
    const msg = await page.evaluate(() => document.getElementById("nb-dev-overlay").shadowRoot.querySelector("pre").textContent);
    assert.match(msg, /ERROR|error/i);
    assert.equal(await h1(page), "Hello from nebula.hello", "the last good version keeps running");

    // 2. fix it with a visible change: overlay disappears and the new code runs in the same page
    writeFileSync(extSrc(), original.replace('"Hello from "', '"Hot swapped by "'));
    await page.waitForFunction(() => document.getElementById("nb-dev-overlay").shadowRoot.querySelector(".ov").hidden, null, { timeout: 60000 });
    await page.waitForFunction(() => window.__root(document.querySelector('[data-extension="nebula.hello"]'))?.querySelector("h1")?.textContent?.startsWith("Hot swapped by"), null, { timeout: 60000 });
    assert.equal(await page.evaluate(() => window.__survivor), "same page", "hot swap must not reload the page");
    assert.equal(await page.locator("[data-extension]").count(), 1, "exactly one extension host after the swap (no duplicates)");
    assert.equal(await page.locator("nav a", { hasText: "Hello" }).count(), 1, "nav has no duplicate entries after re-activation");
    assert.deepEqual(errors, []);
    writeFileSync(extSrc(), original);
    await page.waitForFunction(() => window.__root(document.querySelector('[data-extension="nebula.hello"]'))?.querySelector("h1")?.textContent === "Hello from nebula.hello", null, { timeout: 60000 });
  } finally {
    await page.close();
  }
});

test("a shell change reloads the page with the new shell", { skip, timeout: 240000 }, async () => {
  const { page } = await openHello();
  try {
    await page.evaluate(() => { window.__survivor = "old page"; });
    const css = join(scratch, "shell/shell.css");
    const original = readFileSync(css, "utf8");
    writeFileSync(css, original + "\n.nb-nav{outline:3px solid rgb(1, 2, 3)}\n");
    await page.waitForFunction(() => window.__survivor === undefined, null, { timeout: 120000 });
    await page.waitForSelector("html[data-ready]");
    await page.waitForFunction(() => getComputedStyle(document.querySelector(".nb-nav")).outlineColor === "rgb(1, 2, 3)", null, { timeout: 60000 });
    writeFileSync(css, original);
  } finally {
    await page.close();
  }
});

test("a build error on page load still shows the overlay (events replay to late pages)", { skip, timeout: 240000 }, async () => {
  const original = readFileSync(extSrc(), "utf8");
  writeFileSync(extSrc(), original + "\nexport const = ;\n");
  const page = await browser.newPage();
  try {
    await until(async () => (await (await fetch(devUrl + "/__dev/status")).json()).errors.length > 0, "build error recorded");
    await page.goto(devUrl + "/#token=dev-admin");
    await page.waitForSelector("html[data-ready]");
    await page.waitForFunction(() => {
      const o = document.getElementById("nb-dev-overlay")?.shadowRoot?.querySelector(".ov");
      return o && !o.hidden;
    }, null, { timeout: 30000 });
  } finally {
    writeFileSync(extSrc(), original);
    await until(async () => (await (await fetch(devUrl + "/__dev/status")).json()).errors.length === 0, "error cleared");
    await page.close();
  }
});

test("production server has no dev client, overlay or event stream", { skip, timeout: 120000 }, async () => {
  const dir = mkdtempSync(join(tmp, "prod-"));
  let url, p;
  await startOnFreePort(async (port) => {
    let plog = "";
    p = spawn(bin, ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", dir], { stdio: ["ignore", "ignore", "pipe"] });
    procs.push(p);
    p.stderr.on("data", (d) => (plog += d));
    url = `http://127.0.0.1:${port}`;
    await waitHealthy(url, p, () => plog, { tries: 600 });
  });
  const page = await browser.newPage();
  try {
    const reqs = [];
    page.on("request", (r) => reqs.push(new URL(r.url()).pathname));
    await page.goto(url + "/#token=dev-admin");
    await page.waitForSelector("html[data-ready]");
    await sleep(500);
    assert.equal(await page.locator("#nb-dev-overlay").count(), 0);
    assert.ok(!reqs.includes("/__dev/client.js") && !reqs.includes("/__dev/events"), "dev client must not load in production: " + reqs.filter((r) => r.includes("__dev")));
    for (const path of ["/__dev/client.js", "/__dev/events"]) {
      const r = await fetch(url + path);
      assert.ok(r.status === 404 || (r.headers.get("content-type") ?? "").includes("html"), path + " must not be served by the production server");
      assert.ok(!(await r.text()).includes("createDevClient"), path + " leaked dev code");
    }
    const shellJs = await (await fetch(url + "/_shell/app.js")).text();
    assert.ok(!shellJs.includes("nb-dev-overlay") && !shellJs.includes("build failed"), "the production shell bundle contains no overlay code");
  } finally {
    await page.close();
    p.kill("SIGTERM");
  }
});
