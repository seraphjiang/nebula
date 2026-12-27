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

test("settings: tabs, read-only workspace info and the extension slot", async () => {
  const api = fakeApi(routes([ext("a.alpha")]));
  const m = await mountShadow(<Settings api={api} tenant="acme" user={{ id: "u1", roles: ["admin"], scopes: ["admin"] }} navigate={() => {}} entries={[{ title: "Alerts settings", route: "/alerts/settings", ext: "x.alerts" }]} />);
  assert.deepEqual(m.qa('[role="tab"]').map((t) => t.textContent).slice(0, 4), ["Extensions", "Data sources", "Workspace", "From extensions"]);
  await click(byText(m, '[role="tab"]', "Data sources")!);
  assert.match(m.q('[data-testid="settings-datasources-missing"]').textContent!, /Install the Datasources extension/, "no extension page: say what to install");
  m.unmount();
  const w = await mountShadow(<Settings api={api} tenant="acme" user={{ id: "u1", roles: ["admin"], scopes: ["admin"] }} navigate={() => {}} entries={[{ title: "Data sources", route: "/settings/datasources", ext: "x.ds" }]} />);
  await click(byText(w, '[role="tab"]', "Data sources")!);
  assert.ok(w.q('[data-testid="settings-open-datasources"]'), "the extension's page is linked");
  w.unmount();
  const m2 = await mountShadow(<Settings api={api} tenant="acme" user={{ id: "u1", roles: ["admin"], scopes: ["admin"] }} navigate={() => {}} entries={[{ title: "Alerts settings", route: "/alerts/settings", ext: "x.alerts" }]} />);
  await click(byText(m2, '[role="tab"]', "Workspace")!);
  assert.match(m2.q('[data-testid="settings-workspace"]').textContent!, /acme/);
  assert.equal(m2.qa('[data-testid="settings-workspace"] input, [data-testid="settings-workspace"] button').length, 0, "read only");
  await click(byText(m2, '[role="tab"]', "From extensions")!);
  assert.match(m2.q('[data-testid="settings-page-x.alerts"]').textContent!, /Alerts settings/);
  m2.unmount();
});
