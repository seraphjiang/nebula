// X25.p16-4: the setup-person drill on the real binary, test mode OFF, a first administrator with only `admin`. It fails if the admin-only path of a real server breaks
// (the job that is created "Needs approval", an identity that cannot query, a lost author right, a refusal that is not explained).
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { existsSync, readFileSync, readdirSync, rmSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import { join, resolve, basename, dirname, sep } from "node:path";
import { runSetupPerson, ownChildStart } from "../../scripts/drill/setup-person.mjs";
import { buildBinary } from "../harness/server.mjs";

test("a first administrator with only admin gets an alert checked on a real server (level open)", async () => {
  const logged = [], secrets = [];
  const r = await runSetupPerson({ level: "open", log: (l) => logged.push(l), onSecret: (v) => secrets.push(v) });
  assert.equal(r.outcome, "checked");
  // R120-04: the drill's own log and its result never hold a password, the setup token or a cookie value
  assert.ok(secrets.length >= 4 && secrets.every((v) => v.length >= 8), "the run told the test its secrets: " + secrets.length);
  const text = logged.join("\n") + "\n" + JSON.stringify(r);
  assert.ok(logged.length >= 14, "the log was collected");
  for (const v of secrets) assert.ok(!text.includes(v), "a secret reached the log or the result");
  assert.deepEqual(r.roles, ["admin"]);
  assert.equal(r.jobState, "active");
  assert.ok(r.instanceStates.includes("firing"));
  assert.ok(r.steps.length >= 14 && r.steps.every((s) => s.ok), JSON.stringify(r.steps.filter((s) => !s.ok)));
});

test("at the default level (standard) the same person is told up front why nothing can be approved yet", async () => {
  const r = await runSetupPerson({ level: "standard" });
  assert.equal(r.outcome, "refused-up-front");
  assert.ok(r.steps.at(-1).ok && /step_up_required/.test(r.steps.at(-1).note));
});

// A test cleanup removes only a directory this test made itself (mkdtemp, held in a variable, with its own prefix). Never a path read from a command line, an
// argv slot or any other outside input: `removeOwned` refuses anything that is not strictly inside the root the test made (and a root without the prefix).
const OWN_PREFIX = "nebula-setup-person-test-";
/** Remove a root this test made with mkdtemp: asserts the prefix and the parent before the recursive remove. */
function rmOwnRoot(dir) {
  const d = resolve(dir);
  if (!basename(d).startsWith("nebula-setup-person-") || dirname(d) !== resolve(tmpdir())) throw new Error("refusing to remove a directory this test did not make: " + dir);
  rmSync(d, { recursive: true, force: true });
}
export function removeOwned(path, ownRoot) {
  const root = resolve(ownRoot), target = resolve(path);
  if (!basename(root).startsWith(OWN_PREFIX) || dirname(root) !== resolve(tmpdir()) || !target.startsWith(root + sep)) throw new Error("refusing to remove a path this test did not make: " + path);
  rmSync(target, { recursive: true, force: true });
}

test("the cleanup guard removes nothing outside the directory the test made", () => {
  const own = mkdtempSync(join(tmpdir(), OWN_PREFIX)), other = mkdtempSync(join(tmpdir(), "nebula-setup-person-other-"));
  try {
    writeFileSync(join(other, "keep"), "x");
    assert.throws(() => removeOwned(other, own), /refusing/); // a path outside the root
    assert.throws(() => removeOwned(own, own), /refusing/); // the root itself is not "inside"
    assert.throws(() => removeOwned(join(own, "..", basename(other)), own), /refusing/); // a dot dot escape
    assert.throws(() => removeOwned(join(other, "x"), other), /refusing/); // a root without the prefix
    assert.ok(existsSync(join(other, "keep")), "nothing outside was removed");
    mkdirSync(join(own, "inner"));
    removeOwned(join(own, "inner"), own);
    assert.ok(!existsSync(join(own, "inner")));
  } finally { rmOwnRoot(own); rmOwnRoot(other); } // both made by this test
});

// R120-04: a plain kill (SIGTERM, SIGINT) of the drill stops the server it started and removes its data directory (no orphan, no leftover files).
// The drill runs with TMPDIR set to a directory this test made, so its data directory and binary directory are inside it and the test removes only that one.
for (const signal of ["SIGTERM", "SIGINT"]) {
  test(`a ${signal} stops the server and removes the data directory`, async () => {
    const script = fileURLToPath(new URL("../../scripts/drill.mjs", import.meta.url));
    const own = mkdtempSync(join(tmpdir(), OWN_PREFIX));
    const child = spawn(process.execPath, [script, "setup-person"], { stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, TMPDIR: own } });
    let out = "";
    child.stdout.on("data", (d) => (out += d));
    child.stderr.on("data", (d) => (out += d));
    const exited = new Promise((r) => child.once("exit", (code, sig) => r({ code, sig })));
    let serverPid = 0;
    try {
      for (let i = 0; i < 1200 && !out.includes("one-time setup token"); i++) await new Promise((r) => setTimeout(r, 100));
      assert.ok(out.includes("one-time setup token"), "the server came up: " + out.slice(-300));
      serverPid = Number(/the server was started \(pid (\d+)\)/.exec(out)?.[1] ?? 0); // the drill says which server it started: no pgrep, no /proc
      assert.ok(serverPid > 0, "found the server process");
      const dirs = () => readdirSync(own).filter((n) => n.startsWith("nebula-ui-"));
      assert.ok(dirs().length >= 1, "the data directory exists (inside the test's own temp directory) while it runs");
      child.kill(signal);
      const r = await Promise.race([exited, new Promise((res) => setTimeout(() => res("timeout"), 30000))]);
      assert.notEqual(r, "timeout", "the drill exits after the signal");
      assert.equal(r.code, 130, JSON.stringify(r));
      let alive = true;
      try { process.kill(serverPid, 0); } catch { alive = false; }
      assert.ok(!alive, "the server is gone");
      assert.deepEqual(readdirSync(own), [], "the data directory and the binary directory are removed");
    } finally { // only what this test started and made
      if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
      if (serverPid) { try { process.kill(serverPid, "SIGKILL"); } catch { /* gone */ } }
      rmOwnRoot(own); // `own` is the mkdtemp result above
    }
  });
}

