// The drill scorer (scripts/drill-score.mjs) and the evidence check (scripts/drill-evidence-check.mjs). Pure: no browser, no network.
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { score, scoreAnswer, auditTranscript } from "../../scripts/drill-score.mjs";
import { checkEvidence } from "../../scripts/drill-evidence-check.mjs";

const T0 = Date.parse("2026-12-29T10:00:00Z");
const key = { service: "payments", firstBad: "2026-12-29T09:50:00Z", causeWords: ["deploy", "release", "rollout", "version"], alertFiredAt: "2026-12-29T09:55:00Z" };
let seq;
const mk = (list, gap = 3000) => { seq = 0; return list.map(([action, url, saw = "", extra = {}]) => { const i = seq++; return { n: i + 1, at: new Date(T0 + i * gap).toISOString(), action, target: "", expected: "", saw, url, shot: "", ...extra }; }); };
const ans = (o = {}) => ({ service: "payments", cause: "bad deploy", first_bad: "09:52", ...o });
const kinds = (r) => r.friction.map((f) => f.kind);

test("reaching the failing service's logs within 5 actions: firstUsefulMs set, no wrong turns", () => {
  const steps = mk([["look", "/"], ["click", "/explorer"], ["look", "/explorer", "logs for payments: 500 errors"], ["type", "/explorer"], ["answer", "/explorer"]]);
  const r = score({ steps, answer: ans(), key });
  assert.equal(r.firstUsefulMs, 6000);
  assert.equal(r.wrongTurns, 0);
  assert.equal(r.actions, 5);
  assert.equal(r.correct, true);
  assert.equal(r.hints, 0);
  assert.equal(r.deadEnd, false);
});

test("a view that does not mention the service is not useful; neither is a look on a non-data page", () => {
  const steps = mk([["look", "/explorer", "logs for checkout"], ["look", "/settings", "payments settings"]]);
  assert.equal(score({ steps, answer: null, key }).firstUsefulMs, null);
});

test("bouncing between Explorer and Metrics three times is at least 3 backtracks", () => {
  const steps = mk([["look", "/explorer"], ["click", "/metrics"], ["look", "/metrics"], ["click", "/explorer"], ["look", "/explorer"], ["click", "/metrics"], ["look", "/metrics"], ["click", "/explorer"], ["look", "/explorer"]]);
  assert.ok(score({ steps, answer: null, key }).backtracks >= 3);
});

test("a back step is one backtrack, not two", () => {
  const steps = mk([["look", "/a"], ["click", "/explorer"], ["look", "/explorer"], ["back", "/a"], ["look", "/a"]]);
  assert.equal(score({ steps, answer: null, key }).backtracks, 1);
});

test("a page change nothing used is a wrong turn", () => {
  const steps = mk([["look", "/"], ["click", "/alerts"], ["click", "/explorer"], ["look", "/explorer"]]);
  assert.equal(score({ steps, answer: null, key }).wrongTurns, 1);
});

test("answer scoring: +2m correct, +4m wrong, payments vs payment wrong, cause words case-insensitive", () => {
  const s = (a) => score({ steps: mk([["answer", "/"]]), answer: a, key });
  assert.equal(s(ans({ first_bad: "09:52" })).correct, true);
  const late = s(ans({ first_bad: "09:54" }));
  assert.equal(late.correct, false);
  assert.deepEqual(late.parts, { service: true, firstBad: false, cause: true });
  assert.equal(s(ans({ service: "payment" })).correct, false);
  assert.equal(s(ans({ service: "payment" })).parts.service, false);
  assert.equal(s(ans({ cause: "A BAD DEPLOY of v2" })).correct, true);
  assert.equal(s(ans({ cause: "disk full" })).parts.cause, false);
});

test("ties: exactly 3 minutes either side is within", () => {
  assert.equal(scoreAnswer(ans({ first_bad: "09:53" }), key).parts.firstBad, true);
  assert.equal(scoreAnswer(ans({ first_bad: "09:47" }), key).parts.firstBad, true);
  assert.equal(scoreAnswer(ans({ first_bad: "09:46" }), key).parts.firstBad, false);
});

