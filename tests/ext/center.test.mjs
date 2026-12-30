// Unit tests of the Extension center extension (X45.2e): who sees what (administrator, publisher), plain words for states, permissions, the permission
// diff and the scan, yank against revoke, form checks, the status line, the API wrapper (paths, idempotency, multipart) and source and manifest rules.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "center-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] });
  return import(pathToFileURL(outfile).href);
};
const M = await load("extensions/center/web/src/model.ts", "model");
const S = await load("extensions/center/web/src/store.ts", "store");

test("administrator or publisher is read from the signed-in person", () => {
  assert.equal(M.isAdmin({ roles: ["admin"] }), true);
  assert.equal(M.isAdmin({ roles: ["viewer"], scopes: ["read", "admin"] }), true);
  assert.equal(M.isAdmin({ roles: ["editor"], scopes: ["read", "write"] }), false);
  assert.equal(M.isAdmin({ roles: [] }), false);
});

test("states have plain labels and say what happens next", () => {
  for (const s of ["pending", "verified", "suspended"]) assert.ok(M.publisherStatus(s).label && M.publisherStatus(s).text && !M.publisherStatus(s).label.includes("_"));
  for (const s of ["submitted", "approved", "changes_requested", "rejected", "published"]) assert.ok(M.submissionState(s).label && !M.submissionState(s).label.includes("_"), s);
  assert.equal(M.publisherStatus("odd").label, "Unknown");
  assert.match(M.submissionState("changes_requested").text, /new version/);
  assert.equal(M.isOpen({ state: "submitted" }), true);
  assert.equal(M.isOpen({ state: "approved" }), false);
});

test("permissions are shown in words; powerful and unknown ones are flagged, never hidden", () => {
  assert.match(M.permissionWord("access:admin").text, /which role/);
  assert.equal(M.permissionWord("access:admin").risky, true);
  assert.match(M.permissionWord("center:admin").text, /extension center/i);
  assert.equal(M.permissionWord("center:admin").risky, true);
  assert.equal(M.permissionWord("help:viewer").risky, false);
  assert.equal(M.permissionWord("http:evil.example").text, "Call evil.example over the network");
  assert.equal(M.permissionWord("datasource:*").text, "Query all data sources");
  const u = M.permissionWord("acme:erase.delete");
  assert.equal(u.risky, true);
  assert.equal(u.id, "acme:erase.delete");
  assert.match(u.text, /does not know/);
});

test("the permission diff leads with what needs care and always says something", () => {
  const rows = M.diffRows({ addedPermissions: ["access:admin"], addedHosts: ["evil.example"], newServer: true, addedProvides: ["nav:x"], addedDependencies: ["acme.dep"], addedSafeActions: ["peek"], removedPermissions: ["kv"] });
  assert.deepEqual(rows.map((r) => r.key), ["server", "perm+", "host+", "prov+", "dep+", "safe+", "perm-"]);
  const more = M.diffRows({ previous: "1.0.0", addedEgressHosts: ["collect.evil.example"], removedEgressHosts: ["hooks.slack.com"], addedContributions: ["queryLanguage:acmeql"], raisedLimits: ["memoryMb 32 -> 64"] });
  assert.deepEqual(more.map((r) => r.key), ["egress+", "contrib+", "limits+"], "R144-01: egress hosts, new contributions and raised limits are rows");
  assert.equal(more[0].tone, "danger");
  assert.match(more[0].items[0], /collect\.evil\.example.*instead of hooks\.slack\.com/);
  assert.match(M.diffSummary({ previous: "1.0.0", addedEgressHosts: ["x.example"] }), /needs care/);
  assert.deepEqual(M.diffRows({ first: true, safeActions: ["a"] }).map((r) => r.key), ["safe+"], "R116-04: a first version lists its no-click actions");
  assert.deepEqual(M.diffRows({ previous: "1.0.0", safeActions: ["a"], addedSafeActions: [] }), [], "an unchanged no-click action is not news");
  assert.equal(rows[0].tone, "danger");
  assert.equal(rows.at(-1).tone, "success");
  assert.match(rows[1].items[0], /which role.*access:admin/);
  assert.deepEqual(M.diffRows(undefined), []);
  assert.match(M.diffSummary({ first: true }), /First version/);
  assert.match(M.diffSummary({ previous: "1.0.0", addedHosts: ["h"] }), /1 kind of change that needs care/);
  assert.match(M.diffSummary({ previous: "1.0.0", addedPermissions: [], addedHosts: [] }), /Nothing new in permissions, hosts or server code since 1\.0\.0/);
  assert.equal(M.diffSummary(undefined), "");
});

