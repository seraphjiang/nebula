import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { notPassed, goTestToSuites, suitesToJUnit, parseJUnit, aggregate, summaryMarkdown, parseCoverProfile, badgeSvg, pushHistory, singleCaseJUnit } from "./lib.mjs";
import { buildSite, sparkline } from "./site.mjs";

const ev = (o) => JSON.stringify(o);
const GO = [
  ev({ Action: "run", Package: "m/a", Test: "TestOK" }),
  ev({ Action: "output", Package: "m/a", Test: "TestOK", Output: "ok line\n" }),
  ev({ Action: "pass", Package: "m/a", Test: "TestOK", Elapsed: 0.5 }),
  ev({ Action: "run", Package: "m/a", Test: "TestBad" }),
  ev({ Action: "output", Package: "m/a", Test: "TestBad", Output: "    x_test.go:9: got <1> want & 2\n" }),
  ev({ Action: "fail", Package: "m/a", Test: "TestBad", Elapsed: 0.1 }),
  ev({ Action: "skip", Package: "m/a", Test: "TestSkip", Elapsed: 0 }),
  ev({ Action: "fail", Package: "m/a", Elapsed: 0.7 }),
  ev({ Action: "output", Package: "m/broken", Output: "# m/broken\nbroken.go:3: undefined: foo\n" }),
  ev({ Action: "fail", Package: "m/broken", Elapsed: 0 }),
  "not json at all",
].join("\n");

test("go test -json becomes suites, a build failure becomes a [package] failure", () => {
  const s = goTestToSuites(GO);
  assert.equal(s.length, 2);
  const a = s.find((x) => x.name === "m/a");
  assert.deepEqual(a.cases.map((c) => c.status).sort(), ["fail", "pass", "skip"]);
  const b = s.find((x) => x.name === "m/broken");
  assert.equal(b.cases[0].name, "[package]");
  assert.equal(b.cases[0].status, "fail");
  assert.match(b.cases[0].output, /undefined: foo/);
});

test("JUnit round trip keeps counts, escapes XML and exposes the first lines of a failure", () => {
  const xml = suitesToJUnit(goTestToSuites(GO));
  assert.match(xml, /tests="4" failures="2" skipped="1"/);
  assert.ok(!xml.includes("<1>"), "angle brackets in test output must be escaped");
  const cases = parseJUnit(xml);
  assert.equal(cases.length, 4);
  const bad = cases.find((c) => c.name === "TestBad");
  assert.equal(bad.status, "fail");
  assert.match(bad.message, /got <1> want & 2/);
  assert.match(bad.detail, /x_test.go:9/);
});

test("parseJUnit reads Node's reporter layout (testcases directly under testsuites, nested suites)", () => {
  const node = `<?xml version="1.0"?><testsuites><testcase name="top" time="0.1" classname="test"/><testsuite name="s" tests="2"><testcase name="in" time="0.2" classname="test"><failure type="testCodeFailure" message="boom">stack &lt;here&gt;</failure></testcase><testcase name="sk" time="0" classname="test"><skipped type="skipped" message="x"/></testcase></testsuite></testsuites>`;
  const c = parseJUnit(node);
  assert.deepEqual(c.map((x) => [x.name, x.status]), [["top", "pass"], ["in", "fail"], ["sk", "skip"]]);
  assert.equal(c[1].detail.trim(), "stack <here>");
});

test("aggregate and summary: counts, slowest, failures with first lines", () => {
  const groups = { go: parseJUnit(suitesToJUnit(goTestToSuites(GO))), check: parseJUnit(singleCaseJUnit("typecheck", true, "", 1.5)) };
  const agg = aggregate(groups, 2);
  assert.equal(agg.total, 5);
  assert.equal(agg.failed, 2);
  assert.equal(agg.skipped, 1);
  assert.equal(agg.slowest[0].name, "typecheck");
  const md = summaryMarkdown(agg, null);
  assert.match(md, /2 FAILED/);
  assert.match(md, /undefined: foo/);
});

test("coverage profile: per package statement coverage, duplicate blocks merged", () => {
  const prof = `mode: atomic
m/core/a/a.go:1.1,2.2 4 1
m/core/a/a.go:3.1,4.2 6 0
m/core/a/a.go:3.1,4.2 6 3
m/core/b/b.go:1.1,2.2 10 0
`;
  const c = parseCoverProfile(prof, "m");
  assert.deepEqual(c.packages.map((p) => [p.name, p.statements, p.covered, p.percent]), [["core/a", 10, 10, 100], ["core/b", 10, 0, 0]]);
  assert.equal(c.total, 50);
});

