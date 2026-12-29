// The on-call drill, end to end (docs/DRILL.md, docs/superpowers/specs/2026-12-29-oncall-drill-design.md):
//   node scripts/drill.mjs prepare                     seed the incident, boot the throwaway Nebula and the browser driver, print the driver command and the ticket
//   node scripts/drill.mjs finish [--force] [--transcript <file>] [--run <folder>]
//                                                     stop exactly what prepare started, score, check the evidence, write result.md, print the scorecard
// `host` (internal) is the long-lived process prepare starts: it owns the throwaway server and the driver (so the driver lives in the host's pid).
// Secrets: the session cookie exists only in the host's memory. handoff.json (kept in the evidence folder until finish removes it) holds the port, the ticket, the
// pids with their command lines, the start time and the path of a private directory; the answer key lives only in that private directory (mode 0600, outside the
// folder that is scanned and committed) and is deleted by finish.
import { spawn, execFile } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync, openSync, closeSync, chmodSync, lstatSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, resolve, basename } from "node:path";
import { fileURLToPath } from "node:url";
import { readSteps, pointerFile } from "./drill/steps.mjs";
import { score, auditTranscript, validateKey, ACTION_CAP } from "./drill-score.mjs";
import { checkEvidence, MAX_BYTES } from "./drill-evidence-check.mjs";

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, "..");
export const RUNS_ROOT = join(REPO, "docs", "ux", "drill");
/** The ticket of the spec ("The ticket"): nothing about Nebula's pages or terms. */
export const TICKET = "checkout error rate alert fired about 10 minutes ago. Find out what is wrong and which service to look at.";
export const STOP_WAIT_MS = 5000;
const HANDOFF = "handoff.json";
const KEY = ".key.json";
const READY_TIMEOUT_MS = 10 * 60_000;

