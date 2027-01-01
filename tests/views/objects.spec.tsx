// G10.3b: export and import of the objects of a kind (shell/views/objects.tsx). The walk follows `next`; the dry run carries the totals of the earlier
// pages; a later page may fail after earlier ones were written and the words say so; the workspace scope is for administrators.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { ObjectsTransfer, checkPages, lineName, importPages, MAX_FILE, TOO_LARGE, pagesOf, parseFile, stoppedText, walkExport, PAGE_ITEMS, type Kind } from "../../shell/views/objects";
import { fakeApi, mountShadow, settle } from "./harness";

const K: Kind = { id: "acme.notes.note", ext: "acme.notes", version: 1, title: "Saved notes" };
const items = (n: number, from = 0) => Array.from({ length: n }, (_, i) => ({ id: `n${from + i}`, value: { name: "x" } }));
const report = (o: Record<string, unknown> = {}) => ({ dryRun: true, applied: false, created: 1, createdBytes: 10, updated: 0, skipped: 0, invalid: 0, items: [], ...o });

test("the export walk follows next until it is gone and asks for full pages", async () => {
  const api = fakeApi({ "GET /v1/ext-objects/acme.notes.note/export": (o: { query?: Record<string, unknown> }) => o.query?.after === "t2" ? { items: items(1, 2) } : o.query?.after === "t1" ? { items: items(1, 1), next: "t2" } : { items: items(1), next: "t1" } });
  const r = await walkExport(api, K.id, "user");
  assert.equal(r.pages, 3); assert.deepEqual(r.items.map((i) => i.id), ["n0", "n1", "n2"]);
  assert.equal(api.calls[0]!.query?.limit, PAGE_ITEMS); assert.equal(api.calls[0]!.query?.scope, "user");
});

test("an export that is cut off with no way on, or that never ends, stops with words", async () => {
  await assert.rejects(walkExport(fakeApi({ "GET /v1/ext-objects/acme.notes.note/export": { items: [], truncated: true } }), K.id, "user"), /stopped early/);
  await assert.rejects(walkExport(fakeApi({ "GET /v1/ext-objects/acme.notes.note/export": { items: [], next: "same" } }), K.id, "user"), /did not end/);
});

test("pages stay under the count and size the server takes", () => {
  assert.equal(pagesOf(items(1201)).length, 3);
  assert.ok(pagesOf(items(1201)).every((p) => p.length <= PAGE_ITEMS));
  const big = Array.from({ length: 4 }, (_, i) => ({ id: "b" + i, value: "y".repeat(300 * 1024) }));
  assert.equal(pagesOf(big).length, 2);
});

test("the dry run carries the totals of the earlier pages from page two on, and collects problems", async () => {
  let n = 0;
  const api = fakeApi({ "POST /v1/ext-objects/acme.notes.note/import": () => report({ created: 2 + n, createdBytes: 100, invalid: n++ === 1 ? 1 : 0, items: n === 2 ? [{ id: "bad", status: "invalid", problems: ["name is too long"] }] : [] }) });
  const t = await checkPages(api, K, 1, [items(1), items(1, 1), items(1, 2)], "user", false);
  const bodies = api.calls.map((c) => (c.body as { carry?: unknown }).carry);
  assert.equal(bodies[0], undefined); assert.deepEqual(bodies[1], { objects: 2, bytes: 100 }); assert.deepEqual(bodies[2], { objects: 5, bytes: 200 });
  assert.ok(api.calls.every((c) => c.query?.dryRun === "true"));
  assert.equal(t.invalid, 1); assert.equal(t.lines[0]!.id, "bad");
});

test("a later page that fails leaves the earlier ones written and the words say so", async () => {
  let n = 0;
  const api = fakeApi({ "POST /v1/ext-objects/acme.notes.note/import": () => { if (++n === 3) throw new ApiError(409, "import_stopped", "Another change got in the way.", "Try again."); return report({ dryRun: false, applied: true }); } });
  const o = await importPages(api, K, 1, [items(1), items(1, 1), items(1, 2), items(1, 3)], "user", true);
  assert.equal(o.done, 2); assert.match(o.failed!, /Another change/);
  assert.ok(api.calls.every((c) => c.query === undefined || c.query.dryRun === undefined));
  const t = stoppedText(o, true);
  assert.match(t, /Stopped at page 3 of 4/); assert.match(t, /Pages 1 to 2 were imported and stay in place/); assert.match(t, /replaced/);
  assert.match(stoppedText({ ...o, done: 0 }, false), /^Nothing was imported/);
});

