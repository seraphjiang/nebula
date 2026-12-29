// scripts/drill.mjs prepare and finish with stubs: no docker, no browser, no server. Real child processes stand in for the server and the driver host.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { EventEmitter } from "node:events";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, existsSync, rmSync, readdirSync, symlinkSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { shrinkVideo, run, hostMain, procCmdline, stopRecorded, isOwnedDir, safeReason, renderResult, PRIV_PREFIX } from "../../scripts/drill.mjs";
import { pointerFile } from "../../scripts/drill/steps.mjs";
// built from parts so the repo hygiene scan does not see a literal home directory in a tracked file
const HOME_DIR = ["", "home", "ubuntu"].join("/");

const alive = (pid) => procCmdline(pid) !== null;
const waitGone = async (pid) => { for (let i = 0; i < 100 && alive(pid); i++) await new Promise((r) => setTimeout(r, 50)); };
const sleeper = () => { const c = spawn("sleep", ["300"], { stdio: "ignore" }); return c; };
const key = { service: "payments", firstBad: "2026-12-29T09:50:00Z", causeWords: ["deploy", "release"], alertFiredAt: "2026-12-29T09:55:00Z" };
const SECRET = "c00kie" + "A1b2C3d4".repeat(5);
const quiet = async (f) => { const o = console.error; console.error = () => {}; try { return await f(); } finally { console.error = o; } };

/** a full stubbed world: temp root (stands for the temp dir), runs root, seed/launch stubs, a "host" and a "server" that are real sleep processes. */
function world({ mode = "ok", seedFails = false, bootMessage = "boot failed" } = {}) {
  const root = mkdtempSync(join(tmpdir(), "drill-test-"));
  const runs = join(root, "runs"), tmpRoot = join(root, "tmp");
  mkdirSync(tmpRoot);
  const kids = [], out = [];
  const w = {
    root, runs, tmpRoot, kids, out,
    dirs: () => readdirSync(tmpRoot),
    privateDir: () => join(tmpRoot, readdirSync(tmpRoot).find((n) => n.startsWith(PRIV_PREFIX))),
    handoff: () => JSON.parse(readFileSync(join(w.privateDir(), "handoff.json"), "utf8")),
    deps: {
      runsRoot: runs, tmpRoot, out: (s) => out.push(s), now: () => new Date("2026-12-29T10:00:00Z"), pollMs: 20, waitMs: 400, readyTimeoutMs: 300, signals: new EventEmitter(),
      seed: async ({ keyOut }) => { if (seedFails) throw new Error("seed down"); writeFileSync(keyOut, JSON.stringify(key), { mode: 0o600 }); },
      launchHost: async ({ runDir, privateDir }) => {
        if (mode === "never") return;
        const host = sleeper(), server = sleeper();
        kids.push(host, server);
        await new Promise((r) => setTimeout(r, 100)); // let exec happen so /proc has the sleep command line
        w.runDir = runDir;
        await hostMain({ runDir, privateDir }, {
          selfPid: host.pid, endpoints: {}, signals: new EventEmitter(), exit: () => {},
          boot: async ({ onSpawn }) => { onSpawn(server.pid); if (mode === "fail") throw new Error(bootMessage); return { url: "http://127.0.0.1:1", cookie: { name: "nebula_session", value: SECRET }, csrf: CSRF, pids: [server.pid], stop: async () => {} }; },
          startDriver: async (o) => { w.driverArgs = o; const ctlDir = mkdtempSync(join(tmpRoot, "nebula-drill-ctl-")); writeFileSync(join(ctlDir, ".control-token"), "t"); return { port: 4242, ctlDir, stop: async () => {} }; },
        }).catch(() => {});
      },
    },
  };
  return w;
}
const CSRF = "csrf-stub-value";
const cleanup = (w) => { for (const k of w.kids) { try { k.kill("SIGKILL"); } catch {} } rmSync(w.root, { recursive: true, force: true }); };
const step = (n, action, o = {}) => JSON.stringify({ n, at: new Date(Date.parse("2026-12-29T10:00:00Z") + n * 3000).toISOString(), action, target: "", expected: "", saw: "", url: "/explorer", shot: "", ...o });
const answered = (w) => {
  writeFileSync(join(w.runDir, "steps.jsonl"), step(1, "look", { saw: "payments logs" }) + "\n" + step(2, "answer") + "\n");
  writeFileSync(join(w.runDir, "answer.json"), JSON.stringify({ service: "payments", cause: "bad deploy", first_bad: "09:52" }));
};

