// X30.5 tour source: the format is checked with stable rule codes, the shipped tours are valid, a broken tour stops the recorder before anything is
// booted or written, and the story the help page reads is strict.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, mkdtempSync, mkdirSync, writeFileSync, rmSync, existsSync } from "node:fs";
import { execFileSync, spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";
import { pathToFileURL } from "node:url";
import { RULES, validateTour, parseTourFile, estimateSeconds, readingMs } from "../../scripts/lib/tour-source.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = join(root, "extensions/help/tours");
const shipped = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith(".tour.json")).map((f) => [f, JSON.parse(readFileSync(join(dir, f), "utf8"))]));
const man = JSON.parse(readFileSync(join(root, "extensions/help/nebula.json"), "utf8"));
const clone = (o) => JSON.parse(JSON.stringify(o));
const codes = (t, ctx) => validateTour(t, ctx).errors.map((e) => e.code);
const base = () => clone(shipped["explorer.tour.json"]);

test("every shipped tour is valid, matches its file name and its topic and video entry, and has a caption on every step", () => {
  assert.deepEqual(Object.keys(shipped).sort(), ["explorer.tour.json", "metrics.tour.json", "migrate.tour.json", "traces.tour.json"]);
  for (const [f, t] of Object.entries(shipped)) {
    assert.deepEqual(validateTour(t, { file: f, topics: man.contributes.help }).errors, [], f);
    const sec = estimateSeconds(t.steps);
    assert.ok(sec >= 30 && sec <= 90, `${f}: ${sec} s`);
  }
});

test("every rule code has a message, and each can be provoked (stable codes)", () => {
  const cases = {
    TOUR001: () => [],
    TOUR002: () => { const t = base(); t.stpes = 1; return t; },
    TOUR003: () => { const t = base(); t.format = 2; return t; },
    TOUR004: () => { const t = base(); t.id = "Bad Id"; return t; },
    TOUR005: () => { const t = base(); t.title = ""; return t; },
    TOUR006: () => { const t = base(); t.topic = "X"; return t; },
    TOUR007: () => { const t = base(); t.steps = t.steps.slice(0, 2); return t; },
    TOUR008: () => { const t = base(); t.steps[1].id = t.steps[0].id; return t; },
    TOUR009: () => { const t = base(); t.steps[0].caption = "<script>alert(1)</script>"; return t; },
    TOUR010: () => { const t = base(); t.steps[0].action = "drag"; return t; },
    TOUR011: () => { const t = base(); delete t.steps[0].target; return t; },
    TOUR012: () => { const t = base(); t.steps[0].target = "javascript:alert(1)"; return t; },
    TOUR013: () => { const t = base(); t.steps[3].text = "password=hunter2"; return t; },
    TOUR014: () => { const t = base(); t.steps[0] = { id: "k", caption: "Press a key.", action: "key", key: "Delete" }; return t; },
    TOUR015: () => { const t = base(); t.steps[0] = { id: "c", caption: "Run it.", action: "command", command: "Not A Command" }; return t; },
    TOUR016: () => { const t = base(); t.steps[0].hold = 60000; return t; },
    TOUR017: () => { const t = base(); t.steps[0] = { id: "s", caption: "Pick one.", action: "select", target: "select" }; return t; },
    TOUR018: () => { const t = base(); t.steps = t.steps.slice(0, 5).map((s) => ({ ...s, caption: "Short." })); return t; },
  };
  for (const [code, make] of Object.entries(cases)) {
    assert.ok(RULES[code], code);
    const t = make();
    const got = Array.isArray(t) || !t.steps ? validateTour(t).errors.map((e) => e.code) : codes(t);
    assert.ok(got.includes(code), `${code} was not reported (got ${got.join(",")})`);
  }
  assert.ok(codes(base(), { topics: [] }).includes("TOUR019"));
  assert.ok(codes(base(), { topics: [{ id: "explorer", videos: [] }] }).includes("TOUR019"));
  assert.ok(codes(base(), { file: "other.tour.json" }).includes("TOUR004"));
  assert.deepEqual(Object.keys(RULES), Array.from({ length: 19 }, (_, i) => "TOUR" + String(i + 1).padStart(3, "0")), "codes are numbered without gaps");
});

test("the JSON schema file accepts every shipped tour and refuses the structural mistakes", async () => {
  const { default: Ajv } = await import("ajv/dist/2020.js");
  const validate = new Ajv({ allErrors: true, strict: false }).compile(JSON.parse(readFileSync(join(dir, "tour.schema.json"), "utf8")));
  for (const [f, t] of Object.entries(shipped)) assert.ok(validate(t), f + " " + JSON.stringify(validate.errors));
  const t = base(); t.steps[0].action = "drag"; assert.equal(validate(t), false);
  const u = base(); u.extra = 1; assert.equal(validate(u), false);
  const c = base(); c.steps[0].caption = "<b>x</b>"; assert.equal(validate(c), false);
});

