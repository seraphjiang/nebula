// Tests of conformNotify, mockChannel and conformDetector: the good samples pass every check, each broken variant fails the check named for it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { conformNotify, mockChannel, conformDetector, referenceDetector, hostProblem } from "../src/index.mjs";

const hosts = JSON.parse(readFileSync(new URL("./fixtures/notify-hosts.json", import.meta.url), "utf8"));
const webhook = () => ({
  id: "acme.notify.webhook", title: "Webhook", engines: { notify: "^1.0.0" },
  adapter: { kind: "declarative", protocol: "http-post", request: { method: "POST", contentType: "application/json", bodyMap: { text: "{{title}}: {{summary}}", link: "{{link}}" } }, credential: { slot: "url", inject: "url" } },
  egress: { hosts: ["hooks.example.com"] }, credentialSlots: [{ slot: "url", label: "Webhook URL", kind: "url" }], format: "json", limits: { maxBodyBytes: 4096 }, recipients: { kind: "none" },
});
const failed = (rs) => rs.filter((r) => !r.ok).map((r) => r.check);

test("hostProblem agrees with the host fixtures of the core", () => {
  for (const h of hosts.valid) assert.equal(hostProblem(h), "", h);
  for (const h of hosts.invalid) assert.notEqual(hostProblem(h), "", JSON.stringify(h));
});

test("a good channel type passes every check, with and without the mock channel", async () => {
  assert.deepEqual(failed(await conformNotify(webhook())), []);
  const rs = await conformNotify(webhook(), { driver: mockChannel() });
  assert.deepEqual(failed(rs), []);
  assert.ok(rs.length >= 7);
});

test("bad declarations fail notify-declaration", async () => {
  const cases = {
    wildcard: (c) => { c.egress.hosts = ["*.example.com"]; },
    private: (c) => { c.egress.hosts = ["db.internal"]; },
    ip: (c) => { c.egress.hosts = ["127.0.0.1"]; },
    "unknown variable": (c) => { c.adapter.request.bodyMap.text = "{{token}}"; },
    protocol: (c) => { c.adapter.protocol = "ftp"; },
    "code adapter": (c) => { c.adapter.kind = "wasm"; },
    "slot kind": (c) => { c.credentialSlots[0].kind = "bearer"; },
    "html on http": (c) => { c.format = "html-email"; },
    "id": (c) => { c.id = "Acme"; },
  };
  for (const [name, f] of Object.entries(cases)) {
    const c = webhook(); f(c);
    assert.ok(failed(await conformNotify(c)).includes("notify-declaration"), name);
  }
});

test("a driver that leaks the secret, follows redirects, sends twice or does not escape fails the check named for it", async () => {
  const secretsSeen = {};
  const leaky = (() => { const d = mockChannel(); return { send: (r) => { Object.assign(secretsSeen, r.secrets); return d.send(r); }, observe: async () => { const o = await d.observe(); return { ...o, logs: [...o.logs, JSON.stringify(secretsSeen)] }; } }; })();
  assert.ok(failed(await conformNotify(webhook(), { driver: leaky })).includes("notify-secret-canary"));
  // delivers every call, ignoring the idempotency key
  const twice = (() => { const reqs = []; return { send: async () => { reqs.push({ host: "hooks.example.com", body: "{}" }); return { status: "queued" }; }, observe: async () => ({ requests: [...reqs] }) }; })();
  assert.ok(failed(await conformNotify(webhook(), { driver: twice })).includes("notify-idempotency"));
  // writes the raw text
  const raw = (() => { const reqs = []; return { send: async ({ message }) => { reqs.push({ host: "hooks.example.com", body: JSON.stringify({ text: message.title }) + "\u202e <script>@channel" }); return { status: "queued" }; }, observe: async () => ({ requests: [...reqs] }) }; })();
  assert.ok(failed(await conformNotify(webhook(), { driver: raw })).includes("notify-escaping-fixtures"));
  // sends a body over its limit
  const big = (() => { const reqs = []; return { send: async ({ message }) => { reqs.push({ host: "hooks.example.com", body: "x".repeat(message.summary.length) }); return { status: "queued" }; }, observe: async () => ({ requests: [...reqs] }) }; })();
  assert.ok(failed(await conformNotify(webhook(), { driver: big, skip: ["notify-escaping-fixtures"] })).includes("notify-limits"));
  // follows a redirect
  const server = (() => { let to = null; const hits = []; return { host: "hooks.example.com", redirectTo: (u) => { to = u; }, hits: () => hits, get to() { return to; } }; })();
  const follower = { server, send: async () => { if (server.to) server.hits().push({ host: "127.0.0.1" }); return { status: "queued" }; }, observe: async () => ({ requests: [] }) };
  assert.ok(failed(await conformNotify(webhook(), { driver: follower })).includes("notify-egress-and-redirects"));
});

