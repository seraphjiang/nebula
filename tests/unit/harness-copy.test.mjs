import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { copyComplete } from "../harness/server.mjs";

// flake-22: the harness copies an extension into the server's registry; the server skips a directory with no readable nebula.json without a word.
// The copy is checked, and a source that stays incomplete is an error that names the problem.
const tmp = () => mkdtempSync(join(tmpdir(), "nb-copy-"));

test("a whole extension copies", async () => {
  const src = tmp(), dst = join(tmp(), "x");
  mkdirSync(join(src, "web"));
  writeFileSync(join(src, "nebula.json"), JSON.stringify({ id: "a.b", web: { entry: "web/index.js" } }));
  writeFileSync(join(src, "web/index.js"), "x");
  await copyComplete(src, dst, 2);
  rmSync(src, { recursive: true }); rmSync(dst, { recursive: true });
});

test("a source without nebula.json, with broken JSON or without its web entry is refused, not copied silently", async () => {
  for (const make of [
    (s) => {},
    (s) => writeFileSync(join(s, "nebula.json"), "{bad"),
    (s) => writeFileSync(join(s, "nebula.json"), JSON.stringify({ id: "a.b", web: { entry: "web/index.js" } })),
  ]) {
    const src = tmp(); make(src);
    await assert.rejects(copyComplete(src, join(tmp(), "x"), 2), /stayed incomplete/);
    rmSync(src, { recursive: true });
  }
});

test("a source completed while the copy retries is accepted", async () => {
  const src = tmp(), dst = join(tmp(), "x");
  setTimeout(() => writeFileSync(join(src, "nebula.json"), JSON.stringify({ id: "a.b" })), 150);
  await copyComplete(src, dst, 5);
});
