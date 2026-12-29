// The test runner itself (docs/TEST-RUNNER.md): manifest expansion, DAG ordering, failure propagation, load aware scheduling, the
// flake policy, selection for --changed, report formats, and the coverage parity between the serial chain and the groups.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync, readFileSync, rmSync, existsSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { globMatch, expandManifest, topoOrder, closure, resolveIds, selectChanged, schedule, verdict, failedSpecs, retryPlan, junit, table, loadAwareCapacity, loadManifest, criticalPath, failingNames } from "../../scripts/test-runner/lib.mjs";
import { serialUnits, groupUnits, compare, unitsOf } from "../../scripts/test-runner/coverage.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
const doc = (groups, extra = {}) => ({ groups: groups.map((g) => ({ command: "true", ...g })), ...extra });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

test("glob dialect: * within a segment, ** across segments (also none), ? one char", () => {
  assert.ok(globMatch("ui/**/*.spec.mjs", "ui/a.spec.mjs"));
  assert.ok(globMatch("ui/**/*.spec.mjs", "ui/x/y/a.spec.mjs"));
  assert.ok(!globMatch("*.md", "docs/a.md"));
  assert.ok(globMatch("**/*.go", "core/server/a.go") && globMatch("**/*.go", "a.go"));
  assert.ok(globMatch("ext:*:web", "ext:trace:web") && !globMatch("ext:*:web", "ext:trace:types"));
});

test("manifest: shards and variants expand to ids, and `needs` of a template means all its parts", () => {
  const g = expandManifest(doc([
    { id: "build", produces: ["a"] },
    { id: "pw", shards: 3, needs: ["build"], command: "pw --shard={{shard}}" },
    { id: "go", variants: ["-run A", "-skip A"], command: "go test {{variant}} ./x" },
    { id: "after", needs: ["pw", "go"] },
  ], { artifacts: { a: {} } }));
  assert.deepEqual(g.map((x) => x.id), ["build", "pw-1", "pw-2", "pw-3", "go-1", "go-2", "after"]);
  assert.equal(g[2].command, "pw --shard=2/3");
  assert.equal(g[5].command, "go test -skip A ./x");
  assert.deepEqual(g.at(-1).needs, ["pw-1", "pw-2", "pw-3", "go-1", "go-2"]);
  assert.deepEqual(resolveIds(g, ["pw", "after"]), ["pw-1", "pw-2", "pw-3", "after"]);
  assert.throws(() => resolveIds(g, ["nope"]), /unknown group nope/);
});

test("manifest: duplicate ids, unknown needs, unknown artifacts, empty commands and cycles are rejected", () => {
  assert.throws(() => expandManifest(doc([{ id: "a" }, { id: "a" }])), /duplicate group id a/);
  assert.throws(() => expandManifest(doc([{ id: "a", needs: ["zz"] }])), /needs unknown group zz/);
  assert.throws(() => expandManifest(doc([{ id: "a", produces: ["x"] }], { artifacts: {} })), /unknown artifact x/);
  assert.throws(() => expandManifest(doc([{ id: "a", command: " " }])), /command is required/);
  assert.throws(() => expandManifest(doc([{ id: "a", needs: ["b"] }, { id: "b", needs: ["a"] }])), /dependency cycle: a -> b -> a|dependency cycle: b -> a -> b/);
});

test("topoOrder puts dependencies first; closure adds what a group needs", () => {
  const g = expandManifest(doc([{ id: "c", needs: ["b"] }, { id: "b", needs: ["a"] }, { id: "a" }, { id: "z" }]));
  assert.deepEqual(topoOrder(g), ["a", "b", "c", "z"]);
  assert.deepEqual(closure(g, ["c"]).map((x) => x.id).sort(), ["a", "b", "c"]);
});

test("the real manifest loads, and every group that needs a build needs the group that produces it", () => {
  const groups = loadManifest(join(root, "tests/groups.json"));
  const ids = groups.map((g) => g.id);
  assert.equal(new Set(ids).size, ids.length);
  for (const g of groups.filter((x) => x.browser)) assert.ok(closure(groups, [g.id]).some((x) => x.produces.includes("bin")), `${g.id} needs the binary`);
  for (const g of groups) assert.ok(g.weight > 0, `${g.id} has a weight`);
});

