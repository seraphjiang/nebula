// The drill bootstrap (scripts/drill/env.mjs) on the real binary with FAKE endpoints (local HTTP servers, no Docker):
// an editor session, the incident alert visible and firing, five extensions, no extension rights for the editor, a clean stop.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtempSync, writeFileSync, rmSync, existsSync, readdirSync, readFileSync } from "node:fs";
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
  assert.equal(inst.length, 1);
  assert.equal(inst.filter((i) => i.state === "firing").length, 1);
  // the alert is static after the restart: the evaluation job is paused after its single run and did not go to review (bootDrill waited past a scheduler tick)
  assert.equal(drill.jobState, "paused");
  await new Promise((r) => setTimeout(r, 2500));
  const again = (await (await call("GET", `/v1/alerting/rules/${rules[0].id}/instances`)).json()).items;
  assert.deepEqual(again.map((i) => i.state), ["firing"]);
  const jobs = (await (await call("GET", "/v1/jobs")).json()).items;
  assert.ok(jobs.every((j) => j.state !== "pending_review"));
  const hist = (await (await call("GET", `/v1/alerting/rules/${rules[0].id}/history`)).json()).items;
  assert.ok(hist.some((h) => h.to === "firing"));
  assert.ok(hist.every((h) => h.to !== "error"), "no evaluation error in the history the player sees");

  // The query path the browser takes: only the editor's cookies and the double-submit header, never a bearer token. The shell copies nebula_csrf into
  // X-CSRF-Token on every POST; a session without that cookie is refused as unauthenticated (the failure of the first baseline play: every data page empty).
  const promId = (await (await call("GET", "/v1/datasources")).json()).items.find((d) => d.type === "prometheus").id;
  const q = { query: { type: "instant", expr: "up" }, timeRange: { from: new Date(Date.now() - 900e3).toISOString(), to: new Date().toISOString() } };
  const asBrowser = (cookies, csrf) => fetch(`${drill.url}/v1/datasources/${promId}/query`, { method: "POST", headers: { Cookie: cookies, ...(csrf ? { "X-CSRF-Token": csrf } : {}), Origin: drill.url, "Content-Type": "application/json", "Idempotency-Key": "t" + Date.now() }, body: JSON.stringify(q) });
  const sess = `${drill.cookie.name}=${drill.cookie.value}`;
  assert.equal((await asBrowser(sess)).status, 401, "a session cookie alone cannot post a query: the driver must inject nebula_csrf too");
  const okq = await asBrowser(`${sess}; nebula_csrf=${drill.csrf}`, drill.csrf);
  assert.equal(okq.status, 200, JSON.stringify(await okq.clone().json().catch(() => ({}))));
  assert.ok((await okq.json()).frames, "frames came back from the drill data source");

  // the editor's own saved sources point at the drill data, not the demo defaults of Traces and Explorer
  const tsrc = await (await call("GET", "/v1/ext-storage/nebula.trace/user/trace.sources")).json();
  assert.deepEqual(tsrc.value, { opensearch: { traces: "otel-traces-drill", logs: "otel-logs-drill" }, clickhouse: { traces: "drill.otel_traces", logs: "drill.otel_logs" } });
  const epref = await (await call("GET", "/v1/ext-storage/nebula.explorer/user/explorer.prefs")).json();
  assert.deepEqual(Object.values(epref.value.sources).sort(), ["drill.otel_logs", "otel-logs-drill"]);

  // and the change strip of Alerting, Traces and Metrics reads deploy lines from the drill logs (X25.dr-2)
  for (const ext of ["nebula.alerting", "nebula.trace", "nebula.metrics"]) {
    const cfg = await (await call("GET", `/v1/ext-storage/${ext}/user/changes.config`)).json();
    assert.equal(cfg.value.source, "otel-logs-drill", ext);
  }

  const ex = await call("GET", "/v1/extensions");
  assert.equal(ex.status, 200);
  const body = await ex.json();
  const ids = (body.items ?? body).map((e) => e.id);
  // the five of an on-call engineer, on top of the required core extensions; nothing else optional
  for (const id of ["nebula.explorer", "nebula.metrics", "nebula.trace", "nebula.dashboards", "nebula.alerting"]) assert.ok(ids.includes(id), id);
  for (const id of ["nebula.search", "nebula.sample-data", "nebula.migrate", "nebula.devtools"]) assert.ok(!ids.includes(id), id);

  const ds = (await (await call("GET", "/v1/datasources")).json()).items.map((d) => d.type).sort();
  assert.deepEqual(ds, ["clickhouse", "opensearch", "prometheus"]);

  // the player's server has no test login (it would hand out an administrator session) and no dev surface
  for (const role of ["admin", "editor"]) {
    const tl = await fetch(drill.url + "/_test/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ role, tenant: "drill" }) });
    assert.ok([404, 405].includes(tl.status), "test login answered " + tl.status);
    assert.ok(!/token/.test(await tl.text()));
  }
  assert.equal((await fetch(drill.url + "/healthz")).status, 200);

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

// Orphaned harness servers (nebula-ui-*) and temp directories of harness servers and of the drill (nebula-drill-bin-*).
const leftovers = () => ({
  dirs: readdirSync(tmpdir()).filter((d) => /^nebula-(ui|drill-bin)-/.test(d)).sort(),
  // a server whose data directory is gone is an orphan; servers of other sessions that run right now still have theirs
  procs: readdirSync("/proc").filter((d) => /^\d+$/.test(d)).filter((d) => { try { const m = /--home\0([^\0]*nebula-ui-[^\0]*)\0/.exec(readFileSync(`/proc/${d}/cmdline`, "utf8")); return !!m && !existsSync(m[1]); } catch { return false; } }),
});

const assertNothingNew = (before) => {
  const now = leftovers();
  assert.deepEqual(now.dirs.filter((d) => !before.dirs.includes(d)), []);
  assert.deepEqual(now.procs.filter((d) => !before.procs.includes(d)), []);
};

test("bootDrill refuses a missing endpoint before it starts anything", async () => {
  const before = leftovers();
  await assert.rejects(bootDrill({ keyFile, dataEndpoints: { ...endpoints, clickhouse: "" } }), /dataEndpoints\.clickhouse is missing/);
  await assert.rejects(bootDrill({ keyFile }), /dataEndpoints\.opensearch is missing/);
  assertNothingNew(before);
});

test("a failure in the middle of the boot leaves no process and no directory", async () => {
  const before = leftovers();
  // the server starts, then the data source with this URL is refused
  await assert.rejects(bootDrill({ keyFile, dataEndpoints: { ...endpoints, opensearch: "not a url" } }), /drill setup/);
  assertNothingNew(before);
});
