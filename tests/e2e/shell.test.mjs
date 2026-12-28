// End to end: real nebula binary, real headless Chromium. Proves that an extension built AFTER the core binary
// (no Go rebuild) installs, loads through the import map, renders inside a shadow root, and cannot leak CSS or DOM.
// Run: npm run test:e2e   (needs `go`, and Chromium from ~/.cache/ms-playwright; otherwise the tests are skipped)
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { chromium } from "playwright-core";
import { buildShell, buildExt } from "../../scripts/build.mjs";
import { captureRoots } from "./lib.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
// CI sets NEBULA_REQUIRE_BROWSER=1 so a missing browser is a failure, never a silent skip.
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});
const sha = (p) => createHash("sha256").update(readFileSync(p)).digest("hex");

let tmp, bin, browser;
const procs = [];

before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-e2e-"));
  await buildShell(); // the shell is embedded into the binary at go build time
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
});
after(async () => {
  await browser?.close();
  for (const p of procs) p.kill("SIGTERM");
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

async function startServer(basePath = "") {
  const dir = mkdtempSync(join(tmp, "srv-"));
  const extDir = join(dir, "extensions");
  cpSync(join(root, "extensions/hello-ext"), join(extDir, "hello-ext"), { recursive: true });
  rmSync(join(extDir, "hello-ext/web/index.js"), { force: true }); // the extension is built only after the server runs
  const port = await freePort();
  const args = ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir];
  if (basePath) args.push("--base-path", basePath);
  const p = spawn(bin, args, { stdio: ["ignore", "ignore", "pipe"], env: { ...process.env, NEBULA_DEV_LOCAL_ONLY: "1" } }); // --dev behind a base path needs the local-only statement (R49-03b)
  procs.push(p);
  let log = "";
  p.stderr.on("data", (d) => (log += d));
  const url = `http://127.0.0.1:${port}${basePath}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
    if (i > 600 || p.exitCode !== null) throw new Error("server did not start: " + log);
    await new Promise((r) => setTimeout(r, 100));
  }
  return { url, extDir, dir, stop: () => p.kill("SIGTERM") };
}

const api = (url, token, method, path, body) =>
  fetch(url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });

for (const basePath of ["", "/host-app/nebula"]) {
  test(`hello-ext built after the core binary loads in a shadow root, no CSS leak (base path "${basePath}")`, { skip }, async () => {
    const binBefore = sha(bin);
    const s = await startServer(basePath);
    const page = await browser.newPage();
    await captureRoots(page);
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    page.on("console", (m) => m.type() === "error" && errors.push(m.text() + " " + (m.location().url ?? "")));
    try {
      // 1. nothing installed yet: shell boots, no Hello nav, no extension JS requested
      const reqs = [];
      page.on("request", (r) => reqs.push(new URL(r.url()).pathname));
      await page.goto(s.url + "/#token=dev-admin");
      await page.waitForSelector("html[data-ready]");
      assert.equal(await page.locator("nav a", { hasText: "Hello" }).count(), 0);
      assert.ok(!reqs.some((p) => p.includes("/ext/") && !p.endsWith("/ext/_session")), "no extension code may load before install"); // /ext/_session only mints the cookie (R44-02)

      // 2. build the extension now: core is NOT rebuilt
      const built = await buildExt("extensions/hello-ext", root).then(() => null);
      void built;
      cpSync(join(root, "extensions/hello-ext/web/index.js"), join(s.extDir, "hello-ext/web/index.js"));
      assert.equal(sha(bin), binBefore, "core binary must be untouched");

      // 3. install + enable via the API
      let r = await api(s.url, "dev-admin", "POST", "/v1/extensions", { id: "nebula.hello", allowUnsigned: true });
      assert.equal(r.status, 201, await r.text());
      r = await api(s.url, "dev-admin", "PATCH", "/v1/extensions/nebula.hello", { policy: "default-on", grantPermissions: ["kv"] });
      assert.equal(r.status, 200, await r.text());

      // 4. reload: nav shows Hello; click it
      await page.reload();
      await page.waitForSelector("html[data-ready]");
      await page.locator("nav a", { hasText: "Hello" }).click();
      const host = page.locator('main [data-extension="nebula.hello"]');
      await host.waitFor();
      assert.equal(new URL(page.url()).pathname, basePath + "/hello");

      // 5. rendered inside an open shadow root
      const inShadow = await host.evaluate((h) => window.__root(h)?.querySelector("h1")?.textContent);
      assert.equal(inShadow, "Hello from nebula.hello");
      assert.equal(await page.evaluate(() => document.querySelector("#hello-user")), null, "extension DOM must not be in the light DOM");
      assert.match(await host.evaluate((h) => window.__root(h).querySelector("#hello-user").textContent), /dev-admin.*tenant dev/);
      await page.waitForFunction(() => window.__root(document.querySelector('[data-extension]')).querySelector("#hello-health").textContent.includes("reachable"));

      // 6. the extension's CSS applies inside the shadow root...
      const inner = await host.evaluate((h) => {
        const sr = window.__root(h);
        return { h1: getComputedStyle(sr.querySelector("h1")).color, p: getComputedStyle(sr.querySelector("p")).backgroundColor, styles: sr.querySelectorAll("link[rel=stylesheet]").length };
      });
      assert.equal(inner.h1, "rgb(255, 0, 0)");
      assert.equal(inner.p, "rgb(0, 255, 0)");
      assert.equal(inner.styles, 1);
      // ...and does not leak to the shell (which has an h1, a body and paragraphs of its own)
      const outer = await page.evaluate(() => ({
        h1: getComputedStyle(document.querySelector(".nb-nav .nb-brand")).color,
        body: getComputedStyle(document.body).backgroundColor,
        navLink: getComputedStyle(document.querySelector(".nb-nav a")).backgroundColor,
      }));
      assert.notEqual(outer.h1, "rgb(255, 0, 0)", "extension h1 rule leaked into the shell");
      assert.notEqual(outer.body, "rgb(0, 255, 0)", "extension body rule leaked into the shell");
      // and the shell's stylesheet does not restyle the extension
      assert.equal(await page.evaluate(() => document.styleSheets.length > 0 && [...document.styleSheets].every((ss) => !ss.href?.includes("/ext/"))), true, "extension stylesheet must not be in the document");

      // 7. navigating away unmounts; deep link works
      await page.locator("nav a", { hasText: "Hello" }).waitFor();
      await page.goBack();
      assert.equal(await page.locator(`[data-extension="nebula.hello"]`).count(), 0, "extension host removed on navigation");
      await page.goto(s.url + "/hello");
      await page.locator('[data-extension="nebula.hello"]').waitFor();
      assert.deepEqual(errors, []);
    } finally {
      await page.close();
      s.stop();
    }
  });
}

test("shell assets: unknown asset and path traversal are 404", { skip }, async () => {
  const s = await startServer();
  try {
    for (const p of ["/_shell/nope.js", "/_shell/../go.mod", "/_shell/index.html", "/_shell/%2e%2e/go.mod"]) {
      const r = await fetch(s.url + p);
      assert.equal(r.status, 404, p);
    }
    assert.equal((await fetch(s.url + "/_shell/app.js")).status, 200);
    assert.equal((await fetch(s.url + "/v1/nope", { headers: { Accept: "text/html" } })).status, 404, "API typos stay JSON 404s");
  } finally {
    s.stop();
  }
});
