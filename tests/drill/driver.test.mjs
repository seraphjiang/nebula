// The drill driver (scripts/drill/driver.mjs) and its CLI against tests/drill/fixture.html on a local static server. No Nebula, no Docker.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { readFileSync, mkdtempSync, rmSync, readdirSync, existsSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { startDriver } from "../../scripts/drill/driver.mjs";
import { readSteps, pointerFile, TOKEN_FILE } from "../../scripts/drill/steps.mjs";

const exec = promisify(execFile);
const here = dirname(fileURLToPath(import.meta.url));
const cli = join(here, "../../scripts/drill/cli.mjs");
const SECRET = "s3cr3t-cookie-value-XYZ123";
const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
let web, other, base, otherBase, otherHits = [], dirs = [], drivers = [];

before(async () => {
  const listen = (s) => new Promise((r) => s.listen(0, "127.0.0.1", r));
  other = createServer((req, res) => { otherHits.push(req.url); res.writeHead(200, { "Content-Type": "text/html" }); res.end("<title>elsewhere</title>elsewhere"); });
  await listen(other);
  otherBase = `http://127.0.0.1:${other.address().port}`;
  const tpl = readFileSync(join(here, "fixture.html"), "utf8");
  web = createServer((req, res) => {
    // the Cookie header is echoed into the page so a test can prove the cookie was really sent
    res.writeHead(200, { "Content-Type": "text/html" });
    res.end(tpl.replaceAll("__OTHER__", otherBase).replace("__COOKIE__", esc(String(req.headers.cookie ?? "none"))));
  });
  await listen(web);
  base = `http://127.0.0.1:${web.address().port}/`;
});
after(async () => {
  for (const d of drivers) await d.stop();
  await new Promise((r) => web.close(r));
  await new Promise((r) => other.close(r));
  for (const d of dirs) rmSync(d, { recursive: true, force: true });
});

async function boot(opts = {}) {
  const outDir = mkdtempSync(join(tmpdir(), "drill-drv-"));
  dirs.push(outDir);
  const d = await startDriver({ baseUrl: base, cookie: { name: "sess", value: SECRET }, outDir, ...opts });
  drivers.push(d);
  // The CLI finds its token through the pointer file, exactly as the player's does. Async: the driver lives in this process, so a blocking child call would deadlock it.
  const run = async (...args) => (await exec("node", [cli, String(d.port), ...args])).stdout.trim();
  const ctlDir = () => readFileSync(pointerFile(d.port), "utf8");
  const post = async (cmd, args = []) => (await (await fetch(`http://127.0.0.1:${d.port}/cmd`, { method: "POST", headers: { "x-drill-token": readFileSync(join(ctlDir(), TOKEN_FILE), "utf8") }, body: JSON.stringify({ cmd, args }) })).json()).out;
  return { d, outDir, run, post, ctlDir };
}
const textFiles = (dir) => readdirSync(dir).filter((f) => !/\.(jpg|webm)$/.test(f)).map((f) => readFileSync(join(dir, f), "utf8")).join("\n");
const dirSize = (dir) => readdirSync(dir).reduce((t, f) => t + statSync(join(dir, f)).size, 0);

test("look lists controls with refs", async () => {
  const { outDir, run } = await boot();
  const out = await run("look");
  assert.match(out, /title: Fixture shop/);
  assert.match(out, /headings: Fixture shop/);
  assert.match(out, /\d+\. \[link\] Alerts/);
  assert.match(out, /\d+\. \[button\] Open list/);
  assert.match(out, /\d+\. \[textbox\] Search/);
  assert.ok(readdirSync(outDir).some((f) => f.endsWith(".jpg")));
});

test("the browser runs in UTC with a 24h clock, so first_bad HH:MM means UTC", async () => {
  const { run } = await boot();
  assert.match(await run("look"), /tz: UTC at 15:07/);
});

test("click by ref changes the page and logs a step", async () => {
  const { outDir, run } = await boot();
  const ref = (await run("look")).match(/(\d+)\. \[button\] Open list/)[1];
  assert.match(await run("click", ref), /clicked/);
  assert.match(await run("look"), /Alert list opened/);
  const c = readSteps(outDir).find((s) => s.action === "click");
  assert.equal(c.target, ref);
  assert.match(c.at, /^\d{4}-/);
  assert.ok(c.n >= 2 && "expected" in c && "saw" in c && "url" in c && "shot" in c);
  assert.match(await run("click", "open list"), /clicked/); // by visible text too
});

