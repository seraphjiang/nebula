// Unit tests of the Access extension (X36.4): the pure access model (who holds what, derived from the list endpoints, mirroring the server's
// effective roles), the matrix cases, what the signed-in administrator may hand on, presets and their order, warnings, the plain-language
// mapping of server refusals, the store (every write is a dry run first, a refusal stops before anything real), and source rules
// (no HTML sinks, manifest permission and administrator-only navigation).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "access-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] });
  return import(pathToFileURL(outfile).href);
};
const M = await load("extensions/access/web/src/model.ts", "model");
const S = await load("extensions/access/web/src/store.ts", "store");
const A = await load("extensions/access/web/src/approvals-model.ts", "approvals");
const N = await load("extensions/access/web/src/notifications-model.ts", "notifications");

const role = (name, scopes, datasources = ["*"], builtin = false) => ({ name, scopes, datasources, builtin, bindings: 0 });
const base = () => ({
  people: [
    { id: "u_ann", username: "ann", roles: ["admin"], groups: [] },
    { id: "u_bob", username: "bob", roles: [], groups: ["sre"] },
    { id: "u_cy", username: "cy", roles: ["viewer"], groups: [] },
    { id: "u_dee", username: "dee", roles: [], groups: [], disabled: true },
  ],
  groups: [
    { id: "local:ops", name: "ops", source: "local", memberCount: 1, roles: ["editor"], members: [{ id: "u_cy", name: "cy" }] },
    { id: "idp:sre", name: "sre", source: "idp", memberCount: 0, roles: ["pager"] },
  ],
  roles: [role("admin", ["admin"], ["*"], true), role("editor", ["read", "write", "query", "agent"], ["*"], true), role("member", ["read", "query", "agent"], ["*"], true), role("viewer", ["read", "query"], ["*"], true),
    role("pager", ["read", "query"], ["logs"]), role("auto", ["read", "approve:auto"], []), role("runner", ["read", "run"], [])],
  templates: [], types: [{ name: "nebula.dashboards.dashboard", title: "Dashboard", actions: ["visible", "read", "write", "delete", "share", "admin"], sharing: { everyone: "read", groups: true, users: true } }],
  bindings: [{ kind: "group", principal: "local:ops", role: "editor" }, { kind: "group", principal: "idp:sre", role: "pager" }, { kind: "user", principal: "u_bob", role: "member" }],
  datasources: [{ id: "logs" }, { id: "metrics" }],
});
const sub = (d, id) => M.subjects(d).find((s) => s.id === id);

test("effective roles: account, direct binding and group (local by membership, idp by login claim); admin implies four scopes, never approve:auto or run", () => {
  const d = base();
  const ann = M.reachOf(sub(d, "u_ann"), d);
  for (const s of ["read", "write", "query", "agent", "admin"]) assert.ok(M.has(ann, s), s);
  assert.ok(!M.has(ann, "approve:auto") && !M.has(ann, "run"));
  assert.ok(ann.allDs);
  const bob = M.reachOf(sub(d, "u_bob"), d);
  assert.deepEqual(bob.roles.map((v) => v.role + ":" + v.how).sort(), ["member:binding", "pager:group"]);
  assert.ok(M.has(bob, "agent") && !M.has(bob, "write"));
  assert.match(M.whyText(bob, "query", d), /member given here.*pager through group sre|pager through group sre.*member given here/);
  const cy = M.reachOf(sub(d, "u_cy"), d);
  assert.ok(M.has(cy, "write"), "through the local group ops");
  assert.deepEqual(cy.groups, ["local:ops"]);
  assert.equal(M.whyText(M.reachOf(sub(d, "u_dee"), d), "read", d), "Not given by any role");
});

test("data sources: a star or admin reaches all, otherwise only the named ones", () => {
  const d = base();
  const dee = { kind: "user", id: "u_bob", name: "bob" };
  const r = M.reachOf(dee, { ...d, bindings: [{ kind: "user", principal: "u_bob", role: "pager" }], people: d.people.map((p) => (p.id === "u_bob" ? { ...p, groups: [] } : p)) });
  assert.ok(!r.allDs); assert.ok(M.mayUseDatasource(r, "logs")); assert.ok(!M.mayUseDatasource(r, "metrics"));
  assert.ok(M.reachOf(sub(d, "u_cy"), d).allDs);
});

test("a group is a row of its own; the matrix by resource maps actions to scopes and execute is never given by a role", () => {
  const d = base();
  const g = M.reachOf(sub(d, "idp:sre"), d);
  assert.deepEqual(g.roles.map((v) => v.role), ["pager"]);
  assert.equal(M.scopeForAction("visible"), "read"); assert.equal(M.scopeForAction("read"), "read");
  for (const a of ["write", "delete", "share"]) assert.equal(M.scopeForAction(a), "write");
  assert.equal(M.scopeForAction("admin"), "admin"); assert.equal(M.scopeForAction("execute"), null);
  assert.equal(M.subjects(d).length, 6);
});

test("P11-07: data sources in sentences are names, never raw ids", () => {
  const d = { ...base(), datasources: [{ id: "ds_f35d8b93e4cdffd5", name: "prometheus" }] };
  assert.equal(M.dsLabel("ds_f35d8b93e4cdffd5", d), "prometheus");
  assert.equal(M.dsLabel("ds_5d57cf7709b0e0b0", d), "a data source you cannot see");
  assert.equal(M.dsLabel("*", d), "every data source");
  const a = M.actorOf("u_nobody", ["read"], d);
  const lack = M.missing({ ...a, allDs: false, ds: new Set() }, ["read"], ["ds_5d57cf7709b0e0b0"], d);
  assert.deepEqual(lack, ["a data source you cannot see"]);
  assert.deepEqual(M.missing({ ...a, allDs: false, ds: new Set() }, ["read"], ["ds_f35d8b93e4cdffd5"], d), ["data source prometheus"]);
  for (const t of lack) assert.ok(!/ds_[0-9a-f]{8}/.test(t));
});

