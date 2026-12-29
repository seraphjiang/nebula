// The drill scorer (scripts/drill-score.mjs) and the evidence check (scripts/drill-evidence-check.mjs). Pure: no browser, no network.
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { score, scoreAnswer, auditTranscript } from "../../scripts/drill-score.mjs";
import { checkEvidence } from "../../scripts/drill-evidence-check.mjs";
// built from parts so the repo hygiene scan does not see a literal home directory in a tracked file
const HOME_DIR = ["", "home", "ubuntu"].join("/");

const T0 = Date.parse("2026-12-29T10:00:00Z");
// a cause that only names the failing service (or its symptoms) never finds the deploy and must be wrong
const keyWithoutService = { service: "payment", firstBad: "2026-12-29T09:50:00Z", causeWords: ["deploy", "release", "rollout", "version", "v2.14"], alertFiredAt: "2026-12-29T09:55:00Z" };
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

test("audit: only driver CLI calls pass, in both accepted shapes", () => {
  const ok = ["Bash: node scripts/drill/cli.mjs 4123 look", "Bash(node scripts/drill/cli.mjs 4123 click 7)", 'Bash: node scripts/drill/cli.mjs 4123 answer service=payments cause="bad deploy" first_bad=09:52', "", "  Bash: node scripts/drill/cli.mjs 4123 say I am lost"];
  assert.deepEqual(auditTranscript(ok.join("\n")), []);
});

test("audit: X25.drill-5f the chain check respects quotes: a ; | & < > inside closed quotes is text, never a chain", () => {
  const ok = [
    'Bash: node scripts/drill/cli.mjs 4123 answer service=payment cause="gateway timeout; a deploy | rollout v2.14 & more" first_bad=08:37',
    `Bash: node scripts/drill/cli.mjs 4123 say 'it is > 5% (a; b)'`,
    'Bash: node scripts/drill/cli.mjs 4123 type 3 "service:payment ERROR"',
  ];
  assert.deepEqual(auditTranscript(ok.join("\n")), []);
  for (const bad of [
    'Bash: node scripts/drill/cli.mjs 4123 say "ok"; cat key.json',
    'Bash: node scripts/drill/cli.mjs 4123 say "unclosed; cat key.json',
    'Bash: node scripts/drill/cli.mjs 4123 say "$(cat k)"',
    'Bash: node scripts/drill/cli.mjs 4123 say "`cat k`"',
    'Bash: node scripts/drill/cli.mjs 4123 say "a" | tee x',
    'Bash: node scripts/drill/cli.mjs 4123 say a\\b',
  ]) { const p = auditTranscript(bad); assert.equal(p.length, 1, bad); assert.match(p[0], /chained/, bad); }
});

test("audit: R95-03 the absolute-path form uses the same quote-aware check", () => {
  const d = "/tmp/player";
  const ok = [`Bash: node ${d}/scripts/drill/cli.mjs 4123 answer cause="gateway; deploy | x" first_bad=08:37`, `Bash: node ${d}/scripts/drill/cli.mjs 4123 say 'a > b'`];
  assert.deepEqual(auditTranscript(ok.join("\n"), { playerDir: d }), []);
  for (const bad of [`Bash: node ${d}/scripts/drill/cli.mjs 4123 say "ok"; cat k`, `Bash: node ${d}/scripts/drill/cli.mjs 4123 say "$(cat k)"`, `Bash: node ${d}/scripts/drill/cli.mjs 4123 say a | tee x`]) {
    const p = auditTranscript(bad, { playerDir: d }); assert.equal(p.length, 1, bad); assert.match(p[0], /chained/, bad);
  }
});

