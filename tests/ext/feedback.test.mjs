// Unit tests for the feedback extension (X26): image allowlist and sniffing, blur box geometry, pasted text, data URL gate, the page
// context the shell builds (sensitive by default, same rule as the agent panel, secrets masked), the client error log, and the
// draft and inbox stores against a fake ExtensionContext.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "feedback-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*"] });
  return import(pathToFileURL(outfile).href);
};
const I = await load("extensions/feedback/web/src/image.ts", "image");
const C = await load("shell/pagectx.ts", "pagectx");
const L = await load("shell/pagelog.ts", "pagelog");
const D = await load("extensions/feedback/web/src/draft.ts", "draft");
const X = await load("extensions/feedback/web/src/inbox-store.ts", "inbox");

const bytes = (...a) => Uint8Array.from(a);
test("only PNG, JPEG and WebP pass, by content: SVG, GIF, HTML and a renamed file are refused", () => {
  assert.equal(I.sniff(bytes(0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0)), "image/png");
  assert.equal(I.sniff(bytes(0xff, 0xd8, 0xff, 0xe0)), "image/jpeg");
  assert.equal(I.sniff(new TextEncoder().encode("RIFF\0\0\0\0WEBPVP8 ....")), "image/webp");
  for (const bad of ['<svg xmlns="http://www.w3.org/2000/svg"/>', "GIF89a....", "<html>", "RIFF\0\0\0\0WAVEfmt  ....", ""]) assert.equal(I.sniff(new TextEncoder().encode(bad)), null, bad);
});

test("fit never enlarges and keeps the ratio; boxes stay inside the picture; keyboard moves and resizes", () => {
  assert.deepEqual(I.fit(3200, 1600, 1600), { w: 1600, h: 800 });
  assert.deepEqual(I.fit(100, 50, 1600), { w: 100, h: 50 });
  assert.deepEqual(I.fit(1, 5000, 1600), { w: 1, h: 1600 });
  const b = I.clampBox({ x: 0.9, y: -1, w: 0.5, h: 0 });
  assert.ok(b.x + b.w <= 1 && b.y >= 0 && b.h >= I.MIN_BOX);
  assert.deepEqual(I.boxFrom(0.8, 0.5, 0.2, 0.1), { x: 0.2, y: 0.1, w: 0.6000000000000001, h: 0.4 });
  const m = I.nudge({ x: 0.4, y: 0.4, w: 0.2, h: 0.2 }, "ArrowRight", false);
  assert.ok(Math.abs(m.x - 0.42) < 1e-9 && m.w === 0.2);
  const r = I.nudge({ x: 0.4, y: 0.4, w: 0.2, h: 0.2 }, "ArrowDown", true);
  assert.ok(Math.abs(r.h - 0.22) < 1e-9 && r.y === 0.4);
});

test("pasted text loses control characters and is cut to the room left", () => {
  assert.equal(I.cleanText("a\r\nb\u0000c\u0007d\te", 100), "a\nbcd\te");
  assert.equal(I.cleanText("abcdef", 3), "abc");
  assert.equal(I.cleanText("abc", -5), "");
});

test("only data URLs of allowed image types are ever used as an image source", () => {
  assert.equal(I.safeSrc("data:image/png;base64,AAAA"), "data:image/png;base64,AAAA");
  for (const bad of ["data:image/svg+xml;base64,AAAA", "data:text/html;base64,AAAA", "javascript:alert(1)", "https://evil.example/x.png", "data:image/png;base64,AA\" onerror=\"x", "", null, 5, "/v1/feedback/x"]) assert.equal(I.safeSrc(bad), "", String(bad));
});

const registry = (contexts = [], providers = []) => ({ contexts: new Map(contexts.map((c) => [c.extensionId + ":" + c.key, c])), providers: new Map(providers.map((p) => [p.extensionId + "." + p.id, p])) });
const facts = (o = {}) => ({ path: "/explorer", query: "", extensions: [{ id: "a.b", version: "1.0.0" }], viewport: { width: 1280, height: 720, dpr: 2 }, theme: "dark", userAgent: "UA", language: "en", errors: [], commands: [], registry: registry(), ...o });

test("page context: route, extensions, screen and browser are included; page data is not unless the person opts in", () => {
  const reg = registry([
    { extensionId: "x.one", key: "secret_view", snapshot: { query: "level:error | stats count()", rows: 12 }, sensitive: true },
    { extensionId: "x.two", key: "flags", snapshot: { count: 3 }, sensitive: false },
  ]);
  const off = C.buildPageContext(facts({ registry: reg, query: "q=abc" }));
  const ids = (r, f) => r.entries.filter(f).map((e) => e.id);
  assert.deepEqual(ids(off, (e) => e.included), ["route", "app", "screen", "browser", "snapshot.x.two:flags"].sort((a, b) => 0));
  assert.ok(off.entries.find((e) => e.id === "snapshot.x.one:secret_view" && !e.included && e.sensitive && e.json === ""), "sensitive snapshot withheld, nothing of it shown");
  assert.ok(off.entries.find((e) => e.id === "route.query" && !e.included && e.sensitive));
  assert.ok(!JSON.stringify(off.data).includes("stats count"), "withheld data is not in what is sent");
  assert.ok(!("route.query" in off.data));
  const on = C.buildPageContext(facts({ registry: reg, query: "q=abc" }), { includeSensitive: true });
  assert.ok("snapshot.x.one:secret_view" in on.data && "route.query" in on.data);
  assert.equal(on.entries.find((e) => e.id === "snapshot.x.one:secret_view").included, true);
  // every included entry's json is what `data` holds
  for (const e of on.entries.filter((e) => e.included)) assert.ok(e.id in on.data, e.id);
});