test("click on a missing target returns an error and logs a wrong action but the run goes on", async () => {
  const { outDir, run } = await boot();
  await run("look");
  assert.match(await run("click", "Nonexistent thing"), /error: nothing clickable/);
  assert.match(await run("click", "99"), /error: ref 99/);
  assert.equal(readSteps(outDir).filter((s) => s.wrong).length, 2);
  assert.match(await run("look"), /Fixture shop/); // still alive
});

test('the cap ends the run (action 61 returns "run ended")', async () => {
  const { outDir, post } = await boot({ capActions: 60 });
  for (let i = 1; i <= 60; i++) assert.notEqual(await post("key", ["Shift"]), "run ended", `action ${i}`);
  // the dead end is logged the moment the cap is reached, not when the next command arrives
  assert.ok(readSteps(outDir).some((s) => s.action === "dead_end"));
  assert.equal(await post("look"), "run ended"); // action 61
  assert.equal(await post("say", ["hello"]), "run ended");
  assert.equal(await post("answer", ["service=a", "cause=deploy", "first_bad=10:00"]), "run ended");
  assert.ok(!existsSync(join(outDir, "answer.json")));
  assert.equal(readSteps(outDir).filter((s) => s.action === "dead_end").length, 1);
});

test("the time cap ends the run for every command, say and answer included", async () => {
  const { outDir, post } = await boot({ capMs: 1200 });
  assert.match(await post("look"), /title:/);
  await new Promise((r) => setTimeout(r, 1500));
  assert.ok(readSteps(outDir).some((s) => s.action === "dead_end" && /time cap/.test(s.saw))); // logged by the clock, before any command
  for (const [c, a] of [["say", ["late thought"]], ["look", []], ["answer", ["service=a", "cause=deploy", "first_bad=10:00"]], ["answer", ["service=a"]]]) assert.equal(await post(c, a), "run ended", c);
  assert.ok(!existsSync(join(outDir, "answer.json")));
});

test("answer with a missing field is refused and is not final", async () => {
  const { outDir, run } = await boot();
  assert.match(await run("answer", "service=payments", "cause=bad deploy"), /refused.*first_bad/);
  assert.match(await run("answer", "service=payments", "cause=bad deploy", "first_bad=late"), /refused.*HH:MM/);
  assert.match(await run("answer", "oops", "service=payments", "cause=x", "first_bad=10:00"), /refused.*start with service=/);
  assert.match(await run("florp"), /unknown command/);
  assert.ok(!existsSync(join(outDir, "answer.json")));
  const s = readSteps(outDir);
  assert.equal(s.filter((x) => x.action === "answer_refused").length, 3);
  assert.equal(s.filter((x) => x.action === "unknown_command").length, 1);
  assert.match(await run("look"), /Fixture shop/); // run continues, refusals did not count as actions
  assert.match(await run("answer", "service=payments", "cause=bad", "deploy", "first_bad=14:07"), /recorded/);
  const a = JSON.parse(readFileSync(join(outDir, "answer.json"), "utf8"));
  assert.deepEqual([a.service, a.cause, a.first_bad, a.actions], ["payments", "bad deploy", "14:07", 2]); // the look and the answer; refusals did not count
  assert.equal(await run("look"), "run ended");
});

test("the cookie is sent and never reaches the log, answer.json, stdout or any file next to the run", async () => {
  const { outDir, run, ctlDir } = await boot();
  const seen = [];
  seen.push(await run("look"));
  assert.match(seen[0], /cookie: sess=\[redacted\]/); // the page echoed the Cookie header: it was sent, and was redacted
  seen.push(await run("say", `my cookie is ${SECRET} and ${encodeURIComponent(SECRET)}`));
  const ref = seen[0].match(/(\d+)\. \[textbox\] Search/)[1];
  seen.push(await run("type", ref, SECRET));
  seen.push(await run("click", `no such ${SECRET}`));
  seen.push(await run("answer", "service=checkout", `cause=deploy ${SECRET}`, "first_bad=10:01"));
  for (const t of seen) assert.ok(!t.includes(SECRET), t);
  assert.ok(!textFiles(outDir).includes(SECRET));
  assert.ok(!textFiles(ctlDir()).includes(SECRET));
  assert.ok(readFileSync(join(outDir, "steps.jsonl"), "utf8").includes("[redacted]"));
});