// R121-02: a pid is signalled only when it is still the very child this process started (same parent). A reused pid, a process of another parent or no /proc says "not mine".
test("ownChildStart accepts only a child of this process", () => {
  const stat = (ppid, start, comm = "nebula") => `4242 (${comm}) S ${ppid} 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 5 0 ${start} 1000 100 18446744073709551615`;
  assert.equal(ownChildStart(4242, () => stat(77, "123456"), 77), "123456");
  assert.equal(ownChildStart(4242, () => stat(78, "123456"), 77), "", "another parent");
  assert.equal(ownChildStart(4242, () => stat(77, "123456", "a b) S 1 (c"), 77), "123456", "a name with spaces and brackets does not confuse it");
  assert.equal(ownChildStart(4242, () => { throw new Error("ENOENT"); }, 77), "", "gone, or no /proc");
  assert.equal(ownChildStart(process.pid), "", "this process is not its own child");
});

// R121-02: the Go build is interruptible. A fake `go` (in a directory this test made, first on PATH while the test runs) that would run for a minute is stopped when the signal aborts.
test("buildBinary stops its Go build when aborted", { timeout: 60000 }, async () => {
  const own = mkdtempSync(join(tmpdir(), OWN_PREFIX));
  const oldPath = process.env.PATH, oldBin = process.env.NEBULA_BIN;
  try {
    writeFileSync(join(own, "go"), `#!/bin/sh\necho $$ > "${join(own, "go.pid")}"\nexec sleep 60\n`, { mode: 0o755 });
    process.env.PATH = own + ":" + oldPath;
    delete process.env.NEBULA_BIN;
    const ac = new AbortController();
    const done = buildBinary(own, { signal: ac.signal }).then(() => "built", (e) => e.message);
    for (let i = 0; i < 600 && !existsSync(join(own, "go.pid")); i++) await new Promise((r) => setTimeout(r, 100));
    assert.ok(existsSync(join(own, "go.pid")), "the fake go started");
    const t = Date.now();
    ac.abort();
    assert.equal(await done, "the build was stopped");
    assert.ok(Date.now() - t < 5000, "stopped at once, not after the minute");
    let alive = true;
    try { process.kill(Number(readFileSync(join(own, "go.pid"), "utf8")), 0); } catch { alive = false; }
    assert.ok(!alive, "the go process is gone");
  } finally {
    process.env.PATH = oldPath;
    if (oldBin !== undefined) process.env.NEBULA_BIN = oldBin;
    rmOwnRoot(own); // `own` is the mkdtemp result above
  }
});
