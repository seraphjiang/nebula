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
  assert.equal(r.text, "source=otel-logs-drill | where like(body, '%deploy%') or like(body, '%release%') | where service = 'payment' | sort - @timestamp | head 8 | fields @timestamp, service, body");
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

// X25.dr-5: the look for changes always answers, and in words when it finds nothing
const fakeCtx = ({ sources = [{ id: "d1", name: "logs", type: "opensearch" }], answers, pref } = {}) => {
  const asked = [];
  return { asked, ctx: {
    data: { listDatasources: async () => sources },
    storage: { list: async () => (pref ? [{ key: "changes.config", value: pref }] : []) },
    api: { fetch: async (_p, init) => { const b = JSON.parse(init.body); asked.push(b); const a = answers.shift(); if (typeof a === "number") return { ok: false, status: a, json: async () => ({}) };
      return { ok: true, status: 200, json: async () => ({ frames: [{ fields: [{ name: "@timestamp", type: "time" }, { name: "service", type: "string" }, { name: "body", type: "string" }], values: [a.map((x) => x[0]), a.map((x) => x[1]), a.map((x) => x[2])] }] }) }; } },
  } };
};
const RANGE = { from: "now-6h", to: "now" };
test("a change of the service asked about is found first", async () => {
  const { ctx, asked } = fakeCtx({ answers: [[["2026-12-29T08:41:00Z", "checkout", "deployed checkout v2"]]] });
  const r = await C.findChanges(ctx, RANGE, "checkout");
  assert.equal(r.status, "found"); assert.equal(r.scope, "service"); assert.equal(asked.length, 1);
});
test("when the service has none, every service is asked, because one service's change explains another's alert", async () => {
  const { ctx, asked } = fakeCtx({ answers: [[], [["2026-12-29T08:41:00Z", "payment", "deployed payment v2.14.0"]]] });
  const r = await C.findChanges(ctx, RANGE, "checkout");
  assert.equal(r.status, "found"); assert.equal(r.scope, "all"); assert.equal(r.changes[0].service, "payment");
  assert.match(asked[0].text, /where service = 'checkout'/); assert.doesNotMatch(asked[1].text, /where service/);
});
test("X25.p13b: a question that was superseded asks nothing, before the first query or between the two", async () => {
  const one = fakeCtx({ answers: [[["2026-12-29T08:41:00Z", "checkout", "deployed checkout v2"]]] });
  await C.findChanges(one.ctx, RANGE, "checkout", undefined, () => false);
  assert.equal(one.asked.length, 0);
  let calls = 0; const two = fakeCtx({ answers: [[], [["2026-12-29T08:41:00Z", "payment", "deployed payment v2"]]] });
  await C.findChanges(two.ctx, RANGE, "checkout", undefined, () => ++calls <= 2); // alive for the start and the first query, then superseded
  assert.equal(two.asked.length, 1, "the fallback to every service is not asked once the question is stale");
});
test("nothing found anywhere says none, with the words and the source; no logs source says nosource; a refusal says why", async () => {
  const none = await C.findChanges(fakeCtx({ answers: [[], []], pref: { source: "otel-logs-drill" } }).ctx, RANGE, "checkout");
  assert.equal(none.status, "none"); assert.equal(none.source, "otel-logs-drill"); assert.deepEqual(none.words, C.DEFAULT_WORDS);
  assert.equal((await C.findChanges(fakeCtx({ sources: [{ id: "p", name: "prom", type: "prometheus" }], answers: [] }).ctx, RANGE)).status, "nosource");
  const f = await C.findChanges(fakeCtx({ answers: [403] }).ctx, RANGE, "x");
  assert.equal(f.status, "failed"); assert.match(f.reason, /may not query/);
  assert.equal((await C.findChanges(fakeCtx({ answers: [500] }).ctx, RANGE)).reason, "the data source answered 500");
  // X25.p18-2: a rate limit is said in plain words, never as a status code
  const rl = (await C.findChanges(fakeCtx({ answers: [429] }).ctx, RANGE)).reason;
  assert.match(rl, /too many queries/); assert.doesNotMatch(rl, /429|Retry-After|token|answered/);
});

// X25.p18-2: the Metrics sidebar says a rate limit in plain words (the note under the empty metric list), not the server's raw text
const outM = join(tmp, "metrics-api.mjs");
await build({ entryPoints: [join(root, "extensions/metrics/web/src/api.ts")], outfile: outM, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, external: ["preact", "preact/*"] });
test("X25.p18-2: loadNames puts a rate limit into a plain sentence", async () => {
  const M = await import(pathToFileURL(outM).href);
  const refused = Object.assign(new Error("this token exceeded its query rate of 600 per minute; see the Retry-After header"), { status: 429, retryAfter: 5 });
  const ctx = { data: { query: async () => { throw refused; } } };
  const r = await M.loadNames(ctx, "ds_1");
  assert.match(r.note, /^Metric and label names are not available: too many queries/);
  assert.doesNotMatch(r.note, /Retry-After|exceeded its query rate|token/);
});

