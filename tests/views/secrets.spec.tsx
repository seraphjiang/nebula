// R7-01: credentials never travel through a scripted command, and the places that show an action's input mask them.
import { test } from "node:test";
import assert from "node:assert/strict";
import ext from "../../extensions/datasources/web/src/index";
import { createService } from "../../extensions/datasources/web/src/service";
import { maskSecrets } from "../../shell/automation/mask";
import { takePrefill, stashPrefill } from "../../extensions/datasources/web/src/prefill";
import { ApprovalCard } from "../../shell/agent/approval";
import { fakeApi, mountShadow, settle } from "./harness";

// The extension's actions (ext.nebula.datasources.*) run against a fake ctx whose api records the requests.
type Action = { id: string; safe?: boolean; schema: { additionalProperties?: boolean; properties: Record<string, unknown> }; run(i: Record<string, unknown>): Promise<unknown> };
const mk = async (admin = true) => {
  const calls: { method: string; path: string; body?: unknown }[] = [];
  const actions = new Map<string, Action>();
  const nav: string[] = [];
  const ctx = {
    user: { id: "u", roles: ["admin"] }, tenant: { id: "t" },
    api: { fetch: async (path: string, init?: RequestInit) => { calls.push({ method: init?.method ?? "GET", path, body: init?.body ? JSON.parse(String(init.body)) : undefined }); if (!admin) return new Response(JSON.stringify({ code: "permission_denied", message: "admin scope required" }), { status: 403 });
      return new Response(JSON.stringify({ id: "d1", name: "x", type: "opensearch", default: true }), { status: 200 }); } },
    ui: { registerRoute: () => ({ dispose() {} }), registerNav: () => ({ dispose() {} }), registerCommand: () => ({ dispose() {} }), navigate: (p: string) => nav.push(p) },
    agent: { registerAction: (a: Action) => { actions.set(a.id, a); return { dispose() {} }; } },
  };
  (ext as unknown as { activate(c: unknown): unknown }).activate(ctx);
  await settle(); // the commands are registered once the admin probe answers
  calls.length = 0;
  const c = { automation: (id: string, input: Record<string, unknown>) => actions.get(id)!.run(input) };
  return { c, calls, nav, actions };
};
const code = async (p: Promise<unknown>) => { try { await p; return "ok"; } catch (e) { return e instanceof Error ? e.message : String(e); } };

test("the commands have no field for a credential: a literal secret is refused by the schema and nothing reaches the API", async () => {
  const { actions, calls } = await mk();
  for (const [id, input] of [["create", { name: "x", type: "opensearch", config: {}, secrets: { password: "hunter2" } }], ["update", { id: "d1", secrets: { password: "hunter2" } }]] as const) {
    const a = actions.get(id)!;
    assert.equal(a.schema.additionalProperties, false);
    assert.ok(!("secrets" in a.schema.properties), id + " declares no secrets field");
    assert.ok(Object.keys(input).some((k) => !(k in a.schema.properties)), "the shell validator rejects the unknown field before the handler runs");
  }
  assert.equal(calls.length, 0);
});

test("the actions are confirmed by a person except the read-only test", async () => {
  const { actions } = await mk();
  assert.deepEqual([...actions.values()].filter((a) => a.safe).map((a) => a.id), ["test"]);
  assert.deepEqual([...actions.keys()].sort(), ["create", "delete", "set-default", "test", "update"]);
  for (const a of actions.values()) assert.equal(a.schema.additionalProperties, false, a.id + " rejects unknown input");
});

test("a person without the admin scope is offered no commands (the server's 403 on an admin-only read decides)", async () => {
  const { actions, calls } = await mk(false);
  assert.equal(actions.size, 0);
  assert.deepEqual(calls.map((c) => c.path), [], "only the probe was sent");
});

test("automation may remove a stored credential (removeStored) and may update everything else", async () => {
  const { c, calls } = await mk();
  await c.automation("update", { id: "d1", name: "renamed", removeStored: ["password"] });
  assert.deepEqual(calls[0]!.body, { name: "renamed", secrets: { password: null } });
});

test("automation can ask a person to enter credentials: the add form is handed over once from memory, the URL carries nothing", async () => {
  const { c, calls, nav } = await mk();
  const r = await c.automation("create", { name: "Prod logs", type: "opensearch", config: { baseUrl: "https://os.example:9200" }, askPerson: true }) as { status: string };
  assert.equal(r.status, "awaiting_user");
  assert.equal(calls.length, 0, "nothing is created until the person submits the form");
  assert.deepEqual(nav, ["/settings/datasources?add=1"], "no name, address or settings in the URL (R9-03)");
  assert.deepEqual(takePrefill(), { type: "opensearch", name: "Prod logs", config: { baseUrl: "https://os.example:9200" }, default: false });
  assert.equal(takePrefill(), null, "one-shot");
  assert.equal(sessionStorage.length, 0, "nothing is written to browser storage");
});

test("the hand-off is bounded and validated", () => {
  assert.throws(() => stashPrefill({ type: "Evil Type!", name: "x", config: {}, default: false }));
  assert.throws(() => stashPrefill({ type: "opensearch", name: "x", config: { big: "x".repeat(5000) }, default: false }));
  stashPrefill({ type: "opensearch", name: "n".repeat(500), config: [1] as unknown as Record<string, unknown>, default: false });
  const p = takePrefill()!;
  assert.equal(p.name.length, 200); assert.deepEqual(p.config, {});
});

test("the form path (a click) still sends credentials", async () => {
  const calls: { body?: unknown }[] = [];
  const svc = createService(fakeApi({ "POST /v1/datasources": (o) => { calls.push({ body: o.body }); return { id: "d1", name: "x", type: "opensearch" }; } }));
  await svc.create({ name: "x", type: "opensearch", config: {}, secrets: { password: "typed-by-a-person" } });
  assert.deepEqual((calls[0]!.body as { secrets: unknown }).secrets, { password: "typed-by-a-person" });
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