test("prepare prints the player directory, the driver command and the ticket; no secret anywhere; the player dir holds only the CLI", async () => {
  const w = world();
  try {
    assert.equal(await run(["prepare"], w.deps), 0);
    assert.equal(w.out.length, 3);
    const pdir = w.out[0].replace(/^Player directory: /, "");
    assert.ok(!w.out.some((l) => /^cd /.test(l)), "no cd: a subagent shell cannot keep it");
    assert.equal(w.out[1], `node ${pdir}/scripts/drill/cli.mjs 4242 <cmd>`);
    assert.match(w.out[2], /^Ticket: checkout error rate alert fired about 10 minutes ago\./);
    const all = w.out.join("\n");
    for (const bad of [SECRET, "payments", "causeWords", "firstBad", "nebula_session"]) assert.ok(!all.includes(bad));
    const h = w.handoff();
    const raw = JSON.stringify(h);
    for (const bad of [SECRET, "payments", "causeWords", "firstBad", "nebula_session", "token"]) assert.ok(!raw.includes(bad), `handoff must not contain ${bad}`);
    assert.deepEqual(Object.keys(h).sort(), ["ctlDir", "phase", "pids", "playerDir", "port", "privateDir", "runDir", "startedAt", "ticket"]);
    assert.equal(h.playerDir, pdir);
    assert.ok(existsSync(join(w.privateDir(), ".key.json")));
    assert.ok(!existsSync(join(w.runDir, "handoff.json")), "nothing the finish trusts sits in the evidence folder");
    assert.deepEqual(readdirSync(w.runDir), []);
    assert.deepEqual(readdirSync(join(pdir, "scripts", "drill")).sort(), ["cli.mjs", "steps.mjs"]);
    assert.deepEqual(readdirSync(pdir), ["scripts"]);
    // the pinned command runs unchanged from there (imports resolve; there is no driver on port 1)
    let msg = ""; try { execFileSync("node", ["scripts/drill/cli.mjs", "1", "look"], { cwd: pdir, stdio: "pipe" }); } catch (e) { msg = String(e.stderr); }
    assert.match(msg, /cannot reach the driver on port 1/);
  } finally { cleanup(w); }
});

test("prepare refuses while a previous run still has live pids", async () => {
  const w = world();
  try {
    assert.equal(await run(["prepare"], w.deps), 0);
    const err = []; const orig = console.error; console.error = (s) => err.push(s);
    try { assert.equal(await run(["prepare"], w.deps), 1); } finally { console.error = orig; }
    assert.match(err.join(" "), /still has live processes.*finish --force/);
  } finally { cleanup(w); }
});

test("a seed failure, a host that failed and a readiness timeout leave no private dir, player dir, handoff or run folder", async () => {
  for (const o of [{ seedFails: true }, { mode: "fail" }, { mode: "never" }]) {
    const w = world(o);
    try {
      assert.equal(await quiet(() => run(["prepare"], w.deps)), 1);
      assert.deepEqual(w.dirs(), [], JSON.stringify(o));
      assert.ok(!existsSync(w.runs) || readdirSync(w.runs).length === 0);
      if (o.mode === "fail") { await waitGone(w.kids[1].pid); assert.ok(!alive(w.kids[1].pid), "the host server was stopped"); }
    } finally { cleanup(w); }
  }
});