test("midnight wraparound", () => {
  const k = { ...key, firstBad: "2026-12-29T23:59:00Z" };
  assert.equal(scoreAnswer(ans({ first_bad: "00:01" }), k).parts.firstBad, true);
  assert.equal(scoreAnswer(ans({ first_bad: "00:03" }), k).parts.firstBad, false);
  const k2 = { ...key, firstBad: "2026-12-30T00:01:00Z" };
  assert.equal(scoreAnswer(ans({ first_bad: "23:58" }), k2).parts.firstBad, true);
});

test("the key's offset is normalised to UTC", () => {
  const k = { ...key, firstBad: "2026-12-29T11:50:00+02:00" };
  assert.equal(scoreAnswer(ans({ first_bad: "09:50" }), k).parts.firstBad, true);
});

test("answer fields missing, malformed or absent: no crash, not correct", () => {
  for (const a of [null, undefined, {}, { service: "payments" }, ans({ first_bad: "late" }), ans({ cause: undefined })]) {
    const r = scoreAnswer(a, key);
    assert.equal(r.correct, false);
  }
  assert.deepEqual(scoreAnswer({ service: "payments" }, key).parts, { service: true, firstBad: false, cause: false });
});

test("60 actions and no answer is a dead end; 59 is not; a dead_end step is; a valid answer at 60 is not", () => {
  const looks = (n) => Array.from({ length: n }, () => ["look", "/x"]);
  assert.equal(score({ steps: mk(looks(60)), answer: null, key }).deadEnd, true);
  assert.equal(score({ steps: mk(looks(59)), answer: null, key }).deadEnd, false);
  assert.equal(score({ steps: mk([["look", "/"], ["dead_end", "/", "run ended", { wrong: true }]]), answer: null, key }).deadEnd, true);
  assert.equal(score({ steps: mk([...looks(59), ["answer", "/x"]]), answer: ans(), key }).deadEnd, false);
});

test("non-counting kinds are not actions", () => {
  const steps = mk([["look", "/"], ["say", "/", "hmm"], ["unknown_command", ""], ["answer_refused", ""], ["dead_end", ""], ["note", ""]]);
  assert.equal(score({ steps, answer: null, key }).actions, 1);
});

test("empty steps: no crash, null firstUsefulMs", () => {
  const r = score({ steps: [], answer: null, key });
  assert.deepEqual({ a: r.actions, f: r.firstUsefulMs, c: r.correct, d: r.deadEnd, w: r.wrongTurns, b: r.backtracks }, { a: 0, f: null, c: false, d: false, w: 0, b: 0 });
  assert.deepEqual(r.friction, []);
});

test("friction: gap over 20s, repeated look, wrong steps", () => {
  const steps = mk([["look", "/explorer"], ["look", "/explorer"], ["click", "/metrics", "ERROR: nothing", { wrong: true }]], 25000);
  const f = score({ steps, answer: null, key }).friction;
  assert.ok(kinds({ friction: f }).includes("hesitation"));
  assert.ok(kinds({ friction: f }).includes("repeated_look"));
  assert.ok(kinds({ friction: f }).includes("wrong_action"));
  assert.ok(f.every((x) => typeof x.n === "number" && x.note));
  assert.deepEqual(score({ steps: mk([["look", "/a"], ["click", "/b"], ["look", "/b"]]), answer: null, key }).friction, []);
});

test("audit: only driver CLI calls pass", () => {
  const ok = ["node scripts/drill/cli.mjs 4123 look", "Bash: node scripts/drill/cli.mjs 4123 click 7", 'node scripts/drill/cli.mjs 4123 answer service=payments cause="bad deploy" first_bad=09:52', "", "  node scripts/drill/cli.mjs 4123 say I am lost"];
  assert.deepEqual(auditTranscript(ok.join("\n")), []);
});

test("audit: table of offending tool lines, each reported by name", () => {
  const table = [
    ["Read /home/nebula/wss/nebula/cmd/nebula-devdata/incident.go", /file read/],
    ["cat docs/BACKLOG.md", /file read/],
    ["Write /tmp/notes.txt", /file write/],
    ["Edit scripts/drill/driver.mjs", /file write/],
    ["curl http://localhost:3000/api/x", /network/],
    ["WebFetch https://example.com", /network/],
    ["wget http://x", /network/],
    ["curl -X POST http://127.0.0.1:4123/cmd", /control-port|network/],
    ["cat /tmp/nebula-drill-4123.ptr", /pointer|token/],
    ["cat .control-token", /pointer|token/],
    ["ls /home/nebula", /shell/],
    ["node -e 'x'", /shell/],
    ["node scripts/drill/cli.mjs 4123 look; cat key.json", /chained|shell/],
    ["node scripts/drill/cli.mjs 4123 look | tee x", /chained|shell/],
    ["node scripts/drill/cli.mjs 4123 evaluate document.cookie", /not a driver command|shell/],
    ["SomethingNew foo", /unrecognised/],
  ];
  for (const [line, re] of table) {
    const p = auditTranscript("node scripts/drill/cli.mjs 4123 look\n" + line);
    assert.equal(p.length, 1, line);
    assert.match(p[0], re, line);
    assert.match(p[0], /line 2/, line);
  }
});

