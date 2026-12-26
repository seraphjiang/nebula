// R7-01: credentials never travel through a scripted command, and the places that show an action's input mask them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createCommands, CommandError } from "../../shell/automation/commands";
import { registerViewCommands } from "../../shell/views/commands";
import { maskSecrets } from "../../shell/automation/mask";
import { takePrefill, PREFILL_KEY } from "../../shell/views/prefill";
import { ApprovalCard } from "../../shell/agent/approval";
import { fakeApi, mountShadow } from "./harness";

const mk = () => {
  const c = createCommands({ scopes: ["admin"], automation: () => true });
  const api = fakeApi({ "POST /v1/datasources": { id: "d1", name: "x", type: "opensearch", default: true }, "PATCH /v1/datasources/d1": { id: "d1", name: "x", type: "opensearch" } });
  const nav: string[] = [];
  registerViewCommands(c, api, { navigate: (p) => nav.push(p) });
  return { c, api, nav };
};
const code = async (p: Promise<unknown>) => { try { await p; return "ok"; } catch (e) { return e instanceof CommandError ? e.code + "|" + e.message : String(e); } };

test("automation cannot set a literal secret on create or update; nothing reaches the API", async () => {
  const { c, api } = mk();
  const r1 = await code(c.automation("datasource.create", { name: "x", type: "opensearch", config: { baseUrl: "http://a.example" }, secrets: { password: "hunter2" } }));
  assert.match(r1, /^failed\|.*secrets_not_allowed/);
  assert.doesNotMatch(r1, /hunter2/, "the refusal does not echo the secret");
  const r2 = await code(c.automation("datasource.update", { id: "d1", secrets: { password: "hunter2", apiKey: null } }));
  assert.match(r2, /secrets_not_allowed/);
  assert.equal(api.calls.length, 0);
});

test("automation may remove a stored secret (null) and may update everything else", async () => {
  const { c, api } = mk();
  await c.automation("datasource.update", { id: "d1", name: "renamed", secrets: { password: null } });
  assert.deepEqual(api.calls[0]!.body, { name: "renamed", secrets: { password: null } });
});

test("automation can ask a person to enter credentials: the add form is handed over once through sessionStorage, the URL carries nothing", async () => {
  const { c, api, nav } = mk();
  const r = await c.automation("datasource.create", { name: "Prod logs", type: "opensearch", config: { baseUrl: "https://os.example:9200" }, secretsFromUser: true }) as { status: string };
  assert.equal(r.status, "awaiting_user");
  assert.equal(api.calls.length, 0, "nothing is created until the person submits the form");
  assert.deepEqual(nav, ["/admin/datasources?add=1"], "no name, address or settings in the URL (R9-03)");
  assert.deepEqual(takePrefill(), { type: "opensearch", name: "Prod logs", config: { baseUrl: "https://os.example:9200" }, default: false });
  assert.equal(takePrefill(), null, "one-shot");
});

test("the hand-off is bounded and validated; garbage is ignored", () => {
  sessionStorage.setItem(PREFILL_KEY, "{not json"); assert.equal(takePrefill(), null);
  sessionStorage.setItem(PREFILL_KEY, JSON.stringify({ type: "Evil Type!", name: "x", config: {} })); assert.equal(takePrefill(), null);
  sessionStorage.setItem(PREFILL_KEY, JSON.stringify({ type: "opensearch", name: "n".repeat(500), config: [1] }));
  const p = takePrefill()!;
  assert.equal(p.name.length, 200); assert.deepEqual(p.config, {});
  sessionStorage.setItem(PREFILL_KEY, "x".repeat(5000)); assert.equal(takePrefill(), null);
});

test("the form path (a click) still sends credentials", async () => {
  const { c, api } = mk();
  await c.ui("datasource.create", { name: "x", type: "opensearch", config: {}, secrets: { password: "typed-by-a-person" } });
  assert.deepEqual((api.calls[0]!.body as { secrets: unknown }).secrets, { password: "typed-by-a-person" });
});

test("maskSecrets hides values under secret-looking keys, keeps keys and nulls, does not touch other data", () => {
  const out = maskSecrets({ name: "x", config: { baseUrl: "http://a" }, secrets: { password: "p", apiKey: "k", gone: null }, nested: [{ token: "t", ok: 1 }] });
  assert.deepEqual(out, { name: "x", config: { baseUrl: "http://a" }, secrets: { password: "***", apiKey: "***", gone: null }, nested: [{ token: "***", ok: 1 }] });
});

test("the approval card shows *** for secrets in the input and in the diff", async () => {
  const m = await mountShadow(<ApprovalCard approvalId="a1" action="createDatasource" input={{ name: "x", secrets: { password: "hunter2" } }} diff={{ before: null, after: { secrets: { password: "hunter2" }, name: "x" } }} onDecide={() => {}} />);
  assert.doesNotMatch(m.text(), /hunter2/);
  assert.match(m.text(), /\*\*\*/);
  m.unmount();
});