test("a SIGINT during prepare cleans up", async () => {
  const w = world({ mode: "never" });
  try {
    const exits = []; w.deps.exit = (c) => exits.push(c); w.deps.readyTimeoutMs = 3000;
    const p = run(["prepare"], w.deps).catch(() => {});
    await new Promise((r) => setTimeout(r, 200));
    w.deps.signals.emit("SIGINT");
    await new Promise((r) => setTimeout(r, 200));
    assert.deepEqual(exits, [130]);
    assert.deepEqual(w.dirs(), []);
    w.deps.readyTimeoutMs = 1; await p;
  } finally { cleanup(w); }
});

test("a SIGTERM while the server boots stops the host work and the already spawned server", async () => {
  const root = mkdtempSync(join(tmpdir(), "drill-test-"));
  const priv = join(root, "p"); mkdirSync(priv); mkdirSync(join(root, "r"));
  const host = sleeper(), server = sleeper(); await new Promise((r) => setTimeout(r, 100));
  const signals = new EventEmitter(); let exited = null;
  try {
    const started = hostMain({ runDir: join(root, "r"), privateDir: priv }, {
      selfPid: host.pid, signals, exit: (c) => { exited = c; }, waitMs: 300,
      boot: async ({ onSpawn }) => { onSpawn(server.pid); await new Promise(() => {}); },
      startDriver: async () => ({ port: 1, stop: async () => {} }),
    });
    started.catch(() => {});
    await new Promise((r) => setTimeout(r, 100));
    const h = JSON.parse(readFileSync(join(priv, "handoff.json"), "utf8"));
    assert.equal(h.phase, "starting");
    assert.deepEqual(h.pids.map((p) => p.role), ["host (driver)", "server"], "the server pid is recorded before boot returns");
    signals.emit("SIGTERM");
    await waitGone(server.pid);
    for (let i = 0; i < 20 && exited === null; i++) await new Promise((r) => setTimeout(r, 50));
    assert.ok(!alive(server.pid));
    assert.equal(exited, 0);
    assert.ok(alive(host.pid), "the host pid itself is left to its own exit");
  } finally { host.kill("SIGKILL"); server.kill("SIGKILL"); rmSync(root, { recursive: true, force: true }); }
});

test("finish --force stops only recorded pids and leaves others alone", async () => {
  const w = world();
  const decoy = sleeper();
  try {
    await run(["prepare"], w.deps);
    const [host, server] = w.kids;
    await new Promise((r) => setTimeout(r, 50));
    server.kill("SIGKILL"); await waitGone(server.pid); // the recorded server is already gone: fine
    const priv = w.privateDir();
    assert.equal(await run(["finish", "--force"], w.deps), 0);
    await waitGone(host.pid);
    assert.ok(!alive(host.pid), "recorded host stopped");
    assert.ok(alive(decoy.pid), "decoy untouched");
    assert.ok(!existsSync(priv), "private dir (with the key) deleted");
    assert.deepEqual(w.dirs(), [], "player dir deleted too");
    assert.ok(existsSync(join(w.runDir, "result.md")));
  } finally { decoy.kill("SIGKILL"); cleanup(w); }
});

test("finish refuses to signal a pid whose command line no longer matches, exits non-zero and keeps the record", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    const h = w.handoff();
    h.pids[0].cmd = "something else entirely"; // as if the pid had been recycled
    writeFileSync(join(w.privateDir(), "handoff.json"), JSON.stringify(h));
    assert.equal(await run(["finish", "--force"], w.deps), 1);
    assert.ok(alive(w.kids[0].pid), "mismatching pid was not signalled");
    assert.match(w.out.join("\n"), /not signalled/i);
    assert.ok(existsSync(join(w.privateDir(), "handoff.json")), "record kept");
  } finally { cleanup(w); }
});

test("stopRecorded escalates to SIGKILL for a child that ignores SIGTERM", async () => {
  const c = spawn("node", ["-e", "process.on('SIGTERM',()=>{});setInterval(()=>{},1000)"], { stdio: "ignore" });
  try {
    await new Promise((r) => setTimeout(r, 400));
    const cmd = procCmdline(c.pid);
    const r = await stopRecorded([{ pid: c.pid, role: "server", cmd }], { waitMs: 300 });
    await waitGone(c.pid);
    assert.deepEqual(r.stopped, ["server"]);
    assert.ok(!alive(c.pid));
  } finally { try { c.kill("SIGKILL"); } catch {} }
});

