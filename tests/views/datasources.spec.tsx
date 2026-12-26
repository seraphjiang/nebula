import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { AdminDatasources } from "../../shell/views/datasources";
import { byText, click, fakeApi, fire, mountShadow, settle, type } from "./harness";
import { isRedacted } from "../../shell/automation/context";

const os = { id: "opensearch", label: "OpenSearch", source: "builtin", queryLanguages: ["ppl", "sql"], testConnection: true,
  configSchema: { type: "object", required: ["baseUrl"], properties: { baseUrl: { type: "string", pattern: "^https?://" }, authType: { type: "string", enum: ["none", "basic"], default: "none" }, username: { type: "string" } },
    allOf: [{ if: { properties: { authType: { const: "basic" } }, required: ["authType"] }, then: { required: ["username"] } }] },
  credentialSchema: { type: "object", properties: { password: { type: "string" } } } };
const prom = { id: "prometheus", label: "Prometheus", source: "builtin", queryLanguages: ["promql"], configSchema: { type: "object", required: ["baseUrl"], properties: { baseUrl: { type: "string" } } }, credentialSchema: { type: "object", properties: {} } };
const ds = (o: object) => ({ id: "ds_1", name: "Logs", type: "opensearch", default: true, config: { baseUrl: "http://127.0.0.1:19200" }, queryLanguages: ["ppl", "sql"], ...o });
const routes = (list: object[], extra: Record<string, unknown> = {}) => ({ "GET /v1/datasource-types": { items: [os, prom] }, "GET /v1/datasources": { items: list }, ...extra });
const input = (m: ReturnType<typeof Object>, id: string) => m.shadow.getElementById(id) as HTMLInputElement;

test("lists datasources with type, default badge and actions; empty state when none", async () => {
  const m = await mountShadow(<AdminDatasources api={fakeApi(routes([ds({}), ds({ id: "ds_2", name: "Staging", default: false })]))} />);
  const rows = m.qa("tbody tr");
  assert.equal(rows.length, 2);
  assert.match(rows[0].textContent!, /Logs.*Default.*OpenSearch.*ppl.*sql/s);
  assert.ok(!byText(m, "button", "Make default") || m.qa("button").filter((b) => b.textContent === "Make default").length === 1, "only the non-default offers Make default");
  m.unmount();
  const e = await mountShadow(<AdminDatasources api={fakeApi(routes([]))} />);
  assert.match(e.text(), /No data sources yet/);
  e.unmount();
});

test("add: the form comes from the type's schemas, secrets are redacted and write-only, create is sent with config and secrets", async () => {
  const api = fakeApi(routes([], { "POST /v1/datasources": ds({ id: "n1", name: "New" }) }));
  const m = await mountShadow(<AdminDatasources api={api} />);
  await click(m.q('[data-testid="ds-add"]'));
  assert.ok(m.q('[data-testid="datasource-form"]'));
  const secrets = m.q("[data-nebula-redact]");
  assert.ok(secrets.querySelector('input[type="password"]'), "password input inside the redacted container");
  assert.ok(isRedacted(secrets.querySelector("input")!));
  // required fields are validated before anything is sent
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.equal(api.calls.filter((c) => c.method === "POST").length, 0);
  assert.match(m.text(), /Required\./);
  await type(input(m, "ds-name"), "New"); await type(input(m, "dsf-baseUrl"), "http://127.0.0.1:19200");
  await type(input(m, "dsc-password"), "hunter2");
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.deepEqual(api.calls.find((c) => c.method === "POST")!.body, { name: "New", type: "opensearch", config: { baseUrl: "http://127.0.0.1:19200", authType: "none" }, secrets: { password: "hunter2" } });
  m.unmount();
});