test("a file is checked before anything is sent", () => {
  assert.equal(parseFile("{", K).ok, false);
  assert.match((parseFile(JSON.stringify({ format: "other", items: [] }), K) as { msg: string }).msg, /not an export file/);
  assert.match((parseFile(JSON.stringify({ format: "nebula.objects/1", kind: { id: "acme.other.x", version: 1 }, items: [] }), K) as { msg: string }).msg, /different kind/);
  assert.match((parseFile(JSON.stringify({ format: "nebula.objects/1", kind: { id: K.id, version: 1 }, items: [{ value: 1 }] }), K) as { msg: string }).msg, /Item 1/);
  assert.equal(parseFile(JSON.stringify({ format: "nebula.objects/1", kind: { id: K.id, version: 1 }, items: items(2) }), K).ok, true);
});

test("the page lists kinds by title with the extension name, never an id", async () => {
  const api = fakeApi({ "GET /v1/ext-objects/kinds": { items: [K, { ...K, id: "acme.other.note", ext: "acme.other" }] }, "GET /v1/extensions": { items: [{ id: "acme.notes", name: "Notes" }, { id: "acme.other", name: "Other" }] } });
  const m = await mountShadow(<ObjectsTransfer api={api} />);
  await settle();
  const opts = m.qa("option").map((o) => o.textContent);
  assert.ok(opts.includes("Saved notes (Notes)") && opts.includes("Saved notes (Other)"));
  assert.ok(!m.text().includes("acme.notes.note"));
  assert.equal(m.q('[data-testid="objects-file-name"]').textContent, "No file chosen"); // X25.p36-3
  assert.ok(m.q('[data-testid="objects-choose"]'));
  assert.ok(!/bring a file back in/.test(m.text()), "X25.p36-1: the tab says the intro, the page does not repeat it");
  m.unmount();
});

test("no kinds gives a plain empty state", async () => {
  const m = await mountShadow(<ObjectsTransfer api={fakeApi({ "GET /v1/ext-objects/kinds": { items: [] } })} />);
  await settle();
  assert.match(m.q('[data-testid="objects-none"]').textContent!, /None of your extensions/);
  m.unmount();
});

test("R182-03: a problem line names the place in the file when the server blanked a bad id; a name twice in a file is refused", async () => {
  const api = fakeApi({ "POST /v1/ext-objects/acme.notes.note/import": (o: { body?: { bundle: { items: unknown[] } } }) => report({ invalid: 1, items: o.body!.bundle.items.map((_, j) => (j === 1 ? { id: "", status: "invalid", problems: ["the id must be 1 to 80 characters"] } : { id: "ok" + j, status: "create" })) }) });
  const pages = [items(3), items(3, 3)];
  const t = await checkPages(api, K, 1, pages, "user", false);
  assert.deepEqual(t.lines.map((l) => l.pos), [2, 5]);
  assert.equal(lineName(t.lines[0]!), "Item 2 (no usable name)"); assert.equal(lineName({ id: "n1", pos: 7 }), "Item 7 (n1)");
  const dup = parseFile(JSON.stringify({ format: "nebula.objects/1", kind: { id: K.id, version: 1 }, items: [...items(2), { id: "n0", value: 1 }] }), K) as { msg: string };
  assert.match(dup.msg, /Item 3 has the same name as item 1/);
});

test("R183-02: the file limit leaves room over the 64 MiB an extension may hold, and the words name it", () => {
  assert.equal(MAX_FILE, 72 * 1024 * 1024);
  assert.ok(MAX_FILE > 64 * 1024 * 1024 + 4 * 1024 * 1024, "a full export plus ids and braces must fit");
  assert.match(TOO_LARGE, /over 72 MB/);
});