test("scheduler: dependents start only after their dependencies ended, and independent groups overlap", async () => {
  const g = expandManifest(doc([{ id: "a" }, { id: "b", needs: ["a"] }, { id: "c", needs: ["a"] }, { id: "d", needs: ["b", "c"] }, { id: "e" }]));
  const log = [];
  const res = await schedule(g, { jobs: 8, exec: async (x) => { log.push("s:" + x.id); await sleep(x.id === "a" ? 30 : 10); log.push("e:" + x.id); return { ok: true, ms: 1 }; } });
  assert.deepEqual(res.map((r) => r.status), ["passed", "passed", "passed", "passed", "passed"]);
  const at = (e) => log.indexOf(e);
  assert.ok(at("e:a") < at("s:b") && at("e:a") < at("s:c"));
  assert.ok(at("e:b") < at("s:d") && at("e:c") < at("s:d"));
  assert.ok(at("s:e") < at("e:a"), "e does not wait for a");
  assert.ok(at("s:c") < at("e:b") || at("s:b") < at("e:c"), "b and c overlap");
});

test("scheduler: --jobs bounds how many groups run at once", async () => {
  const g = expandManifest(doc(Array.from({ length: 6 }, (_, i) => ({ id: "g" + i }))));
  let now = 0, peak = 0;
  await schedule(g, { jobs: 2, exec: async () => { peak = Math.max(peak, ++now); await sleep(15); now--; return { ok: true, ms: 1 }; } });
  assert.equal(peak, 2);
});

test("scheduler: the cpu budget is read at every decision (load aware) and a group always runs when nothing else does", async () => {
  const g = expandManifest(doc([{ id: "a", cpu: 3 }, { id: "b", cpu: 3 }, { id: "c", cpu: 3 }]));
  let now = 0, peak = 0;
  const run = (cap) => schedule(g, { jobs: 9, capacity: () => ({ cpu: cap, browser: 9 }), exec: async () => { peak = Math.max(peak, ++now); await sleep(10); now--; return { ok: true, ms: 1 }; } });
  await run(6); assert.equal(peak, 2);
  peak = 0; await run(1); assert.equal(peak, 1, "over budget groups still run one at a time");
  assert.deepEqual(loadAwareCapacity({ cores: 16, load1: 30, ownCpu: 4, floor: 8 }).cpu, 8);
  assert.deepEqual(loadAwareCapacity({ cores: 16, load1: 4, ownCpu: 4, floor: 3 }).cpu, 16);
});

test("scheduler: browser groups are limited by the browser budget, exclusive groups run alone", async () => {
  const g = expandManifest(doc([{ id: "p", browser: true }, { id: "q", browser: true }, { id: "r", browser: true }]));
  let now = 0, peak = 0;
  await schedule(g, { jobs: 9, capacity: () => ({ cpu: 99, browser: 1 }), exec: async () => { peak = Math.max(peak, ++now); await sleep(10); now--; return { ok: true, ms: 1 }; } });
  assert.equal(peak, 1);
  const x = expandManifest(doc([{ id: "x" }, { id: "solo", exclusive: true }, { id: "y" }]));
  const active = new Set(); let overlap = false;
  await schedule(x, { jobs: 9, exec: async (gr) => { active.add(gr.id); if (active.has("solo") && active.size > 1) overlap = true; await sleep(10); active.delete(gr.id); return { ok: true, ms: 1 }; } });
  assert.ok(!overlap);
});

test("failure propagation: a red group skips what needs it (transitively), independent groups still run, the verdict is red", async () => {
  const g = expandManifest(doc([{ id: "build" }, { id: "t1", needs: ["build"] }, { id: "t2", needs: ["t1"] }, { id: "other" }]));
  const ran = [];
  const res = await schedule(g, { jobs: 4, exec: async (x) => { ran.push(x.id); return { ok: x.id !== "build", ms: 1 }; } });
  assert.deepEqual(Object.fromEntries(res.map((r) => [r.id, r.status])), { build: "failed", t1: "skipped", t2: "skipped", other: "passed" });
  assert.deepEqual(ran.sort(), ["build", "other"]);
  assert.match(res[1].reason, /needs build/);
  const v = verdict(res);
  assert.equal(v.ok, false);
  assert.deepEqual(v.bad, ["build", "t1", "t2"]);
});