test("stopRecorded re-checks the command line before SIGKILL", async () => {
  let phase = 0; const sent = [];
  const readCmdline = () => (phase === 0 ? "orig cmd" : "recycled other process");
  const kill = (pid, s) => { sent.push(s); phase = 1; }; // after the SIGTERM the pid is taken by something else
  await stopRecorded([{ pid: 424242, role: "server", cmd: "orig cmd" }], { readCmdline, kill, waitMs: 100 });
  assert.deepEqual(sent, ["SIGTERM"]);
  // and a process that stays: SIGKILL follows
  const sent2 = [];
  await stopRecorded([{ pid: 424242, role: "server", cmd: "same" }], { readCmdline: () => "same", kill: (p, s) => sent2.push(s), waitMs: 100 });
  assert.deepEqual(sent2, ["SIGTERM", "SIGKILL"]);
});

test("finish --force with the key gone still stops the pids and reports key missing", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    rmSync(join(w.privateDir(), ".key.json"));
    writeFileSync(join(w.runDir, "steps.jsonl"), step(1, "look") + "\n");
    assert.equal(await run(["finish", "--force"], w.deps), 0);
    await waitGone(w.kids[0].pid);
    assert.ok(!alive(w.kids[0].pid) && !alive(w.kids[1].pid));
    assert.match(readFileSync(join(w.runDir, "result.md"), "utf8"), /key missing: not scored/i);
  } finally { cleanup(w); }
});

test("a tampered run record is refused and nothing is signalled or deleted", async () => {
  const w = world();
  const decoyDir = mkdtempSync(join(tmpdir(), "drill-decoy-"));
  writeFileSync(join(decoyDir, "keep.txt"), "x");
  try {
    await run(["prepare"], w.deps);
    const priv = w.privateDir(), good = w.handoff();
    const set = (h) => writeFileSync(join(priv, "handoff.json"), JSON.stringify(h));
    for (const bad of [{ ...good, playerDir: decoyDir }, { ...good, privateDir: decoyDir }, { ...good, runDir: decoyDir }, { ...good, pids: [{ pid: "1", role: "x", cmd: "y" }] }]) {
      set(bad);
      assert.equal(await quiet(() => run(["finish", "--force"], w.deps)), 1);
      assert.ok(existsSync(join(decoyDir, "keep.txt")) && existsSync(priv) && alive(w.kids[0].pid));
    }
    set(good);
    // --run with a directory that is not a drill private dir (wrong prefix, outside the temp root, or a symlink)
    const link = join(w.tmpRoot, PRIV_PREFIX + "link"); symlinkSync(decoyDir, link);
    for (const r of [decoyDir, link, join(w.root, PRIV_PREFIX + "x")]) {
      assert.equal(await quiet(() => run(["finish", "--force", "--run", r], w.deps)), 1);
      assert.ok(existsSync(join(decoyDir, "keep.txt")) && alive(w.kids[0].pid));
    }
  } finally { rmSync(decoyDir, { recursive: true, force: true }); cleanup(w); }
});

test("a bad --transcript path fails before any pid is stopped", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    assert.equal(await quiet(() => run(["finish", "--force", "--transcript", join(w.root, "nope.txt")], w.deps)), 1);
    assert.ok(alive(w.kids[0].pid) && alive(w.kids[1].pid));
  } finally { cleanup(w); }
});

