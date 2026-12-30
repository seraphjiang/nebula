// The on-call drill, end to end (docs/DRILL.md, docs/superpowers/specs/2026-12-29-oncall-drill-design.md):
//   node scripts/drill.mjs prepare                     seed the incident, boot the throwaway Nebula and the browser driver, print the driver command and the ticket
//   node scripts/drill.mjs finish [--force] [--transcript <file> | --agent-output <subagent jsonl>] [--run <private dir>]   (finish --sweep removes stale drill directories)
//                                                     stop exactly what prepare started, score, check the evidence, write result.md, print the scorecard
// `host` (internal) is the long-lived process prepare starts: it owns the throwaway server and the driver (so the driver lives in the host's pid).
// Secrets and trust: the session cookie exists only in the host's memory. Everything the run needs to find again lives in a private directory under the temp dir
// (`nebula-drill-private-*`, mode 0700, owned by us): handoff.json (port, ticket, pids with their command lines, start time, evidence folder, player directory) and
// the answer key (.key.json, mode 0600). The evidence folder (docs/ux/drill/<date>-r<n>/, writable by the player) holds only run outputs, never anything finish trusts.
// The player works in its own directory (`nebula-drill-player-*`) that holds only the CLI. finish deletes both directories.
import { spawn, execFile } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync, openSync, closeSync, chmodSync, lstatSync, copyFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, resolve, basename, sep, isAbsolute } from "node:path";
import { fileURLToPath } from "node:url";
import { readSteps, pointerFile } from "./drill/steps.mjs";
import { score, auditTranscript, validateKey, ACTION_CAP, COUNTING } from "./drill-score.mjs";
import { checkEvidence, MAX_BYTES } from "./drill-evidence-check.mjs";
import { convertAgentOutput } from "./drill/transcript.mjs";

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, "..");
export const RUNS_ROOT = join(REPO, "docs", "ux", "drill");
/** The ticket of the spec ("The ticket"): nothing about Nebula's pages or terms. */
export const TICKET = "checkout error rate alert fired about 10 minutes ago. Find out what is wrong and which service to look at.";
export const STOP_WAIT_MS = 5000;
export const HOST_WAIT_MS = 15000; // the host closes the browser (video flush) and the server
export const PRIV_PREFIX = "nebula-drill-private-";
export const PLAYER_PREFIX = "nebula-drill-player-";
export const CTL_PREFIX = "nebula-drill-ctl-";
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
 * SIGTERM, wait (the host gets hostWaitMs, the rest waitMs), then SIGKILL (re-verified). A missing pid is fine.
 * @returns {Promise<{ stopped: string[], skipped: string[], gone: string[] }>}
 */
export async function stopRecorded(pids, { readCmdline = procCmdline, kill = process.kill, waitMs = STOP_WAIT_MS, hostWaitMs = HOST_WAIT_MS } = {}) {
  const res = { stopped: [], skipped: [], gone: [] };
  for (const p of pids) {
    const cur = readCmdline(p.pid);
    if (cur === null) { res.gone.push(p.role); continue; }
    if (cur !== p.cmd) { res.skipped.push(`${p.role} (pid ${p.pid} now runs a different command; not signalled)`); continue; }
    try { kill(p.pid, "SIGTERM"); } catch { res.gone.push(p.role); continue; }
    const until = Date.now() + (p.role.startsWith("host") ? hostWaitMs : waitMs);
    while (Date.now() < until && readCmdline(p.pid) === p.cmd) await sleep(50);
    if (readCmdline(p.pid) === p.cmd) { try { kill(p.pid, "SIGKILL"); } catch { /* gone */ } }
    res.stopped.push(p.role);
  }
  return res;
}
const validPids = (h) => (Array.isArray(h?.pids) ? h.pids : []).filter((p) => p && Number.isInteger(p.pid) && p.pid > 0 && typeof p.role === "string" && typeof p.cmd === "string");
const liveOf = (h, readCmdline) => validPids(h).filter((p) => readCmdline(p.pid) !== null && readCmdline(p.pid) === p.cmd);
const waits = (d) => (d.waitMs === undefined ? {} : { waitMs: d.waitMs, hostWaitMs: d.waitMs });

