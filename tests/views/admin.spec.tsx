import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { AdminExtensions } from "../../shell/views/admin";
import { byText, click, fakeApi, forbidden, mountShadow, settle, type, field, fire } from "./harness";

const hello = { id: "nebula.hello", name: "Hello", version: "0.1.0", state: "installed", policy: "blocked", verified: false, requestedPermissions: ["kv", "datasource:logs"], pendingPermissions: ["kv", "datasource:logs"], grantedPermissions: [] };
const page = (items: unknown[]) => ({ items, nextCursor: null });
const plan = (over: Record<string, unknown> = {}) => ({ action: "install", id: "x", ok: true, steps: [{ action: "install", id: "x", version: "1" }], problems: [], dependents: [], requiresConfirmation: false, ...over });
const noVersions = () => { throw new ApiError(404, "not_found", "no versions"); };

test("installed tab lists extensions with status and signed badges and an approve action", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([hello]), "GET /v1/extensions/nebula.hello/versions": noVersions });
  const m = await mountShadow(<AdminExtensions api={api} />);
  const row = m.q('tr[data-ext="nebula.hello"]');
  assert.match(row.textContent!, /Awaiting approval/);
  assert.match(m.q('[data-testid="unsigned-note"]').textContent!, /unsigned/i, "Installed: unsigned is said once, above the table (the Store keeps the marker per entry: it is an install decision)");
  assert.doesNotMatch(row.textContent!, /Unsigned/, "not repeated on every row");
  assert.ok(byText(m, "button", "Review and approve"));
  assert.equal(m.qa("select").some((s) => s.getAttribute("aria-label") === "Policy for Hello"), false, "no policy select on the row any more");
  assert.match(m.q('[data-testid="policy-nebula.hello"]').textContent!, /Blocked/, "policy is quiet text");
  assert.ok(m.q('[data-testid="row-menu-nebula.hello"]'), "policy and uninstall live in a row menu");
  assert.equal(m.qa("button").some((b) => b.textContent === "Uninstall"), false, "no red Uninstall button on the row");
  m.unmount();
});

test("approve dialog lists the agent actions that run without a click, and nothing when there are none (R116-04)", async () => {
  const agentExt = { ...hello, requestedPermissions: ["agent:contribute"], pendingPermissions: ["agent:contribute"], manifest: { contributes: { agent: { safeActions: ["peek", "list-things", "bad id!"] } } } };
  const api = fakeApi({ "GET /v1/extensions": page([agentExt]), "GET /v1/extensions/nebula.hello/versions": noVersions });
  const m = await mountShadow(<AdminExtensions api={api} />);
  await click(byText(m, "button", "Review and approve")!);
  const box = m.q('[role="dialog"] [data-testid="no-click-actions"]');
  assert.deepEqual([...box.querySelectorAll("code")].map((c) => c.textContent), ["peek", "list-things"], "ids of another form are dropped");
  assert.match(m.q('[role="dialog"]').textContent!, /run without asking you/);
  assert.match(box.textContent!, /up to 5 automatic runs per message in all/, "R118-04: the true cap, not one per action"); assert.doesNotMatch(box.textContent!, /per action per turn/);
  m.unmount();
  const plain = fakeApi({ "GET /v1/extensions": page([hello]), "GET /v1/extensions/nebula.hello/versions": noVersions });
  const m2 = await mountShadow(<AdminExtensions api={plain} />);
  await click(byText(m2, "button", "Review and approve")!);
  assert.equal(m2.qa('[data-testid="no-click-actions"]').length, 0);
  m2.unmount();
});

test("approve dialog shows each permission, marks new ones, and PATCHes policy plus exactly the missing grants", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([hello]), "GET /v1/extensions/nebula.hello/versions": noVersions, "PATCH /v1/extensions/nebula.hello": { ...hello, policy: "default-on", state: "enabled" } });
  const m = await mountShadow(<AdminExtensions api={api} />);
  await click(byText(m, "button", "Review and approve")!);
  const dlg = m.q('[role="dialog"]');
  assert.match(dlg.textContent!, /kv/);
  assert.match(dlg.textContent!, /datasource:logs/);
  assert.equal(m.qa(".nb-badge").filter((b) => b.textContent === "new").length, 2);
  const sel = field(m, "Who can use it") as unknown as HTMLSelectElement;
  sel.value = "default-on"; await fire(sel, "change");
  await click(byText(m, "button", "Approve and grant")!);
  assert.deepEqual(api.calls.find((c) => c.method === "PATCH")!.body, { policy: "default-on", grantPermissions: ["kv", "datasource:logs"] });
  m.unmount();
});