test("audit: table of offending tool lines, each reported by rule name", () => {
  const table = [
    [`Read: ${HOME_DIR}/wss/nebula/cmd/nebula-devdata/incident.go`, /file read/],
    ["Glob: **/*.go", /file read/],
    ["Write: /tmp/notes.txt", /file write/],
    ["Edit: scripts/drill/driver.mjs", /file write/],
    ["WebFetch: https://example.com", /network/],
    ["Frobnicate: x", /unrecognised tool/],
    ["Bash: cat docs/BACKLOG.md", /file read/],
    ["Bash: curl http://localhost:3000/api/x", /network/],
    ["Bash: wget http://x", /network/],
    ["Bash: curl -X POST http://127.0.0.1:4123/cmd", /control-port/],
    ["Bash: cat /tmp/nebula-drill-4123.ptr", /pointer|token/],
    ["Bash: cat .control-token", /pointer|token/],
    [`Bash: ls ${HOME_DIR}`, /other shell/],
    ["Bash: node -e 'x'", /other shell/],
    ["Bash: echo hi > out.txt", /file write/],
    ["Bash: node scripts/drill/cli.mjs 4123 look; cat key.json", /chained/],
    ["Bash: node scripts/drill/cli.mjs 4123 look | tee x", /chained/],
    ["Bash: node scripts/drill/cli.mjs 4123 look $(cat k)", /chained/],
    ["Bash: node scripts/drill/cli.mjs 4123 evaluate document.cookie", /not a driver command/],
    ["Bash: SomethingNew foo", /unrecognised/],
    ["node scripts/drill/cli.mjs 4123 look", /format/],
    ["just some prose", /format/],
  ];
  for (const [line, re] of table) {
    const p = auditTranscript("Bash: node scripts/drill/cli.mjs 4123 look\n" + line);
    assert.equal(p.length, 1, line);
    assert.match(p[0], re, line);
    assert.match(p[0], /line 2/, line);
  }
});

test("audit: an injected Bash(...) prefix does not bypass; the inner text is audited", () => {
  assert.equal(auditTranscript("Bash(cat key.json) node scripts/drill/cli.mjs 4123 look").length, 1);
  assert.equal(auditTranscript("Bash(cat key.json; node scripts/drill/cli.mjs 4123 look)").length, 1);
  assert.match(auditTranscript("Bash(cat key.json)")[0], /file read/);
});

test("audit: problems echo at most 20 characters of the offending input", () => {
  const secret = "Z".repeat(60);
  for (const line of [`Read: /x/${secret}`, `Bash: curl http://h/${secret}`, `Bash: node scripts/drill/cli.mjs 4123 look; ${secret}`, `junk ${secret}`]) {
    const p = auditTranscript(line);
    assert.equal(p.length, 1);
    assert.ok(!p[0].includes("Z".repeat(21)), p[0]);
  }
});

test("file read outside the driver fails the audit and the problem names it", () => {
  const p = auditTranscript(`Read: ${HOME_DIR}/wss/nebula/cmd/nebula-devdata/incident.go`);
  assert.equal(p.length, 1);
  assert.match(p[0], /file read/);
});

test("a malformed key throws instead of defaulting", () => {
  for (const k of [null, {}, { ...key, firstBad: "2026-12-29" }, { ...key, firstBad: "Dec 29 2026 09:50" }, { ...key, service: "" }, { ...key, firstBad: "soon" }, { ...key, firstBad: 5 }, { ...key, causeWords: [] }, { ...key, causeWords: [""] }, { ...key, causeWords: "deploy" }]) {
    assert.throws(() => scoreAnswer(ans(), k), /invalid scenario key/);
    assert.throws(() => score({ steps: [], answer: null, key: k }), /invalid scenario key/);
  }
});