test("switching type swaps the generated fields; conditional fields become required", async () => {
  const m = await mountShadow(<AdminDatasources api={fakeApi(routes([]))} />);
  await click(m.q('[data-testid="ds-add"]'));
  assert.ok(input(m, "dsf-authType"));
  const t = input(m, "ds-type") as unknown as HTMLSelectElement;
  t.value = "prometheus"; await fire(t, "change"); await settle();
  assert.equal(m.shadow.getElementById("dsf-authType"), null);
  assert.equal(m.shadow.querySelector("[data-nebula-redact]")?.querySelectorAll("input").length ?? 0, 0, "no credential fields for a type without credentials");
  t.value = "opensearch"; await fire(t, "change"); await settle();
  const a = input(m, "dsf-authType") as unknown as HTMLSelectElement;
  a.value = "basic"; await fire(a, "change"); await settle();
  assert.match(m.shadow.querySelector('label[for="dsf-username"]')!.textContent!, /\*/);
  m.unmount();
});

test("edit never shows stored secrets, sends only changed ones, and can remove one", async () => {
  const api = fakeApi(routes([ds({})], { "PATCH /v1/datasources/ds_1": ds({}) }));
  const m = await mountShadow(<AdminDatasources api={api} />);
  await click(m.q('[data-testid="ds-edit-Logs"]'));
  assert.equal(input(m, "dsc-password").value, "");
  assert.equal(input(m, "dsf-baseUrl").value, "http://127.0.0.1:19200");
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.deepEqual(api.calls.find((c) => c.method === "PATCH")!.body, { name: "Logs", config: { baseUrl: "http://127.0.0.1:19200", authType: "none" } }, "no secrets key: stored ones stay");
  await click(m.q('[data-testid="ds-edit-Logs"]'));
  const rm = m.qa<HTMLInputElement>('input[type="checkbox"]').find((c) => /Remove stored/.test(c.closest("label")!.textContent!))!;
  rm.checked = true; await fire(rm, "change");
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.deepEqual((api.calls.filter((c) => c.method === "PATCH")[1].body as { secrets: unknown }).secrets, { password: null });
  m.unmount();
});

test("test connection shows the outcome; set default and delete go through their own calls", async () => {
  const api = fakeApi(routes([ds({}), ds({ id: "ds_2", name: "Staging", default: false })], {
    "POST /v1/datasources/ds_1/test": { ok: true, message: "reachable" },
    "POST /v1/datasources/ds_2/test": () => { throw new ApiError(502, "upstream", "connection refused"); },
    "PATCH /v1/datasources/ds_2": ds({ id: "ds_2", default: true }), "DELETE /v1/datasources/ds_2": undefined }));
  const m = await mountShadow(<AdminDatasources api={api} />);
  await click(m.q('[data-testid="ds-test-Logs"]'));
  assert.match(m.q('[data-testid="ds-test-result-Logs"]').textContent!, /OK.*reachable/);
  await click(m.q('[data-testid="ds-test-Staging"]'));
  assert.match(m.q('[data-testid="ds-test-result-Staging"]').textContent!, /Failed.*connection refused/);
  await click(m.q('[data-testid="ds-default-Staging"]'));
  assert.deepEqual(api.calls.find((c) => c.method === "PATCH")!.body, { default: true });
  await click(m.q('[data-testid="ds-delete-Staging"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /Delete Staging\?/);
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.ok(api.calls.some((c) => c.method === "DELETE" && c.path === "/v1/datasources/ds_2"));
  m.unmount();
});

test("an API error on save stays in the dialog", async () => {
  const api = fakeApi(routes([], { "POST /v1/datasources": () => { throw new ApiError(422, "invalid_config", "baseUrl is not allowed", "Ask the operator."); } }));
  const m = await mountShadow(<AdminDatasources api={api} />);
  await click(m.q('[data-testid="ds-add"]'));
  await type(input(m, "ds-name"), "X"); await type(input(m, "dsf-baseUrl"), "http://x.example");
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /baseUrl is not allowed/);
  m.unmount();
});
