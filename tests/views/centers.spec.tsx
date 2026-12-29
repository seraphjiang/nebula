// X45.3b: centers in the Store. Add a center (pinned key, no trust on first use, nothing installed), the one install dialog for an extension a center
// offers (review from the server, the signer is trusted only after a ticked box), and the update path.
import { test } from "node:test";
import assert from "node:assert/strict";
import { AdminExtensions } from "../../shell/views/admin";
import { centerOffers, compareVersions, keyFingerprint, parseNamespaces, validRegistryName } from "../../shell/views/centerlogic";
import { click, fakeApi, fire, mountShadow, settle, type } from "./harness";

const KEY = "untrusted comment: minisign public key 9E11B08C4E09C6AE\nRWSuxglOjLARnvJB6gdOXe/au9gHumsx7vX0RKsn34tPqvajY5rFltQF\n";
const page = (items: unknown[]) => ({ items, nextCursor: null });
const plan = () => ({ action: "install", id: "acme.tool", ok: true, steps: [{ action: "install", id: "acme.tool", version: "1.1.0" }], problems: [], dependents: [], requiresConfirmation: false });

test("key fingerprints, namespaces, names and versions", () => {
  assert.equal(keyFingerprint(KEY), "9E11B08C4E09C6AE");
  assert.equal(keyFingerprint("RWSuxglOjLARnvJB6gdOXe/au9gHumsx7vX0RKsn34tPqvajY5rFltQF"), "9E11B08C4E09C6AE", "the key line alone is enough");
  assert.equal(keyFingerprint("hello"), null);
  assert.equal(keyFingerprint("RWSuxglOjLARnvJB6gdOXe/au9gHumsx7vX0RKsn34tPqvajY5rFltQ"), null);
  assert.deepEqual(parseNamespaces("acme., Other.  acme."), { ok: ["acme.", "other."], bad: [] });
  assert.deepEqual(parseNamespaces("acme, nebula., x.y.").bad, ["acme", "nebula."], "no dot, and nebula. is never granted");
  assert.equal(validRegistryName("acme-center"), true);
  assert.equal(validRegistryName("Acme"), false);
  assert.equal(compareVersions("1.2.10", "1.2.9"), 1);
  assert.equal(compareVersions("1.0.0-beta", "1.0.0"), -1);
  assert.equal(compareVersions("2.0.0", "2.0.0"), 0);
  const m = centerOffers([{ registry: "c", items: [{ id: "a.b", versions: [{ version: "1.0.0" }, { version: "1.2.0", revoked: true }, { version: "1.1.0" }] }, { id: "a.gone", versions: [{ version: "1.0.0", revoked: true }] }] }]);
  assert.deepEqual(m.get("a.b"), { registry: "c", version: "1.1.0" }, "a revoked version is never the offer");
  assert.equal(m.has("a.gone"), false);
});

const entry = { id: "acme.tool", name: "Acme Tool", latestVersion: "1.1.0", publisher: "acme", verified: false, categories: [], requestedPermissions: ["kv"] };
const center = { name: "acme-center", type: "center", scope: "tenant", default: false, settings: { url: "https://center.example/center/v1/", indexKey: KEY, namespaces: ["acme."] } };
const review = (over: Record<string, unknown> = {}) => ({ id: "acme.tool", version: "1.1.0", digest: "d", publisher: "acme", verified: true, permissions: ["kv", "http:api.acme.example"], permissionWords: [], signerFingerprint: "6665C374483451D9", signerTrusted: false, attested: true,
  scan: { status: "pass", counts: {}, findings: [] }, dependencies: [{ id: "acme.lib", range: "^1.0.0" }], ...over });
const installed = { id: "acme.tool", name: "Acme Tool", version: "1.0.0", state: "enabled", policy: "opt-in", verified: true, requestedPermissions: ["kv"], pendingPermissions: [] };
const api = (over: Record<string, unknown> = {}) => fakeApi({
  "GET /v1/extensions": page([]), "GET /v1/store/extensions": page([entry]), "GET /v1/store/registries": page([center]),
  "GET /v1/store/registries/acme-center/extensions": page([{ id: "acme.tool", publisher: "acme", versions: [{ version: "1.1.0" }, { version: "1.0.0" }] }]),
  "GET /v1/store/registries/acme-center/extensions/acme.tool/review": review(), "POST /v1/extensions/plan": plan(), "POST /v1/extensions": { ...installed, pendingPermissions: ["kv", "http:api.acme.example"], policy: "blocked", state: "installed" },
  "PATCH /v1/extensions/acme.tool": { ...installed }, "PUT /v1/me/extensions/acme.tool": { ...installed }, ...over });
