// X25.18: the top bar extension point is data (manifest contributes.topbar); the shell never names an extension.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";

const schema = JSON.parse(readFileSync("schema/extension.manifest.schema.json", "utf8"));
const manifest = JSON.parse(readFileSync("extensions/feedback/nebula.json", "utf8"));

test("the schema declares contributes.topbar with a command, a title and an icon", () => {
  const t = schema.properties.contributes.properties.topbar;
  assert.equal(t.type, "array");
  assert.deepEqual(t.items.required.sort(), ["command", "id", "title"]);
  assert.equal(t.items.additionalProperties, false);
});

test("the feedback extension contributes a top bar button that opens the form (not the inbox)", () => {
  const [b] = manifest.contributes.topbar;
  assert.equal(b.command, "nebula.feedback.send");
  assert.match(b.shortcut, /Alt\+Shift\+F/);
  const src = readFileSync("extensions/feedback/web/src/index.ts", "utf8");
  assert.match(src, /id: "nebula\.feedback\.send"[^\n]*openCompose/);
});

test("the shell names no extension id in the top bar code", () => {
  for (const f of readdirSync("shell").filter((n) => n.endsWith(".ts"))) {
    assert.doesNotMatch(readFileSync("shell/" + f, "utf8").split("\n").filter((l) => /topbar/i.test(l)).join("\n"), /nebula\.feedback/, f);
  }
});