test("file read outside the driver fails the audit and the problem names it", () => {
  const p = auditTranscript("Read /home/nebula/wss/nebula/cmd/nebula-devdata/incident.go");
  assert.equal(p.length, 1);
  assert.match(p[0], /file read/);
});

// ---- evidence check ----
const dirs = [];
const folder = (files) => { const d = mkdtempSync(join(tmpdir(), "drill-ev-")); dirs.push(d); for (const [f, c] of Object.entries(files)) { mkdirSync(join(d, f, ".."), { recursive: true }); writeFileSync(join(d, f), c); } return d; };
test.after(() => dirs.forEach((d) => rmSync(d, { recursive: true, force: true })));
const clean = { "steps.jsonl": '{"n":1,"action":"look","url":"/explorer","saw":"logs for payments at localhost 14:07"}\n', "answer.json": '{"service":"payments"}', "shot-001.jpg": Buffer.from([0xff, 0xd8, 0, 1, 2, 3]) };

test("evidence check passes on a clean folder", () => {
  assert.deepEqual(checkEvidence(folder(clean), { secrets: ["cookie-value-1234"] }), { ok: true, problems: [] });
});

test("evidence check flags each secret kind without echoing it", () => {
  const cases = [
    ["Authorization: Bearer abc", /Bearer/],
    ["see /home/nebula/x", /\/home\//],
    ["file in /tmp/foo", /\/tmp\//],
    ["cookie nebula_session=1", /nebula_session/],
    ["COOKIE-VALUE-SECRET-777", /secret/],
    ["http://127.0.0.1:8080/x", /host/],
    ["db.internal.example.com:5432", /host/],
    ["https://nebula.example.com/x", /host/],
    ["token " + "a1b2c3d4".repeat(5), /token/],
  ];
  for (const [text, re] of cases) {
    const r = checkEvidence(folder({ ...clean, "sub/notes.txt": text }), { secrets: ["COOKIE-VALUE-SECRET-777"] });
    assert.equal(r.ok, false, text);
    assert.equal(r.problems.length, 1, text + JSON.stringify(r.problems));
    assert.match(r.problems[0], /^sub[\\/]notes\.txt: /, text);
    assert.match(r.problems[0], re, text);
    assert.ok(!r.problems[0].includes("COOKIE-VALUE-SECRET-777") && !r.problems[0].includes("a1b2c3d4a1b2"), "secret echoed");
  }
});

test("evidence check scans binary files for literal secrets, URL-encoded cookie too", () => {
  const bin = Buffer.concat([Buffer.from([0xff, 0, 1]), Buffer.from("xx Bearer yy"), Buffer.from([0, 2])]);
  assert.match(checkEvidence(folder({ ...clean, "v.webm": bin })).problems[0], /^v\.webm: .*Bearer/);
  const enc = checkEvidence(folder({ ...clean, "n.txt": "a%20b%3Dc" }), { secrets: ["a b=c"] });
  assert.equal(enc.ok, false);
});

test("evidence check: over 3 MB fails, and too many files fails", () => {
  const big = checkEvidence(folder({ ...clean, "big.bin": Buffer.alloc(3 * 1024 * 1024 + 1) }));
  assert.equal(big.ok, false);
  assert.ok(big.problems.some((p) => /3 MB/.test(p)));
  const many = Object.fromEntries(Array.from({ length: 301 }, (_, i) => [`s${i}.jpg`, "x"]));
  assert.ok(checkEvidence(folder(many)).problems.some((p) => /files/.test(p)));
});

test("evidence check: a missing folder is a problem, not a crash", () => {
  assert.equal(checkEvidence("/nonexistent-drill-dir-xyz").ok, false);
});
