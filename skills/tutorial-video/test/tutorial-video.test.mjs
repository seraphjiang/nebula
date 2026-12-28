// node --test skills/tutorial-video/test
// The validator and the pure builders always run. The recorder tests need Playwright and Chromium and skip with a clear message without them.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, existsSync, mkdtempSync, rmSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import { storyUrl, validateTour, parseTour, readingMs, vtt, transcript, story, mergeTheme, RULES } from "../scripts/lib/tour.mjs";
import { serveDir, launch, record, parseViewport } from "../scripts/lib/record.mjs";
import { postprocess, hasFfmpeg, INSTALL_HINT } from "../scripts/postprocess.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const demoText = readFileSync(join(root, "examples/demo/demo.tour.json"), "utf8");
const demo = () => JSON.parse(demoText);
const codes = (t, ctx) => validateTour(t, ctx).errors.map((e) => e.code);

test("the sample tour is valid and its file name matches", () => {
  const r = parseTour(demoText, "demo.tour.json");
  assert.deepEqual(r.errors, []);
  assert.ok(codes(demo(), { file: "other.tour.json" }).includes("TV004"));
});

test("every rule code has a message and is reachable", () => {
  const hit = new Set();
  const t = (mut, ctx) => { const x = demo(); mut(x); for (const c of codes(x, ctx)) hit.add(c); return codes(x, ctx); };
  assert.ok(t((x) => { x.extra = 1; }).includes("TV002"));
  assert.ok(t((x) => { x.steps[0] = 5; }).includes("TV001"));
  assert.ok(t((x) => { x.format = 2; }).includes("TV003"));
  assert.ok(t((x) => { x.id = "Bad Id"; }).includes("TV004"));
  assert.ok(t((x) => { x.title = ""; }).includes("TV005"));
  assert.ok(t((x) => { x.steps = []; }).includes("TV006"));
  assert.ok(t((x) => { x.steps[1].id = x.steps[0].id; }).includes("TV007"));
  assert.ok(t((x) => { x.steps[0].caption = "<b>x</b>"; }).includes("TV008"));
  assert.ok(t((x) => { x.steps[0].action = "drag"; }).includes("TV009"));
  assert.ok(t((x) => { delete x.steps[0].target; }).includes("TV010"));
  assert.ok(t((x) => { x.steps[0].target = "javascript:alert(1)"; }).includes("TV011"));
  assert.ok(t((x) => { x.steps[1].text = "password=hunter2"; }).includes("TV012"));
  assert.ok(t((x) => { x.steps[0] = { id: "g", caption: "Go.", action: "goto", url: "//evil.example/x" }; }).includes("TV013"));
  assert.ok(t((x) => { x.steps[0] = { id: "g", caption: "Go.", action: "press", key: "rm -rf" }; }).includes("TV014"));
  assert.ok(t((x) => { x.steps[0] = { id: "g", caption: "Go.", action: "scroll" }; }).includes("TV015"));
  assert.ok(t((x) => { x.steps[0].hold = 99999; }).includes("TV016"));
  assert.ok(t((x) => { x.steps[0].expect = { bogus: 1 }; }).includes("TV017"));
  assert.ok(t((x) => { x.theme = { dotColor: "red;background:url(x)" }; }).includes("TV018"));
  assert.ok(t((x) => { x.redact = ["a{color:red}"]; }).includes("TV019"));
  assert.ok(t((x) => { x.start = "no-slash"; }).includes("TV020"));
  assert.ok(t((x) => { x.poster = "missing"; }).includes("TV021"));
  assert.ok(t((x) => { x.login = { url: "/login", user: "#u", password: "#p", submit: "#s", after: "#a", value: "hunter2" }; }).includes("TV002"));
  for (const c of Object.keys(RULES)) assert.ok(hit.has(c), `${c} is not exercised`);
  assert.equal(codes(null)[0], "TV001");
  assert.equal(parseTour("{nope", "x.tour.json").errors[0].code, "TV001");
});

test("warnings do not fail: a click with no expected result is flagged", () => {
  const x = demo();
  delete x.steps[2].expect; delete x.steps[3].expect;
  const r = validateTour(x);
  assert.equal(r.ok, true);
  assert.ok(r.warnings.some((w) => w.code === "TV-W3"));
});