const dlg = (m: { q: (s: string) => HTMLElement }, id: string) => m.q(`[role="dialog"] [data-testid="${id}"]`) as HTMLInputElement & HTMLButtonElement;
const tick = async (el: HTMLInputElement) => { el.checked = true; await fire(el, "change"); };

test("Add a center: pinned key shown as a fingerprint, nothing is subscribed until the fingerprint is confirmed, nothing is installed", async () => {
  const a = api({ "POST /v1/store/registries": { registry: center, check: { ok: true, extensions: 2 } } });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  assert.match(m.q('[data-testid="centers"]').textContent!, /acme-center/);
  await click(m.q('[data-testid="add-center"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /nothing is installed and nothing is turned on/i);
  // a bad key is refused on the page, before anything is sent
  await type(dlg(m, "center-name"), "acme-center"); await type(dlg(m, "center-url"), "https://center.example/center/v1/"); await type(dlg(m, "center-key"), "not a key"); await type(dlg(m, "center-ns"), "acme.");
  await click(dlg(m, "center-next"));
  assert.match(m.q('[role="dialog"]').textContent!, /not a minisign public key/);
  assert.equal(a.calls.some((c) => c.method === "POST"), false);
  // plain http is refused too
  await type(dlg(m, "center-key"), KEY); await type(dlg(m, "center-url"), "http://center.example/");
  await click(dlg(m, "center-next"));
  assert.match(m.q('[role="dialog"]').textContent!, /starts with https/);
  await type(dlg(m, "center-url"), "https://center.example/center/v1/");
  await click(dlg(m, "center-next"));
  assert.equal(m.q('[data-testid="center-fingerprint"]').textContent, "9E11B08C4E09C6AE");
  assert.match(m.q('[data-testid="center-granted"]').textContent!, /acme\./);
  assert.match(m.q('[data-testid="center-promises"]').textContent!, /Nothing is installed and nothing is turned on/);
  assert.equal(dlg(m, "center-subscribe").disabled, true, "the fingerprint has to be confirmed");
  await tick(dlg(m, "center-sure"));
  await click(dlg(m, "center-subscribe")); await settle();
  const post = a.calls.find((c) => c.method === "POST" && c.path === "/v1/store/registries")!;
  assert.deepEqual(post.body, { name: "acme-center", type: "center", settings: { url: "https://center.example/center/v1/", indexKey: KEY.trim(), namespaces: ["acme."] } });
  assert.equal(a.calls.some((c) => c.path === "/v1/extensions" && c.method === "POST"), false, "subscribing installs nothing");
  m.unmount();
});

test("an extension from a center: review from the server, the new signer is trusted only after the tick, and only then trustSigner is sent", async () => {
  const a = api();
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Acme Tool")!);
  assert.equal(m.qa('[role="dialog"] [data-testid="install-unsigned-ack"]').length, 0, "a center version is not 'unsigned'");
  assert.match(m.q('[role="dialog"] [data-testid="center-review"]').textContent!, /Offered by acme-center/);
  assert.equal(dlg(m, "signer-fingerprint").textContent, "6665C374483451D9");
  assert.match(m.q('[role="dialog"] [data-testid="center-scan"]').textContent!, /nothing found/);
  assert.match(m.q('[role="dialog"] [data-testid="center-deps"]').textContent!, /acme\.lib/);
  assert.match(m.q('[role="dialog"]').textContent!, /Call api\.acme\.example|api\.acme\.example/);
  assert.equal(dlg(m, "install-enable").disabled, true, "a new signer: nothing happens until the box is ticked");
  assert.equal(dlg(m, "install-only").disabled, true);
  await tick(dlg(m, "trust-signer"));
  assert.equal(dlg(m, "install-enable").disabled, false);
  await click(dlg(m, "install-enable")); await settle();
  assert.deepEqual(a.calls.find((c) => c.method === "POST" && c.path === "/v1/extensions")!.body, { id: "acme.tool", allowUnsigned: false, registry: "acme-center", trustSigner: "6665C374483451D9" });
  assert.deepEqual(a.calls.find((c) => c.method === "PATCH")!.body, { policy: "opt-in", grantPermissions: ["kv", "http:api.acme.example"] }, "exactly the permissions the review showed");
  m.unmount();
});

test("a signer you already trust: no box, and no trustSigner is sent", async () => {
  const a = api({ "GET /v1/store/registries/acme-center/extensions/acme.tool/review": review({ signerTrusted: true }) });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Acme Tool")!);
  assert.equal(m.qa('[role="dialog"] [data-testid="trust-signer"]').length, 0);
  assert.equal(dlg(m, "install-only").disabled, false);
  await click(dlg(m, "install-only")); await settle();
  assert.deepEqual(a.calls.find((c) => c.method === "POST" && c.path === "/v1/extensions")!.body, { id: "acme.tool", allowUnsigned: false, registry: "acme-center" });
  m.unmount();
});

test("a version the center did not approve cannot be installed", async () => {
  const a = api({ "GET /v1/store/registries/acme-center/extensions/acme.tool/review": review({ attested: false, signerTrusted: true }) });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Acme Tool")!);
  assert.match(m.q('[role="dialog"]').textContent!, /Not approved by the center/);
  assert.equal(dlg(m, "install-only").disabled, true);
  m.unmount();
});

test("an extension no center offers keeps the old install dialog (unsigned acknowledgement, 4 permissions and Show all)", async () => {
  const perms = ["datasource:*", "kv", "http:example.org", "events:ready", "agent:invoke", "page:context", "journey:emit"];
  const a = api({ "GET /v1/store/registries": page([]), "GET /v1/store/extensions": page([{ ...entry, requestedPermissions: perms }]) });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Acme Tool")!);
  assert.equal(m.qa('[role="dialog"] [data-testid="center-review"]').length, 0);
  assert.equal(m.qa('[role="dialog"] .nbv-perms li').length, 4);
  await click(dlg(m, "perms-show-all"));
  assert.equal(m.qa('[role="dialog"] .nbv-perms li').length, 7);
  assert.equal(m.qa('[role="dialog"] [data-testid="install-unsigned-ack"]').length, 1);
  m.unmount();
});

test("update path: an installed extension with a newer version at its center is fetched with the same review and the same tick", async () => {
  const a = api({ "GET /v1/extensions": page([installed]), "GET /v1/extensions/acme.tool/versions": { id: "acme.tool", active: { version: "1.0.0", status: "active", permissions: ["kv"], newPermissions: [], signed: true, revoked: false }, pending: null, previous: null, rollbackAvailable: false },
    "POST /v1/extensions/acme.tool/update": { id: "acme.tool", active: null, pending: null, previous: null, rollbackAvailable: false } });
  const m = await mountShadow(<AdminExtensions api={a} />);
  await click(m.q('[data-testid="center-update-acme.tool"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /Users keep the current version until you approve/);
  assert.equal(dlg(m, "center-update-fetch").disabled, true);
  await tick(dlg(m, "trust-signer"));
  await click(dlg(m, "center-update-fetch")); await settle();
  assert.deepEqual(a.calls.find((c) => c.path === "/v1/extensions/acme.tool/update")!.body, { registry: "acme-center", version: "1.1.0", trustSigner: "6665C374483451D9" });
  m.unmount();
});

test("Stop following a center asks first and says what stays", async () => {
  const a = api({ "DELETE /v1/store/registries/acme-center": null });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.q('[data-testid="remove-center-acme-center"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /keep running/);
  assert.equal(a.calls.some((c) => c.method === "DELETE"), false);
  await click(dlg(m, "remove-center-confirm")); await settle();
  assert.ok(a.calls.some((c) => c.method === "DELETE" && c.path === "/v1/store/registries/acme-center"));
  m.unmount();
});

test("the center review lists the agent actions that run without a click (R116-04)", async () => {
  const a = api({ "GET /v1/store/registries/acme-center/extensions/acme.tool/review": review({ safeActions: ["peek", "list-things"] }) });
  const m = await mountShadow(<AdminExtensions api={a} initialTab="store" />);
  await click(m.qa("button").find((b) => b.getAttribute("aria-label") === "Install Acme Tool")!);
  const box = m.q('[role="dialog"] [data-testid="no-click-actions"]');
  assert.deepEqual([...box.querySelectorAll("code")].map((c) => c.textContent), ["peek", "list-things"]);
  assert.match(box.textContent!, /up to 5 automatic runs per message in all/, "R118-04: the true cap, not one per action"); assert.doesNotMatch(box.textContent!, /per action per turn/);
  m.unmount();
  const b = api();
  const m2 = await mountShadow(<AdminExtensions api={b} initialTab="store" />);
  await click(m2.qa("button").find((x) => x.getAttribute("aria-label") === "Install Acme Tool")!);
  assert.equal(m2.qa('[data-testid="no-click-actions"]').length, 0);
  m2.unmount();
});