test("badge is valid SVG with escaped text", () => {
  const s = badgeSvg("tests", "3 <failing>", "#c00");
  assert.match(s, /^<svg [^>]*xmlns/);
  assert.ok(!s.includes("<failing>"));
});

test("history keeps one entry per commit and kind and trims to N", () => {
  let h = [];
  for (let i = 0; i < 5; i++) h = pushHistory(h, { kind: "ci", commit: "c" + i }, 3);
  assert.deepEqual(h.map((e) => e.commit), ["c2", "c3", "c4"]);
  h = pushHistory(h, { kind: "ci", commit: "c4", v: 2 }, 3);
  assert.equal(h.length, 3);
  assert.equal(h.at(-1).v, 2);
});

test("site: CI run, then a perf run on top of it keeps CI data; hostile test names are escaped", () => {
  const ci = { total: 2, passed: 1, failed: 1, skipped: 0, seconds: 1, groups: { go: { passed: 1, failed: 1, skipped: 0, seconds: 1 } }, slowest: [], failures: [{ group: "go", name: "<script>alert(1)</script>", message: "m", detail: "d" }], coverage: { total: 71.3, statements: 10, covered: 7, packages: [{ name: "core/a", statements: 10, percent: 71.3 }] } };
  const s1 = buildSite({ ci, prev: {}, repo: "o/r", commit: "abcdef123456", branch: "main", maxHistory: 50 });
  assert.ok(!s1["index.html"].includes("<script>alert"), "failure names must be escaped");
  assert.match(s1["badges/tests.svg"], /1 failing/);
  assert.match(s1["badges/coverage.svg"], /71.3%/);
  assert.match(s1["badges/perf.svg"], /no data/);
  assert.match(s1["index.html"], /github\.com\/o\/r\/commit\/abcdef123456/);

  const perf = { machine: { os: "linux", arch: "amd64", cpus: 4, goVersion: "go1" }, mode: "smoke", bench: { "spec/Parse": { nsPerOp: 100, bytesPerOp: 1, allocsPerOp: 1 } } };
  const prev = { ciLatest: s1["data/ci-latest.json"], ciHistory: s1["data/ci-history.json"] };
  const s2 = buildSite({ perf, perfCompare: { ok: false, violations: [{ key: "bench.spec/Parse.nsPerOp", value: 100, note: "too slow" }], rows: [] }, prev, commit: "fff", maxHistory: 50 });
  assert.match(s2["badges/tests.svg"], /1 failing/, "CI badge survives a perf-only publish");
  assert.match(s2["badges/perf.svg"], /exceeded/);
  assert.equal(s2["data/ci-history.json"].length, 1);
  assert.match(s2["perf.html"], /too slow/);
  const s3 = buildSite({ perf, prev: { perfHistory: s2["data/perf-history.json"] }, commit: "ggg", maxHistory: 50 });
  assert.equal(s3["data/perf-history.json"].length, 2);
  assert.match(s3["perf.html"], /<polyline/);
});

test("sparkline needs at least two points", () => {
  assert.equal(sparkline([1]), "");
  assert.match(sparkline([1, 2, 3]), /polyline/);
});