test("the administrator is never offered what they do not hold: approve:auto and run are not implied by admin", () => {
  const d = base();
  const actor = M.actorOf("u_ann", ["admin", "read", "write", "query", "agent"], d);
  assert.ok(actor.allDs);
  assert.equal(M.mayGive(actor, ["read", "write"], ["*"]), true);
  assert.equal(M.mayGive(actor, ["read", "approve:auto"], []), false);
  assert.equal(M.mayGive(actor, ["run"], []), false);
  assert.deepEqual(M.missing(actor, ["read", "run"], []), ["Run workflows"]);
  const holder = M.actorOf("u_ann", ["admin", "run", "approve:auto"], d);
  assert.equal(M.mayGive(holder, ["run", "approve:auto"], []), true);
  // a restricted administrator-like actor: only the data sources of their own roles
  const limited = M.actorOf("u_bob", ["read", "query", "agent"], { ...d, bindings: [{ kind: "user", principal: "u_bob", role: "pager" }], people: d.people.map((p) => (p.id === "u_bob" ? { ...p, groups: [] } : p)) });
  assert.equal(limited.allDs, false);
  assert.equal(M.mayGive(limited, ["read"], ["logs"]), true);
  assert.equal(M.mayGive(limited, ["read"], ["metrics"]), false);
  assert.equal(M.mayGive(limited, ["read"], ["*"]), false);
  assert.equal(M.mayGive(limited, ["write"], []), false);
});

test("presets: the new level is bound before the old ones are removed; other roles stay; nothing to do when unchanged", () => {
  const d = { ...base(), bindings: [...base().bindings, { kind: "user", principal: "u_cy", role: "viewer" }, { kind: "user", principal: "u_cy", role: "pager" }] };
  const cy = sub(d, "u_cy");
  assert.deepEqual(M.planLevel(cy, "editor", d), [{ op: "put", kind: "user", principal: "u_cy", role: "editor" }, { op: "delete", kind: "user", principal: "u_cy", role: "viewer" }]);
  assert.deepEqual(M.planLevel(cy, "viewer", d), []);
  assert.deepEqual(M.planLevel(cy, null, d), [{ op: "delete", kind: "user", principal: "u_cy", role: "viewer" }]);
});

test("warnings in plain words: administrator, auto-approve, write, wildcard data sources, the only administrator", () => {
  const w = (s, ds = ["*"]) => M.roleWarnings(s, ds).map((x) => x.text).join("|");
  assert.match(w(["admin"]), /change who has access/);
  assert.match(w(["read", "approve:auto"], []), /without asking/);
  assert.match(w(["read", "run"], []), /workflows/);
  assert.match(w(["read", "write"], []), /shared content/);
  assert.match(w(["read", "query"], ["*"]), /every data source/);
  assert.equal(w(["read", "query"], ["logs"]), "");
  const d = { ...base(), bindings: [{ kind: "user", principal: "u_ann", role: "admin" }], people: base().people.map((p) => (p.id === "u_ann" ? { ...p, roles: [] } : p)) };
  assert.deepEqual(M.administrators(d), ["u_ann"]);
  const lw = M.levelWarnings(sub(d, "u_ann"), "viewer", d);
  assert.ok(lw.some((x) => x.tone === "danger" && /only administrator/.test(x.text)));
});

test("first run checklist follows the data", () => {
  const d = base();
  const byId = (c) => Object.fromEntries(c.map((i) => [i.id, i.done]));
  assert.deepEqual(byId(M.checklist(d)), { admins: false, groups: true, bound: true, review: true });
  const d2 = { ...d, people: [...d.people, { id: "u_eve", username: "eve", roles: ["admin"] }], groups: [...d.groups, { id: "local:new", name: "new", source: "local", memberCount: 0, roles: [] }], bindings: [...d.bindings, { kind: "user", principal: "u_cy", role: "runner" }] };
  assert.deepEqual(byId(M.checklist(d2)), { admins: true, groups: true, bound: false, review: false });
  assert.deepEqual(byId(M.checklist({ ...d, groups: [], bindings: [] })).groups, false);
});

test("X25.71: a 501 is one product sentence with no operation, milestone or doc names", () => {
  const p = M.plainError({ status: 501, code: "not_implemented", message: "operation listUsers is defined in the API but not implemented yet", hint: "It is planned for milestone M3 (see docs/PLAN.md)." });
  assert.equal(p.code, "not_implemented");
  assert.doesNotMatch(p.text, /operation|milestone|PLAN|M3/i);
});

test("R152-01: a locked step-up says why and when to try again, in the server's wait, not the shared 60 second cap", async () => {
  assert.match(M.plainError({ status: 429, code: "locked", wait: 840, retryAfter: 60 }).text, /Too many wrong passwords.*Try again in 14 minutes\./);
  assert.match(M.plainError({ status: 429, code: "locked", wait: 30 }).text, /Try again in 30 seconds\./);
  assert.match(M.plainError({ status: 429, code: "locked" }).text, /Try again in a few minutes\./);
  assert.doesNotMatch(M.plainError({ status: 429, code: "locked", wait: 840 }).text, /Too many requests|few seconds/, "not the generic rate sentence");
  assert.equal(M.plainError({ status: 429, code: "rate_limited", retryAfter: 5 }).retryAfter, 5, "other 429 keep the shared wait");
  // through the store: the Retry-After header of the dry run reaches the sentence the Remove person dialog shows
  const ctx = { user: { id: "u_ann", roles: ["admin"], scopes: ["admin"] }, log: { warn() {} },
    api: { fetch: async () => new Response(JSON.stringify({ code: "locked", message: "too many failed logins; try again later" }), { status: 429, headers: { "Retry-After": "900", "Content-Type": "application/json" } }) } };
  const st = S.createStore(ctx);
  await assert.rejects(() => st.removePerson("u_x", "pw", "u_ann", true), (e) => e.code === "locked" && /Try again in 15 minutes\./.test(e.text));
});