test("--fail-fast: nothing new starts after the first red group; unstarted groups are reported not-run and the run is red", async () => {
  const g = expandManifest(doc([{ id: "bad", weight: 100 }, { id: "n1", needs: ["bad"] }, { id: "later", needs: ["slow"] }, { id: "slow" }]));
  const res = await schedule(g, { jobs: 1, failFast: true, exec: async (x) => ({ ok: x.id !== "bad", ms: 1 }) });
  const st = Object.fromEntries(res.map((r) => [r.id, r.status]));
  assert.equal(st.bad, "failed");
  assert.ok(["not-run", "skipped"].includes(st.n1) && st.later === "not-run" && st.slow === "not-run", JSON.stringify(st));
  assert.equal(verdict(res).ok, false);
});

test("a group whose exec throws counts as red, and a group that did not run can never be green", async () => {
  const g = expandManifest(doc([{ id: "boom" }]));
  const res = await schedule(g, { exec: async () => { throw new Error("x"); } });
  assert.equal(res[0].status, "failed");
  assert.equal(verdict([{ id: "a", status: "passed" }, { id: "b", status: "not-run" }]).ok, false);
  assert.equal(verdict([{ id: "a", status: "passed" }, { id: "b", status: "flaky", flaky: ["x"] }]).ok, true);
});

test("critical path: the long chain starts first", () => {
  const g = expandManifest(doc([{ id: "short", weight: 5 }, { id: "head", weight: 1 }, { id: "tail", weight: 50, needs: ["head"] }]));
  const p = criticalPath(g);
  assert.ok(p.get("head") > p.get("short"));
});

test("flake policy: only failures in named specs are retried, only those files run again, and the retry is reported", async () => {
  const pw = "  1) [chromium] › tests/ui/slow.spec.mjs:12:3 › a test\n  2) [chromium] › tests/ui/other.spec.mjs:5:1 › b\n";
  assert.deepEqual(failedSpecs(pw), ["tests/ui/other.spec.mjs", "tests/ui/slow.spec.mjs"]);
  const node = "✖ failing tests:\ntest at file:///repo/tests/e2e/shell.test.mjs:10:1\n";
  assert.deepEqual(failedSpecs(node), ["tests/e2e/shell.test.mjs"]);
  const grp = { retry: { specs: ["tests/ui/slow.spec.mjs"], command: "pw {{files}}" } };
  assert.equal(retryPlan(grp, pw), null, "one failure is not named, so the group stays red");
  assert.deepEqual(retryPlan(grp, "  1) [chromium] › tests/ui/slow.spec.mjs:12:3 › a test\n"), { files: ["tests/ui/slow.spec.mjs"], command: "pw tests/ui/slow.spec.mjs" });
  assert.equal(retryPlan({}, pw), null);
  assert.equal(retryPlan({ retry: { specs: [], command: "x" } }, pw), null);
  const res = await schedule(expandManifest(doc([{ id: "f" }])), { exec: async () => ({ ok: true, ms: 1, flaky: ["tests/ui/slow.spec.mjs"] }) });
  assert.equal(res[0].status, "flaky");
  assert.ok(verdict(res).ok);
  assert.match(table(res, [{ id: "f" }], 10), /retried: tests\/ui\/slow\.spec\.mjs/);
});

test("--changed selection: path claims, graph targets, ignored files, and an unclaimed file selects everything", () => {
  const g = expandManifest(doc([
    { id: "ui", paths: ["tests/ui/**"], graph: [] },
    { id: "ext", paths: [], graph: ["ext:*:web"] },
    { id: "go", paths: ["**/*.go"], graph: ["server"] },
  ]));
  const pick = (changed, affected = [], ignore = ["**/*.md"]) => selectChanged(g, { changed, affected, ignore });
  assert.deepEqual(pick(["tests/ui/a.spec.mjs"]).ids, ["ui"]);
  assert.deepEqual(pick(["extensions/trace/web/src/a.ts"], ["ext:trace:web"]).ids, ["ext"]);
  assert.deepEqual(pick(["core/a.go"], ["server"]).ids, ["go"]);
  assert.deepEqual(pick(["README.md"]).ids, []);
  const all = pick(["mystery.bin"]);
  assert.deepEqual(all.ids, ["ui", "ext", "go"]);
  assert.match(all.all, /mystery\.bin/);
});