// R135-01/02: the look never asks a listing of names first (an alias or a data stream is not listed by its own name), so it cannot say "none" for a source that works,
// and a source that could not answer is not asked again for a minute.
const stub = ({ statuses = [], rows = [["2026-12-29T08:41:00Z", "checkout", "deployed checkout v2"]], prefer } = {}) => {
  const urls = [];
  const ctx = {
    user: { id: "u0" },
    data: { listDatasources: async () => [{ id: "d1", name: "logs", type: "opensearch" }] },
    storage: { list: async () => (prefer ? [{ key: "changes.config", value: prefer }] : []) },
    api: { fetch: async (path, init) => {
      urls.push(path);
      if (path !== "/v1/query") return { ok: false, status: 404, json: async () => ({}) }; // a listing, a schema, anything else: failing or empty, must change nothing
      const st = statuses.shift();
      if (st) return { ok: false, status: st, json: async () => ({}) };
      return { ok: true, status: 200, json: async () => ({ frames: [{ fields: [{ name: "@timestamp", type: "time" }, { name: "service", type: "string" }, { name: "body", type: "string" }], values: [rows.map((x) => x[0]), rows.map((x) => x[1]), rows.map((x) => x[2])] }] }) };
    } },
  };
  return { ctx, urls };
};
for (const [name, source] of [["a plain index", "otel-logs-demo"], ["an alias", "logs-current"], ["a data stream", "logs-app"], ["a wildcard", "logs-*"]]) {
  test(`R135-01: ${name} is asked the query, never judged by a list of names`, async () => {
    C.forgetRefused();
    const { ctx, urls } = stub({ prefer: { source } });
    const r = await C.findChanges(ctx, RANGE, "checkout", { source });
    assert.equal(r.status, "found", "the change line is shown");
    assert.deepEqual(urls, ["/v1/query"], "one request, the query itself; no listing first");
  });
}
test("R135-01: a missing index is told by the data source's own answer, and a failing or empty listing can never turn into none", async () => {
  C.forgetRefused();
  const { ctx, urls } = stub({ statuses: [502] });
  const r = await C.findChanges(ctx, RANGE, "checkout");
  assert.equal(r.status, "failed"); assert.match(r.reason, /answered 502/);
  assert.ok(urls.every((u) => u === "/v1/query"));
});
test("R135-02: a source that could not answer is not asked again for a minute; a refusal of the person, a rate limit or a rejected query is not remembered", async () => {
  C.forgetRefused();
  const a = stub({ statuses: [404] });
  assert.equal((await C.findChanges(a.ctx, RANGE, "checkout")).status, "failed");
  const again = await C.findChanges(a.ctx, RANGE, "checkout");
  assert.equal(again.status, "failed"); assert.equal(again.reason, "the data source answered 404");
  assert.equal(a.urls.length, 1, "the second look asked nothing");
  assert.equal(C.refusedRecently("u0", "d1", "otel-logs-demo", Date.now() + 61_000), undefined, "a minute later it is asked again");
  C.forgetRefused();
  const b = stub({ statuses: [403, 429, 422, 400] });
  for (let i = 0; i < 4; i++) await C.findChanges(b.ctx, RANGE, "checkout");
  assert.equal(b.urls.length, 4, "403, 429, 422 (query_too_expensive depends on the limit and the range) and 400 are asked again");
  C.forgetRefused();
  const c = stub({ statuses: [502] });
  await C.findChanges(c.ctx, RANGE, "checkout");
  const ok = await C.findChanges(c.ctx, RANGE, "checkout", { source: "other-source" });
  assert.equal(ok.status, "found", "another source is not held back by the first");
});
test("R136-02: what one person's lookup remembered is not used for another person on the same tab", async () => {
  C.forgetRefused();
  const a = stub({ statuses: [502] }); a.ctx.user = { id: "u1" };
  assert.equal((await C.findChanges(a.ctx, RANGE, "checkout")).status, "failed");
  const b = stub(); b.ctx.user = { id: "u2" };
  assert.equal((await C.findChanges(b.ctx, RANGE, "checkout")).status, "found", "the second person asks for themselves");
  assert.equal(b.urls.length, 1);
  assert.equal(C.refusedRecently("u1", "d1", "otel-logs-demo"), "the data source answered 502");
  assert.equal(C.refusedRecently("u2", "d1", "otel-logs-demo"), undefined);
});
test("R137-01: without a person id nothing is remembered and nothing is shared", async () => {
  C.forgetRefused();
  const a = stub({ statuses: [502] }); delete a.ctx.user;
  assert.equal((await C.findChanges(a.ctx, RANGE, "checkout")).status, "failed");
  const b = stub(); delete b.ctx.user;
  assert.equal((await C.findChanges(b.ctx, RANGE, "checkout")).status, "found", "a caller with no person id asks again, a 502 was not kept for it");
  assert.equal(C.refusedRecently("", "d1", "otel-logs-demo"), undefined);
});