test("page context never carries secrets or tokens, at any depth, with or without the opt-in", () => {
  const reg = registry([{ extensionId: "x.one", key: "s", snapshot: { apiToken: "tok-123", nested: { password: "pw", list: [{ authorization: "Bearer abc" }] }, ok: "fine" }, sensitive: true }]);
  const on = C.buildPageContext(facts({ registry: reg, query: "api_key=SECRET123&x=1" }), { includeSensitive: true });
  const all = JSON.stringify(on);
  for (const bad of ["tok-123", '"pw"', "Bearer abc", "SECRET123"]) assert.ok(!all.includes(bad), bad);
  assert.ok(all.includes("fine"));
});

test("page context lists errors and command names only when there are some; commands carry no inputs", () => {
  const none = C.buildPageContext(facts());
  assert.ok(!none.entries.find((e) => e.id === "errors").included && !none.entries.find((e) => e.id === "commands").included);
  const some = C.buildPageContext(facts({ errors: [{ at: 1, message: "boom" }], commands: [{ id: "ext.x.run", ok: true, source: "ui" }] }));
  assert.deepEqual(some.data.commands, { commands: [{ id: "ext.x.run", ok: true, source: "ui" }] });
  assert.equal(some.data.errors.errors[0].message, "boom");
});

test("client error log keeps ten short messages with tokens and query strings removed", () => {
  L.clearErrors();
  for (let i = 0; i < 14; i++) L.note("error " + i, i);
  assert.equal(L.recentErrors().length, 10);
  assert.equal(L.recentErrors()[0].message, "error 4");
  assert.equal(L.cleanMessage("failed GET /v1/x?token=abc&y=1 with Bearer abcdefghijkl and eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.sig"), "failed GET /v1/x?… with *** and ***");
  assert.equal(L.cleanMessage("x".repeat(500)).length, 160);
  assert.equal(L.cleanMessage(new Error("no stack here")), "no stack here");
  L.clearErrors();
});

// ---- stores against a fake context ----
const fakeCtx = (over = {}) => {
  const calls = [];
  const ctx = {
    user: { id: "u", roles: ["admin"], scopes: ["admin"] }, signal: new AbortController().signal, log: { warn() {} },
    page: { context: (o) => ({ entries: [{ id: "route", label: "Page", sensitive: false, included: true, json: "{}", bytes: 2 }], data: { route: { path: "/explorer" }, ...(o?.includeSensitive ? { snap: 1 } : {}) } }), capture: async () => { throw new Error("no capture in node"); } },
    api: { fetch: async (path, init) => { calls.push({ path, init }); return over.reply ? over.reply(path, init) : { ok: true, status: 201, json: async () => ({ id: "fb_0123456789abcdef" }) }; } },
    ...over.ctx,
  };
  return { ctx, calls };
};

test("draft: validation, category, text cap, page details opt-in per feedback, nothing sent until submit", async () => {
  const { ctx, calls } = fakeCtx();
  const d = D.createDraft(ctx);
  assert.equal(d.get().includeContext, false, "page details are off by default");
  await assert.rejects(d.submit(), /Write a few words/);
  assert.equal(calls.length, 0);
  d.setCategory("idea"); d.setCategory("nonsense");
  assert.equal(d.get().category, "idea");
  d.setText("x".repeat(5000));
  assert.equal(d.get().text.length, D.MAX_TEXT);
  d.setText("  hello  ");
  await d.submit();
  const body = JSON.parse(calls[0].init.body);
  assert.deepEqual(Object.keys(body).sort(), ["category", "route", "text"], "no image, no context unless chosen");
  assert.equal(body.text, "hello"); assert.equal(body.route, "/explorer");
  assert.ok(calls[0].init.headers["Idempotency-Key"]);
  assert.equal(d.get().sent.id, "fb_0123456789abcdef");
  assert.equal(d.get().text, "", "the draft is cleared after sending");
  // with page details
  d.reset(); d.setText("again"); d.setIncludeContext(true); d.setIncludeSensitive(true);
  assert.equal(d.get().includeSensitive, true);
  await d.submit();
  assert.deepEqual(JSON.parse(calls[1].init.body).context, { route: { path: "/explorer" }, snap: 1 });
  // turning page details off also turns the sensitive part off
  d.reset(); d.setIncludeContext(true); d.setIncludeSensitive(true); d.setIncludeContext(false);
  assert.equal(d.get().includeSensitive, false);
});