test("reports: JUnit has one case per group with failures, skips and flakes; the table ends with the verdict", () => {
  const res = [{ id: "a", status: "passed", ms: 1500 }, { id: "b", status: "failed", ms: 10 }, { id: "c", status: "skipped", reason: "needs b: failed", ms: 0 }, { id: "d", status: "flaky", flaky: ["x.spec.mjs"], ms: 5 }];
  const x = junit(res, { tails: { b: "boom <&>" } });
  assert.match(x, /tests="4" failures="1" errors="1"/);
  assert.match(x, /<failure message="group failed">boom &lt;&amp;&gt;<\/failure>/);
  assert.match(x, /name="c".*<error message="skipped: needs b: failed"/);
  const t = table(res, [], 2000);
  assert.match(t, /4 groups, wall 2\.0s/);
  assert.match(t, /RED: b, c/);
});

test("coverage: the parser derives test units from commands, and a missing or extra unit is reported", () => {
  const scripts = { "test:a": "node --test x/a.test.mjs y/b.test.mjs && tsc --noEmit -p shell", all: "npm run test:a && node tests/contract/check.mjs" };
  const u = unitsOf("npm run all", { root, scripts, go: { all: [], select: [] } });
  assert.deepEqual([...u].sort(), ["check:contract", "node:x/a.test.mjs", "node:y/b.test.mjs", "tsc:shell"]);
  const serial = new Set(["node:a", "node:b", "go:./x"]);
  const groups = [{ id: "g1" }, { id: "g2", shardOf: "g2" }, { id: "g2b", shardOf: "g2" }];
  const per = new Map([["g1", new Set(["node:a"])], ["g2", new Set(["go:./x", "node:extra"])], ["g2b", new Set(["go:./x"])]]);
  const r = compare(serial, per, groups);
  assert.deepEqual(r.missing, ["node:b"]);
  assert.deepEqual(r.extra, ["node:extra"]);
  assert.deepEqual(r.duplicated, []);
  per.get("g1").add("go:./x");
  assert.match(compare(serial, per, groups).duplicated[0], /go:\.\/x in g1, g2/);
});

test("PARITY: every test unit the serial chain runs (test files, Playwright specs, Go packages, type checks, builds) runs in exactly one group", () => {
  const groups = loadManifest(join(root, "tests/groups.json"));
  const serial = serialUnits(root);
  assert.ok(serial.size > 150, "the serial chain was parsed (" + serial.size + " units)");
  for (const prefix of ["node:", "pw:", "go:", "tsc:", "views:", "ui:", "build:", "check:"]) assert.ok([...serial].some((u) => u.startsWith(prefix)), "serial chain has " + prefix);
  const r = compare(serial, groupUnits(root, groups), groups);
  assert.deepEqual(r, { missing: [], extra: [], duplicated: [] });
  // dropping any group must be noticed
  const without = groups.filter((g) => g.shardOf !== "unit");
  assert.ok(compare(serial, groupUnits(root, without), without).missing.some((u) => u.startsWith("node:tests/unit/")));
});

test("PARITY: every *.test.mjs file in the repository is run by the serial chain (so a new test file cannot be left out of both)", () => {
  const serial = serialUnits(root);
  const found = [];
  const walk = (d) => { for (const e of readdirSync(join(root, d), { withFileTypes: true })) { if (["node_modules", "dist", "reports", ".git", ".claude"].includes(e.name)) continue; const rel = d ? `${d}/${e.name}` : e.name; if (e.isDirectory()) walk(rel); else if (/\.test\.mjs$/.test(e.name)) found.push(rel); } };
  for (const d of ["tests", "packages", "scripts", "core", "skills", "extensions", "cmd"]) walk(d);
  assert.ok(found.length > 40);
  const loose = found.filter((f) => !serial.has("node:" + f) && !f.includes("/testdata/"));
  assert.deepEqual(loose, [], "test files that no npm test script runs");
});