test("the reference detector passes every check", async () => {
  const contribution = { id: "nebula.anomaly.mad", params: [{ key: "sensitivity", type: "enum", values: ["low", "medium", "high"], default: "medium" }], limits: { maxPoints: 20000, maxMillis: 2000 } };
  const rs = await conformDetector(referenceDetector, { contribution });
  assert.deepEqual(rs.filter((r) => !r.ok).map((r) => r.check + ": " + r.errors.join("; ")), []);
  assert.equal(rs.length, 7);
});

test("broken detectors fail the check named for them", async () => {
  const contribution = { limits: { maxPoints: 2000, maxMillis: 500 } };
  const ref = referenceDetector;
  const variants = {
    "detector-is-deterministic": { ...ref, fit: (h, t, p) => { const r = ref.fit(h, t, p); r.model = new TextEncoder().encode(JSON.stringify({ med: Math.random(), mad: 1, k: 4 })); return r; } },
    "detector-has-no-side-effects": { ...ref, fit: (h, t, p) => { h[0] = 1e9; return ref.fit(h, t, p); } },
    "detector-output-bounds": { ...ref, score: (m, r, t, p) => ({ ...ref.score(m, r, t, p), lower: new Array(r.length).fill(10), upper: new Array(r.length).fill(1) }) },
    "detector-numeric-edge-cases": { ...ref, score: (m, r, t, p) => { if (r.some((x) => Number.isNaN(x))) throw new Error("NaN"); return ref.score(m, r, t, p); } },
    "detector-shape": { ...ref, fit: (h, t, p) => ({ ...ref.fit(h, t, p), model: new Uint8Array(300 * 1024) }) },
    "detector-sees-no-labels": { ...ref, score: (m, r, t, p, extra) => { const s = ref.score(m, r, t, p); if (extra) s.score = s.score.map((x) => x + 1); return s; } },
    "detector-limits": { ...ref, fit: (h, t, p) => { const e = performance.now() + 700; while (performance.now() < e); return ref.fit(h, t, p); } },
  };
  for (const [name, d] of Object.entries(variants)) {
    const rs = await conformDetector(d, { contribution });
    assert.ok(rs.filter((r) => !r.ok).map((r) => r.check).includes(name), name + " -> " + JSON.stringify(rs.filter((r) => !r.ok).map((r) => r.check)));
  }
  // a detector that reads the clock
  const clock = { ...ref, fit: (h, t, p) => { Date.now(); return ref.fit(h, t, p); } };
  assert.ok((await conformDetector(clock, { contribution })).some((r) => !r.ok && r.check === "detector-has-no-side-effects"));
});

// X34.4a: the channel types the product ships pass the kit, with the mock channel as the driver.
test("the shipped webhook channel type passes conformNotify", async () => {
  const m = JSON.parse(readFileSync(fileURLToPath(new URL("../../../extensions/notify-webhook/nebula.json", import.meta.url)), "utf8"));
  assert.deepEqual(m.permissions, ["notify:provide"]);
  assert.equal(m.web, undefined);
  const ch = m.contributes.notifications[0];
  const rs = await conformNotify(ch, { driver: mockChannel() });
  assert.deepEqual(rs.filter((r) => !r.ok).map((r) => r.check + ": " + r.errors.join("; ")), []);
  assert.ok(rs.length >= 7);
});

// X34.4b: the email channel type (smtp, relay named by the instance) passes the kit too.
test("the shipped email channel type passes conformNotify", async () => {
  const m = JSON.parse(readFileSync(fileURLToPath(new URL("../../../extensions/notify-email/nebula.json", import.meta.url)), "utf8"));
  assert.deepEqual(m.permissions, ["notify:provide"]);
  assert.equal(m.web, undefined);
  const ch = m.contributes.notifications[0];
  assert.equal(ch.adapter.protocol, "smtp");
  assert.deepEqual(ch.egress.hosts, []);
  const rs = await conformNotify(ch, { driver: mockChannel() });
  assert.deepEqual(rs.filter((r) => !r.ok).map((r) => r.check + ": " + r.errors.join("; ")), []);
});

// X34.4c: the Slack incoming webhook type (fixed host, third party statement in its description) passes the kit.
test("the shipped slack channel type passes conformNotify", async () => {
  const m = JSON.parse(readFileSync(fileURLToPath(new URL("../../../extensions/notify-slack/nebula.json", import.meta.url)), "utf8"));
  assert.deepEqual(m.permissions, ["notify:provide"]);
  assert.equal(m.web, undefined);
  assert.match(m.description, /^Third party statement:/);
  const ch = m.contributes.notifications[0];
  assert.deepEqual(ch.egress.hosts, ["hooks.slack.com"]);
  const rs = await conformNotify(ch, { driver: mockChannel() });
  assert.deepEqual(rs.filter((r) => !r.ok).map((r) => r.check + ": " + r.errors.join("; ")), []);
});
