// OpenAPI conformance of the live vanilla server: what the server answers matches api/openapi.yaml. Every read operation
// that needs no path parameter is called with real credentials and its JSON body is validated against the response schema of
// the status it returned; refusals (no credential, not enough scope, unknown thing) carry the documented error body.
import { readFileSync } from "node:fs";
import { test, expect } from "../harness/fixtures.mjs";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { parse } from "yaml";
import { root } from "../harness/env.mjs";

const spec = parse(readFileSync(root + "/api/openapi.yaml", "utf8"));
const ajv = addFormats(new Ajv2020({ allErrors: true, strict: false }));
let n = 0;
const deref = (o) => (o && o.$ref ? o.$ref.split("/").slice(1).reduce((x, k) => x[k.replace(/~1/g, "/").replace(/~0/g, "~")], spec) : o);
const validatorFor = (schema) => ajv.compile({ ...schema, $id: "urn:nebula:r" + ++n, components: spec.components });

const ops = [];
for (const [path, item] of Object.entries(spec.paths)) {
  for (const method of ["get", "post", "put", "patch", "delete"]) {
    const op = item[method];
    if (!op) continue;
    const params = [...(item.parameters ?? []), ...(op.parameters ?? [])].map(deref);
    ops.push({ path, method, op, id: op.operationId, scope: op["x-nebula-scope"], pathParams: params.some((p) => p.in === "path"), requiredQuery: params.some((p) => p.in === "query" && p.required) });
  }
}
const readable = ops.filter((o) => o.method === "get" && !o.pathParams && !o.requiredQuery && o.path.startsWith("/v1/") && !/event-stream/.test(JSON.stringify(o.op.responses)));

function responseSchema(op, status) {
  const r = deref(op.responses[String(status)] ?? op.responses.default);
  const json = r?.content?.["application/json"]?.schema;
  return { documented: !!(op.responses[String(status)] ?? op.responses.default), schema: json };
}
const errorValidator = validatorFor(deref(spec.components.responses.Error).content["application/json"].schema);

test("the spec itself is the contract: it has read operations to check", () => {
  expect(readable.length, "read operations without path parameters").toBeGreaterThan(10);
});

test("every readable operation answers a documented status with a body that matches its schema", async ({ apiAs }) => {
  const admin = await apiAs("admin");
  const checked = [], problems = [];
  for (const o of readable) {
    const res = await admin.get(o.path);
    const { documented, schema } = responseSchema(o.op, res.status());
    if (!documented) { problems.push(`${o.id} ${o.path}: status ${res.status()} is not documented`); continue; }
    if (!schema || res.status() === 204) { checked.push(o.id); continue; }
    const body = await res.json().catch(() => undefined);
    const validate = validatorFor(schema);
    if (!validate(body)) problems.push(`${o.id} ${o.path} (${res.status()}): ${ajv.errorsText(validate.errors, { dataVar: "body" }).slice(0, 300)}`);
    else checked.push(o.id);
  }
  console.log(`# openapi: ${checked.length} of ${readable.length} readable operations validated against the live server`);
  expect(problems).toEqual([]);
  expect(checked.length).toBeGreaterThanOrEqual(readable.length - 3);
});

test("no credential: every /v1 read operation is refused with the documented error body", async ({ playwright, baseURL }) => {
  const anon = await playwright.request.newContext({ baseURL });
  const wrong = [];
  for (const o of readable) {
    const res = await anon.get(o.path);
    const body = await res.json().catch(() => undefined);
    if (res.status() !== 401 || !errorValidator(body)) wrong.push(`${o.id} ${o.path}: ${res.status()} ${JSON.stringify(body)?.slice(0, 120)}`);
  }
  expect(wrong).toEqual([]);
});

test("a viewer is refused every admin-scope read operation, with a documented error", async ({ apiAs }) => {
  const viewer = await apiAs("viewer");
  const adminOps = readable.filter((o) => o.scope === "admin");
  expect(adminOps.length).toBeGreaterThan(0);
  const wrong = [];
  for (const o of adminOps) {
    const res = await viewer.get(o.path);
    const body = await res.json().catch(() => undefined);
    if (res.status() !== 403 || !errorValidator(body)) wrong.push(`${o.id} ${o.path}: ${res.status()}`);
  }
  expect(wrong).toEqual([]);
});

test("an unknown extension is a documented 404 with a code and a hint", async ({ apiAs }) => {
  const admin = await apiAs("admin");
  const res = await admin.get("/v1/extensions/nobody.here");
  expect(res.status()).toBe(404);
  const body = await res.json();
  expect(errorValidator(body), JSON.stringify(errorValidator.errors)).toBe(true);
  expect(body.code).toBe("not_found");
});

test("a write with a body that does not fit the schema is a documented validation error; a repeated idempotent write is not applied twice", async ({ apiAs }) => {
  const admin = await apiAs("admin");
  const bad = await admin.post("/v1/extensions", { data: { id: 42 }, headers: { "Idempotency-Key": "vanilla-bad-body" } });
  expect(bad.status()).toBe(422);
  const body = await bad.json();
  expect(errorValidator(body), JSON.stringify(errorValidator.errors)).toBe(true);
  expect(body.code).toBe("validation_failed");
  // not in any registry: the same refusal twice with the same key, never a second effect
  const a = await admin.post("/v1/extensions", { data: { id: "nobody.here", allowUnsigned: true }, headers: { "Idempotency-Key": "vanilla-same" } });
  const b = await admin.post("/v1/extensions", { data: { id: "nobody.here", allowUnsigned: true }, headers: { "Idempotency-Key": "vanilla-same" } });
  expect([a.status(), b.status()]).toEqual([404, 404]);
});