test("reading time grows with length, wide characters count more, and is clamped", () => {
  assert.equal(readingMs("Hi."), 2600);
  assert.ok(readingMs("a".repeat(100)) > readingMs("a".repeat(50)));
  assert.ok(readingMs("你".repeat(40)) > readingMs("a".repeat(40)));
  assert.equal(readingMs("a".repeat(500)), 9000);
  assert.equal(readingMs("Hi.", 2), 5200);
});

test("theme merging accepts known keys only", () => {
  assert.equal(mergeTheme({ dotColor: "#ff0000" }).dotColor, "#ff0000");
  assert.throws(() => mergeTheme({ nope: 1 }));
  assert.throws(() => mergeTheme({ dotSize: 500 }));
});

test("captions, transcript and story are built from the cues", () => {
  const cues = [{ id: "a", start: 0.5, end: 3.2, text: "First.", action: "click", target: "#x", url: "/?tab=1" }, { id: "b", start: 3.2, end: 7, text: "Second." }];
  const v = vtt(cues);
  assert.match(v, /^WEBVTT\n\n1\n00:00:00\.500 --> 00:00:03\.150\nFirst\./);
  assert.match(v, /2\n00:00:03.200 --> 00:00:06.950\nSecond\./);
  assert.equal(transcript("T", cues), "T\n\nFirst.\n\nSecond.\n");
  const s = story({ id: "t", title: "T" }, cues, 7.4);
  assert.equal(s.seconds, 7);
  assert.deepEqual(s.steps[0], { id: "a", caption: "First.", action: "click", target: "#x", url: "/?tab", start: 0.5, end: 3.2 });
});

test("the static server stays inside its directory", async () => {
  const s = await serveDir(join(root, "examples/demo"));
  try {
    assert.equal((await fetch(s.url + "/")).status, 200);
    assert.equal((await fetch(s.url + "/..%2f..%2fSKILL.md")).status, 403);
    assert.equal((await fetch(s.url + "/nope")).status, 404);
  } finally { await s.close(); }
});

test("postprocess without ffmpeg prints the install hint and writes nothing", () => {
  const lines = [];
  assert.deepEqual(postprocess("x.webm", { bin: "ffmpeg-does-not-exist", log: (l) => lines.push(l) }), []);
  assert.equal(lines[0], INSTALL_HINT);
  assert.throws(() => postprocess("x.webm", { bin: "ffmpeg-does-not-exist", strict: true }));
});

// ---- tests that need a browser -------------------------------------------------------------------------------------------------------------------------
let browserProblem;
try { await (await launch()).close(); } catch (e) { browserProblem = e.message; }
const needsBrowser = { skip: browserProblem ? `SKIPPED, no browser: ${browserProblem}` : false };

test("--check drives the demo page and fails when the page drifts", needsBrowser, async () => {
  const s = await serveDir(join(root, "examples/demo"));
  try {
    const r = await record({ tour: demo(), baseUrl: s.url, check: true });
    assert.equal(r.cues.length, 6);
    assert.equal(r.cues[2].url, "/?tab");
    const broken = demo(); broken.steps[3].target = "[data-testid=gone]"; broken.timeoutMs = 1000;
    await assert.rejects(record({ tour: broken, baseUrl: s.url, check: true }), /step 4 "load".*Press Load report/);
  } finally { await s.close(); }
});

test("a recording of the demo has video, captions, transcript, story and a poster without the spinner", needsBrowser, async () => {
  const s = await serveDir(join(root, "examples/demo")), out = mkdtempSync(join(tmpdir(), "tv-test-"));
  try {
    const tour = demo();
    const r = await record({ tour, baseUrl: s.url, outDir: out, pace: 0.3, viewport: parseViewport("phone"), scheme: "dark" });
    const names = readdirSync(out).sort();
    assert.deepEqual(names, ["demo-phone-dark.poster.png", "demo-phone-dark.story.json", "demo-phone-dark.txt", "demo-phone-dark.vtt", "demo-phone-dark.webm"]);
    const webm = readFileSync(join(out, "demo-phone-dark.webm"));
    assert.ok(webm.length > 5000);
    assert.equal(webm.subarray(0, 4).toString("hex"), "1a45dfa3"); // EBML header: a real webm
    assert.equal(readFileSync(join(out, "demo-phone-dark.poster.png")).subarray(1, 4).toString(), "PNG");
    const st = JSON.parse(readFileSync(join(out, "demo-phone-dark.story.json"), "utf8"));
    assert.equal(st.steps.length, 6);
    assert.ok(st.steps.every((x, i) => x.end > x.start && (i === 0 || x.start >= st.steps[i - 1].start)));
    assert.equal(st.steps[2].url, "/?tab");
    assert.deepEqual(st.steps[2].expect, tour.steps[2].expect);
    assert.match(readFileSync(join(out, "demo-phone-dark.vtt"), "utf8"), /^WEBVTT/);
    assert.ok(r.seconds > 5);
    // optional ffmpeg stage
    if (hasFfmpeg()) { const f = postprocess(join(out, "demo-phone-dark.webm"), { out: join(out, "post"), budgetKb: 4000 }); assert.ok(f.every((p) => existsSync(p))); }
  } finally { await s.close(); rmSync(out, { recursive: true, force: true }); }
});