// ---- processes ----
/** The command line of a live process as one string, or null when it is gone (a zombie has an empty one and counts as gone). */
export function procCmdline(pid) {
  try {
    const s = readFileSync(`/proc/${pid}/cmdline`, "latin1").split("\0").join(" ").trim();
    return s || null;
  } catch { return null; }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const entryOf = (pid, role, readCmdline = procCmdline) => ({ pid, role, cmd: readCmdline(pid) ?? "" });

/**
 * Stop exactly the recorded processes. A pid is signalled only while its command line still equals the recorded one (never by name, never a pid that was recycled).
 * SIGTERM, wait up to STOP_WAIT_MS, then SIGKILL (re-verified). A missing pid is fine.
 * @returns {Promise<{ stopped: string[], skipped: string[], gone: string[] }>}
 */
export async function stopRecorded(pids, { readCmdline = procCmdline, kill = process.kill, waitMs = STOP_WAIT_MS } = {}) {
  const res = { stopped: [], skipped: [], gone: [] };
  for (const p of pids) {
    const cur = readCmdline(p.pid);
    if (cur === null) { res.gone.push(p.role); continue; }
    if (cur !== p.cmd) { res.skipped.push(`${p.role} (pid ${p.pid} now runs a different command; not signalled)`); continue; }
    try { kill(p.pid, "SIGTERM"); } catch { res.gone.push(p.role); continue; }
    const until = Date.now() + waitMs;
    while (Date.now() < until && readCmdline(p.pid) === p.cmd) await sleep(100);
    if (readCmdline(p.pid) === p.cmd) { try { kill(p.pid, "SIGKILL"); } catch { /* gone */ } }
    res.stopped.push(p.role);
  }
  return res;
}
const liveOf = (h, readCmdline) => (h?.pids ?? []).filter((p) => p && Number.isInteger(p.pid) && readCmdline(p.pid) !== null && readCmdline(p.pid) === p.cmd);

// ---- handoff ----
const readHandoff = (dir) => { try { return JSON.parse(readFileSync(join(dir, HANDOFF), "utf8")); } catch { return null; } };
function writeHandoff(dir, h) {
  const tmp = join(dir, `.${HANDOFF}.${process.pid}`);
  writeFileSync(tmp, JSON.stringify(h, null, 2), { mode: 0o600 });
  renameSync(tmp, join(dir, HANDOFF));
}
const runDirs = (root) => { try { return readdirSync(root, { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => join(root, e.name)).sort(); } catch { return []; } };

function nextRunDir(root, now) {
  const day = now().toISOString().slice(0, 10);
  const used = new Set(runDirs(root).map((d) => basename(d)));
  for (let i = 1; ; i++) if (!used.has(`${day}-r${i}`)) return join(root, `${day}-r${i}`);
}

export function endpointsFromEnv(env = process.env) {
  return {
    opensearch: `http://127.0.0.1:${env.NEBULA_DEV_OS_PORT || 19200}`,
    clickhouse: `http://127.0.0.1:${env.NEBULA_DEV_CH_HTTP_PORT || 18123}`,
    prometheus: `http://127.0.0.1:${env.NEBULA_DEV_DRILL_PROM_PORT || 19091}`,
  };
}

// ---- host (the long-lived process) ----
/**
 * Boot the throwaway Nebula and start the driver, and record the handoff. Returns once ready; `stop()` tears both down.
 * deps: boot({keyFile, dataEndpoints}), startDriver({baseUrl, cookie, outDir}), selfPid, readCmdline, endpoints.
 */
export async function hostMain({ runDir, privateDir }, deps) {
  const readCmdline = deps.readCmdline ?? procCmdline;
  const self = entryOf(deps.selfPid ?? process.pid, "host (driver)", readCmdline);
  const base = { privateDir, startedAt: (deps.now ?? (() => new Date()))().toISOString(), ticket: TICKET };
  writeHandoff(runDir, { ...base, phase: "starting", pids: [self] });
  let boot = null, driver = null;
  const stop = async () => { try { await driver?.stop(); } finally { await boot?.stop(); } };
  try {
    boot = await deps.boot({ keyFile: join(privateDir, KEY), dataEndpoints: deps.endpoints ?? endpointsFromEnv() });
    driver = await deps.startDriver({ baseUrl: boot.url, cookie: boot.cookie, outDir: runDir });
    const pids = [self, ...(boot.pids ?? []).map((p) => entryOf(p, "server", readCmdline))];
    writeHandoff(runDir, { ...base, phase: "ready", port: driver.port, pids });
    return { stop, port: driver.port };
  } catch (e) {
    await stop().catch(() => {});
    writeHandoff(runDir, { ...base, phase: "failed", pids: [] });
    throw e;
  }
}

async function hostProcess(runDir, privateDir) {
  const { bootDrill } = await import("./drill/env.mjs");
  const { startDriver } = await import("./drill/driver.mjs");
  const host = await hostMain({ runDir, privateDir }, { boot: bootDrill, startDriver });
  let closing = false;
  const down = async () => { if (closing) return; closing = true; try { await host.stop(); } finally { process.exit(0); } };
  process.on("SIGTERM", down);
  process.on("SIGINT", down);
  setInterval(() => {}, 1 << 30); // stay alive: the driver server keeps the loop busy, this is only a guard
}

// ---- prepare ----
function defaultSeed({ keyOut }) {
  return new Promise((res, rej) => {
    execFile("go", ["run", "./cmd/nebula-devdata", "seed-incident", "--key-out", keyOut], { cwd: REPO, timeout: 300_000 }, (err, _out, errOut) => {
      if (err) rej(new Error("seed-incident failed (is the dev data stack up? see docs/DRILL.md): " + String(errOut || err.message).trim().split("\n").slice(-4).join(" | ").slice(0, 400)));
      else res();
    });
  });
}
function defaultLaunchHost({ runDir, privateDir }) {
  const log = openSync(join(privateDir, "host.log"), "a", 0o600);
  const child = spawn(process.execPath, [join(HERE, "drill.mjs"), "host", runDir, privateDir], { cwd: REPO, detached: true, stdio: ["ignore", log, log] });
  child.unref();
  closeSync(log);
}

export async function prepare(deps) {
  const { out, runsRoot, readCmdline } = deps;
  for (const d of runDirs(runsRoot)) {
    const live = liveOf(readHandoff(d), readCmdline);
    if (live.length) throw new Error(`a previous run (${basename(d)}) still has live processes (${live.map((p) => p.role).join(", ")}); run: node scripts/drill.mjs finish --force --run docs/ux/drill/${basename(d)}`);
  }
  const privateDir = mkdtempSync(join(tmpdir(), "nebula-drill-private-")); // mode 0700
  const runDir = nextRunDir(runsRoot, deps.now);
  mkdirSync(runDir, { recursive: true });
  const fail = async (e) => {
    const h = readHandoff(runDir);
    if (h) await stopRecorded(h.pids ?? [], { readCmdline, kill: deps.kill, waitMs: deps.waitMs });
    rmSync(privateDir, { recursive: true, force: true });
    rmSync(join(runDir, HANDOFF), { force: true });
    throw e;
  };
  try {
    const keyOut = join(privateDir, KEY);
    await deps.seed({ keyOut });
    if (!existsSync(keyOut)) throw new Error("seed-incident wrote no key file");
    chmodSync(keyOut, 0o600);
    validateKey(JSON.parse(readFileSync(keyOut, "utf8")));
    await deps.launchHost({ runDir, privateDir });
    const until = Date.now() + (deps.readyTimeoutMs ?? READY_TIMEOUT_MS);
    for (;;) {
      const h = readHandoff(runDir);
      if (h?.phase === "ready") break;
      if (h?.phase === "failed") throw new Error("the drill host failed to start" + hostLogTail(privateDir));
      if (Date.now() > until) throw new Error("the drill host did not become ready in time" + hostLogTail(privateDir));
      await sleep(deps.pollMs ?? 250);
    }
  } catch (e) { return fail(e); }
  const h = readHandoff(runDir);
  out(`node scripts/drill/cli.mjs ${h.port} <cmd>`);
  out(`Ticket: ${h.ticket}`);
}
function hostLogTail(privateDir) {
  try { return ": " + readFileSync(join(privateDir, "host.log"), "utf8").trim().split("\n").slice(-3).join(" | ").slice(0, 300); } catch { return ""; }
}

// ---- finish ----
const fmtMs = (ms) => (ms == null ? "none" : `${Math.floor(ms / 60000)}:${String(Math.floor(ms / 1000) % 60).padStart(2, "0")}`);
const clip = (s, n) => String(s ?? "").replace(/\s+/g, " ").trim().slice(0, n);
const folderBytes = (dir) => { let t = 0; const w = (d) => { for (const e of readdirSync(d, { withFileTypes: true })) { const p = join(d, e.name); try { if (e.isDirectory()) w(p); else if (e.isFile()) t += lstatSync(p).size; } catch { /* unreadable */ } } }; try { w(dir); } catch { /* none */ } return t; };

export function renderResult({ name, key, answer, sc, auditLines, auditProblems, evidenceProblems, bytes, steps, forced }) {
  const audited = auditLines !== null;
  const parts = sc.parts;
  const yn = (b) => (b ? "yes" : "NO");
  const hhmm = new Date(key.firstBad).toISOString().slice(11, 16);
  const L = [];
  let verdict;
  if (audited && auditProblems.length) verdict = `INVALID: the transcript audit found ${auditProblems.length} problem(s); the run is not a fair measurement`;
  else if (sc.deadEnd || !answer) verdict = `DEAD END: no answer within the caps${forced ? " (stopped with --force)" : ""}; scored as failed`;
  else if (!sc.correct) verdict = "FAIL: the answer is wrong";
  else verdict = `PASS: correct answer in ${sc.actions} actions, first useful view at ${fmtMs(sc.firstUsefulMs)}`;
  if (!audited) verdict += " (UNAUDITED: isolation was not verified)";
  if (evidenceProblems.length) verdict += " (EVIDENCE PROBLEMS: do not commit this folder)";
  L.push(`# Drill run ${name}`, "", `Verdict: ${verdict}`, "");
  L.push(audited ? `Transcript audit: ${auditLines} line(s) audited, ${auditProblems.length} problem(s).` : "**Transcript audit: NOT RUN.** This run is unaudited: nothing proves the player stayed inside the driver. Do not use it as a baseline.", "");
  L.push("## Scorecard", "", "| measure | value | target (proposal) |", "|---|---|---|");
  L.push(`| correct | ${yn(sc.correct)} | yes |`, `| time to first useful view | ${fmtMs(sc.firstUsefulMs)} | under 5:00 for the whole cause |`, `| actions | ${sc.actions} (cap ${ACTION_CAP}) | under 25 |`);
  L.push(`| wrong turns | ${sc.wrongTurns} | 0 |`, `| backtracks | ${sc.backtracks} | 0 |`, `| hints | ${sc.hints} | 0 |`, `| dead end | ${yn(sc.deadEnd)} | no |`, `| evidence size | ${(bytes / 1024).toFixed(0)} KiB of ${MAX_BYTES / 1024} KiB | within budget |`, "");
  L.push("## Answer against the key", "", "| part | given | expected | ok |", "|---|---|---|---|");
  L.push(`| service | ${clip(answer?.service, 60) || "(none)"} | ${key.service} | ${yn(parts.service)} |`);
  L.push(`| cause | ${clip(answer?.cause, 120) || "(none)"} | contains one of: ${key.causeWords.join(", ")} | ${yn(parts.cause)} |`);
  L.push(`| first bad minute (UTC) | ${answer?.first_bad ?? "(none)"} | ${hhmm}, within 3 minutes | ${yn(parts.firstBad)} |`, "");
  L.push("## Friction", "");
  if (!sc.friction.length) L.push("None derived.");
  for (const f of sc.friction) {
    const shot = steps.find((s) => s.n === f.n && s.shot)?.shot;
    L.push(`- step ${f.n}, ${f.kind}: ${clip(f.note, 200)}${shot ? ` (${shot})` : ""}`);
  }
  L.push("", "## What the player said (lost, confused, expected)", "");
  const said = steps.filter((s) => s.action === "say" && /lost|confus|stuck|expect|can't|cannot|where|unclear|no idea|hard/i.test(s.saw ?? "")).slice(0, 20);
  if (!said.length) L.push("Nothing flagged.");
  for (const s of said) L.push(`- step ${s.n}: ${clip(s.saw, 200)}`);
  L.push("", "## Audit problems", "");
  if (!audited) L.push("Not run."); else if (!auditProblems.length) L.push("None."); else for (const p of auditProblems) L.push(`- ${p}`);
  L.push("", "## Evidence problems", "");
  if (!evidenceProblems.length) L.push("None."); else for (const p of evidenceProblems) L.push(`- ${p}`);
  L.push("", "Steps, screenshots and the video of the run are in this folder (`steps.jsonl`, `shot-*.jpg`, `*.webm`).", "");
  return { text: L.join("\n"), verdict };
}

export async function finish(deps, { force = false, transcript = null, run = null } = {}) {
  const { out, runsRoot, readCmdline } = deps;
  const dir = run ? resolve(run) : runDirs(runsRoot).reverse().find((d) => existsSync(join(d, HANDOFF)));
  if (!dir || !existsSync(join(dir, HANDOFF))) throw new Error("no run to finish (no handoff.json found); run prepare first");
  const h = readHandoff(dir);
  if (!h) throw new Error("handoff.json is unreadable");
  const hasAnswer = existsSync(join(dir, "answer.json"));
  const ended = readSteps(dir).some((s) => s.action === "dead_end");
  if (!force && !hasAnswer && !ended) throw new Error("the player has not answered and no cap was hit; wait, or use --force to stop now and score a dead end");

  // the key first: it is needed for scoring and lives in the private dir that is deleted below
  let key;
  try { key = JSON.parse(readFileSync(join(h.privateDir, KEY), "utf8")); validateKey(key); }
  catch (e) { throw new Error("cannot read the answer key from the private directory (" + e.message + "); the processes are left running so nothing is lost"); }

  const stopped = await stopRecorded(h.pids ?? [], { readCmdline, kill: deps.kill, waitMs: deps.waitMs });
  const steps = readSteps(dir);
  let answer = null;
  try { answer = JSON.parse(readFileSync(join(dir, "answer.json"), "utf8")); } catch { /* none */ }
  const sc = score({ steps, answer, key });
  let auditLines = null, auditProblems = [];
  if (transcript) {
    const text = readFileSync(transcript, "utf8");
    auditLines = text.split("\n").filter((l) => l.trim()).length;
    auditProblems = auditTranscript(text);
  }
  // leftovers of a driver that was killed instead of stopped
  if (h.port) {
    try { const ctl = readFileSync(pointerFile(h.port), "utf8"); if (ctl.startsWith(join(tmpdir(), "nebula-drill-ctl-"))) rmSync(ctl, { recursive: true, force: true }); } catch { /* none */ }
    rmSync(pointerFile(h.port), { force: true });
  }
  rmSync(join(dir, HANDOFF), { force: true });
  rmSync(h.privateDir, { recursive: true, force: true });

  const name = basename(dir);
  const render = (evidenceProblems) => renderResult({ name, key, answer, sc, auditLines, auditProblems, evidenceProblems, bytes: folderBytes(dir), steps, forced: force });
  let evidenceProblems = [];
  let r = render(evidenceProblems);
  writeFileSync(join(dir, "result.md"), r.text);
  for (let i = 0; i < 2; i++) {
    const c = checkEvidence(dir, {});
    if (c.problems.join("\n") === evidenceProblems.join("\n")) break;
    evidenceProblems = c.problems;
    r = render(evidenceProblems);
    writeFileSync(join(dir, "result.md"), r.text);
  }
  const bad = [...stopped.skipped];
  out(r.text);
  if (bad.length) out("Not signalled: " + bad.join("; "));
  return r;
}

// ---- entry ----
export async function run(argv, deps = {}) {
  const d = {
    out: (s) => console.log(s), runsRoot: RUNS_ROOT, readCmdline: procCmdline, now: () => new Date(),
    seed: defaultSeed, launchHost: defaultLaunchHost, ...deps,
  };
  const [cmd, ...rest] = argv;
  try {
    if (cmd === "prepare") { await prepare(d); return 0; }
    if (cmd === "finish") {
      const o = { force: rest.includes("--force"), transcript: null, run: null };
      for (const [flag, k] of [["--transcript", "transcript"], ["--run", "run"]]) { const i = rest.indexOf(flag); if (i >= 0) { o[k] = rest[i + 1]; if (!o[k]) throw new Error(`${flag} needs a value`); } }
      await finish(d, o);
      return 0;
    }
    console.error("usage: node scripts/drill.mjs prepare | finish [--force] [--transcript <file>] [--run <folder>]");
    return 2;
  } catch (e) {
    console.error("drill: " + e.message);
    return 1;
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (process.argv[2] === "host") hostProcess(process.argv[3], process.argv[4]).catch((e) => { console.error("drill host: " + e.message); process.exit(1); });
  else process.exit(await run(process.argv.slice(2)));
}
