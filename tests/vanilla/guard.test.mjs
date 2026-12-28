// Guard: the platform must not need any particular extension to boot. Core code (Go), the shell and the SDK/UI packages may not
// name an extension id in code. Extension ids come from extensions/*/nebula.json plus the ids planned by the backlog. A match is
// an error unless it sits in a comment, a test file, or the allow list below (with the reason).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { join, relative } from "node:path";
import { root } from "../harness/env.mjs";

// Ids of extensions that are planned but not in the repository yet (docs/BACKLOG.md X15 to X19).
const PLANNED = ["nebula.sample-data", "nebula.migrate", "nebula.migration"];
// path -> reason. Empty on purpose: add an entry only with a reason a reviewer accepts.
const ALLOW = {
  "core/server/extkv/transitional.go": "S-003 transitional table: keys nebula.search has always read from dashboards and explore count as shared until those extensions mark them (closed table, see the file header)",
  "core/server/extkv/managed.go": "X36.5a managed keys: the first adopter of the authorization engine (dashboards) is named once here as the resource-type table; to move into the extension manifest with X36.3c",
};

const SCAN = ["core", "cmd", "shell", "packages/sdk/src", "packages/ui/src"];
const SOURCE = /\.(go|ts|tsx|js|mjs|css|html)$/;
const SKIP_FILE = /(_test\.go|\.spec\.[jt]sx?|\.test\.[jt]sx?|\/test\/|\/testdata\/|\/dist\/|node_modules)/;

export function extensionIds(repo = root) {
  const ids = new Set(PLANNED);
  for (const d of readdirSync(join(repo, "extensions"))) {
    const f = join(repo, "extensions", d, "nebula.json");
    if (existsSync(f)) ids.add(JSON.parse(readFileSync(f, "utf8")).id);
  }
  return [...ids];
}

/** Lines of `text` that name one of `ids` inside a string literal, ignoring comment-only lines. */
export function findIdUses(text, ids) {
  const out = [];
  const lit = new RegExp("[\"'`/]((?:" + ids.map((i) => i.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + "))(?![\\w.-]*[a-z0-9])", "g");
  text.split("\n").forEach((line, i) => {
    const code = line.replace(/\/\/.*$/, (m, off) => (/["'`]/.test(line.slice(0, off)) && !/^\s*\/\//.test(line) ? m : "")); // drop a trailing // comment
    if (/^\s*(\/\/|\*|\/\*|#)/.test(line)) return;
    for (const m of code.matchAll(lit)) out.push({ line: i + 1, id: m[1] });
  });
  return out;
}

function* walk(dir) {
  for (const n of readdirSync(dir)) {
    const p = join(dir, n);
    if (SKIP_FILE.test("/" + relative(root, p))) continue;
    if (statSync(p).isDirectory()) yield* walk(p);
    else if (SOURCE.test(n)) yield p;
  }
}

test("no core, shell or package code names an extension id", () => {
  const ids = extensionIds();
  assert.ok(ids.length > 5, "the list of extension ids is not empty: " + ids.join(", "));
  const found = [];
  let files = 0;
  for (const base of SCAN) for (const f of walk(join(root, base))) {
    files++;
    const rel = relative(root, f);
    if (ALLOW[rel]) continue;
    for (const u of findIdUses(readFileSync(f, "utf8"), ids)) found.push(`${rel}:${u.line} names ${u.id}`);
  }
  console.log(`# guard: ${files} files scanned for ${ids.length} extension ids`);
  assert.deepEqual(found, [], "core must run without any particular extension; load behaviour from the manifest or an extension point instead");
});

test("the guard itself fires: a string literal with an id is found, comments are not", () => {
  const ids = ["nebula.hello", "nebula.explorer"];
  assert.deepEqual(findIdUses('const x = "nebula.hello";', ids).map((u) => u.id), ["nebula.hello"]);
  assert.deepEqual(findIdUses("if id == `nebula.explorer` {", ids).map((u) => u.id), ["nebula.explorer"]);
  assert.deepEqual(findIdUses("route('/ext/nebula.hello/x')", ids).map((u) => u.id), ["nebula.hello"]);
  assert.deepEqual(findIdUses("// the nebula.hello sample", ids), []);
  assert.deepEqual(findIdUses(' * "nebula.hello" docs', ids), []);
  assert.deepEqual(findIdUses('window.nebula.hello()', ids), [], "a property access is not an id literal");
  assert.deepEqual(findIdUses('"nebula.helloworld"', ids), [], "another id that merely starts the same");
});

test("the guard scans the right places", () => {
  for (const d of SCAN) assert.ok(existsSync(join(root, d)), d + " exists");
  assert.ok([...walk(join(root, "shell"))].length > 5, "the shell sources are scanned");
});