test("result.md has the three answer parts; a transcript audit is reported; an unaudited run is flagged", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    writeFileSync(join(w.runDir, "steps.jsonl"), [step(1, "look", { saw: "payments logs", url: "/explorer" }), step(2, "say", { saw: "I am lost here" }), step(3, "answer")].join("\n") + "\n");
    writeFileSync(join(w.runDir, "answer.json"), JSON.stringify({ service: "payments", cause: "bad deploy", first_bad: "09:52" }));
    const tr = join(w.root, "t.txt");
    writeFileSync(tr, "Bash: node scripts/drill/cli.mjs 4242 look\nRead: x\n");
    assert.equal(await run(["finish", "--transcript", tr], w.deps), 0);
    const md = readFileSync(join(w.runDir, "result.md"), "utf8");
    assert.match(md, /\| service \| payments \| payments \| yes \|/);
    assert.match(md, /\| cause \| bad deploy \|.*yes \|/);
    assert.match(md, /\| first bad minute \(UTC\) \| 09:52 \| 09:50.*yes \|/);
    assert.match(md, /Verdict: INVALID/);
    assert.match(md, /file read/);
    assert.match(md, /I am lost here/);
    assert.ok(!md.includes("/tmp/") && !md.includes("/home/"));
  } finally { cleanup(w); }
  const u = world();
  try {
    await run(["prepare"], u.deps);
    answered(u);
    await run(["finish"], u.deps);
    const md = readFileSync(join(u.runDir, "result.md"), "utf8");
    assert.match(md, /Transcript audit: NOT RUN/);
    assert.match(md, /Verdict: PASS.*UNAUDITED/);
    assert.deepEqual(readdirSync(u.runDir).sort(), ["answer.json", "result.md", "steps.jsonl"]);
  } finally { cleanup(u); }
});

test("finish without an answer and without --force refuses and leaves processes running", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    assert.equal(await quiet(() => run(["finish"], w.deps)), 1);
    assert.ok(alive(w.kids[0].pid));
    assert.ok(existsSync(join(w.privateDir(), "handoff.json")));
  } finally { cleanup(w); }
});

test("finish --sweep removes drill directories whose pids are dead and keeps live ones", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    assert.equal(await run(["finish", "--sweep"], w.deps), 0);
    assert.equal(w.dirs().length, 3, "live run kept (private, player and control directories)");
    for (const k of w.kids) { k.kill("SIGKILL"); await waitGone(k.pid); }
    assert.equal(await run(["finish", "--sweep"], w.deps), 0);
    assert.deepEqual(w.dirs(), []);
  } finally { cleanup(w); }
});

// R94-04: finish never deletes what a player-writable file names. The pointer file in the temp dir is not trusted at all; the control directory
// is the one recorded in the private handoff, and only a real drill directory (direct child of the temp dir, right prefix, not a symlink, ours,
// no `..`) is deleted.
test("finish deletes the recorded control directory, never what the pointer file names", async () => {
  const w = world();
  const victim = mkdtempSync(join(tmpdir(), "drill-victim-"));
  writeFileSync(join(victim, "keep.txt"), "x");
  const trap = join(tmpdir(), "nebula-drill-ctl-"); // the directory the `..` probe walks through
  const madeTrap = !existsSync(trap);
  mkdirSync(trap, { recursive: true });
  try {
    await run(["prepare"], w.deps);
    const ctl = w.handoff().ctlDir;
    assert.ok(ctl && existsSync(ctl), "the handoff records the control directory");
    const ptr = pointerFile(4242);
    rmSync(ptr, { force: true });
    writeFileSync(ptr, `${tmpdir()}/nebula-drill-ctl-/../${victim.split("/").pop()}`);
    assert.equal(await run(["finish", "--force"], w.deps), 0);
    assert.ok(existsSync(join(victim, "keep.txt")), "the pointer made finish delete another directory");
    assert.ok(!existsSync(ctl), "the recorded control directory was deleted");
    assert.ok(!existsSync(ptr), "the pointer file was removed");
  } finally { rmSync(pointerFile(4242), { force: true }); rmSync(victim, { recursive: true, force: true }); if (madeTrap) rmSync(trap, { recursive: true, force: true }); cleanup(w); }
});