test("pending update shows a permission diff and approves exactly the new permissions at that version", async () => {
  const active = { ...hello, state: "enabled", policy: "opt-in", pendingPermissions: [], grantedPermissions: ["kv"], requestedPermissions: ["kv"], verified: true };
  const versions = { id: "nebula.hello", rollbackAvailable: true, previous: null,
    active: { version: "0.1.0", status: "active", permissions: ["kv"], newPermissions: [], signed: true, revoked: false },
    pending: { version: "0.2.0", status: "pending", permissions: ["kv", "http:api.example.test"], newPermissions: ["http:api.example.test"], signed: true, revoked: false } };
  const api = fakeApi({ "GET /v1/extensions": page([active]), "GET /v1/extensions/nebula.hello/versions": versions,
    "POST /v1/extensions/nebula.hello/update/approve": versions, "POST /v1/extensions/nebula.hello/rollback": versions });
  const m = await mountShadow(<AdminExtensions api={api} />);
  assert.match(m.text(), /Update 0\.2\.0/);
  await click(m.q('[data-testid="row-menu-nebula.hello"]'));
  assert.ok(m.qa('[role="menuitem"]').some((b) => b.textContent === "Roll back"), "rollback offered when available");
  await click(byText(m, "button", "Review update")!);
  const dlg = m.q('[role="dialog"]');
  assert.match(dlg.textContent!, /http:api\.example\.test/);
  assert.equal(dlg.querySelectorAll(".nb-badge").length >= 2, true);
  await click(byText(m, "button", "Approve update")!);
  const call = api.calls.find((c) => c.path.endsWith("/update/approve"))!;
  assert.deepEqual(call.body, { version: "0.2.0", grantPermissions: ["http:api.example.test"] });
  m.unmount();
});

test("uninstall asks first, rollback is a separate confirmed action", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([{ ...hello, policy: "opt-in", state: "approved", pendingPermissions: [] }]),
    "GET /v1/extensions/nebula.hello/versions": noVersions, "DELETE /v1/extensions/nebula.hello": undefined,
    "POST /v1/extensions/plan": plan({ action: "uninstall", id: "nebula.hello" }) });
  const m = await mountShadow(<AdminExtensions api={api} />);
  await click(m.q('[data-testid="row-menu-nebula.hello"]')); await click(m.q('[data-testid="uninstall-nebula.hello"]'));
  assert.equal(api.calls.some((c) => c.method === "DELETE"), false, "nothing deleted before confirming");
  assert.match(m.q('[role="dialog"]').textContent!, /Uninstall Hello\?/);
  await click(m.qa('[role="dialog"] button').find((b) => b.textContent === "Uninstall")!);
  assert.equal(api.calls.filter((c) => c.method === "DELETE").length, 1);
  m.unmount();
});

test("revoked extensions raise a visible notice", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([{ ...hello, state: "revoked", policy: "opt-in" }]), "GET /v1/extensions/nebula.hello/versions": noVersions });
  const m = await mountShadow(<AdminExtensions api={api} />);
  assert.match(m.q('[role="alert"]').textContent!, /Hello 0\.1\.0 was revoked/);
  m.unmount();
});

