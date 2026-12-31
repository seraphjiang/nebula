import { test } from "node:test";
import assert from "node:assert/strict";
import { Tokens } from "../../shell/views/tokens";
import { ApiError } from "../../shell/views/api";
import { click, fakeApi, mountShadow, settle } from "./harness";

const future = new Date(Date.now() + 3600_000).toISOString();
const tk = (id: string, over: Record<string, unknown> = {}) => ({ id, label: id, scopes: ["read"], datasources: [], expiresAt: future, ...over });
const SECRET = "nbl_SECRET-VALUE-0123456789abcdef";

test("tokens: list, create shows the secret once in a redacted field, rotate and revoke", async () => {
  let items = [tk("tk_a", { lastUsedAt: new Date().toISOString() }), tk("tk_old", { revoked: true })];
  const api = fakeApi({
    "GET /v1/tokens": () => ({ items }),
    "POST /v1/tokens": (o) => { const b = o.body as { scopes: string[] }; items = [tk("tk_new", { scopes: b.scopes }), ...items]; return { ...tk("tk_new", { scopes: b.scopes }), token: SECRET }; },
    "POST /v1/tokens/tk_a/rotate": () => ({ ...tk("tk_a2"), token: SECRET }),
    "DELETE /v1/tokens/tk_a": () => { items = items.filter((t) => t.id !== "tk_a"); },
  });
  const m = await mountShadow(<Tokens api={api} scopes={["read", "query"]} />);
  assert.equal(m.qa("tr[data-token]").length, 2);
  assert.match(m.q('tr[data-token="tk_old"]').textContent!, /revoked/);
  assert.equal(m.qa('[data-testid="rotate-tk_old"]').length, 0, "no actions on a revoked token");
  assert.equal(m.qa('[data-testid="token-all"]').length, 0, "only admins see everyone's tokens");

  await click(m.q('[data-testid="token-new"]'));
  assert.equal(m.qa('[data-testid="scope-admin"]').length, 0, "only offers scopes the user has");
  await click(m.q('[data-testid="scope-query"]'));
  await click(m.q('[data-testid="dialog-confirm"]'));
  const create = api.calls.find((c) => c.method === "POST" && c.path === "/v1/tokens")!;
  assert.deepEqual((create.body as { scopes: string[] }).scopes, ["read", "query"]);
  const field = m.q<HTMLInputElement>('[data-testid="token-secret"]');
  assert.equal(field.value, SECRET);
  assert.ok(field.closest("[data-nebula-redact]"), "secret sits in a redacted container");
  assert.ok(!m.text().includes(SECRET), "secret is not part of the visible text");
  await click(m.q('[data-testid="token-done"]'));
  assert.equal(m.qa('[data-testid="token-secret"]').length, 0);
  assert.ok(!m.host.outerHTML.includes(SECRET) && !m.text().includes(SECRET), "secret gone after closing");

  await click(m.q('[data-testid="rotate-tk_a"]'));
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.equal(m.q<HTMLInputElement>('[data-testid="token-secret"]').value, SECRET);
  await click(m.q('[data-testid="token-done"]'));

  await click(m.q('[data-testid="revoke-tk_a"]'));
  await click(m.q('[data-testid="dialog-confirm"]'));
  await settle();
  assert.ok(api.calls.some((c) => c.method === "DELETE" && c.path === "/v1/tokens/tk_a"));
  assert.equal(m.qa('tr[data-token="tk_a"]').length, 0);
  m.unmount();
});

test("tokens: a server refusal is shown and nothing is created", async () => {
  const { ApiError } = await import("../../shell/views/api");
  const api = fakeApi({ "GET /v1/tokens": { items: [] }, "POST /v1/tokens": () => { throw new ApiError(403, "scope_escalation", "you cannot grant the 'admin' scope"); } });
  const m = await mountShadow(<Tokens api={api} scopes={["read"]} />);
  assert.match(m.text(), /No tokens yet/);
  await click(m.q('[data-testid="token-new"]'));
  await click(m.q('[data-testid="dialog-confirm"]'));
  assert.match(m.text(), /cannot grant/);
  assert.equal(m.qa('[data-testid="token-secret"]').length, 0);
  m.unmount();
});

test("tokens: a server without token support says so in plain words (X25.10), no raw API error, no dead New token button", async () => {
  const { ApiError } = await import("../../shell/views/api");
  const api = fakeApi({ "GET /v1/tokens": () => { throw new ApiError(501, "not_implemented", "operation listTokens is defined in the API but not implemented yet", "It is planned for milestone M3"); } });
  const m = await mountShadow(<Tokens api={api} scopes={["admin"]} isAdmin />);
  await settle();
  assert.match(m.text(), /not available on this server/);
  assert.doesNotMatch(m.text(), /defined in the API|milestone/);
  assert.equal(m.qa('[data-testid="token-new"]').length, 0);
  m.unmount();
});

