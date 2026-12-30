// X25.p16-4: the setup-person drill on the real binary, test mode OFF, a first administrator with only `admin`. It fails if the admin-only path of a real server breaks
// (the job that is created "Needs approval", an identity that cannot query, a lost author right, a refusal that is not explained).
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, rmSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import { join, resolve, basename, dirname, sep } from "node:path";
import { runSetupPerson } from "../../scripts/drill/setup-person.mjs";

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
  } finally { rmSync(own, { recursive: true, force: true }); rmSync(other, { recursive: true, force: true }); } // both made by this test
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
      // the server is the child of the drill whose command line has `serve --home`; the drill may also have an esbuild child. Read only, nothing is removed by this
      for (const pid of execFileSync("pgrep", ["-P", String(child.pid)]).toString().trim().split("\n").map(Number)) {
        const argv = readFileSync(`/proc/${pid}/cmdline`, "utf8").split("\0");
        if (argv.includes("serve") && argv.includes("--home")) serverPid = pid;
      }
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
      rmSync(own, { recursive: true, force: true }); // `own` is the mkdtemp result above
    }
  });
}
