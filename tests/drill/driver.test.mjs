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
const exec = promisify(execFile);
import { startDriver } from "../../scripts/drill/driver.mjs";
import { readSteps } from "../../scripts/drill/steps.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const cli = join(here, "../../scripts/drill/cli.mjs");
const SECRET = "s3cr3t-cookie-value-XYZ123";
let web, base, dirs = [], drivers = [];

before(async () => {
  const html = readFileSync(join(here, "fixture.html"));
  web = createServer((req, res) => { res.writeHead(200, { "Content-Type": "text/html" }); res.end(html); });
  await new Promise((r) => web.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${web.address().port}/`;
});
after(async () => {
  for (const d of drivers) await d.stop();
  await new Promise((r) => web.close(r));
  for (const d of dirs) rmSync(d, { recursive: true, force: true });
});

async function boot(opts = {}) {
  const outDir = mkdtempSync(join(tmpdir(), "drill-drv-"));
  dirs.push(outDir);
  const d = await startDriver({ baseUrl: base, cookie: { name: "sess", value: SECRET }, outDir, ...opts });
  drivers.push(d);
  // async: the driver lives in this process, so a blocking child call would deadlock it
  const run = async (...args) => (await exec("node", [cli, String(d.port), ...args], { env: { ...process.env, DRILL_OUT: outDir } })).stdout.trim();
  return { d, outDir, run };
}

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

test("click by ref changes the page and logs a step", async () => {
  const { outDir, run } = await boot();
  const ref = (await run("look")).match(/(\d+)\. \[button\] Open list/)[1];
  assert.match(await run("click", ref), /clicked/);
  assert.match(await run("look"), /Alert list opened/);
  const steps = readSteps(outDir);
  const c = steps.find((s) => s.action === "click");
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
  const wrong = readSteps(outDir).filter((s) => s.wrong);
  assert.equal(wrong.length, 2);
  assert.match(await run("look"), /Fixture shop/); // still alive
});

test('the cap ends the run (action 61 returns "run ended")', async () => {
  const { outDir, run } = await boot({ capActions: 60 });
  for (let i = 1; i <= 60; i++) assert.notEqual(await run("key", "Shift"), "run ended", `action ${i}`);
  assert.equal(await run("look"), "run ended"); // action 61
  assert.equal(await run("answer", "service=a", "cause=deploy", "first_bad=10:00"), "run ended");
  assert.ok(!existsSync(join(outDir, "answer.json")));
  assert.ok(readSteps(outDir).some((s) => s.action === "dead_end"));
});

test("answer with a missing field is refused and is not final", async () => {
  const { outDir, run } = await boot();
  assert.match(await run("answer", "service=payments", "cause=bad deploy"), /refused.*first_bad/);
  assert.match(await run("answer", "service=payments", "cause=bad deploy", "first_bad=late"), /refused.*HH:MM/);
  assert.ok(!existsSync(join(outDir, "answer.json")));
  assert.match(await run("look"), /Fixture shop/); // run continues
  assert.match(await run("answer", "service=payments", "cause=bad", "deploy", "first_bad=14:07"), /recorded/);
  const a = JSON.parse(readFileSync(join(outDir, "answer.json"), "utf8"));
  assert.deepEqual([a.service, a.cause, a.first_bad], ["payments", "bad deploy", "14:07"]);
  assert.equal(await run("look"), "run ended");
});

test("the log never contains the cookie value and the player cannot leave the origin", async () => {
  const { outDir, run } = await boot();
  await run("look");
  await run("say", `my cookie is ${SECRET}`);
  await run("click", "Leave site");
  assert.match(await run("look"), /Fixture shop|chrome-error|title/); // navigation to another origin was aborted
  const all = readdirSync(outDir).filter((f) => /\.(jsonl|json|txt)$/.test(f)).map((f) => readFileSync(join(outDir, f), "utf8")).join("\n");
  assert.ok(all.includes("steps") || all.length > 0);
  assert.ok(!all.includes(SECRET));
  assert.ok(!/example\.invalid/.test((await run("look")).split("path:")[1].split("\n")[0]));
});

test("the control port rejects a request without the token, and ports are freed after stop", async () => {
  const { d, outDir } = await boot();
  const r = await fetch(`http://127.0.0.1:${d.port}/cmd`, { method: "POST", body: JSON.stringify({ cmd: "look", args: [] }) });
  assert.equal(r.status, 401);
  const r2 = await fetch(`http://127.0.0.1:${d.port}/cmd`, { method: "POST", headers: { "x-drill-token": "wrong" }, body: "{}" });
  assert.equal(r2.status, 401);
  assert.equal(statSync(join(outDir, ".control-token")).mode & 0o777, 0o600);
  await d.stop();
  await assert.rejects(fetch(`http://127.0.0.1:${d.port}/cmd`, { method: "POST" }));
});