test("errors name the path, not just the code; a file that is not JSON is TOUR001", () => {
  const t = base(); t.steps[2].hold = -1;
  const e = validateTour(t).errors.find((x) => x.code === "TOUR016");
  assert.equal(e.path, "$.steps[2].hold");
  assert.deepEqual(parseTourFile("{nope", "x.tour.json").errors.map((x) => x.code), ["TOUR001"]);
});

test("reading time is bounded and grows with the caption", () => {
  assert.equal(readingMs("Hi."), 2600);
  assert.equal(readingMs("x".repeat(500)), 9000);
  assert.ok(readingMs("x".repeat(70)) > readingMs("x".repeat(40)));
});

test("a broken tour stops the recorder before anything is booted or written; the good files stay", () => {
  const work = mkdtempSync(join(tmpdir(), "tours-"));
  try {
    const tours = join(work, "tours"), media = join(work, "media");
    mkdirSync(tours); mkdirSync(media);
    for (const [f, t] of Object.entries(shipped)) writeFileSync(join(tours, f), JSON.stringify(t));
    const bad = clone(shipped["metrics.tour.json"]); bad.steps[0].target = "javascript:x"; bad.steps[1].action = "teleport";
    writeFileSync(join(tours, "metrics.tour.json"), JSON.stringify(bad));
    writeFileSync(join(media, "metrics-tour.webm"), "the last good recording");
    const r = spawnSync(process.execPath, [join(root, "scripts/record-tours.mjs"), `--tours=${tours}`, `--out=${media}`], { cwd: root, encoding: "utf8", timeout: 20000 });
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.match(r.stderr, /metrics\.tour\.json: TOUR012 \$\.steps\[0\]\.target/);
    assert.match(r.stderr, /metrics\.tour\.json: TOUR010 \$\.steps\[1\]\.action/);
    assert.equal(readFileSync(join(media, "metrics-tour.webm"), "utf8"), "the last good recording");
    assert.deepEqual(readdirSync(media), ["metrics-tour.webm"], "nothing else was written");
    // and validate mode on the shipped tours succeeds without a browser
    const ok = spawnSync(process.execPath, [join(root, "scripts/record-tours.mjs"), "--validate"], { cwd: root, encoding: "utf8", timeout: 20000 });
    assert.equal(ok.status, 0, ok.stderr);
  } finally { rmSync(work, { recursive: true, force: true }); }
});

// ---- the story the help page reads ----
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/story-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
await build({ entryPoints: [join(root, "extensions/help/web/src/story.ts")], outfile: join(out, "story.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const ST = await import(pathToFileURL(join(out, "story.mjs")).href);

test("the shipped story files are the tours, step for step, and parse", () => {
  for (const [f, t] of Object.entries(shipped)) {
    const p = join(root, "extensions/help/web/media", t.id + "-tour.story.json");
    if (!existsSync(p)) assert.fail(`${p} is missing; run node scripts/record-tours.mjs`);
    const s = ST.parseStory(JSON.parse(readFileSync(p, "utf8")));
    assert.ok(s, f);
    assert.deepEqual(s.steps.map((x) => [x.id, x.caption]), t.steps.map((x) => [x.id, x.caption]), `${f}: the story is the tour`);
  }
});

test("parseStory refuses anything but plain strings and forward-going times", () => {
  const good = { format: 1, id: "t", title: "T", seconds: 10, steps: [{ id: "a", caption: "A", start: 0, end: 2 }, { id: "b", caption: "B", start: 2, end: 4 }] };
  assert.ok(ST.parseStory(good));
  for (const mutate of [(s) => { s.format = 2; }, (s) => { s.steps = []; }, (s) => { s.steps[1].start = -1; }, (s) => { s.steps[0].end = -1; }, (s) => { s.steps[0].caption = ""; }, (s) => { s.steps[0].id = "Bad Id"; }, (s) => { s.steps[0].start = "0"; }, (s) => { s.steps[0].end = 1e9; }, (s) => { s.steps = new Array(50).fill(s.steps[0]); }]) {
    const s = clone(good); mutate(s); assert.equal(ST.parseStory(s), undefined);
  }
  assert.equal(ST.parseStory(null), undefined); assert.equal(ST.parseStory("x"), undefined);
  const evil = clone(good); evil.steps[0].caption = "<img src=x onerror=alert(1)>";
  assert.equal(ST.parseStory(evil).steps[0].caption, "<img src=x onerror=alert(1)>", "kept as text; the view draws it as a text node only");
  assert.equal(ST.stepAt(good.steps, 0), 0); assert.equal(ST.stepAt(good.steps, 2.5), 1); assert.equal(ST.stepAt(good.steps, 99), 1);
  assert.equal(ST.clock(75), "1:15");
});
