// The test kit ships its own copy of the manifest schema (it is published without the repository). It must not drift.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

test("packages/testkit/schema is identical to schema/extension.manifest.schema.json", () => {
  const f = "extension.manifest.schema.json";
  assert.equal(readFileSync("packages/testkit/schema/" + f, "utf8"), readFileSync("schema/" + f, "utf8"), "copy it: cp schema/" + f + " packages/testkit/schema/");
});
