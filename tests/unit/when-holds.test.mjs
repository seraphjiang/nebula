// G6.2: shell/when-holds.ts decides whether a `when` condition holds. It reads the shared vectors (tests/unit/fixtures/when-vectors.json) and fails closed.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { build } from "esbuild";

const vectors = JSON.parse(readFileSync(new URL("./fixtures/when-vectors.json", import.meta.url), "utf8"));
const out = await build({ entryPoints: [new URL("../../shell/when-holds.ts", import.meta.url).pathname], bundle: true, format: "esm", write: false, alias: { "@nebula/sdk": new URL("../../packages/sdk/src/index.ts", import.meta.url).pathname } });
const { holds } = await import("data:text/javascript;base64," + Buffer.from(out.outputFiles[0].text).toString("base64"));

test("every evaluation vector gives the same answer through the shell's holds()", () => {
  for (const v of vectors.eval) assert.equal(holds(v.src, v.ctx), v.want, v.src + " with " + JSON.stringify(v.ctx));
});
test("fail closed: text that does not parse, a value that is not text, an empty or oversize condition never hold", () => {
  const ctx = { route: "/a", "user.roles": ["admin"] };
  for (const v of vectors.parse.filter((x) => !x.ok)) assert.equal(holds(v.src, ctx), false, JSON.stringify(v.src));
  for (const v of vectors.limits.filter((x) => !x.ok)) assert.equal(holds(v.src, ctx), false, v.name);
  for (const bad of [undefined, null, 1, true, {}, [], ["route"], () => "route", { toString: () => "route" }, Symbol("x")]) assert.equal(holds(bad, ctx), false, String(typeof bad));
});
test("fail closed: a context that throws while it is read does not hold and does not throw", () => {
  const ctx = { get route() { throw new Error("boom"); } };
  assert.equal(holds("route == '/a'", ctx), false);
  assert.equal(holds("!route", Object.create(null)), true, "an empty context is not an error: an unset key is false");
});
test("a condition that is true does not depend on the extension's own claim: only the context decides", () => {
  assert.equal(holds("'admin' in user.roles", { "user.roles": ["viewer"] }), false);
  assert.equal(holds("'admin' in user.roles", { "user.roles": ["viewer", "admin"] }), true);
  assert.equal(holds("'admin' in user.roles", {}), false);
});
