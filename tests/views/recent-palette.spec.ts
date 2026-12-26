// R27-02 (palette confirmation for actions that are not safe) and R27-04 (recents scoped by tenant and user, cleared on sign out).
import { test } from "node:test";
import assert from "node:assert/strict";
import { runPaletteAction } from "../../shell/agent/palette-actions";
import { readRecents, writeRecents, recentKey } from "../../shell/recent";
import { newRegistry } from "../../packages/sdk/src/host";
import { installViews } from "../../shell/views/install";
import { doc, settle } from "./harness";

const store = new Map<string, string>();
(globalThis as Record<string, unknown>).localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, String(v)), removeItem: (k: string) => void store.delete(k) };
const sig = new AbortController().signal;

const spec = (safe: boolean) => { const ran: number[] = []; return { ran, a: { id: "ext.x.wipe", title: "Wipe", description: "Wipe it", safe, run: () => { ran.push(1); return "done"; } } }; };

test("R27-02: an action with safe:false does not run before confirmation, and not at all when declined or when nothing can ask", async () => {
  const s = spec(false);
  let asked: unknown;
  assert.deepEqual(await runPaletteAction(s.a, async (r) => { asked = r; return false; }, sig), { ran: false });
  assert.equal(s.ran.length, 0, "declined");
  assert.deepEqual(asked, { id: "ext.x.wipe", description: "Wipe it", input: {} });
  assert.deepEqual(await runPaletteAction(s.a, undefined, sig), { ran: false });
  assert.equal(s.ran.length, 0, "no confirm dialog available: fail closed");
  let ranAtAsk = -1;
  const r = await runPaletteAction(s.a, async () => { ranAtAsk = s.ran.length; return true; }, sig);
  assert.equal(ranAtAsk, 0, "confirmation comes before the run");
  assert.deepEqual(r, { ran: true, result: "done" });
});

test("R27-02: a safe action runs without asking", async () => {
  const s = spec(true);
  const r = await runPaletteAction(s.a, async () => { throw new Error("must not ask"); }, sig);
  assert.equal(r.ran, true); assert.equal(s.ran.length, 1);
});

test("R27-04: recents are stored per tenant and user", () => {
  store.clear();
  doc.documentElement.dataset.nebulaScope = "acme:u1";
  writeRecents(["nav:/", "shell:theme.set"]);
  assert.deepEqual(readRecents(), ["nav:/", "shell:theme.set"]);
  assert.match(recentKey(), /acme:u1$/);
  doc.documentElement.dataset.nebulaScope = "acme:u2";
  assert.deepEqual(readRecents(), [], "another user on the same browser sees nothing");
  store.set("nebula.recent", JSON.stringify(["legacy"]));
  assert.deepEqual(readRecents(), [], "the old global key is not read");
});

test("R27-04: signing out clears the recents (this user's and the old global key)", async () => {
  store.clear();
  doc.documentElement.dataset.nebulaScope = "acme:u1";
  writeRecents(["nav:/"]); store.set("nebula.recent", "[\"legacy\"]");
  const g = globalThis as Record<string, unknown>;
  const prev = g.fetch;
  g.fetch = async (url: string) => new Response(JSON.stringify(String(url).endsWith("/v1/auth/me") ? { id: "u", roles: ["viewer"], scopes: ["read"] } : {}), { status: 200 });
  doc.cookie = "nebula_csrf=abc";
  const nav = doc.createElement("nav");
  try {
    await installViews({ registry: newRegistry(), nav: nav as unknown as HTMLElement, base: "/b", headers: () => ({}), user: { id: "u", name: "Una", roles: ["viewer"], scopes: ["read"] }, notify: () => {} });
    nav.querySelector("button")!.dispatchEvent(new (g.Event as typeof Event)("click", { bubbles: true }));
    await settle();
  } finally { g.fetch = prev; }
  assert.deepEqual(readRecents(), []);
  assert.equal(store.has("nebula.recent"), false);
});