test("X25.20: a server without tokens says what to use instead; with tokens a strip counts active, expired and revoked", async () => {
  const none = await mountShadow(<Tokens api={fakeApi({ "GET /v1/tokens": () => { throw new ApiError(501, "not_implemented", "not implemented"); } })} scopes={["read"]} />);
  await settle();
  assert.equal(none.qa('[data-testid="tokens-alternatives"]').length, 1);
  none.unmount();
  const m = await mountShadow(<Tokens api={fakeApi({ "GET /v1/tokens": () => ({ items: [tk("a"), tk("b", { revoked: true }), tk("c", { expiresAt: new Date(Date.now() - 1000).toISOString() })] }) })} scopes={["read"]} />);
  await settle();
  assert.match(m.q('[data-testid="token-summary"]').textContent ?? "", /Active1.*Expired1.*Revoked1/);
  m.unmount();
});

test("R87-01: a token the administrator cannot revoke has its button off and says why", async () => {
  const api = fakeApi({ "GET /v1/tokens": () => ({ items: [tk("tk_mine", { owner: "u1", canRevoke: true }), tk("tk_wide", { owner: "u2", canRevoke: false, scopes: ["admin"] })] }) });
  const m = await mountShadow(<Tokens api={api} scopes={["read", "admin"]} isAdmin />);
  await click(m.q('[data-testid="token-all"]'));
  await settle();
  assert.equal(m.q<HTMLButtonElement>('[data-testid="revoke-tk_wide"]').disabled, true);
  assert.equal(m.q<HTMLButtonElement>('[data-testid="revoke-tk_mine"]').disabled, false);
  assert.match(m.q('[data-testid="why-tk_wide"]').textContent!, /fewer scopes or data sources/);
  assert.equal(m.q('[data-testid="revoke-tk_wide"]').getAttribute("aria-describedby"), "why-tk_wide");
  m.unmount();
});

// flake-27: a server without token support answers 501 and the area becomes a notice. Until that answer is in, no control may be on screen: a checkbox drawn first and then removed
// is detached from under the pointer (the settings hub spec failed on it under load).
test("tokens: no controls are drawn before the first answer, so a 501 never pulls a checkbox away", async () => {
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => { release = r; });
  const api = fakeApi({ "GET /v1/tokens": async () => { await gate; throw new ApiError(501, "not_implemented", "not implemented"); } });
  const m = await mountShadow(<Tokens api={api} scopes={["read"]} isAdmin />);
  assert.equal(m.qa('[data-testid="token-all"]').length, 0, "no checkbox while the list loads");
  assert.equal(m.qa('[data-testid="token-new"]').length, 0, "no New token button while the list loads");
  assert.equal(m.q('[data-testid="settings-tokens"]').getAttribute("aria-busy"), "true");
  release(); await settle();
  assert.equal(m.q('[data-testid="settings-tokens"]').getAttribute("data-unavailable"), "true");
  assert.equal(m.qa('[data-testid="token-all"]').length, 0);
  m.unmount();
  // with token support the controls come with the first answer and stay while a reload runs
  let n = 0; let release2: () => void = () => {};
  const gate2 = new Promise<void>((r) => { release2 = r; });
  const ok = fakeApi({ "GET /v1/tokens": async () => { if (n++ === 0) await gate2; return { items: [tk("tk_a")] }; } });
  const w = await mountShadow(<Tokens api={ok} scopes={["read"]} isAdmin />);
  assert.equal(w.qa('[data-testid="token-all"]').length, 0);
  release2(); await settle();
  const box = w.q('[data-testid="token-all"]');
  assert.ok(box);
  await click(box);
  assert.equal(w.q('[data-testid="token-all"]'), box, "the same element after a reload: it is not replaced");
  w.unmount();
});

test("X25.p24-5: while the tokens load, the panel says Loading in words", async () => {
  let release!: () => void;
  const gate = new Promise<void>((r) => { release = r; });
  const api = fakeApi({ "GET /v1/tokens": async () => { await gate; return { items: [] }; } });
  const m = await mountShadow(<Tokens api={api} scopes={["read"]} />);
  assert.match(m.q('[data-testid="settings-tokens"]').textContent!, /Loading/);
  release(); await settle();
  assert.doesNotMatch(m.text(), /Loading/);
  m.unmount();
});