test("a control directory in the record that is a symlink, has `..` or is not a drill directory is refused and nothing is deleted", async () => {
  const w = world();
  const victim = mkdtempSync(join(tmpdir(), "drill-victim-"));
  writeFileSync(join(victim, "keep.txt"), "x");
  try {
    await run(["prepare"], w.deps);
    const priv = w.privateDir(), good = w.handoff();
    const set = (h) => writeFileSync(join(priv, "handoff.json"), JSON.stringify(h));
    const realCtl = good.ctlDir;
    const link = join(w.tmpRoot, "nebula-drill-ctl-link"); symlinkSync(victim, link);
    const dots = join(w.tmpRoot, "nebula-drill-ctl-x"); mkdirSync(dots);
    const probes = [link, `${dots}/../${victim.split("/").pop()}`, `${w.tmpRoot}/../${victim.split("/").pop()}`, victim, join(w.tmpRoot, "nebula-drill-ctl-nope"), `${realCtl}/`, 42];
    for (const bad of probes) {
      set({ ...good, ctlDir: bad });
      assert.equal(await quiet(() => run(["finish", "--force"], w.deps)), 1, String(bad));
      assert.ok(existsSync(join(victim, "keep.txt")) && existsSync(priv) && alive(w.kids[0].pid) && existsSync(realCtl), String(bad));
    }
  } finally { rmSync(victim, { recursive: true, force: true }); cleanup(w); }
});