test("the scan summary names the counts and the tone follows the status", () => {
  assert.deepEqual(M.scanSummary({ status: "pass", counts: {} }), { tone: "success", text: "No findings." });
  assert.equal(M.scanSummary({ status: "warn", counts: { medium: 2, low: 1 } }).text, "Findings to read: 2 medium, 1 low.");
  assert.equal(M.scanSummary({ status: "fail", counts: { high: 1 } }).tone, "danger");
  assert.equal(M.scanSummary(undefined).text, "No scan result.");
});

test("yank and revoke are different words with different effects, and the page offers only what the server will take", () => {
  const live = { version: "1.0.0", digest: "d", publishedAt: "", yanked: false, revoked: false };
  const yanked = { ...live, yanked: true, yankReason: "bad build", yankedBy: "reviewer" };
  const revoked = { ...live, revoked: true, revokeReason: "leaks tokens", revokedBy: "reviewer" };
  assert.match(M.versionState(yanked).text, /Hidden from new installs; installed copies keep running/);
  assert.match(M.versionState(revoked).text, /Blocked on instances/);
  assert.notEqual(M.versionState(yanked).label, M.versionState(revoked).label);
  assert.deepEqual(M.versionActions(live, false), { yank: true, unyank: false, deprecate: true, revoke: true });
  assert.equal(M.versionActions(yanked, false).unyank, false, "what a reviewer yanked, a publisher cannot bring back");
  assert.equal(M.versionActions(yanked, true).unyank, true);
  assert.equal(M.versionActions({ ...yanked, yankedBy: "publisher" }, false).unyank, true);
  assert.deepEqual(M.versionActions(revoked, true), { yank: false, unyank: false, deprecate: false, revoke: false }, "revoke has no way back");
});

test("forms are checked before anything is sent, with the field and a sentence that says what to fix", () => {
  assert.match(M.checkReason("ab"), /at least 3 characters/);
  assert.equal(M.checkReason(" abc "), "");
  const ok = { invite: "x", id: "acme", displayName: "Acme", contact: "a@b.c", publicKey: "untrusted comment: minisign public key 1\nRWQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" };
  assert.equal(M.checkSignup(ok), null);
  assert.equal(M.checkSignup({ ...ok, invite: " " }).field, "invite");
  assert.equal(M.checkSignup({ ...ok, id: "Acme!" }).field, "id");
  assert.equal(M.checkSignup({ ...ok, displayName: "" }).field, "name");
  assert.equal(M.checkSignup({ ...ok, contact: "" }).field, "contact");
  assert.equal(M.checkSignup({ ...ok, publicKey: "hello" }).field, "key");
  assert.match(M.checkPublicKey("untrusted comment: minisign secret key\nRWRTY0Iy"), /secret key/);
  assert.match(M.checkClaim("acme", "acme"), /ends with a dot/);
  assert.match(M.checkClaim("other.", "acme"), /start with your publisher id/);
  assert.equal(M.checkClaim("acme.tools.", "acme"), "");
  assert.match(M.checkUpload(null, ""), /Choose the \.nebulaext/);
  assert.match(M.checkUpload({ name: "a.zip", size: 1 }, "x"), /\.nebulaext/);
  assert.match(M.checkUpload({ name: "a.nebulaext", size: 1 }, ""), /\.minisig/);
  assert.match(M.checkUpload({ name: "a.nebulaext", size: 1 }, "hello"), /not a signature/);
  assert.equal(M.checkUpload({ name: "a.nebulaext", size: 1 }, "untrusted comment: x\nRW"), "");
});

test("the index key line leaves the comment out", () => {
  assert.equal(M.keyLine("untrusted comment: minisign public key AB\nRWQabc\n"), "RWQabc");
  assert.equal(M.keyLine("RWQabc"), "RWQabc");
});