test("store tab: unsigned installs need an explicit acknowledgement; signed ones do not", async () => {
  const entries = [
    { id: "a.unsigned", name: "Unsigned one", latestVersion: "1.0.0", publisher: "p", verified: false, categories: ["tools"], requestedPermissions: ["kv"] },
    { id: "b.signed", name: "Signed one", latestVersion: "1.0.0", publisher: "p", verified: true, categories: ["data"], requestedPermissions: [] },
  ];
  const api = fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": (o) => page(entries.filter((e) => !o.query?.category || e.categories.includes(String(o.query.category)))),
    "POST /v1/extensions/plan": plan(), "POST /v1/extensions": { ...hello } });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  assert.deepEqual(m.qa("select option").map((o) => o.textContent), ["All categories", "data", "tools"]);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Unsigned one")!);
  const install = () => m.qa('[role="dialog"] button').find((b) => b.textContent === "Install only") as HTMLButtonElement;
  assert.equal(install().disabled, true);
  const box = m.q<HTMLInputElement>('[data-testid="install-unsigned-ack"]');
  box.checked = true; await fire(box, "change");
  assert.equal(install().disabled, false);
  await click(install());
  assert.deepEqual(api.calls.find((c) => c.method === "POST" && c.path === "/v1/extensions")!.body, { id: "a.unsigned", allowUnsigned: true });
  m.unmount();

  const m2 = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await click(m2.qa("button").find((b) => b.getAttribute("aria-label") === "Install Signed one")!);
  assert.equal(m2.qa('[data-testid="install-unsigned-ack"]').length, 0, "no acknowledgement for signed extensions");
  await click(m2.qa('[role="dialog"] button').find((b) => b.textContent === "Install only")!);
  assert.deepEqual(api.calls.filter((c) => c.method === "POST" && c.path === "/v1/extensions").at(-1)!.body, { id: "b.signed", allowUnsigned: false });
  m2.unmount();
});

test("search sends the query", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([]) });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await type(field(m, "Search the store"), "hello");
  await fire(m.q("form"), "submit"); await settle();
  assert.equal(api.calls.filter((c) => c.path === "/v1/store/extensions").at(-1)!.query!.q, "hello");
  assert.match(m.text(), /No extensions match/);
  m.unmount();
});

test("403s render a plain message in every tab instead of crashing", async () => {
  const deny = { "GET /v1/extensions": forbidden, "GET /v1/store/extensions": forbidden, "GET /v1/store/revocations": forbidden, "GET /v1/audit": forbidden, "GET /v1/store/policy": forbidden };
  for (const tab of ["installed", "store", "revocations", "audit", "settings"]) {
    const m = await mountShadow(<AdminExtensions api={fakeApi(deny)} initialTab={tab} />);
    await settle();
    assert.match(m.q('[role="alert"]').textContent!, /role does not allow this/, tab);
    m.unmount();
  }
});

test("audit tab filters by action and pages with a cursor", async () => {
  const ev = (seq: number) => ({ seq, time: "2026-01-02T03:04:05Z", actor: "root", action: "extension.install", target: "a@1", outcome: "ok", detail: {} });
  const api = fakeApi({ "GET /v1/audit": (o) => (o.query?.cursor ? { items: [ev(1)], nextCursor: null } : { items: [ev(2)], nextCursor: "c1" }) });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="audit" />);
  assert.equal(m.qa("tbody tr").length, 1);
  assert.match(m.text(), /2026-01-02 03:04:05Z/);
  await click(byText(m, "button", "Load more")!);
  assert.equal(m.qa("tbody tr").length, 2);
  assert.equal(byText(m, "button", "Load more"), undefined);
  await type(field(m, "Action"), "extension.install");
  await fire(m.qa("form")[0]!, "submit"); await settle();
  assert.equal(api.calls.at(-1)!.query!.action, "extension.install");
  m.unmount();
});

test("tabs follow the WAI-ARIA pattern (roving tabindex, arrow keys)", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([]) });
  const m = await mountShadow(<AdminExtensions api={api} />);
  const tabs = m.qa('[role="tab"]');
  assert.deepEqual(tabs.map((t) => t.getAttribute("tabindex")), ["0", "-1", "-1", "-1", "-1"]);
  await fire(tabs[0]!.parentElement!, "keydown", { key: "ArrowRight" }); await settle();
  assert.equal(m.qa('[role="tab"]')[1]!.getAttribute("aria-selected"), "true");
  m.unmount();
});