test("a failed recording leaves the output directory untouched", needsBrowser, async () => {
  const s = await serveDir(join(root, "examples/demo")), out = mkdtempSync(join(tmpdir(), "tv-test-"));
  try {
    const broken = demo(); broken.steps[4].target = "#nope"; broken.timeoutMs = 1000;
    await assert.rejects(record({ tour: broken, baseUrl: s.url, outDir: out, pace: 0.1 }));
    assert.deepEqual(readdirSync(out), []);
  } finally { await s.close(); rmSync(out, { recursive: true, force: true }); }
});

test("typing into a password field is refused", needsBrowser, async () => {
  const s = await serveDir(join(root, "examples/demo"));
  try {
    const t = demo();
    t.timeoutMs = 1000;
    t.steps[1] = { id: "pw", caption: "Never type a secret.", action: "type", target: "[data-testid=pw]", text: "hunter2" };
    await assert.rejects(record({ tour: t, baseUrl: s.url, check: true }), /refusing to type into a password field/);
  } finally { await s.close(); }
});

test("R49-04: the story keeps paths and query keys only, never values or the fragment", () => {
  const canary = "CANARY_SECRET_123";
  const u = `https://app.example/oauth/callback?code=${canary}&state=${canary}&tab=2#access_token=${canary}`;
  assert.equal(storyUrl(u), "/oauth/callback?code&state&tab");
  assert.equal(storyUrl("/a/b#frag"), "/a/b");
  const st = story({ id: "t", title: "T" }, [{ id: "s", start: 0, end: 1, text: "x", action: "point", url: u }], 1);
  assert.ok(!JSON.stringify(st).includes(canary), "a canary leaked into the story file");
  assert.ok(!JSON.stringify(st).includes("access_token"));
});

test("R49-05: typed text that looks like a credential is refused; serveDir checks Host and symlinks", async () => {
  const bad = (text) => codes({ id: "t", title: "T", steps: [{ id: "a", caption: "Type.", action: "type", target: "#q", text }] }).join(",");
  for (const t of ["eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc", "AKIAABCDEFGHIJKLMNOP", "Bearer abcdefgh12345678", "a".repeat(40), "0123456789abcdef0123456789abcdef"]) assert.ok(bad(t).includes("TV012"), t);
  assert.ok(!bad("error rate by service").includes("TV012"));
  const { mkdtempSync: mk, writeFileSync: wf, symlinkSync } = await import("node:fs");
  const dir = mk(join(tmpdir(), "tv-serve-")), out = mk(join(tmpdir(), "tv-secret-"));
  wf(join(dir, "index.html"), "ok"); wf(join(out, "s.txt"), "secret"); symlinkSync(out, join(dir, "link"));
  const srv = await serveDir(dir);
  try {
    const port = new URL(srv.url).port;
    const get = (path, host) => new Promise((ok) => import("node:http").then(({ request }) => request({ host: "127.0.0.1", port, path, headers: { host } }, (r) => { r.resume(); ok(r.statusCode); }).end()));
    assert.equal(await get("/", `127.0.0.1:${port}`), 200);
    assert.equal(await get("/", `evil.example:${port}`), 403);
    assert.equal(await get("/link/s.txt", `127.0.0.1:${port}`), 403);
  } finally { await srv.close(); rmSync(dir, { recursive: true, force: true }); rmSync(out, { recursive: true, force: true }); }
});
