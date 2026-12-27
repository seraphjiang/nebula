import { test } from "node:test";
import assert from "node:assert/strict";
import { canToggle, describePermission, isAdmin, myExtensions, needsAction, permDiff, scanLine, signedBadge, stateBadge, storeCategories } from "../../shell/views/logic";
import type { Ext } from "../../shell/views/types";

const ext = (o: Partial<Ext>): Ext => ({ id: "a.b", version: "1.0.0", state: "approved", policy: "opt-in", ...o });

test("isAdmin reads scopes first and roles second, never trusts a missing principal", () => {
  assert.equal(isAdmin({ roles: [], scopes: ["admin"] }), true);
  assert.equal(isAdmin({ roles: ["admin"], scopes: [] }), true);
  assert.equal(isAdmin({ roles: ["viewer"], scopes: ["read", "query"] }), false);
  assert.equal(isAdmin(null), false);
  assert.equal(isAdmin(undefined), false);
});

test("permDiff splits added, kept and removed permissions", () => {
  assert.deepEqual(permDiff(["kv", "old"], ["kv", "datasource:logs"]), { added: ["datasource:logs"], kept: ["kv"], removed: ["old"] });
  assert.deepEqual(permDiff(undefined, ["kv"]), { added: ["kv"], kept: [], removed: [] });
});

test("describePermission explains known permissions and flags unknown ones", () => {
  assert.match(describePermission("datasource:logs"), /"logs"/);
  assert.match(describePermission("kv"), /key\/value/);
  assert.equal(describePermission("viz:render"), "Can see the data shown in panels of its types");
  assert.equal(describePermission("weird"), "Unknown permission");
});

test("stateBadge: revoked beats everything, blocked is awaiting approval, pending permissions need review", () => {
  assert.equal(stateBadge(ext({ state: "revoked", policy: "default-on" })).text, "Revoked");
  assert.equal(stateBadge(ext({ state: "installed", policy: "blocked" })).text, "Awaiting approval");
  assert.equal(stateBadge(ext({ pendingPermissions: ["kv"] })).text, "Needs permission review");
  assert.equal(stateBadge(ext({ state: "enabled" })).tone, "success");
  assert.equal(stateBadge(ext({})).text, "Approved");
});

test("needsAction orders revoked, update, approve", () => {
  const v = { id: "a.b", active: null, pending: { version: "2", status: "pending", permissions: [], newPermissions: [], signed: true, revoked: false }, previous: null, rollbackAvailable: false } as const;
  assert.equal(needsAction(ext({ state: "revoked" }), v), "revoked");
  assert.equal(needsAction(ext({}), v), "update");
  assert.equal(needsAction(ext({ policy: "blocked", state: "installed" }), null), "approve");
  assert.equal(needsAction(ext({ pendingPermissions: ["x"] }), null), "approve");
  assert.equal(needsAction(ext({}), null), null);
});

test("signed badge and categories", () => {
  assert.equal(signedBadge(true).text, "Signed");
  assert.equal(signedBadge(undefined).text, "Unsigned");
  assert.deepEqual(storeCategories([{ id: "a", latestVersion: "1", publisher: "p", categories: ["z", "a"] }, { id: "b", latestVersion: "1", publisher: "p", categories: ["a"] }]), ["a", "z"]);
});

test("myExtensions lists approved ones only, sorted; required cannot be toggled", () => {
  const l = myExtensions([ext({ id: "z", name: "Zed" }), ext({ id: "b", policy: "blocked" }), ext({ id: "r", state: "revoked" }), ext({ id: "a", name: "Alpha", policy: "required" })]);
  assert.deepEqual(l.map((e) => e.id), ["a", "z"]);
  assert.equal(canToggle(l[0]!), false);
  assert.equal(canToggle(l[1]!), true);
});

test("X25.23: bundleGroups folds four or more extensions of one publisher or id namespace and leaves the rest loose", async () => {
  const { bundleGroups, groupKey } = await import("../../shell/views/logic");
  const mk = (id: string, publisher?: string) => ({ id, publisher });
  const items = [mk("acme.a"), mk("acme.b"), mk("acme.c"), mk("acme.d"), mk("other.x"), mk("solo", undefined), mk("pub.one", "Vendor"), mk("pub.two", "Vendor")];
  const r = bundleGroups(items, (x) => x);
  assert.deepEqual(r.groups.map((g) => [g.key, g.items.length, g.label]), [["acme", 4, "Acme extensions"]]);
  assert.equal(r.loose.length, 4, "a group of two stays loose");
  assert.equal(groupKey(mk("a.b", "Vendor")), "Vendor");
  assert.equal(groupKey(mk("nodot")), "");
});

test("scanLine turns the stored security scan into one plain sentence, and says nothing without a result", () => {
  assert.equal(scanLine(undefined), null);
  assert.equal(scanLine({ status: "skipped" }), null);
  assert.deepEqual(scanLine({ status: "pass", counts: {} }), { text: "Security scan: nothing found.", tone: "success" });
  const warn = scanLine({ status: "warn", counts: { medium: 2 }, findings: [{ rule: "JS-STORAGE", severity: "medium", file: "web/index.js", message: "uses shared browser storage" }] })!;
  assert.equal(warn.tone, "warning");
  assert.match(warn.text, /2 points to review/);
  assert.doesNotMatch(warn.text, /JS-STORAGE|web\/index\.js/, "no rule ids or paths in user-facing text");
  const fail = scanLine({ status: "fail", counts: { high: 1, critical: 1 } })!;
  assert.equal(fail.tone, "danger");
  assert.match(fail.text, /2 serious issues/);
});
