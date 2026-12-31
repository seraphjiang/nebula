// G6.1: the `when` grammar. The SDK parser (packages/sdk/src/when.ts) is run against the shared vectors; the Go twin (core/server/when) reads the same file
// in its own test. Golden tests, the limits, a fuzz run, and a check that nothing is evaluated as code.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { build } from "esbuild";

const vectors = JSON.parse(readFileSync(new URL("./fixtures/when-vectors.json", import.meta.url), "utf8"));
const out = await build({ entryPoints: [new URL("../../packages/sdk/src/when.ts", import.meta.url).pathname], bundle: true, format: "esm", write: false });
const W = await import("data:text/javascript;base64," + Buffer.from(out.outputFiles[0].text).toString("base64"));

test("every parse vector is accepted or refused as written", () => {
  for (const v of vectors.parse) assert.equal(W.parseWhen(v.src).ok, v.ok, JSON.stringify(v.src));
});
test("a refusal says why and where", () => {
  const r = W.parseWhen("route == "); assert.equal(r.ok, false); assert.match(r.error, /expected a value/); assert.equal(r.at, 9);
  const u = W.parseWhen("user.name == 'a'"); assert.match(u.error, /unknown name "user\.name".*route, datasource\.type, user\.roles, selection\.kind/); assert.equal(u.at, 0);
  assert.match(W.parseWhen("route = 'a'").error, /unexpected "="/);
});
test("an error's `at` counts code points, the same as the Go twin (R169-05)", () => {
  for (const v of vectors.errors) { const r = W.parseWhen(v.src); assert.equal(r.ok, false, v.src); assert.equal(r.at, v.at, v.src); assert.ok(r.error.includes(v.msg), v.src + ": " + r.error); }
});
test("every evaluation vector holds", () => {
  for (const v of vectors.eval) { const p = W.parseWhen(v.src); assert.ok(p.ok, v.src); assert.equal(W.evalWhen(p.ast, v.ctx), v.want, v.src + " with " + JSON.stringify(v.ctx)); }
});
test("the limits: length, parts, depth and list size", () => {
  for (const v of vectors.limits) assert.equal(W.parseWhen(v.src).ok, v.ok, v.name + ": " + v.src.length + " chars");
});
test("a condition that does not parse never holds, and a context cannot reach inherited names", () => {
  assert.equal(W.when("route ==", { route: "/a" }), false);
  assert.equal(W.when("!route ==", {}), false);
  assert.equal(W.when("route == 'x'", Object.create({ route: "x" })), false, "an inherited field is not read");
  assert.equal(W.when("route == 'x'", { route: "x" }), true);
});
test("no code runs: names that look like code are refused, and a hostile context value is only compared", () => {
  for (const s of ["constructor", "__proto__", "process.exit()", "this", "globalThis.x", "route.constructor == 'a'", "eval('1')", "(() => 1)()", "route == `a`"]) assert.equal(W.parseWhen(s).ok, false, s);
  assert.equal(W.when("route == 'a'", { route: { toString() { throw new Error("ran"); } } }), false);
});
test("fuzz: random text and random mutations of valid conditions never throw, and a parsed condition always evaluates", () => {
  let seed = 20260101; const rnd = (n) => { seed = (seed * 1664525 + 1013904223) >>> 0; return seed % n; };
  const alphabet = ["route", "user.roles", "datasource.type", "selection.kind", "'a'", '"b"', "[", "]", ",", "(", ")", "!", "&&", "||", "==", "!=", "in", "true", "false", " ", "\\", "'", '"', "é", "\t", "x", "."];
  const valid = vectors.parse.filter((v) => v.ok).map((v) => v.src);
  const ctx = { route: "a", "user.roles": ["a"], "datasource.type": "b", "selection.kind": "a" };
  for (let i = 0; i < 20000; i++) {
    let s;
    if (i % 2) { s = ""; for (let n = rnd(24); n > 0; n--) s += alphabet[rnd(alphabet.length)]; }
    else { s = valid[rnd(valid.length)]; for (let n = 1 + rnd(3); n > 0; n--) { const at = rnd(s.length + 1); s = rnd(2) ? s.slice(0, at) + alphabet[rnd(alphabet.length)] + s.slice(at) : s.slice(0, at) + s.slice(at + 1 + rnd(3)); } }
    const r = W.parseWhen(s);
    if (r.ok) assert.equal(typeof W.evalWhen(r.ast, ctx), "boolean", s); else { assert.equal(typeof r.error, "string"); assert.ok(r.at >= 0 && r.at <= s.length + 1, s); }
  }
  assert.equal(W.parseWhen("(".repeat(100000)).ok, false, "deep input stops at the length limit, not the stack");
  assert.equal(W.parseWhen("!".repeat(100000)).ok, false);
});
