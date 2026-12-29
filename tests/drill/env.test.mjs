// The drill bootstrap (scripts/drill/env.mjs) on the real binary with FAKE endpoints (local HTTP servers, no Docker):
// an editor session, the incident alert visible and firing, five extensions, no extension rights for the editor, a clean stop.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtempSync, writeFileSync, rmSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { bootDrill } from "../../scripts/drill/env.mjs";

const listen = (handler) => new Promise((res) => { const s = createServer(handler); s.listen(0, "127.0.0.1", () => res(s)); });
const urlOf = (s) => `http://127.0.0.1:${s.address().port}`;
const close = (s) => new Promise((r) => s.close(r));
let fakes = [], keyDir, keyFile, drill, endpoints;

before(async () => {
  // Prometheus answers every instant query with an error ratio of 12%; OpenSearch and ClickHouse only need to be reachable.
  const prom = await listen((req, res) => { req.resume(); res.writeHead(200, { "Content-Type": "application/json" }); res.end(JSON.stringify({ status: "success", data: { resultType: "vector", result: [{ metric: {}, value: [Date.now() / 1000, "0.12"] }] } })); });
  const other = () => listen((req, res) => { req.resume(); res.writeHead(200, { "Content-Type": "application/json" }); res.end("{}"); });
  fakes = [prom, await other(), await other()];
  endpoints = { prometheus: urlOf(prom), opensearch: urlOf(fakes[1]), clickhouse: urlOf(fakes[2]) };
  keyDir = mkdtempSync(join(tmpdir(), "drill-key-"));
  keyFile = join(keyDir, "key.json");
  writeFileSync(keyFile, JSON.stringify({ service: "checkout", firstBad: new Date(Date.now() - 9 * 60000).toISOString(), causeWords: ["deploy"], alertFiredAt: new Date(Date.now() - 5 * 60000).toISOString() }), { mode: 0o600 });
});
after(async () => { await drill?.stop(); for (const f of fakes) await close(f); rmSync(keyDir, { recursive: true, force: true }); });

const call = (method, path, body) => fetch(drill.url + path, { method, headers: { Cookie: `${drill.cookie.name}=${drill.cookie.value}; nebula_csrf=${drill.csrf}`, "X-CSRF-Token": drill.csrf, "Content-Type": "application/json", Origin: new URL(drill.url).origin, "Idempotency-Key": "k" + Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });

test("bootDrill signs in an editor, shows the alert, and stops cleanly", async () => {
  drill = await bootDrill({ keyFile, dataEndpoints: endpoints });
  assert.match(drill.url, /^http:\/\/127\.0\.0\.1:\d+$/);
  assert.ok(drill.pids.length >= 1 && drill.pids.every(Number.isInteger));
  // loopback only
  assert.equal(new URL(drill.url).hostname, "127.0.0.1");

  const g = await call("GET", "/v1/alerting/groups");
  assert.equal(g.status, 200);
  const groups = (await g.json()).items;
  assert.equal(groups.length, 1);
  const rules = (await (await call("GET", "/v1/alerting/rules?group=" + groups[0].id)).json()).items;
  assert.equal(rules.length, 1);
  assert.equal(rules[0].name, "checkout error ratio above 5%");
  const inst = (await (await call("GET", `/v1/alerting/rules/${rules[0].id}/instances`)).json()).items;
  assert.equal(inst.filter((i) => i.state === "firing").length, 1);
  const hist = (await (await call("GET", `/v1/alerting/rules/${rules[0].id}/history`)).json()).items;
  assert.ok(hist.some((h) => h.to === "firing"));

  const ex = await call("GET", "/v1/extensions");
  assert.equal(ex.status, 200);
  const body = await ex.json();
  const ids = (body.items ?? body).map((e) => e.id);
  // the five of an on-call engineer, on top of the required core extensions; nothing else optional
  for (const id of ["nebula.explorer", "nebula.metrics", "nebula.trace", "nebula.dashboards", "nebula.alerting"]) assert.ok(ids.includes(id), id);
  for (const id of ["nebula.search", "nebula.sample-data", "nebula.migrate", "nebula.devtools"]) assert.ok(!ids.includes(id), id);

  const ds = (await (await call("GET", "/v1/datasources")).json()).items.map((d) => d.type).sort();
  assert.deepEqual(ds, ["clickhouse", "opensearch", "prometheus"]);

  const inst403 = await call("POST", "/v1/extensions", { id: "nebula.search", allowUnsigned: true });
  assert.equal(inst403.status, 403, JSON.stringify(await inst403.clone().json()));

  const port = new URL(drill.url).port, dir = drill.dir;
  await drill.stop();
  await drill.stop(); // idempotent
  await assert.rejects(fetch(drill.url + "/healthz"));
  for (const pid of drill.pids) assert.throws(() => process.kill(pid, 0), /ESRCH/);
  assert.ok(!existsSync(dir));
  assert.ok(port);
  drill = null;
});