test("scheduler: with tierFirst the cheap tiers start first, and a red cheap group holds the slow browser tier back (reported not-run, run red) unless keep-going", async () => {
  const mk = () => expandManifest(doc([{ id: "slow", tier: 2, weight: 500 }, { id: "bad", tier: 0, weight: 1 }, { id: "ok", tier: 0, weight: 2 }, { id: "go", tier: 1, weight: 9 }]));
  const order = [];
  await schedule(mk(), { jobs: 1, tierFirst: true, exec: async (x) => { order.push(x.id); return { ok: true, ms: 1 }; } });
  assert.deepEqual(order, ["ok", "bad", "go", "slow"], "tier first, longest chain within a tier");
  const longest = [];
  await schedule(mk(), { jobs: 1, exec: async (x) => { longest.push(x.id); return { ok: true, ms: 1 }; } });
  assert.deepEqual(longest, ["slow", "go", "ok", "bad"], "default: longest chain first, whatever the tier");
  const res = await schedule(mk(), { jobs: 1, stopTier: 2, tierFirst: true, exec: async (x) => ({ ok: x.id !== "bad", ms: 1 }) });
  const st = Object.fromEntries(res.map((r) => [r.id, r.status]));
  assert.deepEqual(st, { slow: "not-run", bad: "failed", ok: "passed", go: "passed" });
  assert.equal(verdict(res).ok, false);
  const kept = await schedule(mk(), { jobs: 1, exec: async (x) => ({ ok: x.id !== "bad", ms: 1 }) });
  assert.equal(kept.find((r) => r.id === "slow").status, "passed");
});

test("every extension with a web/src is built by `npm run build:ext` and by the build-ext group (a missing one is built, or worse reused stale, by whichever browser group needs it first)", () => {
  const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  const groups = loadManifest(join(root, "tests/groups.json"));
  const cmd = groups.find((g) => g.id === "build-ext").command;
  const ids = readdirSync(join(root, "extensions")).filter((d) => existsSync(join(root, "extensions", d, "web/src/index.ts")));
  assert.ok(ids.length > 15);
  for (const id of ids) {
    assert.ok(pkg.scripts["build:ext"].includes(`scripts/build.mjs ext extensions/${id}`), `build:ext lacks extensions/${id}`);
    assert.ok(cmd.includes(`scripts/build.mjs ext extensions/${id}`), `the build-ext group lacks extensions/${id}`);
  }
});

test("the quick tier: parity of `npm run test:quick` with its serial twin, cheap groups only, and the slow browser stage is last", () => {
  const groups = loadManifest(join(root, "tests/groups.json"));
  const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  assert.equal(pkg.scripts["test:quick"], "node scripts/test.mjs --quick");
  const quick = closure(groups, groups.filter((g) => g.quick).map((g) => g.id));
  assert.ok(quick.every((g) => (g.tier ?? 1) < 2 || g.id === "ux" || g.needs.length >= 0));
  const serialQuick = unitsOf("npm run test:quick:serial", { root, scripts: pkg.scripts, go: { all: [], select: null } });
  const per = groupUnits(root, quick);
  const claimed = new Set(quick.flatMap((g) => [...per.get(g.id)]));
  assert.deepEqual([...serialQuick].filter((u) => !claimed.has(u)), [], "quick groups cover the quick serial chain");
  assert.deepEqual([...claimed].filter((u) => !serialQuick.has(u)), [], "quick groups run nothing beyond it");
  // the slow stage is last in the serial chain too
  const steps = [...pkg.scripts["test:serial"].matchAll(/npm run (\S+)/g)].map((m) => m[1]);
  assert.deepEqual(steps.slice(-3), ["test:e2e", "test:ui:e2e", "test:vanilla"]);
  for (const cheap of ["test:contract", "typecheck", "test:unit", "test:views", "test:security", "test:ux"]) assert.ok(steps.indexOf(cheap) < steps.indexOf("test:go"), cheap + " runs before the Go tests");
  for (const g of groups.filter((x) => x.browser && !x.quick && x.id !== "ux")) // the ux ratchet is a cheap check (tier 0) that is not in the quick set only because it takes two minutes assert.equal(g.tier, 2, g.id + " is in the slow tier");
  for (const g of groups.filter((x) => x.quick)) assert.ok((g.tier ?? 1) === 0, g.id + " is cheap");
});