// ---- private directories and the handoff ----
/** A real directory (not a symlink), owned by us, a direct child of the temp root with the given prefix: the only kind of directory finish will delete. */
export function isOwnedDir(p, prefix, tmpRoot) {
  try {
    // the path must already be in normal form: no `..`, `.`, double or trailing slash, so what is checked is what a delete would reach
    if (typeof p !== "string" || !isAbsolute(p) || resolve(p) !== p || resolve(dirname(p)) !== resolve(tmpRoot) || !basename(p).startsWith(prefix)) return false;
    const st = lstatSync(p);
    return st.isDirectory() && !st.isSymbolicLink() && (typeof process.getuid !== "function" || st.uid === process.getuid());
  } catch { return false; }
}
const privDirs = (tmpRoot) => { try { return readdirSync(tmpRoot).filter((n) => n.startsWith(PRIV_PREFIX)).map((n) => join(tmpRoot, n)).filter((p) => isOwnedDir(p, PRIV_PREFIX, tmpRoot)).sort(); } catch { return []; } };
const readHandoff = (privateDir) => { try { return JSON.parse(readFileSync(join(privateDir, HANDOFF), "utf8")); } catch { return null; } };
function writeHandoff(privateDir, h) {
  const tmp = join(privateDir, `.${HANDOFF}.tmp`);
  writeFileSync(tmp, JSON.stringify(h, null, 2), { mode: 0o600 });
  renameSync(tmp, join(privateDir, HANDOFF));
}
/** Refuse a handoff that points anywhere it should not: every path is checked before anything is signalled or deleted. */
function validateHandoff(h, privateDir, d) {
  const bad = (why) => { throw new Error(`refusing a tampered or malformed run record (${why}); nothing was stopped or deleted`); };
  if (!h || typeof h !== "object") bad("not an object");
  if (h.privateDir !== privateDir) bad("privateDir does not match");
  if (typeof h.runDir !== "string" || !resolve(h.runDir).startsWith(resolve(d.runsRoot) + sep)) bad("evidence folder is outside the runs root");
  if (h.playerDir !== undefined && h.playerDir !== null && !isOwnedDir(h.playerDir, PLAYER_PREFIX, d.tmpRoot)) bad("player directory is not a drill directory in the temp dir");
  if (h.ctlDir !== undefined && h.ctlDir !== null && !isOwnedDir(h.ctlDir, CTL_PREFIX, d.tmpRoot)) bad("control directory is not a drill directory in the temp dir");
  if (h.port !== undefined && h.port !== null && !(Number.isInteger(h.port) && h.port > 0 && h.port < 65536)) bad("port");
  if (!Array.isArray(h.pids) || h.pids.some((p) => !p || !Number.isInteger(p.pid) || p.pid <= 0 || typeof p.role !== "string" || typeof p.cmd !== "string")) bad("pids");
  return h;
}
const removeDirs = (h, privateDir) => {
  if (h?.ctlDir && isOwnedDir(h.ctlDir, CTL_PREFIX, dirname(privateDir))) rmSync(h.ctlDir, { recursive: true, force: true });
  if (h?.playerDir && isOwnedDir(h.playerDir, PLAYER_PREFIX, dirname(privateDir))) rmSync(h.playerDir, { recursive: true, force: true });
  rmSync(privateDir, { recursive: true, force: true });
};

