// Unit tests of the shared "changes around this time" helper (X25.dr-2): the query it builds, the rows it reads, the words it accepts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "changes-"));
const out = join(tmp, "changes.mjs");
await build({ entryPoints: [join(root, "extensions/_shared/src/changes.ts")], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
const C = await import(pathToFileURL(out).href);

test("the words are plain words, at most ten, in lower case; anything else is the default list", () => {
  assert.deepEqual(C.cleanWords(["Deploy", " rollout ", "deploy"]), ["deploy", "rollout"]);
  assert.deepEqual(C.cleanWords(undefined), C.DEFAULT_WORDS);
  assert.deepEqual(C.cleanWords(["a"]), C.DEFAULT_WORDS, "one letter is not a word");
  assert.deepEqual(C.cleanWords(["x' or 1=1", "%", "a b"]), C.DEFAULT_WORDS, "quotes, wildcards and spaces are not words");
  assert.equal(C.cleanWords(Array.from({ length: 30 }, (_, i) => "word" + i)).length, 10);
});

test("the OpenSearch query matches any word in any case, can narrow to one service, and quotes what it is given", () => {
  const r = C.changesReq("opensearch", "otel-logs-drill", ["deploy", "release"], "payment");
  assert.equal(r.text, "source=otel-logs-drill | where like(lower(body), '%deploy%') or like(lower(body), '%release%') | where service = 'payment' | sort - @timestamp | head 8 | fields @timestamp, service, body");
  assert.equal(r.language, "ppl"); assert.equal(r.timeField, "@timestamp");
  assert.ok(!/service/.test(C.changesReq("opensearch", "logs", ["deploy"]).text.split("sort")[0].replace("where like", "")), "no service filter without a service");
  assert.equal(C.changesReq("opensearch", "bad source; drop", ["deploy"]), null, "a source that is not a plain name builds nothing");
  assert.equal(C.changesReq("opensearch", "logs", ["deploy"], "pay'ment"), null, "a service that is not a plain name builds nothing");
});

test("the ClickHouse query binds the words and the service, and takes the range from the request", () => {
  const r = C.changesReq("clickhouse", "drill.otel_logs", ["deploy", "release"], "payment");
  assert.match(r.text, /^SELECT Timestamp, ServiceName AS service, Body AS body FROM drill\.otel_logs WHERE Timestamp >= \{from:DateTime64\(3\)\} AND Timestamp <= \{to:DateTime64\(3\)\} AND \(positionCaseInsensitive\(Body, \{w0:String\}\) > 0 OR positionCaseInsensitive\(Body, \{w1:String\}\) > 0\) AND ServiceName = \{svc:String\} ORDER BY Timestamp DESC LIMIT 8$/);
  assert.deepEqual(r.params, { w0: "deploy", w1: "release", svc: "payment" });
  assert.ok(!/deploy|payment/.test(r.text), "no value is written into the text");
});

test("rows are read newest first from either backend's column names, and a row without a time is dropped", () => {
  const f = { fields: [{ name: "Timestamp", type: "time" }, { name: "service", type: "string" }, { name: "body", type: "string" }], values: [["2026-12-29 07:05:00", "not a time", "2026-12-29T07:10:00Z"], ["payment", "x", "checkout"], ["deployed v2", "skipped", "released v3"]] };
  const rows = C.changeRows(f);
  assert.deepEqual(rows.map((r) => [r.service, r.text]), [["checkout", "released v3"], ["payment", "deployed v2"]]);
  assert.equal(rows[1].timeMs, Date.parse("2026-12-29T07:05:00Z"), "a time without a zone is UTC");
  assert.deepEqual(C.changeRows(undefined), []);
});

test("the window looks back before the incident, a short page range is looked at from six hours back, and a change is placed against the incident", () => {
  const at = Date.parse("2026-12-29T07:30:00Z");
  assert.deepEqual(C.windowAround(at), { from: "2026-12-29T01:30:00.000Z", to: "2026-12-29T07:40:00.000Z" });
  assert.deepEqual(C.lookback({ from: "now-1h", to: "now" }), { from: "now-6h", to: "now" });
  assert.deepEqual(C.lookback({ from: "now-24h", to: "now" }), { from: "now-24h", to: "now" });
  assert.deepEqual(C.lookback({ from: "2026-12-29T07:00:00Z", to: "2026-12-29T08:00:00Z" }), { from: "2026-12-29T07:00:00Z", to: "2026-12-29T08:00:00Z" });
  assert.equal(C.relation(at - 25 * 6e4, at), "25 min before");
  assert.equal(C.relation(at + 5 * 6e4, at), "5 min after");
  assert.equal(C.relation(at - 90 * 6e4, at), "1.5 h before");
  assert.equal(C.relation(at, at), "At the same time");
});