test("server refusals become plain sentences", () => {
  assert.match(M.plainError({ code: "escalation_refused" }).text, /cannot give access you do not have/);
  assert.match(M.plainError({ code: "last_admin" }).text, /without an administrator/);
  assert.match(M.plainError({ code: "unknown_principal" }).text, /not found/);
  assert.match(M.plainError({ code: "session_required" }).text, /signed-in session/);
  // X25.p19-1: owner_only_grant carries the server's own sentence (a role is not a person or a group; only the owner lends), never "Only an administrator can change access"
  for (const e of [{ status: 403, code: "owner_only_grant", message: "this access can be lent to a person or a group, not to a role", hint: "Use a local: or idp: group." }, { status: 403, code: "owner_only_grant", message: "only the owner can lend this access to others or take it back", hint: "Ask the owner." }]) {
    for (const f of [M.plainError, M.svcPlainError]) {
      const t = f(e).text;
      assert.doesNotMatch(t, /Only an administrator can change access|owner_only_grant/);
      assert.ok(t.startsWith(e.message[0].toUpperCase() + e.message.slice(1)) && t.includes(e.hint.replace(/\.$/, "")), t);
    }
  }
  assert.match(M.plainError({ status: 403, code: "owner_only_grant" }).text, /Only the owner can lend this access/, "a refusal with no text still says why");
  assert.equal(M.plainError({ code: "group_read_only" }).code, "group_read_only");
  assert.match(M.plainError({ status: 403, message: "x" }).text, /administrator/);
  assert.match(M.plainError({ status: 422, message: "bad scope", hint: "use read" }).text, /bad scope\. use read\./);
  assert.match(M.plainError(new Error("boom")).text, /boom/);
  assert.ok(M.nameProblem("group", "") && M.nameProblem("group", "-x") && M.nameProblem("group", "a b") && !M.nameProblem("group", "platform-team"));
  assert.ok(!M.nameProblem("role", "ops@acme:x"));
});

// ---- the store against a fake host ----
const fakeCtx = (handler, scopes = ["admin"]) => {
  const calls = [];
  return {
    calls,
    ctx: { user: { id: "u_ann", roles: ["admin"], scopes }, log: { warn() {} },
      api: { fetch: async (path, init = {}) => { calls.push({ path, method: init.method ?? "GET", body: init.body ? JSON.parse(init.body) : undefined, key: init.headers?.["Idempotency-Key"] }); const r = await handler(path, init.method ?? "GET"); return new Response(r.status === 204 ? null : JSON.stringify(r.body ?? {}), { status: r.status ?? 200 }); } } },
  };
};
const lists = (d) => (path) => {
  if (path.startsWith("/v1/auth/users")) return { body: { items: d.people } };
  if (path === "/v1/access/groups") return { body: { items: d.groups.map(({ members, ...g }) => g) } };
  if (path.startsWith("/v1/access/groups/")) return { body: d.groups.find((g) => g.id === decodeURIComponent(path.split("/")[4])) };
  if (path === "/v1/access/roles") return { body: { items: d.roles } };
  if (path === "/v1/access/role-templates") return { body: { items: [] } };
  if (path === "/v1/access/bindings") return { body: { items: d.bindings } };
  if (path === "/v1/access/types") return { body: { items: d.types } };
  if (path.startsWith("/v1/datasources")) return { body: { items: d.datasources } };
  return null;
};

test("the store builds the directory from the list endpoints and reads members of local groups only", async () => {
  const d = base();
  const { ctx, calls } = fakeCtx((p) => lists(d)(p) ?? { status: 404 });
  const st = S.createStore(ctx);
  await st.load();
  const s = st.get();
  assert.equal(s.loaded, true); assert.equal(s.error, null);
  assert.equal(s.dir.people.length, 4);
  assert.deepEqual(s.dir.groups.find((g) => g.id === "local:ops").members, [{ id: "u_cy", name: "cy" }]);
  assert.ok(calls.some((c) => c.path === "/v1/access/groups/local%3Aops"));
  assert.ok(!calls.some((c) => c.path.includes("idp")), "idp groups have no member list");
  assert.ok(calls.every((c) => c.method === "GET"), "loading never writes");
  assert.ok(s.actor.scopes.has("read") && !s.actor.scopes.has("run"));
});

test("every change is a dry run first, then real, with fresh idempotency keys; a refusal stops before anything real", async () => {
  const d = base();
  let refuse = "";
  const { ctx, calls } = fakeCtx((p, m) => {
    if (m !== "GET" && refuse && p.includes("dryRun=true")) return { status: 403, body: { code: refuse, message: "no", hint: "" } };
    return lists(d)(p) ?? { status: m === "DELETE" ? 204 : 200 };
  });
  const st = S.createStore(ctx);
  await st.load();
  calls.length = 0;
  await st.bind("user", "u_cy", "editor");
  const writes = calls.filter((c) => c.method !== "GET");
  assert.deepEqual(writes.map((c) => c.method + " " + c.path), ["PUT /v1/access/bindings?dryRun=true", "PUT /v1/access/bindings"]);
  assert.deepEqual(writes[1].body, { kind: "user", principal: "u_cy", role: "editor" });
  assert.notEqual(writes[0].key, writes[1].key);
  calls.length = 0;
  refuse = "escalation_refused";
  await assert.rejects(() => st.putRole("x", ["run"], []), (e) => e.code === "escalation_refused" && /cannot give access/.test(e.text));
  assert.equal(calls.filter((c) => c.method !== "GET").length, 1, "only the dry run was sent");
  calls.length = 0;
  refuse = "last_admin";
  await assert.rejects(() => st.applySteps([{ op: "put", kind: "user", principal: "u_ann", role: "viewer" }, { op: "delete", kind: "user", principal: "u_ann", role: "admin" }]), (e) => e.code === "last_admin");
  assert.ok(calls.filter((c) => c.method !== "GET").every((c) => c.path.includes("dryRun=true")), "no real step ran after a refused dry run");
  refuse = "";
  calls.length = 0;
  await st.applySteps([{ op: "put", kind: "group", principal: "local:ops", role: "viewer" }, { op: "delete", kind: "group", principal: "local:ops", role: "editor" }]);
  assert.deepEqual(calls.filter((c) => c.method !== "GET").map((c) => c.method + " " + c.path), [
    "PUT /v1/access/bindings?dryRun=true", "DELETE /v1/access/bindings?kind=group&principal=local%3Aops&role=editor&dryRun=true",
    "PUT /v1/access/bindings", "DELETE /v1/access/bindings?kind=group&principal=local%3Aops&role=editor"]);
});

