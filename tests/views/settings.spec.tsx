import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { AdminExtensions } from "../../shell/views/admin";
import { Settings } from "../../shell/views/settings";
import { byText, click, fakeApi, fire, mountShadow, settle, type } from "./harness";
const choose = async (el: Element, v: string) => { (el as HTMLSelectElement).value = v; await fire(el, "change"); await settle(); };

const ext = (id: string, over: Record<string, unknown> = {}) => ({ id, name: id.split(".")[1], version: "0.1.0", state: "approved", policy: "opt-in", verified: true, requestedPermissions: ["kv"], pendingPermissions: [], grantedPermissions: ["kv"], ...over });
const page = (items: unknown[]) => ({ items, nextCursor: null });
const noVersions = () => { throw new ApiError(404, "not_found", "no versions"); };
const routes = (items: unknown[]) => ({ "GET /v1/extensions": page(items), "GET /v1/datasources": page([{ id: "d1", name: "x", type: "static" }]),
  ...Object.fromEntries((items as { id: string }[]).map((e) => [`GET /v1/extensions/${e.id}/versions`, noVersions])) });

test("installed tab highlights pending permissions, filters by text and status chip", async () => {
  const items = [ext("a.alpha", { pendingPermissions: ["http:x.example.test"] }), ext("b.beta"), ext("c.gamma", { policy: "blocked", state: "installed", grantedPermissions: [] })];
  const m = await mountShadow(<AdminExtensions api={fakeApi(routes(items))} embedded />);
  assert.match(m.q('[data-testid="pending-a.alpha"]').textContent!, /1 permission to review/);
  assert.equal(m.qa("tr[data-ext]").length, 3);
  assert.equal(m.qa("h1").length, 0, "embedded: the page owns the title");
  await type(m.q('input[data-testid="installed-search"]'), "beta");
  assert.deepEqual(m.qa("tr[data-ext]").map((r) => r.dataset.ext), ["b.beta"]);
  await type(m.q('input[data-testid="installed-search"]'), "");
  await choose(m.q('select[data-testid="installed-status"]'), "blocked");
  assert.deepEqual(m.qa("tr[data-ext]").map((r) => r.dataset.ext), ["c.gamma"]);
  await choose(m.q('select[data-testid="installed-status"]'), "attention");
  assert.deepEqual(m.qa("tr[data-ext]").map((r) => r.dataset.ext).sort(), ["a.alpha", "c.gamma"]);
  m.unmount();
});

test("settings hub: grouped sections open on Account, Data sources is not a section, workspace links out, extension slot", async () => {
  const api = fakeApi(routes([ext("a.alpha")]));
  const user = { id: "u1", roles: ["admin"], scopes: ["admin"] };
  const m = await mountShadow(<Settings api={api} tenant="acme" user={user} navigate={() => {}} entries={[{ title: "Alerts settings", route: "/alerts/settings", ext: "x.alerts" }]} />);
  assert.deepEqual(m.qa('[role="tab"]').map((t) => t.textContent), ["Account", "API tokens", "Appearance and density", "Agent provider", "Workspace", "Extension settings", "Export and import", "From extensions"]);
  assert.equal(m.q('[role="tab"][aria-selected="true"]').textContent, "Account", "opens on the first section");
  assert.match(m.q('[data-testid="settings-account"]').textContent!, /acme/);
  await click(byText(m, '[role="tab"]', "Workspace")!);
  assert.match(m.q('[data-testid="settings-datasources-missing"]').textContent!, /Install the Datasources extension/, "no extension page: say what to install");
  assert.equal(m.qa('[data-testid="settings-workspace"] input, [data-testid="settings-workspace"] button:not([data-testid="settings-audit-again"])').length, 0, "read only");
  await click(byText(m, '[role="tab"]', "From extensions")!);
  assert.match(m.q('[data-testid="settings-page-x.alerts"]').textContent!, /Alerts settings/);
  m.unmount();
  const w = await mountShadow(<Settings api={api} tenant="acme" user={user} navigate={() => {}} entries={[{ title: "Data sources", route: "/settings/datasources", ext: "x.ds" }]} />);
  await click(byText(w, '[role="tab"]', "Workspace")!);
  assert.ok(w.q('[data-testid="settings-open-datasources"]'), "the extension's page is linked");
  w.unmount();
});