function nextRunDir(root, now) {
  const day = now().toISOString().slice(0, 10);
  let used = new Set();
  try { used = new Set(readdirSync(root)); } catch { /* none yet */ }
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
 * Signal handlers are installed first: a SIGTERM or SIGINT at any moment stops the driver, the server and every pid recorded so far (the server pid is recorded
 * the moment it exists, through boot's `onSpawn`), then exits.
 * deps: boot({keyFile, dataEndpoints, onSpawn}), startDriver({baseUrl, cookie, csrf, outDir}), selfPid, readCmdline, endpoints, signals, exit, kill, waitMs.
 */
/** First line of an Error.message only (never the stack), with absolute paths, token-like runs and credential values removed, at most 200 characters. */
export function safeReason(e) {
  const first = String((e && e.message) ?? e ?? "").split(/\r?\n/)[0];
  return first
    .replace(/\b(bearer|token|secret|cookie|password|authorization|key)(\s*[=:]\s*|\s+)\S+/gi, "$1=[redacted]")
    .replace(/(?:\/[\w.@+~-]+){2,}\/?/g, "[path]")
    .replace(/[A-Za-z0-9_\-+=]{24,}/g, "[redacted]")
    .replace(/\s+/g, " ").trim().slice(0, 200) || "unknown error";
}

export async function hostMain({ runDir, privateDir }, deps) {
  const readCmdline = deps.readCmdline ?? procCmdline;
  const sig = deps.signals ?? process, exit = deps.exit ?? ((c) => process.exit(c));
  const self = entryOf(deps.selfPid ?? process.pid, "host (driver)", readCmdline);
  const base = { ...(readHandoff(privateDir) ?? {}), privateDir, runDir, startedAt: (deps.now ?? (() => new Date()))().toISOString(), ticket: TICKET };
  const pids = [self];
  const save = (phase, extra = {}) => writeHandoff(privateDir, { ...base, phase, pids: [...pids], ...extra });
  let boot = null, driver = null, closing = false;
  const stopAll = async () => {
    try { await driver?.stop(); } catch { /* keep going */ }
    try { await boot?.stop(); } catch { /* keep going */ }
    await stopRecorded(pids.filter((p) => p !== self), { readCmdline, kill: deps.kill, ...waits(deps) });
  };
  const onSig = async () => { if (closing) return; closing = true; try { await stopAll(); } finally { exit(0); } };
  sig.once("SIGTERM", onSig);
  sig.once("SIGINT", onSig);
  save("starting");
  try {
    boot = await deps.boot({
      keyFile: join(privateDir, KEY), dataEndpoints: deps.endpoints ?? endpointsFromEnv(),
      onSpawn: (pid) => { if (!pids.some((p) => p.pid === pid)) { pids.push(entryOf(pid, "server", readCmdline)); save("starting"); } },
    });
    driver = await deps.startDriver({ baseUrl: boot.url, cookie: boot.cookie, csrf: boot.csrf, outDir: runDir });
    for (const pid of boot.pids ?? []) if (!pids.some((p) => p.pid === pid)) pids.push(entryOf(pid, "server", readCmdline));
    save("ready", { port: driver.port, ctlDir: driver.ctlDir });
    return { stop: stopAll, port: driver.port };
  } catch (e) {
    await stopAll().catch(() => {});
    pids.length = 0;
    save("failed", { reason: safeReason(e) });
    throw e;
  }
}

async function hostProcess(runDir, privateDir) {
  const { bootDrill } = await import("./drill/env.mjs");
  const { startDriver } = await import("./drill/driver.mjs");
  await hostMain({ runDir, privateDir }, { boot: bootDrill, startDriver });
  setInterval(() => {}, 1 << 30); // stay alive: the driver server keeps the loop busy, this is only a guard
}

// ---- prepare ----
function defaultSeed({ keyOut, noise = false }) {
  return new Promise((res, rej) => {
    execFile("go", ["run", "./cmd/nebula-devdata", "seed-incident", "--key-out", keyOut, ...(noise ? ["--noise"] : [])], { cwd: REPO, timeout: 300_000 }, (err, _out, errOut) => {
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
  const { out, runsRoot, tmpRoot, readCmdline } = deps;
  for (const pd of privDirs(tmpRoot)) {
    const live = liveOf(readHandoff(pd), readCmdline);
    if (live.length) throw new Error(`a previous run still has live processes (${live.map((p) => p.role).join(", ")}); run: node scripts/drill.mjs finish --force`);
  }
  const privateDir = mkdtempSync(join(tmpRoot, PRIV_PREFIX)); // mode 0700
  const playerDir = mkdtempSync(join(tmpRoot, PLAYER_PREFIX));
  const runDir = nextRunDir(runsRoot, deps.now);
  let madeRun = false;
  const abort = async () => {
    const h = readHandoff(privateDir);
    if (h) await stopRecorded(validPids(h), { readCmdline, kill: deps.kill, ...waits(deps) });
    rmSync(privateDir, { recursive: true, force: true });
    rmSync(playerDir, { recursive: true, force: true });
    if (madeRun) rmSync(runDir, { recursive: true, force: true });
  };
  const sig = deps.signals ?? process, exit = deps.exit ?? ((c) => process.exit(c));
  const onSig = () => { abort().catch(() => {}).finally(() => exit(130)); };
  sig.once("SIGINT", onSig);
  sig.once("SIGTERM", onSig);
  try {
    // the player's directory holds the CLI and its one helper, nothing else (no repo, no docs)
    mkdirSync(join(playerDir, "scripts", "drill"), { recursive: true });
    for (const f of ["cli.mjs", "steps.mjs"]) copyFileSync(join(HERE, "drill", f), join(playerDir, "scripts", "drill", f));
    mkdirSync(runDir, { recursive: true });
    madeRun = true;
    const keyOut = join(privateDir, KEY);
    writeHandoff(privateDir, { phase: "preparing", privateDir, runDir, playerDir, startedAt: deps.now().toISOString(), ticket: TICKET, pids: [] });
    await deps.seed({ keyOut, noise: deps.noise === true });
    if (!existsSync(keyOut)) throw new Error("seed-incident wrote no key file");
    chmodSync(keyOut, 0o600);
    validateKey(JSON.parse(readFileSync(keyOut, "utf8")));
    await deps.launchHost({ runDir, privateDir });
    const until = Date.now() + (deps.readyTimeoutMs ?? READY_TIMEOUT_MS);
    for (;;) {
      const h = readHandoff(privateDir);
      if (h?.phase === "ready") break;
      if (h?.phase === "failed") throw new Error("the drill host failed to start" + (typeof h.reason === "string" && h.reason ? ": " + safeReason({ message: h.reason }) : ""));
      if (Date.now() > until) throw new Error("the drill host did not become ready in time");
      await sleep(deps.pollMs ?? 250);
    }
  } catch (e) { await abort(); throw e; }
  finally { sig.removeListener("SIGINT", onSig); sig.removeListener("SIGTERM", onSig); }
  const h = readHandoff(privateDir);
  // a subagent shell cannot keep a cd outside its project: the command carries the absolute path, and the audit accepts exactly that path (the recorded player directory)
  out(`Player directory: ${playerDir}`);
  out(`node ${playerDir}/scripts/drill/cli.mjs ${h.port} <cmd>`);
  out(`Ticket: ${h.ticket}`);
}

/** `finish --sweep`: delete private and player directories whose run has no live process left (a crashed run; its key is lost, so it can no longer be scored). */
export function sweep(deps) {
  const { tmpRoot, readCmdline } = deps;
  let n = 0;
  const referenced = new Set();
  for (const pd of privDirs(tmpRoot)) {
    const h = readHandoff(pd);
    if (h?.playerDir) referenced.add(h.playerDir);
    if (liveOf(h, readCmdline).length) continue;
    if (!h && Date.now() - lstatSync(pd).mtimeMs < 600_000) continue; // a prepare that has just started
    removeDirs(h, pd);
    n++;
  }
  try {
    for (const name of readdirSync(tmpRoot)) {
      const p = join(tmpRoot, name);
      if (name.startsWith(PLAYER_PREFIX) && !referenced.has(p) && isOwnedDir(p, PLAYER_PREFIX, tmpRoot) && Date.now() - lstatSync(p).mtimeMs > 600_000) { rmSync(p, { recursive: true, force: true }); n++; }
    }
  } catch { /* none */ }
  deps.out(`swept ${n} stale drill director${n === 1 ? "y" : "ies"}`);
}

// ---- finish ----
const fmtMs = (ms) => (ms == null ? "none" : `${Math.floor(ms / 60000)}:${String(Math.floor(ms / 1000) % 60).padStart(2, "0")}`);
const TARGET_ACTIONS = 25;
const clip = (s, n) => String(s ?? "").replace(/\s+/g, " ").trim().slice(0, n);
const cell = (s, n) => clip(s, n).replace(/\\/g, "\\\\").replace(/\|/g, "\\|"); // a markdown table cell: player text must not add columns
const folderBytes = (dir) => { let t = 0; const w = (d) => { for (const e of readdirSync(d, { withFileTypes: true })) { const p = join(d, e.name); try { if (e.isDirectory()) w(p); else if (e.isFile()) t += lstatSync(p).size; } catch { /* unreadable */ } } }; try { w(dir); } catch { /* none */ } return t; };

/**
 * The live host leaves a large webm (and a closed-late one can even be cut short). finish re-encodes it into `run.webm` (small, 5 fps) when ffmpeg exists and
 * deletes the original, so the evidence folder fits its budget. Returns one sentence for result.md. Never throws.
 * deps.ffmpeg(input, output) -> Promise<{ ok: boolean, missing?: boolean, reason?: string }> is replaceable for tests.
 */
export const FFMPEG_ARGS = ["-vf", "scale=640:-2,fps=5", "-c:v", "libvpx-vp9", "-crf", "42", "-b:v", "0", "-an"];
const runFfmpeg = (input, output) => new Promise((res) => {
  execFile("ffmpeg", ["-nostdin", "-y", "-v", "error", "-i", input, ...FFMPEG_ARGS, output], { timeout: 300_000 }, (err, _o, errOut) => {
    if (!err) return res({ ok: true });
    res({ ok: false, missing: err.code === "ENOENT", reason: clip(String(errOut || err.message).split("\n")[0], 120) });
  });
});
export async function shrinkVideo(dir, deps = {}) {
  let files = [];
  try { files = readdirSync(dir).filter((n) => n.endsWith(".webm") && n !== "run.webm").map((n) => join(dir, n)).filter((p) => lstatSync(p).isFile()); } catch { /* none */ }
  if (!files.length) return "Video: none was recorded.";
  const size = (p) => lstatSync(p).size;
  const input = files.sort((a, b) => size(b) - size(a))[0];
  const before = size(input);
  const tmpOut = join(dir, ".run-encoding.webm");
  rmSync(tmpOut, { force: true }); // the folder was writable by the player: never encode into something it left behind
  let r;
  try { r = await (deps.ffmpeg ?? runFfmpeg)(input, tmpOut); } catch (e) { r = { ok: false, reason: clip(e?.message, 120) }; }
  if (r.ok && existsSync(tmpOut) && size(tmpOut) > 0) {
    const after = size(tmpOut);
    for (const f of files) rmSync(f, { force: true });
    renameSync(tmpOut, join(dir, "run.webm"));
    return `Video: run.webm, re-encoded from ${(before / 1024).toFixed(0)} KiB to ${(after / 1024).toFixed(0)} KiB (640 px wide, 5 fps).`;
  }
  rmSync(tmpOut, { force: true });
  return r.missing
    ? `Video: NOT re-encoded, ffmpeg is not installed. The original (${(before / 1024).toFixed(0)} KiB) was kept and may exceed the evidence budget; install ffmpeg or delete it before committing.`
    : `Video: NOT re-encoded (${r.reason || "ffmpeg failed"}). The original (${(before / 1024).toFixed(0)} KiB) was kept and may exceed the evidence budget.`;
}

export function renderResult({ name, key, answer, sc, auditLines, auditProblems, evidenceProblems, bytes, steps, forced, videoNote = null }) {
  const audited = auditLines !== null;
  if (!key) sc = { correct: false, parts: {}, firstUsefulMs: null, actions: steps.filter((s) => COUNTING.has(s.action)).length, wrongTurns: "n/a", backtracks: "n/a", hints: 0, deadEnd: !answer, friction: [] };
  const parts = sc.parts;
  const yn = (b) => (b ? "yes" : "NO");
  const hhmm = key ? new Date(key.firstBad).toISOString().slice(11, 16) : "";
  const L = [];
  let verdict;
  if (!key) verdict = "NOT SCORED: key missing, the answer key was not found (the run was stopped and its processes cleaned up)";
  else if (audited && auditProblems.length) verdict = `INVALID: the transcript audit found ${auditProblems.length} problem(s); the run is not a fair measurement`;
  else if (sc.deadEnd || !answer) verdict = `DEAD END: no answer within the caps${forced ? " (stopped with --force)" : ""}; scored as failed`;
  else if (!sc.correct) {
    // partial results read clearly: which parts were right and which were not
    const names = { service: "service", cause: "cause", firstBad: "first bad minute" };
    const right = Object.keys(names).filter((k) => parts[k]), wrong = Object.keys(names).filter((k) => !parts[k]);
    verdict = `FAIL: answer correct on ${right.length} of 3 parts` + (right.length ? ` (${right.map((k) => names[k]).join(", ")})` : "") + `; wrong: ${wrong.map((k) => names[k]).join(", ")}`;
  } else {
    // the verdict rests on correctness, actions and wrong turns; time is reported but is not a criterion (an agent answers in a minute, a person in minutes)
    const slow = [];
    if (sc.actions > TARGET_ACTIONS) slow.push(`${sc.actions} actions (target ${TARGET_ACTIONS})`);
    if (typeof sc.wrongTurns === "number" && sc.wrongTurns > 0) slow.push(`${sc.wrongTurns} wrong turn${sc.wrongTurns === 1 ? "" : "s"} (target 0)`);
    verdict = slow.length ? `PASS WITH FRICTION: answer correct on 3 of 3 parts, but ${slow.join(" and ")}` : `PASS: answer correct on 3 of 3 parts in ${sc.actions} actions, 0 wrong turns`;
  }
  if (!audited) verdict += " (UNAUDITED: isolation was not verified)";
  if (evidenceProblems.length) verdict += " (EVIDENCE PROBLEMS: do not commit this folder)";
  L.push(`# Drill run ${name}`, "", `Verdict: ${verdict}`, "");
  L.push(audited ? `Transcript audit: ${auditLines} line(s) audited, ${auditProblems.length} problem(s).` : "**Transcript audit: NOT RUN.** This run is unaudited: nothing proves the player stayed inside the driver. Do not use it as a baseline.", "");
  L.push("## Scorecard", "", "| measure | value | target (proposal) |", "|---|---|---|");
  L.push(`| correct | ${yn(sc.correct)} | yes |`, `| time to first useful view | ${fmtMs(sc.firstUsefulMs)} | informational: not part of the verdict (calibrate it on the human run) |`, `| actions | ${sc.actions} (cap ${ACTION_CAP}) | ${TARGET_ACTIONS} or fewer |`);
  L.push(`| wrong turns | ${sc.wrongTurns} | 0 |`, `| backtracks | ${sc.backtracks} | 0 |`, `| hints | ${sc.hints} | 0 |`, `| dead end | ${yn(sc.deadEnd)} | no |`, `| evidence size | ${(bytes / 1024).toFixed(0)} KiB of ${MAX_BYTES / 1024} KiB | within budget |`, "");
  L.push("## Answer against the key", "");
  if (!key) L.push(`Key missing: not scored. Answer given: service ${clip(answer?.service, 60) || "(none)"}, cause ${clip(answer?.cause, 120) || "(none)"}, first bad ${answer?.first_bad ?? "(none)"}.`);
  else {
  L.push("| part | given | expected | ok |", "|---|---|---|---|");
  L.push(`| service | ${cell(answer?.service, 60) || "(none)"} | ${key.service} | ${yn(parts.service)} |`);
  L.push(`| cause | ${cell(answer?.cause, 120) || "(none)"} | contains one of: ${key.causeWords.join(", ")} | ${yn(parts.cause)} |`);
  L.push(`| first bad minute (UTC) | ${cell(answer?.first_bad, 40) || "(none)"} | ${hhmm}, within 3 minutes | ${yn(parts.firstBad)} |`);
  }
  L.push("");
  if (key) {
    // the noisy drill (seed-incident --noise): the key is the same, the data also holds decoys. Not scored; the words show whether the player's cause leaned on one.
    const decoys = Array.isArray(key.decoys) ? key.decoys : [];
    L.push(`noise: ${decoys.length ? "on" : "off"}`, "");
    if (decoys.length) {
      const cause = String(answer?.cause ?? "").toLowerCase();
      const hit = [...new Set(decoys.flatMap((d) => (Array.isArray(d.words) ? d.words : []).filter((w) => typeof w === "string" && w && cause.includes(w.toLowerCase()))))];
      L.push(`Decoy words in the cause: ${hit.length ? hit.map((w) => clip(w, 30)).join(", ") : "none"}. A cause that names a decoy still passes the cause check if it also contains a key word (deploy, release, rollout, version, v2.14 are generic); read the cause itself.`, "");
    }
  }
  L.push("## Friction", "");
  if (!sc.friction.length) L.push("None derived.");
  for (const f of sc.friction) {
    const shot = steps.find((s) => s.n === f.n && s.shot)?.shot;
    L.push(`- step ${f.n}, ${f.kind}: ${clip(f.note, 200)}${shot ? ` (${shot})` : ""}`);
  }
  L.push("", "## What the player said when lost or confused", "");
  const said = steps.filter((s) => s.action === "say" && /lost|confus|stuck|can't|cannot|unclear|no idea/i.test(s.saw ?? "")).slice(0, 20);
  if (!said.length) L.push("Nothing flagged.");
  for (const s of said) L.push(`- step ${s.n}: ${clip(s.saw, 200)}`);
  L.push("", "## Audit problems", "");
  if (!audited) L.push("Not run."); else if (!auditProblems.length) L.push("None."); else for (const p of auditProblems) L.push(`- ${p}`);
  L.push("", "## Evidence problems", "");
  if (!evidenceProblems.length) L.push("None."); else for (const p of evidenceProblems) L.push(`- ${p}`);
  L.push("", "Steps, screenshots and the video of the run are in this folder (`steps.jsonl`, `shot-*.jpg`, `run.webm`).");
  if (videoNote) L.push("", videoNote);
  L.push("");
  return { text: L.join("\n"), verdict };
}

export async function finish(deps, { force = false, transcript = null, agentOutput = null, run = null } = {}) {
  const { out, tmpRoot, readCmdline } = deps;
  // everything that can fail on the caller's input fails before any process is touched
  if (transcript && agentOutput) throw new Error("use --transcript or --agent-output, not both");
  const agentRaw = agentOutput ? readFileSync(agentOutput, "utf8") : null;
  let transcriptText = transcript ? readFileSync(transcript, "utf8") : null;
  const pd = run ? resolve(run) : privDirs(tmpRoot).filter((d) => readHandoff(d)).sort((x, y) => String(readHandoff(x).startedAt).localeCompare(String(readHandoff(y).startedAt))).pop();
  if (!pd) throw new Error("no run to finish (no private run directory found); run prepare first");
  if (!isOwnedDir(pd, PRIV_PREFIX, tmpRoot)) throw new Error("refusing a run directory that is not a drill private directory in the temp dir; nothing was stopped or deleted");
  const h = validateHandoff(readHandoff(pd), pd, deps);
  const dir = resolve(h.runDir);
  // the subagent output is converted here, with the player directory recorded in the private handoff (never one the player could name)
  if (agentRaw !== null) transcriptText = convertAgentOutput(agentRaw, { playerDir: h.playerDir ?? undefined });
  const hasAnswer = existsSync(join(dir, "answer.json"));
  const ended = readSteps(dir).some((s) => s.action === "dead_end");
  if (!force && !hasAnswer && !ended) throw new Error("the player has not answered and no cap was hit; wait, or use --force to stop now and score a dead end");

  // stop first, in every case: a missing key must never leave the server running
  const stopped = await stopRecorded(validPids(h), { readCmdline, kill: deps.kill, ...waits(deps) });
  let key = null;
  try { key = JSON.parse(readFileSync(join(pd, KEY), "utf8")); validateKey(key); } catch { key = null; }
  const steps = readSteps(dir);
  let answer = null;
  try { answer = JSON.parse(readFileSync(join(dir, "answer.json"), "utf8")); } catch { /* none */ }
  const sc = key ? score({ steps, answer, key }) : null;
  let auditLines = null, auditProblems = [];
  if (transcriptText !== null) {
    auditLines = transcriptText.split("\n").filter((l) => l.trim()).length;
    auditProblems = auditTranscript(transcriptText, { playerDir: h.playerDir ?? undefined });
  }
  // leftovers of a driver that was killed instead of stopped
  // The pointer file is player-writable, so nothing it says is trusted: the control directory is the one recorded in the private record (already
  // checked by validateHandoff) and is checked again here; the pointer file itself is only unlinked (a file or a symlink, never a directory).
  if (h.ctlDir && isOwnedDir(h.ctlDir, CTL_PREFIX, deps.tmpRoot)) rmSync(h.ctlDir, { recursive: true, force: true });
  if (h.port) {
    try { if (!lstatSync(pointerFile(h.port)).isDirectory()) rmSync(pointerFile(h.port), { force: true }); } catch { /* none */ }
  }

  const name = basename(dir);
  const videoNote = stopped.skipped.length ? null : await shrinkVideo(dir, deps); // only after the host has exited: until then the file may still be written
  const render = (evidenceProblems) => renderResult({ name, key, answer, sc, auditLines, auditProblems, evidenceProblems, bytes: folderBytes(dir), steps, forced: force, videoNote });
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
  out(r.text);
  if (stopped.skipped.length) {
    // keep the record so the survivor can still be found: nothing is deleted
    out("Not signalled: " + stopped.skipped.join("; ") + ". The run record is kept; deal with that process, then run finish again.");
    return { ...r, skipped: stopped.skipped };
  }
  removeDirs(h, pd);
  return { ...r, skipped: [] };
}

// ---- entry ----
export async function run(argv, deps = {}) {
  const d = {
    out: (s) => console.log(s), runsRoot: RUNS_ROOT, readCmdline: procCmdline, now: () => new Date(),
    seed: defaultSeed, launchHost: defaultLaunchHost, tmpRoot: tmpdir(), ...deps,
  };
  const [cmd, ...rest] = argv;
  try {
    if (cmd === "prepare") {
      const bad = rest.filter((a) => a !== "--noise");
      if (bad.length) throw new Error(`prepare: unknown argument ${clip(bad[0], 30)} (the only option is --noise)`);
      await prepare({ ...d, noise: rest.includes("--noise") });
      return 0;
    }
    if (cmd === "setup-person") { // X25.p16-4: the first administrator with only `admin`, on a real server (docs/DRILL.md "Setup person")
      const bad = rest.filter((a) => a !== "--standard");
      if (bad.length) throw new Error(`setup-person: unknown argument ${clip(bad[0], 30)} (the only option is --standard)`);
      const { runSetupPerson } = await import("./drill/setup-person.mjs");
      const r = await runSetupPerson({ level: rest.includes("--standard") ? "standard" : "open", log: d.out });
      d.out(`setup person: ${r.outcome}`);
      return 0;
    }
    if (cmd === "finish") {
      if (rest.includes("--sweep")) { sweep(d); return 0; }
      const o = { force: rest.includes("--force"), transcript: null, agentOutput: null, run: null };
      for (const [flag, k] of [["--transcript", "transcript"], ["--agent-output", "agentOutput"], ["--run", "run"]]) { const i = rest.indexOf(flag); if (i >= 0) { o[k] = rest[i + 1]; if (!o[k]) throw new Error(`${flag} needs a value`); } }
      const r = await finish(d, o);
      return r.skipped.length ? 1 : 0;
    }
    console.error("usage: node scripts/drill.mjs prepare [--noise] | finish [--force] [--transcript <file> | --agent-output <subagent jsonl>] [--run <private dir>] | finish --sweep");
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