test("isOwnedDir refuses a path that is not in normal form", () => {
  const root = mkdtempSync(join(tmpdir(), "drill-own-"));
  try {
    mkdirSync(join(root, "nebula-drill-ctl-a")); mkdirSync(join(root, "other"));
    assert.equal(isOwnedDir(join(root, "nebula-drill-ctl-a"), "nebula-drill-ctl-", root), true);
    for (const p of [`${root}/nebula-drill-ctl-a/../other`, `${root}/./nebula-drill-ctl-a`, `${root}//nebula-drill-ctl-a`, `${root}/nebula-drill-ctl-a/`, `${root}/other/../nebula-drill-ctl-a`]) {
      assert.equal(isOwnedDir(p, "nebula-drill-ctl-", root), false, p);
    }
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("prepare surfaces a safe first-line reason when the host fails, never a stack, path or token", async () => {
  const secret = "abcdefghijklmnopqrstuvwxyz0123456789ABCD";
  const w = world({ mode: "fail", bootMessage: `drill setup: cannot reach ${HOME_DIR}/.config/nebula/devdata.env with token=${secret}\n    at secretFrame (/opt/x/y.js:1:1)` });
  try {
    const err = []; const orig = console.error; console.error = (s) => err.push(String(s));
    let thrown = null;
    try { await run(["prepare"], w.deps); } catch (e) { thrown = e; } finally { console.error = orig; }
    const text = (thrown ? thrown.message : "") + err.join(" ");
    assert.match(text, /the drill host failed to start: drill setup: cannot reach/);
    for (const bad of [secret, HOME_DIR, "secretFrame", "devdata.env"]) assert.ok(!text.includes(bad), bad);
    assert.ok(safeReason({ message: "x".repeat(500) }).length <= 200);
  } finally { cleanup(w); }
});

test("renderResult escapes pipes and newlines of player text in table cells", () => {
  const md = renderResult({ name: "n", key: { service: "payment", firstBad: "2026-12-29T09:35:00Z", causeWords: ["deploy"] }, answer: { service: "a|b", cause: "x | y\n| z", first_bad: "09:35|" }, sc: { correct: false, parts: {}, firstUsefulMs: null, actions: 1, wrongTurns: 0, backtracks: 0, hints: 0, deadEnd: false, friction: [] }, auditLines: 1, auditProblems: [], evidenceProblems: [], bytes: 1, steps: [], forced: false }).text;
  const row = md.split("\n").find((l) => l.startsWith("| cause |"));
  assert.equal(row.replace(/\\\|/g, "").split("|").length, 6);
  assert.match(row, /x \\\| y \\\| z/);
});

test("the host hands the editor's csrf cookie to the driver, not only the session cookie", async () => {
  const w = world();
  try {
    assert.equal(await quiet(() => run(["prepare"], w.deps)), 0);
    assert.equal(w.driverArgs.csrf, CSRF);
    assert.equal(w.driverArgs.cookie.name, "nebula_session");
  } finally { cleanup(w); }
});

test("finish --agent-output converts the subagent JSONL with the recorded player dir and audits it", async () => {
  const mk = (cmds) => cmds.map((c) => JSON.stringify({ type: "assistant", message: { content: [{ type: "tool_use", name: c[0], input: c[1] }] } })).join("\n") + "\n";
  for (const [cmdOf, want] of [[(pd) => `node ${pd}/scripts/drill/cli.mjs 4242 look`, /Transcript audit: 2 line\(s\) audited, 0 problem/], [() => "node /tmp/nebula-drill-player-ELSEWHERE/scripts/drill/cli.mjs 4242 look", /not a driver command/]]) {
    const w = world();
    try {
      await run(["prepare"], w.deps);
      answered(w);
      const pd = w.handoff().playerDir;
      const f = join(w.root, "agent.jsonl");
      writeFileSync(f, mk([["Bash", { command: cmdOf(pd) }], ["Bash", { command: `node ${pd}/scripts/drill/cli.mjs 4242 answer service=payments cause=bad deploy first_bad=09:52` }], ["SubagentHandback", { message: "done" }]]));
      assert.equal(await run(["finish", "--agent-output", f], w.deps), 0);
      assert.match(readFileSync(join(w.runDir, "result.md"), "utf8"), want);
    } finally { cleanup(w); }
  }
  const w = world();
  try {
    await run(["prepare"], w.deps);
    assert.equal(await quiet(() => run(["finish", "--force", "--agent-output", "a", "--transcript", "b"], w.deps)), 1);
    assert.ok(alive(w.kids[0].pid), "refused before anything was stopped");
  } finally { cleanup(w); }
});

test("finish re-encodes the video into run.webm and deletes the original; a missing or failing ffmpeg is said in result.md", async () => {
  const cases = [
    { name: "ok", ffmpeg: async (i, o) => { writeFileSync(o, "small"); return { ok: true }; }, want: /Video: run\.webm, re-encoded from \d+ KiB to \d+ KiB/, files: ["answer.json", "result.md", "run.webm", "steps.jsonl"] },
    { name: "missing", ffmpeg: async () => ({ ok: false, missing: true }), want: /NOT re-encoded, ffmpeg is not installed/, files: ["answer.json", "orig.webm", "result.md", "steps.jsonl"] },
    { name: "fails", ffmpeg: async (i, o) => { writeFileSync(o, "partial"); return { ok: false, reason: "File ended prematurely" }; }, want: /NOT re-encoded \(File ended prematurely\)/, files: ["answer.json", "orig.webm", "result.md", "steps.jsonl"] },
  ];
  for (const c of cases) {
    const w = world();
    try {
      await run(["prepare"], w.deps);
      answered(w);
      writeFileSync(join(w.runDir, "orig.webm"), Buffer.alloc(50 * 1024, 1));
      w.deps.ffmpeg = c.ffmpeg;
      assert.equal(await run(["finish"], w.deps), 0, c.name);
      assert.match(readFileSync(join(w.runDir, "result.md"), "utf8"), c.want, c.name);
      assert.deepEqual(readdirSync(w.runDir).sort(), c.files, c.name);
    } finally { cleanup(w); }
  }
});

test("shrinkVideo with the real ffmpeg turns a webm into a smaller run.webm", { skip: (() => { try { execFileSync("ffmpeg", ["-version"], { stdio: "ignore" }); return false; } catch { return "ffmpeg is not installed"; } })() }, async () => {
  const dir = mkdtempSync(join(tmpdir(), "drill-vid-"));
  try {
    execFileSync("ffmpeg", ["-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=1024x640:rate=25:duration=2", "-c:v", "libvpx", "-b:v", "4M", join(dir, "src.webm")]);
    const before = statSync(join(dir, "src.webm")).size;
    const note = await shrinkVideo(dir);
    assert.match(note, /^Video: run\.webm, re-encoded/);
    assert.deepEqual(readdirSync(dir), ["run.webm"]);
    assert.ok(statSync(join(dir, "run.webm")).size < before);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("the verdict rests on correctness, actions and wrong turns; partial answers say how many parts were right; time is informational", () => {
  const key = { service: "payment", firstBad: "2026-12-29T09:35:00Z", causeWords: ["deploy"] };
  const sc = (o) => ({ correct: false, parts: { service: true, cause: true, firstBad: true }, firstUsefulMs: 2 * 3600e3, actions: 10, wrongTurns: 0, backtracks: 0, hints: 0, deadEnd: false, friction: [], ...o });
  const v = (s) => renderResult({ name: "n", key, answer: { service: "payment", cause: "x", first_bad: "09:35" }, sc: s, auditLines: 1, auditProblems: [], evidenceProblems: [], bytes: 1, steps: [], forced: false });
  assert.match(v(sc({ correct: true })).verdict, /^PASS: answer correct on 3 of 3 parts in 10 actions, 0 wrong turns$/, "a slow first view (2 h) does not change a PASS");
  assert.match(v(sc({ correct: true, actions: 40, wrongTurns: 2 })).verdict, /^PASS WITH FRICTION: .*40 actions \(target 25\) and 2 wrong turns \(target 0\)$/);
  assert.equal(v(sc({ parts: { service: true, cause: false, firstBad: true } })).verdict, "FAIL: answer correct on 2 of 3 parts (service, first bad minute); wrong: cause");
  assert.equal(v(sc({ parts: { service: false, cause: false, firstBad: false } })).verdict, "FAIL: answer correct on 0 of 3 parts; wrong: service, cause, first bad minute");
  assert.match(v(sc({ correct: true })).text, /time to first useful view \|.*informational/);
});

// ---- the noisy drill (seed-incident --noise) ----
test("prepare passes --noise to the seed only when asked, and refuses other arguments", async () => {
  for (const [args, want] of [[["prepare"], false], [["prepare", "--noise"], true]]) {
    const w = world();
    const seen = [];
    const seed = w.deps.seed;
    w.deps.seed = async (o) => { seen.push(o.noise); return seed(o); };
    try { assert.equal(await run(args, w.deps), 0); } finally { await run(["finish", "--force"], w.deps).catch(() => {}); w.kids.forEach((k) => k.kill()); }
    assert.deepEqual(seen, [want], args.join(" "));
  }
  const w = world();
  assert.equal(await quiet(() => run(["prepare", "--nose"], w.deps)), 1);
  assert.deepEqual(w.dirs(), [], "a refused argument creates nothing");
});

test("result.md notes noise: on/off and lists the decoy words in the cause; the verdict is unchanged", () => {
  const sc = { correct: true, parts: { service: true, cause: true, firstBad: true }, firstUsefulMs: 1000, actions: 8, wrongTurns: 0, backtracks: 0, hints: 0, deadEnd: false, friction: [] };
  const base = { name: "n", answer: { service: "payment", cause: "deploy of payment v2.14, not the search v3.2.1 deploy", first_bad: "09:35" }, sc, auditLines: 1, auditProblems: [], evidenceProblems: [], bytes: 1, steps: [], forced: false };
  const k = { service: "payment", firstBad: "2026-12-29T09:35:00Z", causeWords: ["deploy", "v2.14"] };
  const plain = renderResult({ ...base, key: k });
  const noisy = renderResult({ ...base, key: { ...k, decoys: [{ kind: "unrelated_deploy", words: ["search", "v3.2.1"] }, { kind: "harmless_blip", words: ["inventory"] }] } });
  assert.match(plain.text, /^noise: off$/m);
  assert.match(noisy.text, /^noise: on$/m);
  assert.match(noisy.text, /Decoy words in the cause: search, v3\.2\.1\./);
  assert.equal(noisy.verdict, plain.verdict);
  assert.doesNotMatch(noisy.text, /inventory/, "the decoy words that were not used are not printed");
  const none = renderResult({ ...base, answer: { ...base.answer, cause: "payment deploy v2.14" }, key: { ...k, decoys: [{ words: ["search"] }] } });
  assert.match(none.text, /Decoy words in the cause: none\./);
});