test("settings shows the release version as a muted line, and nothing when the server cannot say", async () => {
  const user = { id: "u1", roles: ["admin"], scopes: ["admin"] };
  const a = await mountShadow(<Settings api={fakeApi({ "GET /v1/version": { version: "1.2.3", apiVersion: "0.1.0" } })} user={user} navigate={() => {}} entries={[]} />);
  assert.match(a.q('[data-testid="settings-version"]').textContent!, /1\.2\.3/);
  a.unmount();
  const b = await mountShadow(<Settings api={fakeApi({})} user={user} navigate={() => {}} entries={[]} />);
  assert.equal(b.qa('[data-testid="settings-version"]').length, 0);
  b.unmount();
}); 

test("X25.p25-1b: the Security row says when a new check runs, only while that time is ahead", async () => {
  const at = (ms: number) => new Date(Date.now() + ms).toISOString();
  const verify = (next?: string, checked = new Date(Date.now() - 600_000).toISOString()) => ({ state: "ok", checkedAt: checked, cached: true, anchor: "none", anchorConfigured: false, ...(next ? { nextCheckAt: next } : {}) });
  const open = async (v: unknown) => { const m = await mountShadow(<Settings api={fakeApi({ ...routes([]), "GET /v1/audit/verify": v })} tenant="acme" user={{ id: "u1", roles: ["admin"], scopes: ["admin"] }} navigate={() => {}} entries={[]} />); await click(byText(m, '[role="tab"]', "Workspace")!); await settle(); return m; };
  const soon = at(20_000), a = await open(verify(soon));
  const hhmm = new Date(soon).toLocaleTimeString([], { timeStyle: "short" });
  assert.equal(a.q('[data-testid="settings-audit-next"]').textContent!.trim(), `a new check can run from ${hhmm}.`);
  assert.match(a.q('[data-testid="settings-audit-when"]').textContent!, /^Showing the check from .+;$/, "the cached answer says it is the earlier check");
  a.unmount();
  const b = await open(verify(undefined, new Date().toISOString()));
  assert.equal(b.qa('[data-testid="settings-audit-next"]').length, 0, "no nextCheckAt, no sentence");
  assert.match(b.q('[data-testid="settings-audit-when"]').textContent!, /^Checked just now\.$/);
  b.unmount();
  const c = await open(verify(at(-60_000)));
  assert.equal(c.qa('[data-testid="settings-audit-next"]').length, 0, "a time already passed is not announced");
  c.unmount();
});

test("X25.p27-4: when the earlier check and the next one fall in the same minute the time is not said twice", async () => {
  const checked = "2031-05-05T10:10:05.000Z", sameMinute = "2031-05-05T10:10:35.000Z", later = "2031-05-05T10:12:35.000Z"; // both in the future, so the sentence shows
  const open = async (next: string) => { const m = await mountShadow(<Settings api={fakeApi({ ...routes([]), "GET /v1/audit/verify": { state: "ok", checkedAt: checked, cached: true, anchor: "none", anchorConfigured: false, nextCheckAt: next } })} tenant="acme" user={{ id: "u1", roles: ["admin"], scopes: ["admin"] }} navigate={() => {}} entries={[]} />); await click(byText(m, '[role="tab"]', "Workspace")!); await settle(); return m; };
  const a = await open(sameMinute);
  assert.equal(a.q('[data-testid="settings-audit-next"]').textContent!.trim(), "a new check can run in a few seconds.");
  assert.equal((a.q('[data-testid="settings-audit-state"]').textContent!.match(/\d:\d\d/g) ?? []).length, 1, "the clock time is said once");
  a.unmount();
  const b = await open(later);
  assert.match(b.q('[data-testid="settings-audit-next"]').textContent!.trim(), /^a new check can run from .*\d.*\.$/);
  b.unmount();
});