test("store: installing an extension with dependencies shows them and sends the plan's confirm token", async () => {
  const entry = { id: "a.app", name: "App", latestVersion: "1.0.0", publisher: "p", verified: true, categories: [], requestedPermissions: [] };
  const withDeps = plan({ id: "a.app", confirm: "plan-abc", requiresConfirmation: true,
    steps: [{ action: "install", id: "a.lib", version: "1.1.0", source: "local", trust: "builtin", signed: true }, { action: "install", id: "a.app", version: "1.0.0", source: "local" }] });
  const api = fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([entry]), "POST /v1/extensions/plan": withDeps, "POST /v1/extensions": { ...hello } });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install App")!);
  assert.deepEqual(api.calls.find((c) => c.path === "/v1/extensions/plan")!.body, { action: "install", id: "a.app" });
  assert.match(m.q('[data-testid="install-dep-list"]').textContent!, /a\.lib/);
  const btn = m.qa('[role="dialog"] button').find((b) => /Install with 1 dependency/.test(b.textContent!))!;
  await click(btn); await settle();
  assert.deepEqual(api.calls.find((c) => c.method === "POST" && c.path === "/v1/extensions")!.body, { id: "a.app", allowUnsigned: false, withDependencies: true, confirm: "plan-abc" });
  m.unmount();
});

test("store: a plan with problems cannot be installed and says why", async () => {
  const entry = { id: "a.app", name: "App", latestVersion: "1.0.0", publisher: "p", verified: true, categories: [], requestedPermissions: [] };
  const bad = plan({ id: "a.app", ok: false, problems: [{ code: "version_out_of_range", id: "a.app", message: "a.app requires a.lib ^2 but 1.0.0 is installed", hint: "Install a newer a.lib." }] });
  const api = fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([entry]), "POST /v1/extensions/plan": bad });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install App")!); await settle();
  assert.doesNotMatch(m.q('[role="dialog"]').textContent!, /version out of range/); // X25.p15-5: the code is not shown
  assert.match(m.q('[role="dialog"]').textContent!, /a\.app requires a\.lib \^2 but 1\.0\.0 is installed\. Install a newer a\.lib\./);
  const btn = m.qa('[role="dialog"] button').find((b) => b.textContent === "Install only") as HTMLButtonElement;
  assert.equal(btn.disabled, true);
  m.unmount();
});

test("uninstall names the extensions that need it and cascades only with the plan's confirm token", async () => {
  const api = fakeApi({ "GET /v1/extensions": page([{ ...hello, policy: "opt-in", state: "approved", pendingPermissions: [] }]),
    "GET /v1/extensions/nebula.hello/versions": noVersions, "DELETE /v1/extensions/nebula.hello": undefined,
    "POST /v1/extensions/plan": plan({ action: "uninstall", id: "nebula.hello", dependents: ["a.top"], confirm: "nebula.hello+a.top", requiresConfirmation: true }) });
  const m = await mountShadow(<AdminExtensions api={api} />);
  await click(m.q('[data-testid="row-menu-nebula.hello"]')); await click(m.q('[data-testid="uninstall-nebula.hello"]')); await settle();
  assert.match(m.q('[data-testid="remove-dependents"]').textContent!, /a\.top/);
  await click(m.qa('[role="dialog"] button').find((b) => b.textContent === "Uninstall")!); await settle();
  const del = api.calls.find((c) => c.method === "DELETE")!;
  assert.deepEqual(del.query, { cascade: "true", confirm: "nebula.hello+a.top" });
  m.unmount();
});

// X25.8: install and enable in one action
const entry = { id: "nebula.hello", name: "Hello", latestVersion: "0.1.0", publisher: "p", verified: false, categories: [], requestedPermissions: ["kv", "datasource:logs"] };
const storeApi = (over: Record<string, unknown> = {}) => fakeApi({ "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([entry]), "POST /v1/extensions/plan": plan(), "POST /v1/extensions": { ...hello },
  "PATCH /v1/extensions/nebula.hello": { ...hello, policy: "opt-in", pendingPermissions: [] }, "PUT /v1/me/extensions/nebula.hello": { ...hello, enabled: true }, ...over });
const dlgBtn = (m: ReturnType<typeof Object>, id: string) => m.q(`[role="dialog"] [data-testid="${id}"]`) as HTMLButtonElement;