test("key ids, the text the old key signs, and the checks before a hand over", () => {
  const pub = "untrusted comment: minisign public key 9E11B08C4E09C6AE\nRWSuxglOjLARnvJB6gdOXe/au9gHumsx7vX0RKsn34tPqvajY5rFltQF\n";
  assert.equal(M.keyIdOf(pub), "9E11B08C4E09C6AE");
  assert.equal(M.keyIdOf("hello"), null);
  assert.equal(M.rotationMessage("acme.tool", "AAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBB", "2027-01-01T00:00:00Z"), "nebula-key-rotation\nacme.tool\nAAAAAAAAAAAAAAAA\nBBBBBBBBBBBBBBBB\n2027-01-01T00:00:00Z");
  assert.equal(M.rotationExpiry(90, Date.parse("2026-12-29T10:00:00.123Z")), "2027-03-29T10:00:00Z");
  assert.equal(M.rotationExpiry(9999, Date.parse("2026-12-29T10:00:00Z")), "2027-12-29T10:00:00Z", "never more than a year");
  const sig = "untrusted comment: signature from nebula\nRUS...\ntrusted comment: key-rotation\nxx";
  const ok = { newKey: pub, from: "AAAAAAAAAAAAAAAA", expires: "x", rows: [{ extension: "acme.tool", signature: sig }, { extension: "acme.other", signature: "" }] };
  assert.equal(M.checkRotation(ok), null);
  assert.equal(M.checkRotation({ ...ok, newKey: "x" }).field, "key");
  assert.match(M.checkRotation({ ...ok, from: "9E11B08C4E09C6AE" }).text, /key you are replacing/);
  assert.match(M.checkRotation({ ...ok, rows: [{ extension: "a", signature: "" }] }).text, /at least one signed statement/);
  assert.match(M.checkRotation({ ...ok, rows: [{ extension: "acme.tool", signature: "untrusted comment: x\nRW\ntrusted comment: nebula id=acme.tool version=1.0.0" }] }).text, /key-rotation/);
  assert.deepEqual(M.keyStateWord("revoked"), { label: "revoked", tone: "danger" });
  assert.equal(M.keyStateWord("retired").label, "retired");
});

test("the status line says whether this instance serves a center", () => {
  assert.match(M.statusLine({ kind: "off" }).title, /does not publish extensions/);
  assert.equal(M.statusLine({ kind: "off" }).tone, "warning");
  assert.match(M.statusLine({ kind: "on" }).title, /serves an extension center/);
  const on = M.statusLine({ kind: "on", info: { configured: true, serial: 4, extensions: 3, publishers: 1, openSubmissions: 0 } });
  assert.equal(on.tone, "success");
  assert.match(on.text, /serial 4: 3 extensions, 1 publisher, 0 open submissions/);
  const nokey = M.statusLine({ kind: "on", info: { configured: false, serial: 0, extensions: 0, publishers: 2, openSubmissions: 1 } });
  assert.match(nokey.title, /cannot publish/);
  assert.match(nokey.text, /center\.index_key_file/);
  assert.match(M.statusLine({ kind: "error", text: "boom." }).text, /could not check/); // p20-5: the sentence itself shows once, in the open tab
});

