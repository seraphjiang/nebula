// Remote mode self test: the harness is pointed at servers it did not start itself (BASE_URL) and must still log in.
// Each case starts a separate server, then runs the @remote-tagged tests as a child `playwright test` process with
// BASE_URL set, exactly like a run against staging, with one credential kind each: test login endpoint, bearer
// token, and user name plus password against the real login.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { randomBytes } from "node:crypto";
import { root } from "../harness/env.mjs";

test.skip(!!process.env.BASE_URL, "this test is itself the remote-mode proof; run it locally");
test.setTimeout(120_000);

const config = join(root, "tests/harness/playwright.config.mjs");

// Async on purpose: a blocking spawnSync freezes this process, which also drains the stdout/stderr pipes of the servers it started;
// once a server's log fills the 64 KB pipe it blocks on write and the child run sees hung requests.
async function runChild(baseUrl, grep, extraEnv) {
  const dir = mkdtempSync(join(tmpdir(), "nebula-remote-run-"));
  const env = { ...process.env, BASE_URL: baseUrl, NEBULA_UI_REPORT_DIR: dir, NEBULA_UI_WORKERS: "1", CI: "", ...extraEnv };
  for (const k of ["NEBULA_UI_BASE_URL", "NEBULA_UI_BIN", "NEBULA_TEST_MODE", "NEBULA_UI_TOKEN", "NEBULA_UI_TEST_LOGIN", "NEBULA_UI_USER", "NEBULA_UI_PASSWORD"]) if (!(k in extraEnv)) delete env[k];
  const r = await new Promise((res) => {
    const p = spawn("npx", ["playwright", "test", "-c", config, "--grep", grep, "--reporter=junit"], { cwd: root, env });
    let out = "";
    p.stdout.on("data", (d) => (out += d)); p.stderr.on("data", (d) => (out += d));
    const t = setTimeout(() => p.kill("SIGTERM"), 100_000);
    p.on("close", (status) => { clearTimeout(t); res({ status, stdout: out, stderr: "" }); });
  });
  let xml = "";
  try { xml = readFileSync(join(dir, "ui-e2e.xml"), "utf8"); } catch { /* reporter writes to stdout with --reporter=junit */ }
  rmSync(dir, { recursive: true, force: true });
  return { status: r.status, out: r.stdout + r.stderr, xml: xml || r.stdout };
}
const tests = (xml) => Number(/<testsuites[^>]*tests="(\d+)"/.exec(xml)?.[1] ?? 0);
const failures = (xml) => Number(/<testsuites[^>]*failures="(\d+)"/.exec(xml)?.[1] ?? -1);

test("remote target in test mode: the harness logs in per role through the test login", async () => {
  const s = await startServer({ extensions: ["hello-ext"] });
  try {
    const { token } = await httpLogin(s.url, "admin", "acme");
    await installExtension(s.url, token, "nebula.hello", ["kv"]);
    const r = await runChild(s.url, "@remote", { NEBULA_UI_TEST_LOGIN: "1" });
    expect(r.status, r.out).toBe(0);
    expect(tests(r.xml)).toBeGreaterThanOrEqual(6); // smoke (4) and the three role logins
    expect(failures(r.xml)).toBe(0);
  } finally { await s.stop(); }
});

test("remote target given a bearer token (no test login needed or used)", async () => {
  const s = await startServer({ extensions: ["hello-ext"] });
  try {
    const { token } = await httpLogin(s.url, "admin", "acme");
    await installExtension(s.url, token, "nebula.hello", ["kv"]);
    const r = await runChild(s.url, "boots, shows the nav", { NEBULA_UI_TOKEN: token });
    expect(r.status, r.out).toBe(0);
    expect(tests(r.xml)).toBe(1);
  } finally { await s.stop(); }
});

test("remote target without credentials: the run fails with a clear message instead of guessing", async () => {
  const s = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies"] });
  try {
    const r = await runChild(s.url, "boots, shows the nav", {});
    expect(r.status).not.toBe(0);
    expect(r.out).toMatch(/no credential for role "admin"/);
  } finally { await s.stop(); }
});

test("remote target with user name and password (real login, no test mode)", async () => {
  const s = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies"] });
  try {
    const setup = /"token":"([^"]+)"/.exec(s.stdout())?.[1];
    expect(setup, "the server prints a one-time setup token").toBeTruthy();
    const password = randomBytes(18).toString("base64url");
    const res = await fetch(s.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "harness-admin", password }) });
    expect(res.status).toBe(201);
    const r = await runChild(s.url, "boots, shows the nav", { NEBULA_UI_USER: "harness-admin", NEBULA_UI_PASSWORD: password });
    expect(r.status, r.out).toBe(0);
    expect(tests(r.xml)).toBe(1);
  } finally { await s.stop(); }
});