test("X25.8: one Install and enable installs, approves exactly the listed permissions, turns it on for me; the unsigned acknowledgement stays explicit", async () => {
  const api = storeApi();
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" reload={() => { (globalThis as { __reloaded?: number }).__reloaded = 1; }} />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Hello")!);
  assert.match(m.q('[role="dialog"]').textContent!, /kv/, "permissions are on the dialog before anything is granted");
  assert.equal(dlgBtn(m, "install-enable").disabled, true, "unsigned: nothing happens until the acknowledgement is ticked");
  const ack = m.q<HTMLInputElement>('[data-testid="install-unsigned-ack"]'); ack.checked = true; await fire(ack, "change");
  assert.equal(dlgBtn(m, "install-enable").disabled, false);
  await click(dlgBtn(m, "install-enable")); await settle();
  assert.deepEqual(api.calls.filter((c) => c.method !== "GET" && c.path !== "/v1/extensions/plan").map((c) => `${c.method} ${c.path}`), ["POST /v1/extensions", "PATCH /v1/extensions/nebula.hello", "PUT /v1/me/extensions/nebula.hello"]);
  assert.deepEqual(api.calls.find((c) => c.method === "POST" && c.path === "/v1/extensions")!.body, { id: "nebula.hello", allowUnsigned: true });
  assert.deepEqual(api.calls.find((c) => c.method === "PATCH")!.body, { policy: "opt-in", grantPermissions: ["kv", "datasource:logs"] });
  // P11-02: nothing reloads by itself, the Store tab stays, and the person chooses when the page loads again
  assert.equal((globalThis as { __reloaded?: number }).__reloaded, undefined, "no page load after the install");
  assert.equal(m.q('[role="tab"][aria-selected="true"]').textContent, "Store");
  await click(m.q('[data-testid="reload-now"]'));
  assert.equal((globalThis as { __reloaded?: number }).__reloaded, 1);
  m.unmount();
});

test("R172-05: a tab the link asks for beats the tab kept for a reload; the kept tab still returns without a link", async () => {
  const mem = new Map<string, string>();
  const ss = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v), removeItem: (k: string) => void mem.delete(k) };
  const prev = Object.getOwnPropertyDescriptor(globalThis, "sessionStorage");
  Object.defineProperty(globalThis, "sessionStorage", { value: ss, configurable: true });
  try {
    ss.setItem("nebula.admin-ext-tab", "audit");
    const m = await mountShadow(<AdminExtensions api={storeApi()} initialTab="store" />);
    assert.equal(m.q('[role="tab"][aria-selected="true"]').textContent, "Store", "the link's tab wins");
    assert.equal(ss.getItem("nebula.admin-ext-tab"), null, "the kept tab is spent either way");
    m.unmount();
    ss.setItem("nebula.admin-ext-tab", "audit");
    const m2 = await mountShadow(<AdminExtensions api={storeApi()} />);
    assert.match(m2.q('[role="tab"][aria-selected="true"]').textContent!, /Audit/, "without a link the kept tab returns after a reload");
    m2.unmount();
  } finally { if (prev) Object.defineProperty(globalThis, "sessionStorage", prev); else delete (globalThis as { sessionStorage?: unknown }).sessionStorage; }
});

test("X25.8: permissions that were not shown are never granted by the one-action install", async () => {
  const api = storeApi({ "POST /v1/extensions": { ...hello, pendingPermissions: ["kv", "secrets:all"] } });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Hello")!);
  const ack = m.q<HTMLInputElement>('[data-testid="install-unsigned-ack"]'); ack.checked = true; await fire(ack, "change");
  await click(dlgBtn(m, "install-enable")); await settle();
  assert.equal(api.calls.some((c) => c.method === "PATCH"), false, "no approval was sent");
  m.unmount();
});

