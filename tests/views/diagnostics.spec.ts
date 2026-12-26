import { test } from "node:test";
import assert from "node:assert/strict";
import { createDiagnostics, redactPath } from "../../shell/diagnostics";

const f = (status: number, rid = "req-1") => (async () => new Response("{}", { status, headers: { "X-Request-Id": rid } })) as unknown as typeof fetch;

test("query values never reach the record, only the shape of the query", () => {
  assert.equal(redactPath("/v1/x?q=secret-token&limit=5"), "/v1/x?q&limit");
  assert.equal(redactPath("/v1/x"), "/v1/x");
});

test("a call is recorded with method, status, request id, trace id and source; a traceparent is sent; no header or body is kept", async () => {
  let sent: Headers | undefined;
  const d = createDiagnostics({ base: "/p", enabled: () => true });
  const fx = d.fetch("nebula.hello", (async (_u: unknown, i: RequestInit) => { sent = new Headers(i.headers); return new Response("{}", { status: 404, headers: { "x-request-id": "abc" } }); }) as unknown as typeof fetch);
  const r = await fx("http://localhost/p/v1/datasources?q=top-secret", { method: "post", headers: { Authorization: "Bearer SECRET" }, body: "{\"password\":\"x\"}" });
  assert.equal(r.status, 404);
  const [rec] = d.requests();
  assert.equal(rec!.method, "POST"); assert.equal(rec!.path, "/v1/datasources?q"); assert.equal(rec!.status, 404);
  assert.equal(rec!.requestId, "abc"); assert.equal(rec!.source, "nebula.hello"); assert.equal(rec!.error, "HTTP 404");
  assert.match(sent!.get("traceparent")!, /^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
  assert.equal(rec!.traceId, sent!.get("traceparent")!.split("-")[1]);
  assert.doesNotMatch(JSON.stringify(d.requests()), /SECRET|top-secret|password/);
});

test("X-Nebula-Source: automation relabels the source; failures are recorded and rethrown", async () => {
  const d = createDiagnostics({ base: "", enabled: () => true });
  await d.fetch("shell", f(200))("/v1/a", { headers: { "X-Nebula-Source": "automation" } });
  assert.equal(d.requests()[0]!.source, "automation");
  await assert.rejects(d.fetch("shell", (async () => { throw new TypeError("net"); }) as unknown as typeof fetch)("/v1/b"));
  assert.equal(d.requests()[1]!.error, "TypeError");
});

test("disabled: nothing is recorded and no traceparent is added; the ring keeps 200", async () => {
  let on = false, sent: Headers | undefined;
  const d = createDiagnostics({ base: "", enabled: () => on });
  const g = (async (_u: unknown, i?: RequestInit) => { sent = new Headers(i?.headers); return new Response("{}"); }) as unknown as typeof fetch;
  await d.fetch("shell", g)("/v1/a");
  assert.equal(d.requests().length, 0); assert.equal(sent!.has("traceparent"), false);
  d.extension({ id: "x", version: "1", importMs: 1, activateMs: 1, at: 1 });
  assert.equal(d.extensions().length, 0);
  on = true;
  for (let i = 0; i < 230; i++) await d.fetch("shell", f(200))("/v1/c");
  assert.equal(d.requests().length, 200);
});

test("malformed percent-encoding in a query never breaks the call or the recorder", async () => {
  assert.equal(redactPath("/v1/x?%E0%A4%A=1&ok=2"), "/v1/x?%E0%A4%A&ok");
  const d = createDiagnostics({ base: "", enabled: () => true });
  const r = await d.fetch("shell", f(200))("/v1/x?%E0%A4%A=1&%zz=2");
  assert.equal(r.status, 200);
  assert.equal(d.requests()[0]!.path, "/v1/x?%E0%A4%A&%zz");
});

test("a call to another origin is neither recorded nor given a traceparent; a failing recorder cannot break a request", async () => {
  let sent: Headers | undefined;
  const g = (async (_u: unknown, i?: RequestInit) => { sent = new Headers(i?.headers); return new Response("{}"); }) as unknown as typeof fetch;
  const d = createDiagnostics({ base: "", enabled: () => true });
  (globalThis as { location?: unknown }).location = { href: "http://nebula.test/", origin: "http://nebula.test" };
  try {
    await d.fetch("ext", g)("https://other.example/v1/x", { headers: { "X-Test": "1" } });
    assert.equal(d.requests().length, 0); assert.equal(sent!.has("traceparent"), false); assert.equal(sent!.get("x-test"), "1");
    await d.fetch("ext", g)("http://nebula.test/v1/x");
    assert.equal(d.requests().length, 1); assert.equal(sent!.has("traceparent"), true);
    // an input the URL parser rejects goes straight through
    const bad = createDiagnostics({ base: "", enabled: () => { throw new Error("boom"); } });
    assert.equal((await bad.fetch("ext", g)("/v1/y")).status, 200);
  } finally { delete (globalThis as { location?: unknown }).location; }
});