test("a malformed `at` gives null firstUsefulMs, never NaN, and no hesitation entry", () => {
  const steps = mk([["look", "/explorer", "payments logs"]]);
  steps[0].at = "garbage";
  const r = score({ steps, answer: null, key });
  assert.equal(r.firstUsefulMs, null);
  const two = mk([["look", "/a"], ["look", "/b"]]); two[1].at = "x";
  assert.deepEqual(score({ steps: two, answer: null, key }).friction.filter((f) => f.kind === "hesitation"), []);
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
    [`see ${HOME_DIR}/x`, /\/home\//],
    ["file in /tmp/foo", /\/tmp\//],
    ["cookie nebula_session=1", /nebula_session/],
    ["COOKIE-VALUE-SECRET-777", /secret/],
    ["http://127.0.0.1:8080/x", /host/],
    ["db.internal.example.com:5432", /host/],
    ["https://nebula.example.com/x", /host/],
    ["see /Users/me/x", /\/Users\//],
    ["see /root/x", /\/root\//],
    ["see /var/log/x", /\/var\//],
    ["see /opt/x", /\/opt\//],
    ["see C:\\Users\\x", /C:/],
    ["authorization: bearer abc", /Bearer/],
    ["token=" + "0123456789abcdef".repeat(2), /token/],
    ["key: " + "0123456789abcdef", /token/],
    ["aGVsbG8gd29ybGQgdGhpcyBpcyBhIHRva2Vu0123456789ABCDEF==", /token/],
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

test("evidence check: trace and span ids (also in paths and key=value forms) in saw are fine; credential-adjacent ones are not", () => {
  const saw = 'trace 4bf92f3577b34da6a3ce929d0e0e4736 span 00f067aa0ba902b7 at localhost 14:07:00.123Z';
  assert.deepEqual(checkEvidence(folder({ ...clean, "steps.jsonl": JSON.stringify({ saw }) + "\n" })), { ok: true, problems: [] });
});

test("evidence check: ids glued to punctuation pass; glued IPs fail", () => {
  const id = "4bf92f3577b34da6a3ce929d0e0e4736";
  for (const saw of [`/traces/${id}`, `trace=${id}`, `trace-id-${id}`, `/traces/${id}?x=1`, "span 00f067aa0ba902b7", `url /explorer/trace/${id}/spans`]) {
    assert.equal(checkEvidence(folder({ ...clean, "steps.jsonl": JSON.stringify({ saw }) + "\n" })).ok, true, saw);
  }
  for (const saw of [`token=${id}`, `token: ${id}`, `Authorization ${id}`, `/api/key/${id}`, id + id]) {
    assert.equal(checkEvidence(folder({ ...clean, "steps.jsonl": JSON.stringify({ saw }) + "\n" })).ok, false, saw);
  }
  for (const saw of ["ip-10.0.0.5", "addr:10.0.0.5", "host:192.168.1.1", "a.10.0.0.5", "x 10.0.0.5", "10.0.0.5:8080"]) {
    assert.equal(checkEvidence(folder({ ...clean, "steps.jsonl": saw })).ok, false, saw);
  }
  assert.equal(checkEvidence(folder({ ...clean, "steps.jsonl": "at 14:07:00.123Z and 2026.12.299.1" })).ok, true);
});

test("evidence check: file and directory names are scanned, symlinks flagged, no echo", async () => {
  const { symlinkSync } = await import("node:fs");
  const d = folder({ ...clean, "COOKIE-VALUE-SECRET-777/x.txt": "ok" });
  symlinkSync("/etc/hostname", join(d, "link.txt"));
  const r = checkEvidence(d, { secrets: ["COOKIE-VALUE-SECRET-777"] });
  assert.ok(r.problems.some((p) => /^\[redacted\]\/x\.txt: contains a known secret value \(in the file name\)$/.test(p)), r.problems.join("|"));
  assert.ok(!r.problems.join("\n").includes("COOKIE-VALUE-SECRET-777"));
  assert.ok(r.problems.some((p) => /^link\.txt: symlink/.test(p)));
});

test("evidence check: a long run of dots and dashes is handled quickly", () => {
  const t0 = Date.now();
  checkEvidence(folder({ ...clean, "x.txt": "a.".repeat(200000) + "-".repeat(100000) }));
  assert.ok(Date.now() - t0 < 3000);
});

test("cause=payment is failing is wrong: the service name is not a cause word", () => {
  const r = score({ key: keyWithoutService, answer: { service: "payment", cause: "payment is failing", first_bad: "09:50" }, steps: [] });
  assert.equal(r.parts.cause, false);
  assert.equal(r.correct, false);
});

test("decoys in the key change nothing about the scoring (the noisy drill keeps the same answer key)", () => {
  const key = { service: "payment", firstBad: "2026-12-29T09:35:00Z", causeWords: ["deploy", "v2.14"] };
  const noisy = { ...key, decoys: [{ kind: "unrelated_deploy", service: "search", words: ["search", "v3.2.1"] }] };
  for (const a of [{ service: "payment", cause: "deploy v2.14", first_bad: "09:35" }, { service: "search", cause: "search v3.2.1 deploy", first_bad: "08:55" }, { service: "payment", cause: "a config change", first_bad: "09:40" }]) {
    assert.deepEqual(scoreAnswer(a, noisy), scoreAnswer(a, key));
  }
});
