// scripts/drill.mjs prepare and finish with stubs: no docker, no browser, no server. Real child processes stand in for the server and the driver host.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync, writeFileSync, readFileSync, existsSync, rmSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { run, hostMain, procCmdline } from "../../scripts/drill.mjs";

const alive = (pid) => procCmdline(pid) !== null;
const waitGone = async (pid) => { for (let i = 0; i < 60 && alive(pid); i++) await new Promise((r) => setTimeout(r, 100)); };
const sleeper = (tag) => { const c = spawn("sleep", ["300"], { stdio: "ignore" }); c.tag = tag; return c; };
const key = { service: "payments", firstBad: "2026-12-29T09:50:00Z", causeWords: ["deploy", "release"], alertFiredAt: "2026-12-29T09:55:00Z" };
const SECRET = "c00kie" + "A1b2C3d4".repeat(5);

/** a full stubbed world: runs root, stub seed/launch, a "host" and a "server" that are real sleep processes. */
function world() {
  const root = mkdtempSync(join(tmpdir(), "drill-test-"));
  const runs = join(root, "runs");
  const kids = [];
  const out = [];
  const w = {
    root, runs, kids, out,
    deps: {
      runsRoot: runs, out: (s) => out.push(s), now: () => new Date("2026-12-29T10:00:00Z"), pollMs: 20, waitMs: 400,
      seed: async ({ keyOut }) => writeFileSync(keyOut, JSON.stringify(key), { mode: 0o600 }),
      launchHost: async ({ runDir, privateDir }) => {
        const host = sleeper("host"), server = sleeper("server");
        kids.push(host, server);
        await new Promise((r) => setTimeout(r, 100)); // let exec happen so /proc has the sleep command line
        w.runDir = runDir; w.privateDir = privateDir;
        await hostMain({ runDir, privateDir }, {
          selfPid: host.pid, endpoints: {},
          boot: async () => ({ url: "http://127.0.0.1:1", cookie: { name: "nebula_session", value: SECRET }, pids: [server.pid], stop: async () => {} }),
          startDriver: async ({ outDir }) => { w.outDir = outDir; return { port: 4242, stop: async () => {} }; },
        });
      },
    },
  };
  return w;
}
const cleanup = (w) => { for (const k of w.kids) { try { k.kill("SIGKILL"); } catch {} } rmSync(w.root, { recursive: true, force: true }); if (w.privateDir) rmSync(w.privateDir, { recursive: true, force: true }); };
const step = (n, action, o = {}) => JSON.stringify({ n, at: new Date(Date.parse("2026-12-29T10:00:00Z") + n * 3000).toISOString(), action, target: "", expected: "", saw: "", url: "/explorer", shot: "", ...o });

test("prepare prints only the driver command and the ticket; handoff holds no cookie, token or key", async () => {
  const w = world();
  try {
    assert.equal(await run(["prepare"], w.deps), 0);
    assert.equal(w.out.length, 2);
    assert.match(w.out[0], /^node scripts\/drill\/cli\.mjs 4242 <cmd>$/);
    assert.match(w.out[1], /^Ticket: checkout error rate alert fired about 10 minutes ago\./);
    const raw = readFileSync(join(w.runDir, "handoff.json"), "utf8");
    for (const bad of [SECRET, "payments", "causeWords", "firstBad", "nebula_session", "token"]) assert.ok(!raw.includes(bad), `handoff must not contain ${bad}`);
    assert.deepEqual(Object.keys(JSON.parse(raw)).sort(), ["phase", "pids", "port", "privateDir", "startedAt", "ticket"]);
    assert.ok(existsSync(join(w.privateDir, ".key.json")));
    assert.ok(!w.runDir.startsWith(w.privateDir));
  } finally { cleanup(w); }
});

test("prepare refuses while a previous handoff lists live pids", async () => {
  const w = world();
  try {
    assert.equal(await run(["prepare"], w.deps), 0);
    const err = []; const orig = console.error; console.error = (s) => err.push(s);
    try { assert.equal(await run(["prepare"], w.deps), 1); } finally { console.error = orig; }
    assert.match(err.join(" "), /still has live processes.*finish --force/);
  } finally { cleanup(w); }
});

test("finish --force stops only recorded pids and leaves others alone", async () => {
  const w = world();
  const decoy = sleeper("decoy");
  try {
    await run(["prepare"], w.deps);
    const [host, server] = w.kids;
    await new Promise((r) => setTimeout(r, 50));
    server.kill("SIGKILL"); await waitGone(server.pid); // the recorded server is already gone: fine
    assert.ok(alive(decoy.pid));
    const privateDir = w.privateDir;
    assert.equal(await run(["finish", "--force"], w.deps), 0);
    await waitGone(host.pid);
    assert.ok(!alive(host.pid), "recorded host stopped");
    assert.ok(alive(decoy.pid), "decoy untouched");
    assert.ok(!existsSync(privateDir), "private dir (with the key) deleted");
    assert.ok(!existsSync(join(w.runDir, "handoff.json")));
    assert.ok(existsSync(join(w.runDir, "result.md")));
  } finally { decoy.kill("SIGKILL"); cleanup(w); }
});

test("finish refuses to signal a pid whose command line no longer matches", async () => {
  const w = world();
  try {
    await run(["prepare"], w.deps);
    const h = JSON.parse(readFileSync(join(w.runDir, "handoff.json"), "utf8"));
    h.pids[0].cmd = "something else entirely"; // as if the pid had been recycled
    writeFileSync(join(w.runDir, "handoff.json"), JSON.stringify(h));
    assert.equal(await run(["finish", "--force"], w.deps), 0);
    assert.ok(alive(w.kids[0].pid), "mismatching pid was not signalled");
    assert.match(w.out.join("\n"), /not signalled/i);
  } finally { cleanup(w); }
});

test("result.md has the three answer parts and flags an unaudited run; a transcript audit is reported", async () => {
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
    writeFileSync(join(u.runDir, "steps.jsonl"), step(1, "look", { saw: "payments logs" }) + "\n" + step(2, "answer") + "\n");
    writeFileSync(join(u.runDir, "answer.json"), JSON.stringify({ service: "payments", cause: "bad deploy", first_bad: "09:52" }));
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
    const orig = console.error; console.error = () => {};
    try { assert.equal(await run(["finish"], w.deps), 1); } finally { console.error = orig; }
    assert.ok(alive(w.kids[0].pid));
    assert.ok(existsSync(join(w.runDir, "handoff.json")));
  } finally { cleanup(w); }
});