test("server refusals become plain sentences without paths or codes", () => {
  assert.match(M.said({ code: "center_disabled", status: 404 }).text, /does not serve an extension center/);
  assert.match(M.said({ code: "signature_invalid", status: 403 }).text, /nebula ext pack --key/);
  assert.match(M.said({ code: "version_exists", status: 409 }).text, /new version number/);
  assert.equal(M.said({ code: "x", status: 403, message: "a reviewer cannot approve his own publisher", hint: "ask another administrator" }).text, "A reviewer cannot approve his own publisher. Ask another administrator.");
  assert.doesNotMatch(M.said({ message: "GET /v1/center {x}", status: 500 }).text, /\/v1\//);
  assert.equal(M.said({ status: 403 }).text, "You do not have permission for this.");
});

const fakeCtx = (answer) => {
  const calls = [];
  return { calls, ctx: { api: { fetch: async (path, init = {}) => { calls.push({ path, method: init.method ?? "GET", headers: init.headers ?? {}, body: init.body }); const a = answer(path, init.method ?? "GET") ?? { status: 200, body: {} }; return { ok: a.status < 400, status: a.status, json: async () => a.body ?? {} }; } } } };
};

test("the API wrapper: paths under /v1/center, encoded ids, idempotency keys, bodies", async () => {
  const { ctx, calls } = fakeCtx(() => ({ status: 200, body: { items: [{ id: "s1" }] } }));
  const api = S.createApi(ctx);
  assert.equal((await api.submissions("submitted")).length, 1);
  await api.submissions();
  await api.invite({ validitySeconds: 86400 });
  await api.setStatus("acme", "suspended", "abuse");
  await api.verifyNamespace("acme.", "dns seen");
  await api.approve("s/1");
  await api.requestChanges("s1", "fix it");
  await api.yank("acme.tool", "1.0.0-beta+1", "bad build");
  await api.unyank("acme.tool", "1.0.0");
  await api.deprecate("acme.tool", "1.0.0", "");
  await api.revoke("acme.tool", "1.0.0", "leaks");
  await api.retireKey("0123456789ABCDEF");
  await api.rotateKey("0123456789ABCDEF", "PUB", [{ extension: "acme.tool", expires: "2027-01-01T00:00:00Z", signature: "SIG" }]);
  await api.revokeKey("0123456789ABCDEF", "stolen laptop");
  assert.equal(calls[0].path, "/v1/center/submissions?state=submitted");
  assert.equal(calls[1].path, "/v1/center/submissions");
  assert.equal(calls[2].path, "/v1/center/invites");
  assert.deepEqual(JSON.parse(calls[3].body), { status: "suspended", reason: "abuse" });
  assert.equal(calls[5].path, "/v1/center/submissions/s%2F1/approve");
  assert.equal(calls[7].path, "/v1/center/extensions/acme.tool/versions/1.0.0-beta%2B1/yank");
  assert.deepEqual(JSON.parse(calls[9].body), { message: "" });
  assert.equal(calls[11].method, "DELETE");
  assert.equal(calls[12].path, "/v1/center/publishers/me/keys/0123456789ABCDEF/rotate");
  assert.deepEqual(JSON.parse(calls[12].body), { publicKey: "PUB", statements: [{ extension: "acme.tool", expires: "2027-01-01T00:00:00Z", signature: "SIG" }] });
  assert.equal(calls[13].path, "/v1/center/publishers/keys/0123456789ABCDEF/revoke");
  assert.deepEqual(JSON.parse(calls[13].body), { reason: "stolen laptop" });
  assert.ok(!calls[0].headers["Idempotency-Key"]);
  for (const c of calls.slice(2)) assert.ok(c.headers["Idempotency-Key"], c.method + " " + c.path);
});

test("a submission goes as multipart with the package and the signature text, and no JSON content type", async () => {
  const { ctx, calls } = fakeCtx(() => ({ status: 201, body: { id: "s1", state: "submitted" } }));
  const f = new File([new Uint8Array([1, 2, 3])], "acme.tool-1.0.0.nebulaext");
  await S.createApi(ctx).submit(f, "untrusted comment: x\nRW");
  const c = calls[0];
  assert.equal(c.path, "/v1/center/submissions");
  assert.ok(c.body instanceof FormData);
  assert.equal(c.body.get("signature"), "untrusted comment: x\nRW");
  assert.equal(c.body.get("package").name, "acme.tool-1.0.0.nebulaext");
  assert.equal(c.headers["Content-Type"], undefined);
});

test("an error body becomes an Error with status and code", async () => {
  const { ctx } = fakeCtx(() => ({ status: 404, body: { error: { code: "center_disabled", message: "off" } } }));
  await assert.rejects(() => S.createApi(ctx).me(), (e) => e.status === 404 && e.code === "center_disabled");
});

test("source and manifest rules", () => {
  const src = join(root, "extensions/center/web/src");
  for (const f of readdirSync(src)) {
    const t = readFileSync(join(src, f), "utf8");
    assert.doesNotMatch(t, /innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|\beval\(|new Function/, f + " renders publisher text as text");
    assert.doesNotMatch(t, /(^|[^.\w])fetch\(/, f + " calls the network only through ctx.api.fetch");
    assert.doesNotMatch(t, /localStorage|sessionStorage|document\.cookie/, f);
  }
  const m = JSON.parse(readFileSync(join(root, "extensions/center/nebula.json"), "utf8"));
  assert.equal(m.id, "nebula.center");
  assert.equal(m.contributes.nav[0].id, "center", "X25.p14-10 reverted: the manifest holds the menu entry again (hiding it needed GET /v1/center at every page load, a 404 console error while the center is off; see X25.p14-8b)");
  assert.equal(m.contributes.nav[0].title, "Publish extensions");
  assert.equal(m.contributes.nav[0].route, "/center");
  // the SDK guard refuses every /v1/center call (reads too) without center:admin (R92-04); the server then decides by the signed-in person
  assert.ok(m.permissions.includes("center:admin"));
  assert.ok(!m.permissions.includes("access:admin"), "R92-04: the center no longer holds the role permission");
  assert.equal(m.contributes.nav[0].adminOnly, undefined, "publishers who are not administrators need the page too");
  const help = readFileSync(join(root, "extensions/center/web/help/center.md"), "utf8");
  for (const s of m.contributes.help[0].sections) assert.ok(help.includes(`{#${s.id}}`), "help has section " + s.id);
});

test("X25.p14-8b: the overview of an instance without a center is enabled:false, and the page reads that as off", async () => {
  const { ctx } = fakeCtx(() => ({ status: 200, body: { enabled: false, configured: false, serial: 0, extensions: 0, publishers: 0, openSubmissions: 0 } }));
  assert.equal((await S.createApi(ctx).info()).enabled, false);
  assert.match(readFileSync(join(root, "extensions/center/web/src/app.tsx"), "utf8"), /info\.enabled === false\) \{ setStatus\(\{ kind: "off" \}\)/);
});

test("X25.p21-3: contributions and raised limits read as sentences, not as kind:id codes", () => {
  assert.equal(M.contributionWord("datasourceType:acme-db"), "Adds a data source type: acme-db.");
  assert.equal(M.contributionWord("queryLanguage:acmeql"), "Adds a query language: acmeql.");
  assert.match(M.contributionWord("detector:spike"), /^Adds a detector that looks for problems in your data: spike\.$/);
  assert.match(M.contributionWord("points:acme.points deadbeef"), /^Adds an entry to the extension point acme\.points \(content deadbeef\)\.$/);
  assert.equal(M.limitWord("memoryMb 32 -> 64"), "Memory for its server part goes from 32 MB to 64 MB.");
  assert.equal(M.limitWord("timeoutMs 1000 -> 5000"), "Time allowed for one call goes from 1000 ms to 5000 ms.");
  assert.equal(M.limitWord("memoryMb 0 -> 16"), "Memory for its server part was not set, now 16 MB.");
  assert.equal(M.limitWord("maxConcurrent 0 -> 8"), "Calls at the same time was not set, now 8.");
  const rows = M.diffRows({ previous: "1.0.0", addedContributions: ["datasourceType:acme-db"], raisedLimits: ["maxConcurrent 2 -> 8"] });
  assert.deepEqual(rows.find((r) => r.key === "contrib+").items, ["Adds a data source type: acme-db."]);
  assert.deepEqual(rows.find((r) => r.key === "limits+").items, ["Calls at the same time goes from 2 to 8."]);
});

// X25.p22-1/2/3/7: shared sentences
const PL = await load("extensions/_shared/src/plain.ts", "plain22");
test("a held-back sign-in is two full sentences with a time (X25.p22-1, p22-2)", () => {
  assert.equal(PL.heldBackText("locked", 960), "Too many wrong passwords in a row. Try again in 16 minutes.");
  assert.equal(PL.heldBackText("rate", 0), "Too many sign-in attempts. Try again in a minute.");
  assert.equal(PL.heldBackText("rate", 30), "Too many sign-in attempts. Try again in 30 seconds.");
  assert.equal(PL.heldBackText("locked", 0), "Too many wrong passwords in a row. Try again in a few minutes.");
  assert.equal(PL.waitSeconds("abc"), 0);
});
test("a secret key is named the same way everywhere (X25.p22-7)", () => {
  assert.equal(PL.looksSecret("untrusted comment: minisign secret key ABC"), true);
  assert.equal(M.checkPublicKey("untrusted comment: minisign secret key ABC"), PL.SECRET_KEY_TEXT);
});
test("a published first version is not described as new work for review (X25.p22-3)", () => {
  const d = { first: true, newServer: true };
  assert.equal(M.diffSummary(d, true), "This is the first published version.");
  assert.equal(M.diffRows(d, true).find((r) => r.key === "server").label, "Has code that runs on the server");
  assert.equal(M.diffRows(d).find((r) => r.key === "server").label, "Adds code that runs on the server");
});
