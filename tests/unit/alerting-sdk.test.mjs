// SDK types of alerting and notifications (X34.2a, ADR 0010): the runtime constants mirror the server and the manifest schema, the state
// rule that decides what notifies, and the SDK entry point exports them. The Go side checks the notification lists against notify.ts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "alerting-sdk-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  return import(pathToFileURL(outfile).href);
};
const A = await load("packages/sdk/src/alerting.ts", "alerting");
const N = await load("packages/sdk/src/notify.ts", "notify");
const schema = JSON.parse(readFileSync(join(root, "schema/extension.manifest.schema.json"), "utf8"));
const note = schema.properties.contributes.properties.notifications.items.properties;
const detect = schema.properties.contributes.properties.detectors.items.properties;

test("only a change to firing, resolved, nodata or error notifies", () => {
  const all = A.ALERT_STATES;
  for (const from of all) {
    for (const to of all) {
      const want = from !== to && ["firing", "resolved", "nodata", "error"].includes(to);
      assert.equal(A.notifiesOn(from, to), want, `${from} to ${to}`);
    }
  }
});

test("the closed lists equal the manifest schema", () => {
  assert.deepEqual([...N.NOTIFY_PROTOCOLS], note.adapter.properties.protocol.enum);
  assert.deepEqual([...N.NOTIFY_FORMATS], note.format.enum);
  assert.deepEqual([...A.MATCHER_OPS].length, 4);
  assert.equal(schema.properties.contributes.properties.notifications.maxItems, 8);
  assert.equal(detect.params.items.properties.type.enum.length, 4);
});

test("body slots are the fields of the message model, and a template never exposes more", () => {
  assert.ok(N.NOTIFY_BODY_SLOTS.includes("summary") && !N.NOTIFY_BODY_SLOTS.includes("labels") && !N.NOTIFY_BODY_SLOTS.includes("tenant"));
  const ids = N.NOTIFY_TEMPLATES.map((t) => t.id);
  assert.equal(new Set(ids).size, ids.length);
  for (const t of N.NOTIFY_TEMPLATES) {
    for (const [name, v] of Object.entries(t.vars)) {
      assert.ok(["string", "int", "enum", "link"].includes(v.type), `${t.id}.${name}`);
      if (v.type === "string") assert.ok(v.max > 0 && v.max <= 80, `${t.id}.${name} is bounded`);
      if (v.type === "enum") assert.ok(v.enum.length > 0);
    }
  }
});

test("limits of the SDK equal the design", () => {
  assert.equal(A.MAX_GROUP_RULES, 50);
  assert.equal(A.BROAD_SILENCE_RULES, 10);
  assert.equal(A.MAX_LABELS, 16);
  assert.equal(A.MAX_LABEL_VALUE, 64);
});

test("the SDK entry point exports the alerting and notification types (constants stay in their files so the shell bundle does not grow)", () => {
  const src = readFileSync(join(root, "packages/sdk/src/index.ts"), "utf8");
  for (const name of ["NotifyRequest", "NotifyMessage", "NotifyRefusal", "AlertState", "NotifyApi", "AlertsApi", "Detector", "NotificationContribution", "DetectorContribution"]) {
    assert.ok(src.includes(name), `${name} is not exported from the SDK index`);
  }
});

test("the AGENTS and design docs name the frozen scope and type names", () => {
  const doc = readFileSync(join(root, "docs/ALERTING.md"), "utf8");
  for (const n of ["nebula.alerting.rule", "nebula.alerting.silence", "nebula.alerting.policy", "core.channel", "alerts:read", "alerts:silence", "notify:send"]) {
    assert.ok(doc.includes(n) || readFileSync(join(root, "docs/NOTIFICATIONS.md"), "utf8").includes(n), `${n} is not in the docs`);
  }
});
