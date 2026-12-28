// X32.2: the shell side of the sandbox bridge (shell/viz/sandbox/protocol.ts and channel.ts). Everything a frame sends is untrusted: a closed schema per
// message type, size, depth, array and rate caps, sequence numbers, strikes, heartbeat kill. A fuzz run feeds garbage and checks nothing throws and
// nothing malformed is ever delivered to the host. Also the export byte checks (R43-05) and the link rules (R43-04).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const root = resolve(import.meta.dirname, "../..");
const out = mkdtempSync(join(tmpdir(), "sbx-bridge-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
for (const f of ["protocol", "channel"]) await build({ entryPoints: [join(root, `shell/viz/sandbox/${f}.ts`)], outfile: join(out, f + ".mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const P = await import(pathToFileURL(join(out, "protocol.mjs")).href);
const C = await import(pathToFileURL(join(out, "channel.mjs")).href);

const m = (seq, t, body = {}) => ({ v: 1, t, seq, ...body });
function rig() {
  let now = 0; const timers = new Map(); let nid = 1;
  const got = [], kills = [], sent = [];
  const port = { postMessage: (x) => sent.push(x), close() { port.closed = true; }, onmessage: null };
  const ch = new C.FrameChannel({
    port, now: () => now, onMessage: (x) => got.push(x), onKill: (r) => kills.push(r),
    setInterval: (fn, ms) => { const id = nid++; timers.set(id, { fn, ms, next: now + ms, every: true }); return id; }, clearInterval: (id) => timers.delete(id),
    setTimeout: (fn, ms) => { const id = nid++; timers.set(id, { fn, ms, next: now + ms }); return id; }, clearTimeout: (id) => timers.delete(id),
  });
  const advance = (ms) => { const end = now + ms; for (;;) { let best; for (const [id, t] of timers) if (t.next <= end && (!best || t.next < best[1].next)) best = [id, t]; if (!best) break; now = best[1].next; if (best[1].every) best[1].next += best[1].ms; else timers.delete(best[0]); best[1].fn(); } now = end; };
  return { ch, port, got, kills, sent, advance, tick: (ms) => { now += ms; } };
}
const post = (r, x) => r.port.onmessage?.({ data: x });

test("a valid hello, ready, event sequence is delivered in order", () => {
  const r = rig();
  post(r, m(1, "hello", { runtime: "nebula-frame/1" }));
  post(r, m(2, "ready", { types: ["acme.viz.a"] }));
  post(r, m(3, "event", { event: { type: "click", selection: { frame: 0, fields: { a: 1 } } } }));
  assert.deepEqual(r.got.map((x) => x.t), ["hello", "ready", "event"]);
  assert.equal(r.ch.ready, true);
  assert.deepEqual(r.kills, []);
});

test("every malformed message kills the frame and is never delivered", () => {
  const bad = {
    "not an object": 5, "array": [], "null": null, "no version": { t: "hello", seq: 1 }, "wrong version": { v: 2, t: "hello", seq: 1, runtime: "x" },
    "unknown type": m(1, "eval", { code: "1" }), "skipped sequence": m(5, "heartbeat"), "negative seq": m(-1, "heartbeat"), "float seq": m(1.5, "heartbeat"),
    "extra field": m(1, "heartbeat", { extra: 1 }), "proto pollution": JSON.parse('{"v":1,"t":"heartbeat","seq":1,"__proto__":{"x":1}}'),
    "class instance": Object.assign(new (class X {})(), { v: 1, t: "heartbeat", seq: 1 }), "function value": m(1, "state", { state: () => 1 }),
    "huge string": m(1, "error", { message: "x".repeat(501) }), "deep": m(1, "state", { state: JSON.parse("[".repeat(20) + "]".repeat(20)) }),
    "event with a bad type": m(1, "event", { event: { type: "navigate" } }), "event too big": m(1, "event", { event: { type: "click", selection: { fields: { a: "y".repeat(5000) } } } }),
    "report state": m(1, "report", { state: "pwned" }), "storage bad key": m(1, "storage", { id: 1, op: "get", key: "../x" }), "storage bad op": m(1, "storage", { id: 1, op: "drop", key: "a" }),
    "storage value on get": m(1, "storage", { id: 1, op: "get", key: "a", value: 1 }), "export without bytes": m(1, "exported", { id: 1, kind: "png" }), "export bad kind": m(1, "exported", { id: 1, kind: "exe", bytes: new ArrayBuffer(1) }),
    "bytes on another type": m(1, "state", { state: 1, bytes: new ArrayBuffer(1) }), "link too long": m(1, "link", { url: "https://a/" + "x".repeat(2100) }), "NaN": m(1, "state", { state: NaN }),
  };
  for (const [name, x] of Object.entries(bad)) {
    const r = rig();
    assert.doesNotThrow(() => post(r, x), name);
    assert.equal(r.got.length, 0, name + " was delivered");
    assert.equal(r.kills.length, 1, name + " did not kill");
    assert.equal(r.ch.alive, false);
    post(r, m(1, "heartbeat")); assert.equal(r.got.length, 0, "a dead channel delivers nothing");
  }
});

test("rate limits: a flood is dropped, three strikes kill; events are limited on their own; heartbeats keep a quiet frame alive", () => {
  const r = rig(); let seq = 0;
  for (let i = 0; i < 400 && r.ch.alive; i++) post(r, m(++seq, "rendered"));
  assert.ok(r.got.length >= 100 && r.got.length <= 125, "burst of about 120 accepted, got " + r.got.length);
  assert.equal(r.kills.length, 1);
  assert.match(r.kills[0], /too many violations/);
  const e = rig(); seq = 0; let delivered = 0;
  for (let i = 0; i < 40 && e.ch.alive; i++) { post(e, m(++seq, "event", { event: { type: "hover", selection: null } })); }
  delivered = e.got.length; assert.ok(delivered <= 31, "events capped at 30 per second, delivered " + delivered);
  const q = rig(); seq = 0; post(q, m(++seq, "ready", { types: [] }));
  for (let s = 0; s < 20; s++) { q.advance(1000); post(q, m(++seq, "heartbeat")); }
  assert.equal(q.kills.length, 0, "heartbeats are never counted against the budget");
});

test("a frame that stops sending heartbeats is killed; one that never gets ready is killed", () => {
  const r = rig();
  post(r, m(1, "hello", { runtime: "x" }));
  r.advance(2000); assert.equal(r.kills.length, 0);
  r.advance(3000); assert.deepEqual(r.kills, ["no heartbeat"]);
  const s = rig(); let seq = 0;
  for (let i = 0; i < 14; i++) { s.advance(1000); post(s, m(++seq, "heartbeat")); }
  assert.equal(s.kills[0], "not ready in time");
  const d = rig(); post(d, m(1, "ready", { types: [] })); d.ch.expectRendered(1000); post(d, m(2, "heartbeat"));
  d.advance(1500); assert.equal(d.kills.length, 1); assert.match(d.kills[0], /did not draw/);
});

test("the channel sends with its own increasing sequence and refuses to send once dead", () => {
  const r = rig();
  r.ch.send("mount", { typeId: "a" }); r.ch.send("resize", { size: { width: 1, height: 2 } });
  assert.deepEqual(r.sent.map((x) => [x.t, x.seq, x.v]), [["mount", 1, 1], ["resize", 2, 1]]);
  r.ch.kill("test"); r.ch.send("update", {});
  assert.equal(r.sent.length, 2); assert.equal(r.port.closed, true);
});

test("fuzz: random garbage never throws, is never delivered unless it is a valid message, and the channel ends dead or healthy", () => {
  let seed = 1234567;
  const rnd = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 2 ** 32;
  const pick = (a) => a[Math.floor(rnd() * a.length)];
  const types = ["hello", "ready", "heartbeat", "rendered", "event", "state", "report", "error", "exported", "storage", "link", "x", "", "__proto__", 5, null];
  const val = (d = 0) => { const k = Math.floor(rnd() * (d > 3 ? 6 : 9)); switch (k) { case 0: return null; case 1: return rnd() * 1e9; case 2: return "s".repeat(Math.floor(rnd() * 70000 * rnd())); case 3: return rnd() < 0.5; case 4: return undefined; case 5: return pick([NaN, Infinity, -0, 2 ** 53, "<script>", "javascript:alert(1)"]); case 6: return Array.from({ length: Math.floor(rnd() * 5) }, () => val(d + 1)); case 7: { const o = {}; for (let i = 0; i < Math.floor(rnd() * 5); i++) o[pick(["a", "type", "selection", "fields", "__proto__", "constructor", "key", "bytes"])] = val(d + 1); return o; } default: return rnd() < 0.5 ? new ArrayBuffer(Math.floor(rnd() * 100)) : () => 1; } };
  let delivered = 0, killed = 0;
  for (let run = 0; run < 400; run++) {
    const r = rig(); let seq = 0;
    for (let i = 0; i < 60 && r.ch.alive; i++) {
      const base = rnd() < 0.5 ? { v: 1, t: pick(types), seq: rnd() < 0.8 ? ++seq : Math.floor(rnd() * 10) } : val();
      if (base && typeof base === "object" && !Array.isArray(base)) for (let j = 0; j < Math.floor(rnd() * 4); j++) base[pick(["event", "state", "message", "id", "kind", "bytes", "key", "op", "url", "types", "runtime", "value"])] = val();
      assert.doesNotThrow(() => post(r, base));
    }
    for (const g of r.got) { const v = P.validateFromFrame(g, g.seq - 1); assert.equal(v.ok, true, "delivered an invalid message " + JSON.stringify(g).slice(0, 100)); }
    delivered += r.got.length; killed += r.kills.length;
  }
  assert.ok(killed > 300, "garbage must kill almost every run, killed " + killed);
  assert.ok(delivered >= 0);
});

test("measure: plain JSON within the caps only", () => {
  assert.ok(P.measure({ a: [1, "x", null, true] }) > 0);
  assert.equal(P.measure(new Date()), -1); assert.equal(P.measure(new Map()), -1); assert.equal(P.measure(Symbol("x")), -1); assert.equal(P.measure(10n), -1);
  assert.equal(P.measure(Infinity), -1); assert.equal(P.measure("x".repeat(65537)), -1); assert.equal(P.measure(new Array(100001).fill(0)), -1);
  assert.equal(P.measure(Object.create({ inherited: 1 })), -1);
  let deep = 1; for (let i = 0; i < 12; i++) deep = [deep]; assert.equal(P.measure(deep), -1);
  assert.equal(P.measure(JSON.parse('{"__proto__":1}')), -1);
});

test("export bytes: PNG signature, SVG without active content, never accepted on a wrong kind; links are http(s) only", () => {
  const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0]);
  assert.deepEqual(P.exportCheck("png", png), { type: "image/png" });
  assert.ok("error" in P.exportCheck("png", new TextEncoder().encode("<svg onload=alert(1)>")));
  const svg = (s) => P.exportCheck("svg", new TextEncoder().encode(s));
  assert.deepEqual(svg('<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>'), { type: "image/svg+xml" });
  for (const bad of ["<html></html>", "<svg><script>alert(1)</script></svg>", '<svg onload="x()"></svg>', "<svg><foreignObject><div/></foreignObject></svg>", '<svg><a href="javascript:alert(1)"/></svg>',
    '<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg/>', '<svg><image href="https://evil.example/x"/></svg>', '<svg><use href="//evil.example/x#a"/></svg>', "not svg at all"]) assert.ok("error" in svg(bad), bad);
  assert.equal(P.safeLink("https://example.com/a?b=1"), "https://example.com/a?b=1");
  for (const bad of ["javascript:alert(1)", "data:text/html,x", "file:///etc/passwd", "https://u:p@example.com/", "//example.com", "", "not a url"]) assert.equal(P.safeLink(bad), "", bad);
});

test("the iframe is created with sandbox=allow-scripts and nothing else, and no source file names allow-same-origin", () => {
  const host = readFileSync(join(root, "shell/viz/sandbox/host.ts"), "utf8");
  assert.match(host, /export const SANDBOX_ATTR = "allow-scripts";/);
  for (const f of ["host.ts", "channel.ts", "protocol.ts"]) {
    const src = readFileSync(join(root, "shell/viz/sandbox", f), "utf8").replace(/\/\/.*$/gm, "");
    assert.doesNotMatch(src, /allow-same-origin|allow-top-navigation|allow-popups|allow-forms|allow-modals|allow-downloads/, f);
  }
  assert.doesNotMatch(host.replace(/\/\/.*$/gm, ""), /innerHTML|insertAdjacentHTML|DOMParser|outerHTML/, "export bytes and pack data are never put into the DOM as markup");
});
