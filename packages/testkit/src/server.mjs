// Start the real nebula binary on an ephemeral loopback port, in test mode, with the extension(s) under test in its
// extension directory. Nothing here touches the network beyond 127.0.0.1.
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, cpSync, rmSync, existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { delimiter, join, resolve, dirname, basename } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { loginAs, installAndApprove as install } from "./auth.mjs";

const here = dirname(fileURLToPath(import.meta.url));

/** The nebula repository root when the kit runs inside it (go.mod plus cmd/nebula), else "". */
export function repoRoot(from = process.cwd()) {
  for (const start of [from, here]) {
    let d = resolve(start);
    for (;;) {
      if (existsSync(join(d, "go.mod")) && existsSync(join(d, "cmd/nebula")) && existsSync(join(d, "scripts/build.mjs"))) return d;
      const up = dirname(d);
      if (up === d) break;
      d = up;
    }
  }
  return "";
}

export const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});

let built; // one build per process
/**
 * Which binary to run: opts.bin, NEBULA_BIN or NEBULA_UI_BIN; else, inside the nebula repository, a fresh build (shell
 * and binary, once per process); else `nebula` on PATH.
 */
export async function resolveBinary(bin) {
  bin ||= process.env.NEBULA_BIN || process.env.NEBULA_UI_BIN;
  if (bin) {
    if (!existsSync(bin)) throw new Error(`testkit: nebula binary not found at ${bin}`);
    return resolve(bin);
  }
  const root = repoRoot();
  if (root) {
    built ??= (async () => {
      const { buildShell } = await import(pathToFileURL(join(root, "scripts/build.mjs")).href);
      await buildShell(root);
      const dir = mkdtempSync(join(tmpdir(), "nebula-testkit-bin-"));
      const out = join(dir, "nebula");
      execFileSync("go", ["build", "-o", out, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
      process.once("exit", () => rmSync(dir, { recursive: true, force: true }));
      process.env.NEBULA_BIN = out; // later calls, and child processes (a nested `nebula ext test`), reuse it
      return out;
    })();
    return built;
  }
  for (const d of (process.env.PATH || "").split(delimiter)) {
    const p = join(d, "nebula");
    if (d && existsSync(p)) return p;
  }
  throw new Error("testkit: no nebula binary. Set NEBULA_BIN, put `nebula` on PATH, or run inside the nebula repository.");
}

const isExtDir = (d) => existsSync(join(d, "nebula.json"));
function manifestOf(dir) { return JSON.parse(readFileSync(join(dir, "nebula.json"), "utf8")); }

/** Copy one extension directory into the server's extension directory (under its own name). */
function place(src, extDir) {
  const s = resolve(src);
  if (isExtDir(s)) { cpSync(s, join(extDir, basename(s)), { recursive: true }); return [manifestOf(s).id]; }
  if (!existsSync(s) || !statSync(s).isDirectory()) throw new Error(`testkit: extensionDir ${src} is not a directory`);
  const ids = [];
  for (const n of readdirSync(s)) { // a directory of extensions
    const c = join(s, n);
    if (statSync(c).isDirectory() && isExtDir(c)) { cpSync(c, join(extDir, n), { recursive: true }); ids.push(manifestOf(c).id); }
  }
  if (!ids.length) throw new Error(`testkit: ${src} has no nebula.json, and no sub directory with one`);
  return ids;
}

/**
 * Start a server. What goes into its extension directory:
 *   extensions    ids of directories under extensions/ of the nebula repository (built first, in-repo only)
 *   extensionDir  a directory holding nebula.json (one extension) or sub directories that do (several); already built
 *   package       a .nebulaext file (tar.gz, see `nebula ext pack`), unpacked with `tar`
 * With none of them the server runs vanilla: no extensions at all.
 * Other options: bin, basePath, args (flags, or a function of {port,url,origin}), env, testMode (default true).
 * Returns { url, dir, extDir, bin, testMode, ids, logs(), stdout(), loginAs(role, tenant), installAndApprove(id, opts), stop() }.
 */
export async function startServer({ extensions = [], extensionDir, package: pkg, bin, basePath = "", args = [], env = {}, testMode = true } = {}) {
  bin = await resolveBinary(bin);
  const dir = mkdtempSync(join(tmpdir(), "nebula-testkit-"));
  const extDir = join(dir, "extensions");
  mkdirSync(extDir, { recursive: true });
  const ids = [];
  if (extensions.length) {
    const root = repoRoot();
    if (!root) throw new Error("testkit: `extensions` names extensions of the nebula repository; use extensionDir or package elsewhere");
    const { buildExt } = await import(pathToFileURL(join(root, "scripts/build.mjs")).href);
    for (const id of extensions) {
      await buildExt(`extensions/${id}`, root);
      ids.push(...place(join(root, "extensions", id), extDir));
    }
  }
  if (extensionDir) for (const d of [].concat(extensionDir)) ids.push(...place(d, extDir));
  if (pkg) {
    for (const p of [].concat(pkg)) {
      const into = mkdtempSync(join(dir, "pkg-"));
      execFileSync("tar", ["-xzf", resolve(p), "-C", into]);
      rmSync(join(into, ".nebulaext"), { recursive: true, force: true }); // the hash list is for `nebula ext verify`
      ids.push(...place(into, extDir));
    }
  }
  const port = await freePort();
  const origin = `http://127.0.0.1:${port}`;
  const url = origin + basePath;
  const extra = typeof args === "function" ? args({ port, url, origin }) : args;
  const full = ["serve", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--db", join(dir, "nebula.db"), "--allow-unsigned", ...(basePath ? ["--base-path", basePath] : []), ...extra];
  const childEnv = { ...process.env, ...env };
  // The testkit installs deliberately bad extensions to see them caught; the install scan only warns here (`nebula ext scan` is the gate).
  childEnv.NEBULA_EXTENSIONS_SCAN_MODE ||= "warn";
  childEnv.NEBULA_DEV_LOCAL_ONLY = "1"; // the kit binds 127.0.0.1 only; dev and test starts need this statement (R56-01)
  if (testMode) childEnv.NEBULA_TEST_MODE = "1"; else delete childEnv.NEBULA_TEST_MODE;
  const p = spawn(bin, full, { stdio: ["ignore", "pipe", "pipe"], env: childEnv });
  let log = "", out = "";
  p.stdout.on("data", (d) => (out += d));
  p.stderr.on("data", (d) => (log += d));
  const stop = async () => {
    if (p.exitCode === null && p.signalCode === null) { p.kill("SIGTERM"); await new Promise((r) => p.once("exit", r)); }
    rmSync(dir, { recursive: true, force: true });
  };
  for (let i = 0; ; i++) {
    try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
    if (i > 600 || p.exitCode !== null) { await stop(); throw new Error("testkit: server did not start: " + log.slice(-2000)); }
    await new Promise((r) => setTimeout(r, 100));
  }
  const server = { url, origin, basePath, dir, extDir, bin, testMode, ids, pid: p.pid, logs: () => log, stdout: () => out, stop };
  server.loginAs = (role, tenant) => loginAs(server, role, tenant);
  server.installAndApprove = (id, opts) => install(server, id, opts);
  return server;
}