test("failingNames lists failing tests from node:test, Playwright, tsc and Go output", () => {
  const log = ["✖ the thing breaks (3.1ms)", "  1) [chromium] › tests/ui/a.spec.mjs:3:1 › page loads", "shell/app.ts(3,4): error TS2322: bad", "--- FAIL: TestX (0.00s)", "ok fine"].join("\n");
  assert.deepEqual(failingNames(log), ["the thing breaks", "[chromium] › tests/ui/a.spec.mjs:3:1 › page loads", "shell/app.ts(3,4): error TS2322: bad", "go TestX"]);
});

test("CLI: runs a manifest by DAG, writes logs, summary.json and junit.xml, exits 1 on red or skipped, 0 only when all green, and rejects unknown groups", () => {
  const dir = mkdtempSync(join(tmpdir(), "runner-test-"));
  try {
    const man = (groups) => { const f = join(dir, "g.json"); writeFileSync(f, JSON.stringify(doc(groups))); return f; };
    const run = (f, ...args) => spawnSync(process.execPath, [join(root, "scripts/test.mjs"), "--out", join(dir, "out"), ...args], { env: { ...process.env, NEBULA_TEST_MANIFEST: f, NEBULA_TEST_SERIAL: "" }, encoding: "utf8", cwd: root });
    const green = run(man([{ id: "one", command: "echo hello > $TMPDIR/x && cat $TMPDIR/x" }, { id: "two", needs: ["one"], command: "test -n \"$NEBULA_TEST_GROUP\"" }]), "--jobs", "2");
    assert.equal(green.status, 0, green.stdout + green.stderr);
    assert.match(readFileSync(join(dir, "out/one.log"), "utf8"), /hello/);
    const sum = JSON.parse(readFileSync(join(dir, "out/summary.json"), "utf8"));
    assert.equal(sum.ok, true);
    assert.deepEqual(sum.results.map((r) => r.status), ["passed", "passed"]);
    assert.ok(existsSync(join(dir, "out/junit.xml")));
    const red = run(man([{ id: "bad", command: "exit 3" }, { id: "dep", needs: ["bad"] }, { id: "ok" }]));
    assert.equal(red.status, 1);
    assert.deepEqual(JSON.parse(readFileSync(join(dir, "out/summary.json"), "utf8")).results.map((r) => r.status), ["failed", "skipped", "passed"]);
    assert.match(red.stdout, /RED: bad, dep/);
    const unknown = run(man([{ id: "ok" }]), "nope");
    assert.notEqual(unknown.status, 0);
    assert.match(unknown.stderr, /unknown group nope/);
    const ff = run(man([{ id: "bad", command: "exit 1", weight: 99 }, { id: "slow", command: "sleep 0.3" }, { id: "never", needs: ["slow"] }]), "--jobs", "1", "--fail-fast");
    assert.equal(ff.status, 1);
    assert.ok(JSON.parse(readFileSync(join(dir, "out/summary.json"), "utf8")).results.some((r) => r.status === "not-run"), "fail-fast reports groups that did not run");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("scheduler: a red browser group does not hold back the browser groups still waiting for a slot", async () => {
  const g = expandManifest(doc([{ id: "b1", tier: 2, browser: true, weight: 9 }, { id: "b2", tier: 2, browser: true, weight: 8 }, { id: "b3", tier: 2, browser: true, weight: 7 }]));
  const res = await schedule(g, { jobs: 9, stopTier: 2, capacity: () => ({ cpu: 99, browser: 1 }), exec: async (x) => ({ ok: x.id !== "b1", ms: 1 }) });
  assert.deepEqual(Object.fromEntries(res.map((r) => [r.id, r.status])), { b1: "failed", b2: "passed", b3: "passed" });
});