test("the CI workflow runs the groups of `npm test` as a matrix, checks parity, pins actions by commit SHA (version in a comment) and never hard-codes the repository", () => {
  const pkg = JSON.parse(readFileSync(new URL("../../package.json", import.meta.url), "utf8"));
  const wf = readFileSync(new URL("../../.github/workflows/ci.yml", import.meta.url), "utf8");
  // The serial reference chain keeps the old steps; `npm test` is the parallel runner over the same groups (docs/TEST-RUNNER.md).
  const steps = [...pkg.scripts["test:serial"].matchAll(/npm run (\S+)/g)].map((m) => m[1]);
  assert.deepEqual(steps, ["test:contract", "typecheck", "test:unit", "test:ui", "build:shell", "test:views", "build:ext", "test:security", "test:ux", "test:go", "test:e2e", "test:ui:e2e", "test:vanilla"]); // cheap checks first, the browser stages last (X31, docs/TESTING.md)
  assert.equal(pkg.scripts.test, "node scripts/test.mjs");
  // The matrix comes from the manifest, so it is the same set of groups by construction; the parity job proves they cover the serial chain.
  assert.ok(wf.includes("node scripts/test.mjs --matrix") && wf.includes("fromJson(needs.plan.outputs.groups)"), "ci.yml builds its matrix from tests/groups.json");
  assert.ok(wf.includes("node scripts/test.mjs --check-parity --deep"), "ci.yml runs the parity check");
  assert.ok(wf.includes('node scripts/test.mjs "$GROUP"'), "each matrix job runs its group through the runner");
  assert.ok(pkg.scripts["test:unit"].includes("scripts/ci/ci.test.mjs") && pkg.scripts["test:unit"].includes("tests/unit/test-runner.test.mjs"));
  assert.ok(wf.includes("security-scan.mjs --format sarif") && wf.includes("matrix.group == 'ux'"), "the SARIF report and the browser for the ux group stay in ci.yml");
  for (const f of ["ci.yml", "perf.yml"]) {
    const t = readFileSync(new URL(`../../.github/workflows/${f}`, import.meta.url), "utf8");
    for (const m of t.matchAll(/uses:\s*(\S+)/g)) assert.match(m[1], /^\.\//.test(m[1]) ? /^\.\// : /@[0-9a-f]{40}$/, `${f}: ${m[1]} must be pinned to a full commit SHA`);
    for (const l of t.split("\n").filter((x) => /uses:\s*[\w./-]+@[0-9a-f]{40}/.test(x))) assert.match(l, /@[0-9a-f]{40} # v\d+(\.\d+)*\s*$/, `${f}: "${l.trim()}" needs the version in a trailing comment`);
    assert.ok(!/github\.com\/[A-Za-z0-9_-]+\/[A-Za-z0-9_-]+(?![\w/.-]*\$)/.test(t.replace(/\$\{\{[^}]*\}\}/g, "")), `${f} must not contain a hard-coded repository URL`);
  }
});

test("the vanilla job is its own job and gates the build and docker jobs", () => {
  const wf = readFileSync(new URL("../../.github/workflows/ci.yml", import.meta.url), "utf8");
  const job = wf.slice(wf.indexOf("\n  vanilla:"), wf.indexOf("\n  datastack:"));
  assert.ok(job.includes("node scripts/test.mjs vanilla-guard vanilla-e2e") && job.includes('NEBULA_REQUIRE_BROWSER: "1"'), "vanilla job runs the suite and requires the browser");
  assert.equal((wf.match(/needs: \[test, vanilla\]/g) || []).length, 2, "build and docker wait for the vanilla suite");
});

test("the datastack job runs the connector integration tests against service containers with the gate set", () => {
  const wf = readFileSync(new URL("../../.github/workflows/ci.yml", import.meta.url), "utf8");
  const job = wf.slice(wf.indexOf("\n  datastack:"), wf.indexOf("\n  perf-smoke:"));
  assert.ok(job.length > 100, "datastack job missing");
  for (const need of ['NEBULA_DEVDATA: "1"', "services:", "opensearchproject/opensearch", "clickhouse/clickhouse-server", "web.enable-remote-write-receiver", "./cmd/nebula-devdata seed", "./core/server/connector/devdata/"])
    assert.ok(job.includes(need), `datastack job must include ${need}`);
  assert.ok(!/password:\s*\S*[A-Za-z0-9]{8,}\s*$/im.test(job.replace(/\$\{\{[^}]*\}\}/g, "")), "no literal password in the job");
});

test("site: size page is built from the git-kept history plus the measured build, and escapes subjects", () => {
  const line = (sha, subject, gz) => JSON.stringify({ v: 1, sha, subject, ts: "2026-01-01T00:00:00Z", metrics: { "home.gzip": gz, "ext.explore.gzip": 5000 } });
  const sizeHistory = [line("aaa1111", "first", 28000), line("bbb2222", "<img src=x onerror=alert(1)>", 28500)].join("\n") + "\n";
  const s = buildSite({ prev: {}, commit: "ccc3333444", maxHistory: 50, sizeHistory, sizeReport: { sha: "ccc3333", metrics: { "home.gzip": 29000, "ext.explore.gzip": 5000 } } });
  assert.equal(s["data/size-history.json"].length, 3, "the published build is appended after the recorded runs");
  assert.match(s["size.html"], /home\.gzip/);
  assert.match(s["size.html"], /<polyline/);
  assert.ok(!s["size.html"].includes("<img src=x"), "subjects must be escaped");
  assert.equal(buildSite({ prev: {}, maxHistory: 5 })["size.html"], undefined, "no size data, no page");
});

test("notPassed names the tests that were skipped or never ran", () => {
  const out = [
    ev({ Action: "pass", Package: "m/live/sample", Test: "TestA" }),
    ev({ Action: "skip", Package: "m/live/sample", Test: "TestB" }),
    ev({ Action: "pass", Package: "m/other", Test: "TestC" }),
  ].join("\n");
  assert.deepEqual(notPassed(out, ["TestA", "sample:TestA", "TestB", "TestMissing", "live/other:TestC"]), ["TestB", "TestMissing", "live/other:TestC"]);
  assert.deepEqual(notPassed("", ["TestA"]), ["TestA"], "no output at all is a failure, not a pass");
});