// ---- source and manifest rules ----
test("no HTML sinks, no storage of secrets, administrator-only navigation, the access:admin permission", () => {
  const src = join(root, "extensions/access/web/src");
  for (const f of readdirSync(src)) {
    const t = readFileSync(join(src, f), "utf8");
    assert.doesNotMatch(t, /innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|\beval\(|new Function/, f);
    assert.doesNotMatch(t, /sessionStorage|document\.cookie|Authorization|Bearer/, f + " touches no credentials");
    assert.doesNotMatch(t, /(?<!api\.)\bfetch\(/, f + " goes through ctx.api.fetch");
  }
  const man = JSON.parse(readFileSync(join(root, "extensions/access/nebula.json"), "utf8"));
  assert.equal(man.id, "nebula.access"); assert.equal(man.coreExtension, true);
  assert.ok(man.permissions.includes("access:admin"));
  assert.deepEqual([...man.permissions].sort(), ["access:admin", "access:share", "alerts:read", "help:viewer"], "alerts:read to list groups; approving is gated by access:admin alone, so no alerts:write; access:share (X25.p18-1) is only for lending a service identity to a person or group from its panel, and the server still needs the signed-in owner of the identity (use right) for every grant");
  const nav = man.contributes.nav[0];
  assert.equal(nav.adminOnly, true); assert.equal(nav.pageDensity, "dense"); assert.equal(nav.route, "/access");
  const shell = readFileSync(join(root, "shell/app.ts"), "utf8");
  assert.match(shell, /manifestNav\.filter\(\(n\) => \(!n\.adminOnly \|\| isAdminUser\(\)\) && whenHolds\(n\.when\)\)/);
});

// R60-03: the order of a multi-step preset and what a failure in the middle says
test("a preset puts the new level first and deletes the old ones last, admin last of all", () => {
  const d = { ...base(), bindings: [{ kind: "user", principal: "u_cy", role: "admin" }, { kind: "user", principal: "u_cy", role: "editor" }, { kind: "user", principal: "u_cy", role: "viewer" }] };
  const cy = sub(d, "u_cy");
  assert.deepEqual(M.planLevel(cy, "member", d).map((s) => s.op + ":" + s.role), ["put:member", "delete:editor", "delete:viewer", "delete:admin"]);
  assert.deepEqual(M.planLevel(cy, null, d).map((s) => s.op + ":" + s.role), ["delete:editor", "delete:viewer", "delete:admin"]);
  assert.deepEqual(M.planLevel(cy, "admin", d).map((s) => s.op + ":" + s.role), ["delete:editor", "delete:viewer"]);
});

test("a failing second delete leaves the safer state and the error says how many steps were applied", async () => {
  const d = base();
  let reals = 0;
  const { ctx, calls } = fakeCtx((p, m) => {
    if (m !== "GET" && !p.includes("dryRun=true")) { reals++; if (reals === 3) return { status: 403, body: { code: "forbidden", message: "no" } }; }
    return lists(d)(p) ?? { status: m === "DELETE" ? 204 : 200 };
  });
  const st = S.createStore(ctx);
  await st.load();
  const self = { kind: "user", principal: "u_ann" };
  const d2 = { ...d, bindings: [{ ...self, role: "admin" }, { ...self, role: "editor" }] };
  const steps = M.planLevel({ kind: "user", id: "u_ann", name: "ann" }, "viewer", d2);
  assert.deepEqual(steps.map((s) => s.op + ":" + s.role), ["put:viewer", "delete:editor", "delete:admin"]);
  calls.length = 0;
  await assert.rejects(() => st.applySteps(steps), (e) => /Only the first 2 of 3 steps were applied/.test(e.text) && /administrator/.test(e.text));
  const real = calls.filter((c) => c.method !== "GET" && !c.path.includes("dryRun=true")).map((c) => c.method + " " + decodeURIComponent(c.path));
  assert.equal(real.length, 3);
  assert.match(real[2], /role=admin/, "the administrator binding was the last step tried");
  assert.ok(!real.slice(0, 2).some((r) => /role=admin/.test(r)), "admin was not taken away before the others");
});

// ---- service identities (X35.3e) ----
test("service identity form rules: names, scope choices by purpose, state texts", () => {
  assert.equal(M.svcNameProblem("nightly-report"), "");
  for (const bad of ["", "ab", "Nightly", "9lives", "svc-x", "a_b_c", "x".repeat(41)]) assert.notEqual(M.svcNameProblem(bad), "", bad);
  assert.deepEqual(M.svcScopeChoices("report"), ["read", "query", "run"]);
  assert.ok(M.svcScopeChoices("workflow").includes("write") && M.svcScopeChoices("ci").includes("write") && !M.svcScopeChoices("alert").includes("write"));
  assert.ok(!M.svcScopeChoices("report").includes("admin") && !M.svcScopeChoices("workflow").includes("admin"));
  const now = Date.parse("2026-12-28T00:00:00Z");
  assert.equal(M.svcStateText({ state: "active", expiresAt: "2027-06-01T00:00:00Z" }, now).tone, "success");
  assert.equal(M.svcStateText({ state: "active", expiresAt: "2026-12-30T00:00:00Z" }, now).tone, "warning");
  assert.equal(M.svcStateText({ state: "revoked", expiresAt: "" }, now).tone, "danger");
  assert.match(M.svcPlainError({ code: "step_up_required", status: 403 }).text, /cannot ask for that yet/);
  assert.match(M.svcPlainError({ code: "scope_not_held" }).text, /do not hold/);
  assert.equal(M.svcPlainError({ code: "scope_not_held" }).field, "scopes");
  assert.match(M.svcPlainError({ status: 501, code: "four_eyes_unavailable" }).text, /second person/);
});

test("the store reads identities without breaking the page when the server has none, and every write is dry run first", async () => {
  const d = base();
  const mkId = { id: "si_aaaaaaaaaaaaaaaaaaaaaaaaaa", name: "bot", purpose: "p", purposeKind: "report", owner: "ann", scopes: ["read"], datasources: [], state: "active", expiresAt: "2027-01-01T00:00:00Z", credentialMode: "none", credentialVersion: 0, version: 1 };
  let have = true, refuse = "";
  const { ctx, calls } = fakeCtx((p, m) => {
    if (p.startsWith("/v1/service-identities") && m === "GET" && !have) return { status: 404, body: { code: "not_found" } };
    if (p === "/v1/service-identities" && m === "GET") return { body: { items: [mkId] } };
    if (m !== "GET" && p.includes("service-identities") && refuse && p.includes("dryRun=true")) return { status: 403, body: { code: refuse, message: "no" } };
    if (p.includes("/credentials")) return { body: { token: "nbsi_secret", expiresAt: "2027-01-01T00:00:00Z" } };
    if (p.startsWith("/v1/service-identity-bindings/")) return p.endsWith("/none") ? { status: 404, body: { code: "not_found" } } : { body: { identity: mkId.id, state: "active", scopes: ["read"], datasources: [] } };
    return lists(d)(p) ?? { status: 200, body: {} };
  });
  const st = S.createStore(ctx);
  await st.load();
  assert.equal(st.get().identities.length, 1);
  calls.length = 0;
  await st.createIdentity({ name: "bot2", purpose: "p2", purposeKind: "report", scopes: ["read"], datasources: [] });
  assert.deepEqual(calls.filter((c) => c.method !== "GET").map((c) => c.method + " " + c.path), ["POST /v1/service-identities?dryRun=true", "POST /v1/service-identities"]);
  calls.length = 0;
  await st.stopIdentity(mkId.id, "disable");
  assert.deepEqual(calls.filter((c) => c.method !== "GET").map((c) => c.path), ["/v1/service-identities/" + mkId.id + "/disable"]);
  calls.length = 0;
  await st.stopIdentity(mkId.id, "enable");
  assert.deepEqual(calls.filter((c) => c.method !== "GET").map((c) => c.path), [`/v1/service-identities/${mkId.id}/state?dryRun=true`, `/v1/service-identities/${mkId.id}/state`]);
  refuse = "step_up_required"; calls.length = 0;
  await assert.rejects(() => st.createIdentity({ name: "bot3", purpose: "p3", purposeKind: "report", scopes: ["read"], datasources: [] }), (e) => e.code === "step_up_required");
  assert.equal(calls.filter((c) => c.method !== "GET").length, 1, "only the dry run was sent");
  refuse = "";
  const cred = await st.issueCredential(mkId.id);
  assert.equal(cred.token, "nbsi_secret");
  assert.ok(!JSON.stringify(st.get()).includes("nbsi_secret"), "the secret is not kept in the store");
  assert.equal(await st.identityBinding("workflow", "none"), null);
  assert.equal((await st.identityBinding("workflow", "nightly")).state, "active");
  have = false;
  await st.load();
  assert.equal(st.get().error, null, "a server without service identities still shows the other tabs");
  assert.deepEqual(st.get().identities, []);
});

test("the Access manifest offers the service identities tab and its help", () => {
  const man = JSON.parse(readFileSync(join(root, "extensions/access/nebula.json"), "utf8"));
  assert.ok(man.contributes.help[0].sections.some((s) => s.id === "identities"));
  assert.match(readFileSync(join(root, "extensions/access/web/help/access.md"), "utf8"), /## Service identities \{#identities\}/);
  assert.match(readFileSync(join(root, "extensions/access/web/src/index.ts"), "utf8"), /"identities"/);
});

test("lostByUnbind names exactly the abilities a role alone gave (X25.88); svcDate is a short stable date (X25.91)", () => {
  const d = base();
  const ann = { kind: "user", id: "u_ann", name: "ann" };
  d.bindings.push({ kind: "user", principal: "u_cy", role: "editor" });
  const cy = { kind: "user", id: "u_cy", name: "cy" };
  assert.deepEqual(M.lostByUnbind(cy, "editor", d), [], "cy keeps everything: the ops group gives editor too");
  assert.deepEqual(M.lostByUnbind(cy, "pager", d), [], "a role that is not held changes nothing");
  assert.deepEqual(M.lostByUnbind({ kind: "user", id: "u_bob", name: "bob" }, "member", d), ["use the assistant"], "the group's pager role still gives read and query");
  assert.equal(M.actorOf("u_ann", ["admin"], d).me, "u_ann");
  assert.equal(M.svcDate("2027-12-28T10:00:00Z"), "28 Dec 2027");
  assert.equal(M.svcDate(""), "");
  assert.ok(ann.id);
});

test("the identity probe turns a refused dry run into a reason, writes nothing and leaves the controls usable on other failures (X25.89, X25.91)", async () => {
  const mkId = { id: "si_aaaaaaaaaaaaaaaaaaaaaaaaaa", name: "bot", purpose: "p", purposeKind: "report", owner: "ann", scopes: ["read"], datasources: [], state: "active", expiresAt: "2027-01-01T00:00:00Z", credentialMode: "none", credentialVersion: 0, version: 1 };
  let create = "", cred = "";
  const { ctx, calls } = fakeCtx((p, m) => {
    if (p === "/v1/service-identities" && m === "GET") return { body: { items: [mkId] } };
    if (m === "POST" && p.startsWith("/v1/service-identities?") && create) return { status: 403, body: { code: create, message: "no" } };
    if (m === "POST" && p.includes("/credentials") && cred) return { status: 403, body: { code: cred, message: "no" } };
    return lists(base())(p) ?? { status: 200, body: {} };
  });
  const st = S.createStore(ctx);
  await st.load();
  assert.ok(calls.every((c) => c.method === "GET"), "loading never writes");
  await st.probeIdentities();
  assert.deepEqual(st.get().svc, { createBlocked: "", credentials: true });
  create = "step_up_required"; cred = "credentials_disabled";
  await st.probeIdentities();
  assert.match(st.get().svc.createBlocked, /cannot ask for that yet/);
  assert.doesNotMatch(st.get().svc.createBlocked, /Sign in again/);
  assert.equal(st.get().svc.credentials, false);
  create = "internal"; cred = "internal";
  await st.probeIdentities();
  assert.deepEqual(st.get().svc, { createBlocked: "", credentials: true });
  assert.ok(calls.filter((c) => c.method !== "GET").every((c) => c.path.includes("dryRun=true")), "a probe is only ever a dry run");
});

test("the admin scope does not widen the data source list: only * does (R86-01)", () => {
  const d = base();
  d.roles.push(role("delegate", ["admin", "read", "query"], ["logs"]), role("bare-admin", ["admin"], []));
  d.people.push({ id: "u_fay", username: "fay", roles: ["delegate"], groups: [] }, { id: "u_gus", username: "gus", roles: ["bare-admin"], groups: [] });
  const fay = M.reachOf({ kind: "user", id: "u_fay", name: "fay" }, d);
  assert.equal(fay.allDs, false, "a limited administrator does not reach every data source");
  assert.ok(M.has(fay, "admin") && M.mayUseDatasource(fay, "logs") && !M.mayUseDatasource(fay, "metrics"));
  assert.equal(M.reachOf({ kind: "user", id: "u_gus", name: "gus" }, d).allDs, false);
  assert.ok(M.reachOf({ kind: "user", id: "u_ann", name: "ann" }, d).allDs, "the built-in administrator lists *");
  // the matrix words
  assert.equal(M.dsSummary(d.roles.find((r) => r.name === "delegate")), "1 data source");
  assert.equal(M.dsSummary(d.roles.find((r) => r.name === "admin")), "All data sources");
  // the actor: a restricted administrator holds one data source and cannot hand out every data source
  const a = M.actorOf("u_fay", ["admin", "read", "query"], d);
  assert.equal(a.allDs, false);
  assert.ok(M.missing(a, ["read"], ["*"]).length > 0 && M.missing(a, ["read"], ["metrics"]).length > 0 && M.missing(a, ["read", "admin"], ["logs"]).length === 0);
  assert.ok(!M.mayGive(a, ["admin"], ["*"]));
  // an operator credential that is not in the directory is unrestricted
  assert.equal(M.actorOf("op", ["admin"], d).allDs, true);
});

// ---- X34.3a: approving alert groups ----
test("a group waits for approval when it is new or changed after the last approval", () => {
  assert.equal(A.waiting({ state: "pending_review", hash: "a" }), true);
  assert.equal(A.waiting({ state: "active", hash: "b", approvedHash: "a" }), true);
  assert.equal(A.waiting({ state: "active", hash: "a", approvedHash: "a" }), false);
  assert.equal(A.waiting({ state: "denied", hash: "b", approvedHash: "a" }), false);
  assert.equal(A.ruleChange({ approved: false }), "New: never approved");
  assert.equal(A.ruleChange({ approved: true, hash: "b", approvedHash: "a" }), "Changed since the last approval");
  assert.equal(A.ruleChange({ approved: true, hash: "a", approvedHash: "a" }), "");
  assert.equal(A.queryOf({ expr: { kind: "query", query: "up" } }), "up");
});

test("approval refusals are sentences, and the ones a click cannot fix are final", () => {
  for (const c of ["session_required", "step_up_required", "four_eyes_unavailable"]) assert.equal(A.said({ code: c, status: 403 }).final, true, c);
  assert.equal(A.said({ code: "version_conflict", status: 409 }).final, false);
  assert.match(A.said({ status: 409 }).text, /changed this group after you opened it/);
  assert.match(A.said({ code: "step_up_required" }).text, /confirm your identity again/);
  assert.match(A.said({ status: 403 }).text, /do not have permission/);
});

test("the approval calls: a dry run first, then the approval with the hash that was shown", async () => {
  const calls = [];
  const ctx = { api: { fetch: async (path, init) => { calls.push({ path, init }); return { ok: true, status: 200, json: async () => ({ items: [] }) }; } } };
  const api = A.createApprovals(ctx);
  await api.groups(); await api.rules("ag_x"); await api.check("ag_x", "h1"); await api.approve("ag_x", "h1");
  assert.deepEqual(calls.map((c) => (c.init?.method ?? "GET") + " " + c.path), ["GET /v1/alerting/groups", "GET /v1/alerting/rules?group=ag_x", "POST /v1/alerting/groups/ag_x/approve?dryRun=true", "POST /v1/alerting/groups/ag_x/approve"]);
  assert.deepEqual(JSON.parse(calls[3].init.body), { hash: "h1" });
  assert.ok(calls[3].init.headers["Idempotency-Key"]);
});

// ---- X25.p12-03: notification channels and routing ----
test("a channel form is checked before anything is sent, and the secret rules are said plainly", () => {
  const ok = { ...N.emptyChannel(), name: "Ops hook", host: "hooks.example.com", secret: "https://hooks.example.com/abc" };
  assert.equal(N.checkChannel(ok), null);
  assert.equal(N.checkChannel({ ...ok, name: "ab" }).field, "name");
  assert.equal(N.checkChannel({ ...ok, host: "" }), null, "X25.p13-7: a webhook names its host once, in its address");
  assert.equal(N.createBody(ok).host, "hooks.example.com"); assert.equal(N.hostOf({ ...ok, secret: "https://bad host/x" }), ""); assert.equal(N.checkChannel({ ...ok, secret: "https://bad host/x" }).field, "secret");
  assert.match(N.said({ message: "The server cannot use that" }).text, /\.$/, "an error ends with a full stop");
  assert.equal(N.checkChannel({ ...ok, secret: "" }).field, "secret");
  assert.equal(N.checkChannel({ ...ok, secret: "http://hooks.example.com/abc" }).field, "secret");
  const slack = { ...N.emptyChannel(), type: "nebula.notify.slack", name: "Slack ops", secret: "https://hooks.slack.com/services/T/B/x" };
  assert.equal(N.checkChannel(slack), null);
  assert.equal(N.checkChannel({ ...slack, secret: "https://evil.example/x" }).field, "secret");
  const mail = { ...N.emptyChannel(), type: "nebula.notify.email", name: "Mail ops", host: "smtp.example.com", port: "465", from: "alerts@example.com", domains: "example.com, corp.example", secret: "user:pass" };
  assert.equal(N.checkChannel(mail), null);
  assert.match(N.checkChannel({ ...mail, port: "25" }).text, /Port 25 and plain text are refused/);
  assert.equal(N.checkChannel({ ...mail, from: "nope" }).field, "from");
  assert.equal(N.checkChannel({ ...mail, domains: "" }).field, "domains");
  assert.equal(N.checkChannel({ ...mail, secret: "nocolon" }).field, "secret");
  assert.deepEqual(N.splitList("Example.com, corp.example  a.b"), ["example.com", "corp.example", "a.b"]);
  assert.deepEqual(N.createBody(slack), { name: "Slack ops", type: "nebula.notify.slack" });
  assert.deepEqual(N.createBody(mail), { name: "Mail ops", type: "nebula.notify.email", host: "smtp.example.com", config: { port: "465", from: "alerts@example.com" } });
  assert.ok(!JSON.stringify(N.createBody(mail)).includes("pass"), "the secret is never in the create body");
});

test("channel states, failed tests and routing read as sentences", () => {
  for (const s of ["active", "disabled", "failing", "blocked", "pending_review"]) assert.ok(N.channelState(s).label && N.channelState(s).text, s);
  assert.equal(N.deliveryText({ status: "sent" }).tone, "success");
  assert.match(N.deliveryText({ status: "failed", reason: "tls" }).text, /secure connection failed/);
  assert.match(N.deliveryText({ status: "dead", reason: "status_4xx" }).text, /rejected the message/);
  assert.match(N.refusalText("rate"), /5 an hour/);
  const p = N.withDefaultChannel(null, "nc_1", [], true);
  assert.deepEqual(p, { receivers: [{ id: "default", channel: "nc_1", sendResolved: true }], routes: [], default: "default" });
  { // R94-01: escalation steps survive an edit of another field, and are said in words
    const esc = [{ after: "15m", to: "oncall" }, { after: "1h", to: "def" }];
    const pol = { receivers: [{ id: "oncall", channel: "nc_2" }, { id: "def", channel: "nc_3" }], routes: [], default: "def", escalation: esc };
    const kept = N.withDefaultChannel(pol, "nc_3", [], false);
    assert.deepEqual(kept.escalation, esc); assert.notEqual(kept.escalation, esc, "a copy, never the loaded array");
    assert.equal(N.withDefaultChannel({ ...pol, escalation: undefined }, "nc_3", [], false).escalation, undefined);
    assert.deepEqual(N.describeEscalation(pol, (id) => id.toUpperCase()), ["After 15m without an answer: ONCALL", "After 1h without an answer: DEF"]);
    assert.deepEqual(N.describeEscalation({ ...pol, escalation: [{ odd: 1 }] }, String), ["A step this page cannot show"]);
    assert.deepEqual(N.describeEscalation({ ...pol, builtin: true }, String), []);
  }
  const q = N.withDefaultChannel({ receivers: [{ id: "oncall", channel: "nc_2" }, { id: "def", channel: "nc_3" }], routes: [{ match: [{ key: "team", op: "=", value: "pay" }], receiver: "oncall" }], default: "def" }, "nc_9", ["a@x.com"], false);
  assert.equal(q.receivers.find((r) => r.id === "def").channel, "nc_9"); assert.equal(q.receivers.length, 2); assert.equal(q.routes.length, 1);
  assert.equal(N.describeRoute(q.routes[0], (r) => r), "When team is pay: oncall");
  assert.match(N.said({ code: "in_use" }).text, /routing policy still sends/);
});

test("the notification calls: write only secret, review with the hash, test then delivery", async () => {
  const calls = [];
  const ctx = { api: { fetch: async (p, i) => { calls.push({ p, m: i?.method ?? "GET", b: i?.body }); return { ok: true, status: 200, json: async () => ({ items: [] }) }; } } };
  const api = N.createNotifyApi(ctx);
  await api.channels(); await api.checkCreate({ a: 1 }); await api.create({ a: 1 }); await api.recipients("nc_1", 3, ["x.com"]); await api.setSecret("nc_1", "target", "s3cret"); await api.approve("nc_1", "h"); await api.state("nc_1", "disable"); await api.test("nc_1"); await api.delivery("nd_1"); await api.policy(); await api.checkPolicy({ receivers: [], routes: [], default: "d" }); await api.savePolicy({ receivers: [], routes: [], default: "d" });
  assert.deepEqual(calls.map((c) => c.m + " " + c.p), ["GET /v1/notify/channels", "POST /v1/notify/channels?dryRun=true", "POST /v1/notify/channels", "PATCH /v1/notify/channels/nc_1", "PUT /v1/notify/channels/nc_1/secrets/target", "POST /v1/notify/channels/nc_1/review", "POST /v1/notify/channels/nc_1/state", "POST /v1/notify/channels/nc_1/test", "GET /v1/notify/deliveries/nd_1", "GET /v1/alerting/policy", "POST /v1/alerting/policy/dry-run", "PUT /v1/alerting/policy"]);
  assert.deepEqual(JSON.parse(calls[3].b), { recipients: { domains: ["x.com"] }, version: 3 });
  assert.deepEqual(JSON.parse(calls[4].b), { value: "s3cret" });
  assert.deepEqual(JSON.parse(calls[5].b), { expectHash: "h" });
  assert.deepEqual(JSON.parse(calls[6].b), { action: "disable" });
});

test("X25.p12-05: the identity a group runs as is shown by name, never as an si_ id", () => {
  const l = [{ id: "si_1", name: "alert-eval" }];
  assert.equal(A.identityLabel(l, "si_1"), "alert-eval");
  assert.equal(A.identityLabel(l, "si_2"), "a service identity");
  assert.equal(A.identityLabel(undefined, "si_2"), "a service identity");
});

test("X25.p16-3: an alert identity starts with Run queries ticked; the approval answer says scheduled only when the job is active", () => {
  assert.deepEqual(M.svcDefaultScopes("alert"), ["read", "query"]);
  assert.deepEqual(M.svcDefaultScopes("ci"), ["read"]);
  const g = { id: "ag_1", name: "Checkout health", state: "active", hash: "h", approvedHash: "h" };
  assert.match(A.approvedText({ ...g, schedule: { state: "scheduled" } }), /is approved and is being checked/);
  assert.doesNotMatch(A.approvedText({ ...g, schedule: { state: "waiting" } }), /being checked/);
  assert.match(A.approvedText({ ...g, schedule: { state: "waiting" } }), /waiting for approval/);
});

test("X25.p63: a wrong confirmation password says how many tries are left; a lock says it is separate from signing in", async () => {
  assert.match(M.plainError({ status: 403, code: "step_up_required", triesLeft: 2 }).text, /That password is not right\..* 2 tries left before this confirmation locks for 5 minutes\. Signing in is not affected\./);
  assert.match(M.plainError({ status: 403, code: "step_up_required", triesLeft: 1 }).text, / 1 try left /);
  assert.match(M.plainError({ status: 403, code: "step_up_required", triesLeft: 0 }).text, /now locked for 5 minutes/);
  assert.doesNotMatch(M.plainError({ status: 403, code: "step_up_required" }).text, /tries? left|locked/);
  const lock = M.plainError({ status: 429, code: "locked", wait: 300 }).text;
  assert.match(lock, /Try again in 5 minutes\. This lock only stops this confirmation\. Signing in is separate; a sign-in lock lasts 15 minutes per name\./);
  const ctx = { user: { id: "u_ann", roles: ["admin"], scopes: ["admin"] }, log: { warn() {} },
    api: { fetch: async () => new Response(JSON.stringify({ code: "step_up_required", message: "x", triesLeft: 3 }), { status: 403, headers: { "Content-Type": "application/json" } }) } };
  await assert.rejects(() => S.createStore(ctx).removePerson("u_x", "pw", "u_ann", true), (e) => /3 tries left/.test(e.text));
});

test("X25.p23-3: unlocking a person posts the administrator's own password and says whether a lock was holding; a wrong password has tries left", async () => {
  const seen = [];
  const mk = (status, body) => ({ user: { id: "u_ann", roles: ["admin"], scopes: ["admin"] }, log: { warn() {} }, api: { fetch: async (url, init) => { seen.push({ url, method: init?.method, body: init?.body }); return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }); } } });
  const ok = await S.createStore(mk(200, { dryRun: false, signInLocked: true, stepUpLocked: false })).unlockPerson("u_x", "pw");
  assert.deepEqual(ok, { signInLocked: true, stepUpLocked: false });
  assert.equal(seen[0].method, "POST"); assert.equal(seen[0].url, "/v1/auth/users/u_x/unlock"); assert.deepEqual(JSON.parse(seen[0].body), { password: "pw" });
  assert.deepEqual(await S.createStore(mk(200, { dryRun: false, signInLocked: false, stepUpLocked: false })).unlockPerson("u_x", "pw"), { signInLocked: false, stepUpLocked: false });
  await assert.rejects(() => S.createStore(mk(403, { code: "step_up_required", message: "x", triesLeft: 4 })).unlockPerson("u_x", "bad"), (e) => /4 tries left/.test(e.text));
  await assert.rejects(() => S.createStore(mk(403, { code: "escalation_refused", message: "x" })).unlockPerson("u_x", "pw"), (e) => /cannot give access you do not have/.test(e.text) || e.code === "escalation_refused");
});

test("X25.p23-3: a lock that still holds reads as a clock time with the time left; none reads as nothing", () => {
  const now = Date.parse("2026-12-31T10:00:00Z");
  assert.match(M.lockedLine("2026-12-31T10:12:00Z", now), /^Sign-in is locked until \d{1,2}:\d{2}.* \(in 12 minutes\)\.$/);
  assert.match(M.lockedLine("2026-12-31T10:00:20Z", now), /\(in a minute\)\.$/);
  assert.match(M.lockedLine("2026-12-31T13:00:00Z", now), /\(in 3 hours\)\.$/);
  assert.equal(M.lockedLine("2026-12-31T09:59:00Z", now), "", "an expired lock says nothing");
  assert.equal(M.lockedLine(undefined, now), "");
  assert.equal(M.lockedLine("not a time", now), "");
  const dir = { people: [{ id: "u1", username: "una", roles: [], signInLockedUntil: "2026-12-31T10:12:00Z" }, { id: "u2", username: "bo", roles: [] }], groups: [] };
  assert.equal(M.subjects(dir).find((s) => s.id === "u1").lockedUntil, "2026-12-31T10:12:00Z");
  assert.equal(M.subjects(dir).find((s) => s.id === "u2").lockedUntil, undefined);
});

test("X25.p24-7: a server sentence and its hint are two sentences with a stop between them", () => {
  const t = M.plainError({ status: 422, code: "validation_failed", message: "host: the name could not be resolved", hint: "Check the spelling, or try again." }).text;
  assert.equal(t, "host: the name could not be resolved. Check the spelling, or try again.");
  assert.equal(M.plainError({ status: 500, code: "x", message: "Broke." }).text, "Broke.");
});

test("X25.p51-1: the recipients of a channel are counted, added and removed without losing the other kinds, and the whole set is what is sent", async () => {
  const ch = { id: "nc_1", recipients: { users: ["u_1"], domains: ["example.com"], external: [{ address: "a@x.com", until: "2099-01-01T00:00:00Z" }] } };
  assert.deepEqual(N.recipientsOf({ id: "x" }), { users: [], domains: [], external: [] });
  assert.equal(N.recipientCount(ch), 3);
  assert.equal(N.recipientCount({ recipients: { users: [], domains: [], external: [] } }), 0);
  const now = new Date("2030-01-01T00:00:00Z");
  const d = N.addRecipient(N.recipientsOf(ch), "domain", " Corp.Example ", 0, now);
  assert.deepEqual(d.set.domains, ["example.com", "corp.example"]); assert.deepEqual(d.set.users, ["u_1"]);
  assert.match(N.addRecipient(N.recipientsOf(ch), "domain", "example.com", 0, now).error, /already/);
  assert.match(N.addRecipient(N.recipientsOf(ch), "domain", "not a domain", 0, now).error, /domain/i);
  assert.match(N.addRecipient(N.recipientsOf(ch), "domain", "a@b.com", 0, now).error, /domain/i);
  const a = N.addRecipient(N.recipientsOf(ch), "address", "New@Example.com", 30, now);
  assert.equal(a.set.external[1].address, "new@example.com"); assert.equal(a.set.external[1].until, "2030-01-31T00:00:00.000Z");
  assert.match(N.addRecipient(N.recipientsOf(ch), "address", "nobody", 30, now).error, /address/i);
  assert.match(N.addRecipient(N.recipientsOf(ch), "address", "a@x.com", 30, now).error, /already/);
  assert.deepEqual(N.removeRecipient(N.recipientsOf(ch), "domain", "example.com").domains, []);
  assert.equal(N.removeRecipient(N.recipientsOf(ch), "address", "a@x.com").external.length, 0);
  assert.deepEqual(N.removeRecipient(N.recipientsOf(ch), "user", "u_1").users, []);
  const calls = [];
  const api = N.createNotifyApi({ api: { fetch: async (p, i) => { calls.push({ p, m: i?.method, b: i?.body }); return { ok: true, status: 200, json: async () => ({}) }; } } });
  await api.setRecipients("nc_1", 4, d.set);
  assert.equal(calls[0].m, "PATCH"); assert.equal(calls[0].p, "/v1/notify/channels/nc_1");
  assert.deepEqual(JSON.parse(calls[0].b), { recipients: { users: ["u_1"], domains: ["example.com", "corp.example"], external: ch.recipients.external }, version: 4 });
});
