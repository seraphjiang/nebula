// End to end for the built-in screens: real binary with --auth, headless Chromium.
// setup -> login -> install hello-ext -> approve -> a user enables it -> it renders; non-admins never see admin views; session expiry.
// Run: node --test tests/e2e/views.test.mjs   (needs `go` and Chromium in ~/.cache/ms-playwright; otherwise skipped)
import { captureRoots } from "./lib.mjs";
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, cpSync, rmSync, existsSync, readdirSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir, homedir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { buildShell, buildExt } from "../../scripts/build.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const pw = join(process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright"));
const chromeDir = existsSync(pw) ? readdirSync(pw).filter((d) => d.startsWith("chromium-")).sort().pop() : undefined;
const chromePath = chromeDir && join(pw, chromeDir, "chrome-linux64/chrome");
const skip = !chromePath || !existsSync(chromePath) ? "no Chromium found in ~/.cache/ms-playwright" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});

let tmp, bin, browser;
const procs = [];
before(async () => {
  if (skip) return;
  tmp = mkdtempSync(join(tmpdir(), "nebula-views-"));
  await buildShell();
  await buildExt("extensions/hello-ext", root);
  bin = join(tmp, "nebula");
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
});
after(async () => {
  await browser?.close();
  for (const p of procs) p.kill("SIGTERM");
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

/** Starts the real binary with the identity module; resolves with the one-time setup token from its stdout. */
async function startServer(basePath = "") {
  const dir = mkdtempSync(join(tmp, "srv-"));
  const extDir = join(dir, "extensions");
  cpSync(join(root, "extensions/hello-ext"), join(extDir, "hello-ext"), { recursive: true });
  const port = await freePort();
  const args = ["serve", "--auth", "--auth-insecure-cookies", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--allow-unsigned"]; // operator ceiling for unsigned extensions: the settings test flips the tenant policy
  if (basePath) args.push("--base-path", basePath);
  const p = spawn(bin, args, { stdio: ["ignore", "pipe", "pipe"] });
  procs.push(p);
  let out = "", log = "";
  p.stdout.on("data", (d) => (out += d));
  p.stderr.on("data", (d) => (log += d));
  const url = `http://127.0.0.1:${port}${basePath}`;
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
    if (i > 600 || p.exitCode !== null) throw new Error("server did not start: " + log);
    await new Promise((r) => setTimeout(r, 100));
  }
  const token = /"token":"([^"]+)"/.exec(out)?.[1];
  assert.ok(token, "the server prints a setup token on stdout");
  return { url, token, stop: () => p.kill("SIGTERM") };
}

const PASSWORD = "correct horse battery staple";
const ready = (page) => page.waitForSelector("html[data-ready]");
const csrf = async (ctx) => (await ctx.cookies()).find((c) => c.name === "nebula_csrf")?.value;
/** Same-origin API call carrying the session cookie and CSRF header, like the app itself. */
const call = async (ctx, url, method, path, body) => {
  const r = await ctx.request.fetch(url + path, { method, headers: { "X-CSRF-Token": await csrf(ctx), "Idempotency-Key": Math.random().toString(36).slice(2) }, data: body });
  assert.ok(r.ok(), `${method} ${path}: ${r.status()} ${await r.text()}`);
  return r;
};
const signIn = async (page, url, user, pw) => {
  await page.goto(url + "/");
  await page.waitForSelector('[data-view="login"]');
  await page.getByLabel("Username").fill(user);
  await page.getByLabel("Password").fill(pw);
  await page.getByRole("button", { name: "Sign in" }).click();
  await ready(page);
};