test("the player cannot leave the app origin: no request reaches another server and no extra page survives", async (t) => {
  const { d, run } = await boot();
  otherHits.length = 0;
  await run("look");
  assert.match(await run("click", "Leave site"), /blocked|clicked/);
  assert.match(await run("click", "Open elsewhere"), /clicked/);
  assert.match(await run("click", "Pop out"), /clicked/);
  await new Promise((r) => setTimeout(r, 500));
  assert.deepEqual(otherHits, [], "another origin was contacted");
  assert.equal(d.pageCount(), 1);
  const out = await run("look");
  assert.match(out, /title: Fixture shop/); // still on the app
  assert.ok(!/title: elsewhere/.test(out));
  t.diagnostic(`hits on other origin: ${otherHits.length}`);
});

test("the control port rejects a request without the token; the real CLI path works and cleans up", async () => {
  const { d, outDir, post, ctlDir } = await boot();
  const url = `http://127.0.0.1:${d.port}/cmd`;
  assert.equal((await fetch(url, { method: "POST", body: JSON.stringify({ cmd: "look", args: [] }) })).status, 401);
  assert.equal((await fetch(url, { method: "POST", headers: { "x-drill-token": "wrong" }, body: "{}" })).status, 401);
  const ctl = ctlDir();
  assert.equal(statSync(ctl).mode & 0o777, 0o700);
  assert.equal(statSync(join(ctl, TOKEN_FILE)).mode & 0o777, 0o600);
  assert.ok(!readdirSync(outDir).some((f) => f.includes("token")), "no token in the run folder");
  assert.ok(!textFiles(outDir).includes(readFileSync(join(ctl, TOKEN_FILE), "utf8")));
  assert.match(await post("look"), /title:/);
  // bound to loopback only
  const { stdout } = await exec("ss", ["-ltnH", `sport = :${d.port}`]);
  const local = stdout.trim().split(/\s+/)[3]; // Local Address:Port column
  assert.match(local, /^127\.0\.0\.1:\d+$/, stdout);
  await d.stop();
  assert.ok(!existsSync(pointerFile(d.port)), "pointer removed");
  assert.ok(!existsSync(ctl), "private dir removed");
  await assert.rejects(fetch(url, { method: "POST" }));
});

test("say is bounded, and 60 looks keep the evidence folder under 3 MB", async (t) => {
  const { d, outDir, post } = await boot();
  assert.match(await post("say", ["x".repeat(2000)]), /truncated/);
  for (let i = 0; i < 199; i++) await post("say", ["note"]);
  assert.match(await post("say", ["one too many"]), /too many notes/);
  assert.equal(readSteps(outDir).filter((s) => s.action === "say").length, 200);
  assert.ok(readSteps(outDir).find((s) => s.action === "say").saw.length < 520);
  for (let i = 0; i < 60; i++) assert.match(await post("look"), /title:/);
  await d.stop(); // finalizes the video
  const size = dirSize(outDir);
  t.diagnostic(`evidence size after 60 looks: ${size} bytes`);
  assert.ok(size < 3 * 1024 * 1024, `evidence is ${size} bytes`);
});

test("the editor's csrf cookie is injected next to the session cookie, and redacted like it", async () => {
  const CSRF = "csrf-value-QWERTY987";
  const { run, outDir } = await boot({ csrf: CSRF });
  const out = await run("look");
  assert.match(out, /sess=\[redacted\]/);
  assert.match(out, /nebula_csrf=\[redacted\]/); // sent with the page request, and never shown
  assert.ok(!out.includes(CSRF) && !readFileSync(join(outDir, "steps.jsonl"), "utf8").includes(CSRF));
});

test("X25.dr-6: look lists at most 60 controls and says how many more there are; the rest are clicked by their text", async () => {
  const { run } = await boot();
  const out = await run("look");
  assert.equal((out.match(/^\d+\. \[/gm) ?? []).length, 60);
  assert.match(out, /\.\.\. \d+ more controls are not listed; click one by the text it shows/);
  assert.match(out, /Open list/, "the controls at the top of the page are the ones kept");
  assert.match(await run("click", "Row link 77"), /clicked/);
});

test("X25.dr-6: a number from an older look whose control is gone says so at once instead of waiting for a timeout", async () => {
  const { run } = await boot();
  const out = await run("look");
  const open = out.match(/(\d+)\. \[button\] Open list/)[1], swap = out.match(/(\d+)\. \[button\] Swap the page/)[1];
  assert.match(await run("click", swap), /clicked/);
  const t0 = Date.now();
  assert.match(await run("click", open), /error: ref \d+ is from an older look/);
  assert.ok(Date.now() - t0 < 2000, "no 4 s timeout");
});