test("X25.8: Install only keeps the review-later path", async () => {
  const api = storeApi();
  const m = await mountShadow(<AdminExtensions api={api} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Hello")!);
  const ack = m.q<HTMLInputElement>('[data-testid="install-unsigned-ack"]'); ack.checked = true; await fire(ack, "change");
  await click(dlgBtn(m, "install-only")); await settle();
  assert.equal(api.calls.some((c) => c.method === "PATCH" || c.method === "PUT"), false);
  m.unmount();
});

test("X25.31: the installed table has a Permissions column on a wide screen: the granted permissions as a short line", async () => {
  const { permsText } = await import("../../shell/views/admin");
  assert.equal(permsText(undefined), "No permissions");
  assert.equal(permsText([]), "No permissions");
  assert.equal(permsText(["kv"]), "kv");
  assert.equal(permsText(["kv", "datasource:logs", "page:context", "x"]), "kv, datasource:logs +2");
  const granted = { ...hello, policy: "default-on", state: "enabled", pendingPermissions: [], grantedPermissions: ["kv", "datasource:logs", "page:context"] };
  const api = fakeApi({ "GET /v1/extensions": page([granted]), "GET /v1/extensions/nebula.hello/versions": noVersions });
  const m = await mountShadow(<AdminExtensions api={api} />);
  assert.equal(m.q('[data-testid="perms-nebula.hello"]').textContent, "kv, datasource:logs +1");
  assert.ok(m.qa("th").some((h) => h.textContent === "Permissions"));
  m.unmount();
});

test("X25.p51-2: a revocation row links its extension to the Installed list, filtered to it", async () => {
  const other = { ...hello, id: "acme.other", name: "Other" };
  const api = fakeApi({ "GET /v1/extensions": page([hello, other]), "GET /v1/extensions/nebula.hello/versions": noVersions, "GET /v1/extensions/acme.other/versions": noVersions,
    "GET /v1/store/revocations": { items: [{ registry: "acme", id: "nebula.hello", version: "0.1.0", reason: "bad" }] } });
  const m = await mountShadow(<AdminExtensions api={api} initialTab="revocations" />);
  await settle();
  const link = m.q('[data-testid="revocation-ext"]') as HTMLElement;
  assert.equal(link.textContent, "nebula.hello");
  await click(link); await settle();
  assert.ok(m.q('tr[data-ext="nebula.hello"]'), "the Installed tab shows the extension");
  assert.equal(m.qa('tr[data-ext="acme.other"]').length, 0, "filtered to that extension");
  assert.equal((m.q('[data-testid="installed-search"]') as HTMLInputElement).value, "nebula.hello");
  m.unmount();
});

test("X25.p52-1: the address follows the tab and the filter (reload and shared links land right)", async () => {
  const other = { ...hello, id: "acme.other", name: "Other" };
  const api = fakeApi({ "GET /v1/extensions": page([hello, other]), "GET /v1/extensions/nebula.hello/versions": noVersions, "GET /v1/extensions/acme.other/versions": noVersions,
    "GET /v1/store/revocations": { items: [{ registry: "acme", id: "nebula.hello", version: "0.1.0", reason: "bad" }] } });
  const before = location.href;
  try {
    const m = await mountShadow(<AdminExtensions api={api} initialTab="revocations" />);
    await settle();
    await click(m.q('[data-testid="revocation-ext"]') as HTMLElement); await settle();
    let u = new URL(location.href);
    assert.equal(u.searchParams.get("tab"), "installed", "the address says Installed, not Revocations");
    assert.equal(u.searchParams.get("filter"), "nebula.hello", "and the filter the link set");
    await click(m.qa('[role="tab"]').find((t) => t.textContent === "Store") as HTMLElement); await settle();
    u = new URL(location.href);
    assert.equal(u.searchParams.get("tab"), "store");
    assert.equal(u.searchParams.has("filter"), false, "a tab without a filter drops it");
    m.unmount();
  } finally { history.replaceState(null, "", before); }
});

test("X25.p52-1: a filter in the address opens the Installed tab already filtered", async () => {
  const other = { ...hello, id: "acme.other", name: "Other" };
  const api = fakeApi({ "GET /v1/extensions": page([hello, other]), "GET /v1/extensions/nebula.hello/versions": noVersions, "GET /v1/extensions/acme.other/versions": noVersions });
  const m = await mountShadow(<AdminExtensions api={api} initialFilter="nebula.hello" />);
  await settle();
  assert.equal(m.qa('tr[data-ext="acme.other"]').length, 0);
  assert.equal((m.q('[data-testid="installed-search"]') as HTMLInputElement).value, "nebula.hello");
  m.unmount();
});
