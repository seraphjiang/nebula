import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError, createApi, describeError, readCookie } from "../../shell/views/api";

function fake(status: number, body?: unknown) {
  const seen: { url: string; init: RequestInit }[] = [];
  const fetchImpl = (async (url: string, init: RequestInit) => {
    seen.push({ url, init });
    return new Response(status === 204 ? null : body === undefined ? "" : JSON.stringify(body), { status });
  }) as unknown as typeof fetch;
  return { seen, fetchImpl };
}

test("requests are base path aware, carry credentials and the injected headers", async () => {
  const f = fake(200, { ok: 1 });
  const api = createApi({ base: "/p", headers: () => ({ "X-CSRF-Token": "tok" }), fetchImpl: f.fetchImpl });
  assert.deepEqual(await api.get("/v1/extensions", { limit: 5, q: "", cursor: undefined }), { ok: 1 });
  assert.equal(f.seen[0]!.url, "/p/v1/extensions?limit=5");
  assert.equal(f.seen[0]!.init.credentials, "same-origin");
  assert.equal((f.seen[0]!.init.headers as Record<string, string>)["X-CSRF-Token"], "tok");
  assert.equal((f.seen[0]!.init.headers as Record<string, string>)["Idempotency-Key"], undefined, "GET has no idempotency key");
});

test("writes get a JSON body and a fresh Idempotency-Key each", async () => {
  const f = fake(200, {});
  let n = 0;
  const api = createApi({ base: "", headers: () => ({}), fetchImpl: f.fetchImpl, newKey: () => "k" + ++n });
  await api.request("POST", "/v1/extensions", { body: { id: "x" } });
  await api.request("DELETE", "/v1/extensions/x");
  const h = (i: number) => f.seen[i]!.init.headers as Record<string, string>;
  assert.equal(h(0)["Content-Type"], "application/json");
  assert.equal(f.seen[0]!.init.body, '{"id":"x"}');
  assert.deepEqual([h(0)["Idempotency-Key"], h(1)["Idempotency-Key"]], ["k1", "k2"]);
});

test("paths outside the app are refused", async () => {
  const api = createApi({ base: "", headers: () => ({}), fetchImpl: fake(200).fetchImpl });
  await assert.rejects(() => api.get("//evil.example/x"), /absolute within the app/);
  await assert.rejects(() => api.get("v1/x"), /absolute within the app/);
});

test("401 calls onUnauthorized and throws; 403 does not", async () => {
  let gone = 0;
  const e401 = createApi({ base: "", headers: () => ({}), fetchImpl: fake(401, { code: "unauthenticated", message: "no" }).fetchImpl, onUnauthorized: () => gone++ });
  await assert.rejects(() => e401.get("/v1/x"), (e: ApiError) => e.unauthenticated && e.code === "unauthenticated");
  assert.equal(gone, 1);
  const e403 = createApi({ base: "", headers: () => ({}), fetchImpl: fake(403, { code: "permission_denied", message: "admin only", hint: "ask" }).fetchImpl, onUnauthorized: () => gone++ });
  await assert.rejects(() => e403.get("/v1/x"), (e: ApiError) => e.forbidden && e.hint === "ask");
  assert.equal(gone, 1, "a 403 is a role problem, not an expired session");
});

test("204 resolves to undefined and network failures become ApiError(0)", async () => {
  assert.equal(await createApi({ base: "", headers: () => ({}), fetchImpl: fake(204).fetchImpl }).request("DELETE", "/v1/x"), undefined);
  const down = (async () => { throw new TypeError("fetch failed"); }) as unknown as typeof fetch;
  await assert.rejects(() => createApi({ base: "", headers: () => ({}), fetchImpl: down }).get("/v1/x"), (e: ApiError) => e.status === 0 && e.code === "network");
});

test("describeError is plain and actionable", () => {
  assert.match(describeError(new ApiError(403, "permission_denied", "x", "Ask an admin.")), /role does not allow this\. Ask an admin\./);
  assert.match(describeError(new ApiError(403, "admin_required", "x")), /role does not allow this/);
  assert.equal(describeError(new ApiError(403, "bad_setup_token", "the setup token is wrong", "Use the printed one.")), "the setup token is wrong Use the printed one.");
  assert.match(describeError(new ApiError(401, "unauthenticated", "x")), /session has ended/);
  assert.equal(describeError(new ApiError(401, "invalid_credentials", "invalid username or password")), "invalid username or password");
  assert.equal(describeError(new Error("boom")), "boom");
});

test("readCookie finds the CSRF cookie among others and decodes it", () => {
  assert.equal(readCookie("a=1; nebula_csrf=ab%2Fc; b=2", "nebula_csrf"), "ab/c");
  assert.equal(readCookie("xnebula_csrf=1", "nebula_csrf"), "");
  assert.equal(readCookie("", "nebula_csrf"), "");
});

test("R139-01: a refusal carries the wait of Retry-After as whole seconds, digits only, at most 60", async () => {
  const wait = async (h: string | null) => {
    const fetchImpl = (async () => new Response(JSON.stringify({ code: "rate_limited", message: "slow down" }), { status: 429, headers: h === null ? {} : { "Retry-After": h } })) as unknown as typeof fetch;
    try { await createApi({ base: "", headers: () => ({}), fetchImpl }).get("/v1/x"); } catch (e) { return (e as ApiError).retryAfter; }
    return -1;
  };
  assert.equal(await wait("7"), 7);
  assert.equal(await wait("3600"), 60);
  assert.equal(await wait("Wed, 21 Oct 2026 07:28:00 GMT"), 0);
  assert.equal(await wait("1.5"), 0);
  assert.equal(await wait("-3"), 0);
  assert.equal(await wait(null), 0);
});

test("R140-02: only a 429 carries the wait; a 503 or 404 with Retry-After has none", async () => {
  for (const status of [503, 404, 500]) {
    const fetchImpl = (async () => new Response(JSON.stringify({ code: "x", message: "no" }), { status, headers: { "Retry-After": "30" } })) as unknown as typeof fetch;
    try { await createApi({ base: "", headers: () => ({}), fetchImpl }).get("/v1/x"); assert.fail("must reject"); } catch (e) { assert.equal((e as ApiError).retryAfter, 0, String(status)); }
  }
});
