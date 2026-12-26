// AGENTS.md must not rot: every repo path and npm script it names has to exist.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, existsSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const TOP = ["api", "cmd", "core", "deploy", "docs", "extensions", "packages", "schema", "scripts", "shell", "tests"];
const FILES = ["README.md", "AGENTS.md", "CLAUDE.md", "Dockerfile", "Makefile", "docker-compose.yml", "package.json", "tsconfig.ext.json"];

/** Returns { missingPaths, missingScripts } for a markdown text. Exported shape is tiny so the checker itself can be tested. */
export function check(text, scripts, exists = (p) => existsSync(join(root, p))) {
  const missingPaths = new Set(), missingScripts = new Set();
  for (const [, tok] of text.matchAll(/`([^`\n]+)`/g)) {
    for (const m of tok.matchAll(/npm run ([A-Za-z0-9:_-]+)/g)) if (!(m[1] in scripts)) missingScripts.add(m[1]);
    if (/[<>*{}\s|]/.test(tok) || tok.includes("...")) {
      // commands: look at path-like words inside
      for (const w of tok.split(/\s+/)) pathCheck(w);
    } else pathCheck(tok);
  }
  function pathCheck(w) {
    w = w.replace(/^\.\//, "").replace(/[,;:)]+$/, "");
    if (/[<>*{}]/.test(w) || w.includes("...") || w.startsWith("-")) return;
    const first = w.split("/")[0];
    const isPath = (w.includes("/") && TOP.includes(first)) || FILES.includes(w);
    if (isPath && !exists(w.replace(/\/$/, ""))) missingPaths.add(w);
  }
  return { missingPaths: [...missingPaths], missingScripts: [...missingScripts] };
}

const scripts = JSON.parse(readFileSync(join(root, "package.json"), "utf8")).scripts;

test("AGENTS.md names only paths and npm scripts that exist", () => {
  const r = check(readFileSync(join(root, "AGENTS.md"), "utf8"), scripts);
  assert.deepEqual(r.missingPaths, [], "paths in AGENTS.md that do not exist");
  assert.deepEqual(r.missingScripts, [], "npm scripts in AGENTS.md that do not exist");
});

test("the checker fails on a bogus path and a bogus script", () => {
  const r = check("see `core/server/nope/x.go` and `npm run does-not-exist` and `npm test`", scripts);
  assert.deepEqual(r.missingPaths, ["core/server/nope/x.go"]);
  assert.deepEqual(r.missingScripts, ["does-not-exist"]);
});

test("AGENTS.md covers the required sections and CLAUDE.md points to it", () => {
  const t = readFileSync(join(root, "AGENTS.md"), "utf8");
  for (const h of ["Architecture", "Repo map", "Commands", "Workflow", "must not", "How to add", "Testing expectations", "Security review"])
    assert.ok(t.includes(h), `AGENTS.md lacks a section about: ${h}`);
  assert.match(readFileSync(join(root, "CLAUDE.md"), "utf8"), /AGENTS\.md/);
  assert.match(readFileSync(join(root, "docs/AGENT-BRIEF.md"), "utf8"), /AGENTS\.md/);
});
