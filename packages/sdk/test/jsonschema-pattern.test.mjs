// R176-02: a `pattern` in an extension schema is run by a backtracking JS RegExp on the main thread, so it is evaluated only when its shape is safe and the value is short;
// otherwise the value is refused (fail closed) and the check returns at once.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-jsonschema-")), "js.mjs");
await build({ entryPoints: [resolve(here, "../src/jsonschema.ts")], outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const J = await import(pathToFileURL(out).href);
const check = (pattern, value) => J.validateJsonSchema({ type: "string", pattern }, value);
const timed = (f) => { const t = performance.now(); const r = f(); return [r, performance.now() - t]; };

test("the reviewer's patterns return at once and are refused, not run", () => {
  for (const [p, v] of [["^.*.*.*.*.*.*.*.*.*.*X$", "a".repeat(40)], ["^(a+)(a+)(a+)(a+)$", "a".repeat(40) + "b"], ["^(a|aa)+$", "a".repeat(40) + "b"], ["^(?:a?){100}a{100}$", "a".repeat(100)], ["^(a*)*$", "a".repeat(40) + "b"]]) {
    const [r, ms] = timed(() => check(p, v));
    assert.match(r ?? "", /too complex/, p);
    assert.ok(ms < 50, `${p} took ${ms} ms`);
  }
});
test("a long value is refused before the pattern runs", () => {
  const [r, ms] = timed(() => check("^a+$", "a".repeat(J.PATTERN_MAX_INPUT + 1)));
  assert.match(r ?? "", /too long to check/);
  assert.ok(ms < 50);
  assert.equal(check("^a+$", "a".repeat(J.PATTERN_MAX_INPUT)), undefined);
});
test("ordinary patterns still work: match, no match", () => {
  assert.equal(check("^[a-z][a-z0-9_-]{0,20}$", "abc"), undefined);
  assert.match(check("^[a-z][a-z0-9_-]{0,20}$", "ABC") ?? "", /does not match/);
  assert.equal(check("^\\d{4}-\\d{2}-\\d{2}$", "2026-12-31"), undefined);
  assert.equal(check("^https://[^/]+/.*$", "https://x.test/p"), undefined);
  assert.equal(check("^(get|put)$", "put"), undefined);
});
test("patternIsSafe: the limits", () => {
  assert.equal(J.patternIsSafe("^a+b*$"), true);
  assert.equal(J.patternIsSafe("^a+b*c+$"), false, "three unbounded repeats");
  assert.equal(J.patternIsSafe("^(a|b)+$"), false, "repeat over an alternation");
  assert.equal(J.patternIsSafe("^(a+)+$"), false, "nested repeat");
  assert.equal(J.patternIsSafe("^(a)\\1$"), false, "back reference");
  assert.equal(J.patternIsSafe("^(?=a)a$"), false, "look-ahead");
  assert.equal(J.patternIsSafe("^[+*]+$"), true, "a quantifier character inside a class is a letter");
  assert.equal(J.patternIsSafe("^a\\+b$"), true, "an escaped quantifier is a letter");
  assert.equal(J.patternIsSafe("^a{2,}$"), true);
  assert.equal(J.patternIsSafe("^a{2,}b{3,}c{1,}$"), false);
  assert.equal(J.patternIsSafe("^/[A-Za-z0-9/_?&=.-]{1,120}$"), true, "a bounded repeat of a class is linear, whatever its size (an existing schema uses it)");
});

// R177-01: counted repeats are not linear in a sequence; every variable length repeat shares one budget of 2, and what is accepted is fast.
test("R177-01: a sequence of counted repeats is refused, a fixed count is free", () => {
  for (const n of [3, 5, 8]) assert.equal(J.patternIsSafe("^" + "a{0,100}".repeat(n) + "$"), false, `x${n}`);
  assert.equal(J.patternIsSafe("^a{0,100}a{0,100}$"), true);
  assert.equal(J.patternIsSafe("^a{0,100}a{0,100}a{0,100}$"), false);
  assert.equal(J.patternIsSafe("^a?b?c?$"), false, "three optional parts");
  assert.equal(J.patternIsSafe("^a{4}b{4}c{4}d{4}e*$"), true, "fixed counts cost nothing");
  assert.equal(J.patternIsSafe("^a{3,3}b{3,3}c*d*$"), true, "{n,n} is a fixed count");
  assert.equal(J.patternIsSafe("^a+?b*?$"), true, "a lazy marker is not another repeat");
  const t = performance.now();
  assert.match(check("^" + "a{0,100}".repeat(8) + "$", "a".repeat(250) + "b") ?? "", /too complex/);
  assert.ok(performance.now() - t < 50);
});
test("R177-01: every pattern patternIsSafe accepts finishes under 50 ms on 256 characters plus a mismatch", () => {
  const ok = ["^[a-z][a-z0-9-]{0,40}$", "^a+b*$", "^.*X$", "^(a+)b$", "^a{0,100}a{0,100}$", "^[a-z]+.*$", "^(?:ab){3}c*d*$", "^\\d{4}-\\d{2}-\\d{2}$", "^[^<>`]*$"];
  for (const p of ok) {
    assert.ok(J.patternIsSafe(p), p);
    for (const v of ["a".repeat(255) + "b", "ab".repeat(127) + "Z", "a".repeat(256)]) {
      const t = performance.now(); new RegExp(p, "u").test(v); const ms = performance.now() - t;
      assert.ok(ms < 50, `${p} took ${ms} ms`);
    }
  }
});

// R178-03: a chain of alternation groups is exponential; each group with a `|` counts as a variable repeat.
test("R178-03: chains of alternation groups are refused, ordinary alternations pass, accepted patterns are fast", () => {
  for (const n of [3, 16, 18, 20]) assert.equal(J.patternIsSafe("^" + "(a|a|a)".repeat(n) + "b$"), false, "x" + n);
  assert.equal(J.patternIsSafe("^" + "(a|a)".repeat(24) + "$"), false);
  assert.equal(J.patternIsSafe("^(get|put)$"), true);
  assert.equal(J.patternIsSafe("^(get|put)(x|y)$"), true);
  const ok = ["^(get|put)$", "^[a-z][a-z0-9-]{0,40}$", "^/[A-Za-z0-9/_?&=.-]{1,120}$", "^[^<>`]*$", "^(a|b)e+$"].filter((p) => J.patternIsSafe(p));
  assert.equal(ok.length, 5);
  for (const p of ok) { const t = Date.now(); new RegExp(p, "u").test("a".repeat(255) + "!"); assert.ok(Date.now() - t < 50, p); }
});
