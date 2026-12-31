import { test } from "node:test";
import assert from "node:assert/strict";
import { newRegistry } from "../../packages/sdk/src/host";
import { installViews } from "../../shell/views/install";
import { doc, settle } from "./harness";

const me = (scopes: string[], roles: string[]) => async (url: string) =>
  new Response(JSON.stringify(url.endsWith("/v1/auth/me") ? { id: "u", roles, scopes } : {}), { status: url.endsWith("/v1/auth/me") ? 200 : 404 });

async function install(scopes: string[], roles: string[], cookie = "") {
  const g = globalThis as Record<string, unknown>;
  const prevFetch = g.fetch;
  g.fetch = me(scopes, roles);
  doc.cookie = cookie ? cookie : "nebula_csrf=; Max-Age=0";
  const registry = newRegistry();
  const nav = doc.createElement("nav");
  try {
    await installViews({ registry, nav: nav as unknown as HTMLElement, base: "/b", headers: () => ({}), user: { id: "u", name: "Una", roles, scopes }, notify: () => {} });
  } finally { g.fetch = prevFetch; }
  return { registry, nav };
}

test("admins get the admin route and nav entry; everyone gets My extensions", async () => {
  const { registry } = await install(["admin", "read"], ["admin"]);
  assert.deepEqual([...registry.nav.values()].map((n) => n.title).sort(), ["Extensions", "My extensions", "Notices", "Settings"]);
  assert.ok(registry.routes.has("/notices") && registry.routes.has("/admin/extensions") && registry.routes.has("/me/extensions") && registry.routes.has("/settings") && registry.routes.has("/settings/me"));
  assert.equal(registry.routes.get("/admin/extensions")!.extensionId, "nebula.shell");
});

test("non-admins get no admin nav and the admin route renders only a notice", async () => {
  const { registry } = await install(["read", "query"], ["viewer"]);
  assert.deepEqual([...registry.nav.values()].map((n) => n.title), ["My extensions"]);
  assert.ok(registry.routes.has("/notices"), "a deep link to the notices gets the administrators-only notice, never data");
  const root = doc.createElement("div").attachShadow({ mode: "open" });
  const d = await registry.routes.get("/admin/extensions")!.mount({ root, route: { path: "/admin/extensions", params: {}, query: new URLSearchParams() }, theme: { mode: "light", subscribe: () => ({ dispose() {} }) }, signal: new AbortController().signal });
  assert.equal((root as unknown as Element).textContent, "This page is for administrators.");
  assert.equal(root.querySelector("[data-view]"), null, "no admin UI");
  (d as { dispose(): void }).dispose();
  await settle();
  assert.equal(root.childNodes.length, 0);
});

test("the user menu shows who is signed in, and Sign out only for cookie sessions", async () => {
  const withSession = await install(["read"], ["viewer"], "nebula_csrf=abc");
  assert.match(withSession.nav.textContent!, /Una/);
  assert.equal(withSession.nav.querySelectorAll("button").length, 1);
  assert.equal(withSession.nav.querySelector("button")!.textContent, "Sign out");
  const noSession = await install(["read"], ["viewer"]);
  assert.equal(noSession.nav.querySelectorAll("button").length, 0, "token or proxy auth has no session to end");
});

test("when /v1/auth/me is unavailable the boot payload's roles decide", async () => {
  const g = globalThis as Record<string, unknown>;
  const prev = g.fetch;
  g.fetch = async () => new Response("{}", { status: 404 });
  try {
    const registry = newRegistry();
    await installViews({ registry, nav: doc.createElement("nav") as unknown as HTMLElement, base: "", headers: () => ({}), user: { id: "u", roles: ["admin"] }, notify: () => {} });
    assert.ok(registry.nav.has("shell.admin-extensions"));
  } finally { g.fetch = prev; }
});

test("a custom role that carries the admin scope is recognised through the scopes in the boot payload", async () => {
  const { registry } = await install(["admin"], ["ops-lead"]);
  assert.ok(registry.nav.has("shell.admin-extensions"));
});