test("draft: a failing send keeps the text and reports the server's words and hint; the summary never holds the text", async () => {
  const { ctx } = fakeCtx({ reply: async () => ({ ok: false, status: 429, json: async () => ({ message: "you can send 20 feedback items per hour", hint: "Try again later." }) }) });
  const d = D.createDraft(ctx);
  d.setText("keep me");
  await assert.rejects(d.submit(), /20 feedback items per hour/);
  assert.equal(d.get().text, "keep me");
  assert.equal(d.get().hint, "Try again later.");
  assert.ok(!JSON.stringify(d.summary()).includes("keep me"));
  d.appendText("more\u0000");
  assert.equal(d.get().text, "keep me\nmore");
});

test("draft: capture failure is shown in plain words and leaves no picture", async () => {
  const { ctx } = fakeCtx();
  const d = D.createDraft(ctx);
  await assert.rejects(d.capture(), /no capture/);
  assert.equal(d.get().shot, null);
  assert.equal(d.get().busy, "");
  assert.match(d.get().error, /no capture/);
});

test("inbox store: admin detection, filters become query parameters, status and notes update the open item, tools never return a picture", async () => {
  const items = [{ id: "fb_0123456789abcdef", submitter: "ann", category: "bug", text: "t".repeat(300), route: "/x", status: "new", hasImage: true, hasContext: true, createdAt: "2026-12-27T00:00:00Z", updatedAt: "2026-12-27T00:00:00Z", image: "data:image/png;base64,AAAA" }];
  const seen = [];
  const reply = (path, init) => {
    seen.push((init?.method ?? "GET") + " " + path);
    const j = (v, status = 200) => ({ ok: true, status, json: async () => v });
    if (init?.method === "PATCH") return j({ ...items[0], status: JSON.parse(init.body).status ?? "new", comments: [{ id: "c1", author: "root", text: "n", createdAt: "2026-12-27T00:01:00Z" }] });
    if (path.startsWith("/v1/feedback/fb_")) return j(items[0]);
    return j({ items, counts: { new: 1, triaged: 0, done: 0, "wont-fix": 0, total: 1 } });
  };
  const { ctx } = fakeCtx({ reply });
  const s = X.createInbox(ctx);
  assert.equal(s.get().admin, true);
  await s.filter({ status: "new", category: "bug", q: " dark " });
  assert.match(seen.at(-1), /status=new/); assert.match(seen.at(-1), /category=bug/); assert.match(seen.at(-1), /q=dark/);
  await s.open("fb_0123456789abcdef");
  assert.match(seen.at(-1), /image=true/);
  await s.setStatus("fb_0123456789abcdef", "done");
  assert.equal(s.get().detail.status, "done");
  assert.equal(s.get().detail.image, "data:image/png;base64,AAAA", "the picture stays after a status change");
  await s.comment("fb_0123456789abcdef", "n");
  assert.equal(s.get().detail.comments.length, 1);
  const list = await s.toolList({ limit: 500 });
  assert.match(seen.at(-1), /limit=50/);
  assert.equal(list.items[0].text.length, 200);
  assert.ok(!JSON.stringify(list).includes("data:image"));
  const full = await s.toolGet("fb_0123456789abcdef");
  assert.equal(full.text.length, 300);
  assert.ok(!JSON.stringify(full).includes("data:image"), "the agent never gets the picture");
  const user = X.createInbox(fakeCtx({ ctx: { user: { id: "u2", roles: [], scopes: ["read"] } } }).ctx);
  assert.equal(user.get().admin, false);
});

test("declared size is read from the header without decoding: PNG, WebP (VP8X, VP8L) and JPEG (R36-05)", () => {
  const png = new Uint8Array(33); png.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  new DataView(png.buffer).setUint32(16, 5000); new DataView(png.buffer).setUint32(20, 4000);
  assert.deepEqual(I.declaredSize(png), { w: 5000, h: 4000 });
  const vp8x = new Uint8Array(30); vp8x.set([0x52, 0x49, 0x46, 0x46, 0, 0, 0, 0, 0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x58]);
  vp8x.set([0x9f, 0x0f, 0], 24); vp8x.set([0x0f, 0x0f, 0], 27);
  assert.deepEqual(I.declaredSize(vp8x), { w: 4000, h: 3856 });
  const jpg = Uint8Array.from([0xff, 0xd8, 0xff, 0xe0, 0, 4, 0, 0, 0xff, 0xc0, 0, 11, 8, 0x13, 0x88, 0x0f, 0xa0, 3, 0, 0]);
  assert.deepEqual(I.declaredSize(jpg), { w: 4000, h: 5000 });
  assert.equal(I.declaredSize(Uint8Array.from([1, 2, 3])), null);
  assert.ok(5000 * 4000 > I.MAX_PIXELS && 4000 * 4000 <= I.MAX_PIXELS);
});
