// X36.2 (audit part): every operation of the spec has an entry in scripts/authz-audit.mjs and in docs/AUTHORIZATION-AUDIT.md.
// The enforcement test (a rule per operation and MCP tool, failing CI) is X36.2b; this one keeps the audit from rotting.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { operations, RESOURCE, table } from "../../scripts/authz-audit.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const ops = operations(join(root, "api/openapi.yaml"));

test("every operation has an audit entry and no entry is stale", () => {
  const ids = new Set(ops.map((o) => o.id));
  assert.deepEqual(ops.filter((o) => !RESOURCE[o.id]).map((o) => o.id), []);
  assert.deepEqual(Object.keys(RESOURCE).filter((k) => !ids.has(k)), []);
});

test("docs/AUTHORIZATION-AUDIT.md contains the current generated matrix", () => {
  const doc = readFileSync(join(root, "docs/AUTHORIZATION-AUDIT.md"), "utf8");
  assert.ok(doc.includes(table(ops)), "regenerate: node scripts/authz-audit.mjs, paste between the matrix markers");
});

test("the only operations without a credential are the liveness probe and the signed scheduler trigger", () => {
  assert.deepEqual(ops.filter((o) => o.public).map((o) => o.id), ["getHealth", "triggerScheduler"]);
  assert.deepEqual(ops.filter((o) => o.public && o.check !== "public").map((o) => [o.id, o.check]), [["triggerScheduler", "signed-trigger"]]);
});

test("the x-nebula-authz rule in the spec agrees with the audit and every scope is explicit (S-032)", () => {
  assert.deepEqual(ops.filter((o) => !o.check).map((o) => o.id), []);
  assert.deepEqual(ops.filter((o) => RESOURCE[o.id] && RESOURCE[o.id][0] !== o.check).map((o) => o.id), []);
  assert.deepEqual(ops.filter((o) => !o.public && !o.explicit).map((o) => o.id), []);
});