for (const basePath of ["", "/nebula-test"]) {
  test(`setup, login, install, approve, user enables, renders; RBAC and expiry (base path "${basePath}")`, { skip }, async () => {
    const s = await startServer(basePath);
    const errors = [];
    const watch = (page) => {
      page.on("pageerror", (e) => errors.push(String(e)));
      page.on("console", (m) => m.type() === "error" && !/status of (404|403|401)/.test(m.text()) && errors.push(m.text()));
    };
    const adminCtx = await browser.newContext();
    const admin = await adminCtx.newPage();
    await captureRoots(admin, { forceOpen: true });
    watch(admin);
    try {
      // 1. first run: setup form, validated, then signed in
      await admin.goto(s.url + "/");
      await admin.waitForSelector('[data-view="login"]');
      await admin.getByRole("heading", { name: "Set up Nebula" }).waitFor(); // the view marker is there before the form is drawn; wait for it, then count
      assert.equal(await admin.getByRole("heading", { name: "Set up Nebula" }).count(), 1);
      await admin.getByLabel("Setup token").fill(s.token);
      await admin.getByLabel("Username").fill("root-admin");
      await admin.getByLabel("Password", { exact: true }).fill("short");
      await admin.getByLabel("Confirm password").fill("different");
      await admin.getByRole("button", { name: "Create administrator" }).click();
      assert.equal(await admin.getByText("Use at least 12 characters.").count(), 1, "short password is explained");
      assert.equal(await admin.getByText("The passwords do not match.").count(), 1);
      await admin.getByLabel("Password", { exact: true }).fill(PASSWORD);
      await admin.getByLabel("Confirm password").fill(PASSWORD);
      await admin.getByRole("button", { name: "Create administrator" }).click();
      await ready(admin);
      assert.ok((await csrf(adminCtx)), "cookie session with CSRF cookie");
      assert.equal(await admin.locator(".nb-user-name").textContent(), "root-admin");

      // 2. Admin > Extensions: store browse, install flow with permission review and unsigned badge
      await admin.locator("nav a", { hasText: /^Extensions$/ }).click();
      const view = admin.locator('[data-extension="nebula.shell"]');
      await view.getByRole("tab", { name: "Store" }).click();
      const row = view.locator('[data-store="nebula.hello"]');
      await row.waitFor();
      assert.equal(await row.getByText("Unsigned").count(), 1);
      await row.getByRole("button", { name: "Install Hello" }).click();
      const dlg = view.getByRole("dialog");
      assert.equal(await dlg.getByText("kv", { exact: true }).count(), 1, "permission is listed for review");
      const install = dlg.getByRole("button", { name: "Install only", exact: true });
      assert.equal(await install.isDisabled(), true, "unsigned needs an explicit acknowledgement");
      await dlg.getByLabel(/not signed/).check();
      await install.click();
      // the Store tab stays after an install (X25.94); open Installed to approve
      await view.getByRole("tab", { name: "Installed" }).click();
      const inst = view.locator('tr[data-ext="nebula.hello"]');
      await inst.waitFor();
      assert.equal(await inst.getByText("Awaiting approval").count(), 1);
      await inst.getByRole("button", { name: "Review and approve" }).click();
      const ap = view.getByRole("dialog");
      assert.equal(await ap.getByText("new", { exact: true }).count(), 1, "kv is marked as newly granted");
      await ap.getByLabel("Who can use it").selectOption("opt-in");
      await ap.getByRole("button", { name: "Approve and grant" }).click();
      await inst.getByRole("img", { name: "Approved" }).waitFor(); // the status is a dot with a text label, not a pill

      // 3. settings change is written to, and shown in, the audit log
      await view.getByRole("tab", { name: "Trust" }).click();
      const unsigned = view.getByLabel("Allow installing unsigned extensions");
      await unsigned.waitFor();
      const was = await unsigned.isChecked();
      await unsigned.click();
      await view.getByText(was ? "Unsigned extensions refused" : "Unsigned extensions allowed").waitFor();
      await view.getByRole("tab", { name: "Audit log" }).click();
      await view.getByText("store.policy.set").first().waitFor();

      // 4. a non-admin user
      await call(adminCtx, s.url, "POST", "/v1/auth/users", { username: "alice", password: PASSWORD, roles: ["viewer"] });
      const userCtx = await browser.newContext();
      const user = await userCtx.newPage();
      await captureRoots(user, { forceOpen: true });
      watch(user);
      // a wrong password stays on the form and explains
      await user.goto(s.url + "/");
      await user.waitForSelector('[data-view="login"]');
      await user.getByLabel("Username").fill("alice");
      await user.getByLabel("Password").fill("wrong password here");
      await user.getByRole("button", { name: "Sign in" }).click();
      await user.getByRole("alert").filter({ hasText: /invalid username or password/i }).waitFor();
      await user.getByLabel("Password").fill(PASSWORD);
      await user.getByRole("button", { name: "Sign in" }).click();
      await ready(user);
      // non-admins never see admin views
      assert.equal(await user.locator("nav a", { hasText: "Admin" }).count(), 0);
      await user.goto(s.url + "/admin/extensions");
      await ready(user);
      assert.equal(await user.getByRole("alert").filter({ hasText: "for administrators" }).count(), 1);
      assert.equal(await user.locator('[data-view="admin-extensions"]').count(), 0);
      // the API agrees: 403, handled without a crash
      const r = await userCtx.request.fetch(s.url + "/v1/store/policy");
      assert.equal(r.status(), 403);

      // 5. the user enables it, reloads, and it renders inside a shadow root
      await user.locator("nav a", { hasText: "My extensions" }).click();
      const mine = user.locator('[data-extension="nebula.shell"]');
      const sw = mine.getByRole("switch", { name: /Hello/ });
      await sw.waitFor();
      assert.equal(await sw.isChecked(), false);
      assert.equal(await user.locator("nav a", { hasText: /^Hello$/ }).count(), 0, "not loaded before opting in");
      await sw.click();
      await mine.getByText("Your changes apply after the page reloads").waitFor();
      await mine.getByRole("button", { name: "Reload now" }).click();
      await ready(user);
      await user.locator("nav a", { hasText: /^Hello$/ }).click();
      const host = user.locator('main [data-extension="nebula.hello"]');
      await host.waitFor();
      assert.equal(await host.evaluate((h) => h.shadowRoot.querySelector("h1")?.textContent), "Hello from nebula.hello");

      // 6. keyboard: the switch is reachable and toggles with Space
      await user.locator("nav a", { hasText: "My extensions" }).click();
      await sw.focus();
      assert.equal(await sw.evaluate((el) => el.getRootNode().activeElement === el), true);
      await user.keyboard.press("Space");
      await mine.getByRole("status").filter({ hasText: "Hello disabled" }).waitFor();
      assert.equal(await sw.isChecked(), false);

      // 7. session expiry: the cookies vanish; the next API call lands on the sign-in screen with a notice
      assert.deepEqual(errors, [], "no console errors before the session ends");
      await userCtx.clearCookies();
      await user.locator("nav a", { hasText: /^Hello$/ }).click();
      await user.locator("nav a", { hasText: "My extensions" }).click();
      await user.waitForSelector('[data-view="login"]');
      await user.getByText("Your session expired").waitFor();

      // 8. sign out as admin returns to sign-in
      await admin.getByRole("button", { name: "Sign out" }).click();
      await admin.waitForSelector('[data-view="login"]');
      assert.equal(await admin.getByText("Your session expired").count(), 0);
      // S-001: /ext/ answers only signed-in callers, so the browser's own stylesheet MIME complaint for the Hello route opened after the
      // cookies vanished is the expected trace of an expired session (the request is refused with a JSON 404), nothing else is
      assert.deepEqual(errors.filter((e) => !/\/ext\/nebula\.hello\/.*style\.css.*MIME type/.test(e)), []);
    } finally {
      for (const c of browser.contexts()) await c.close();
      s.stop();
    }
  });
}
