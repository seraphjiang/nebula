// Build and launch the real nebula binary on an ephemeral loopback port. Used by the global setup and by tests
// that need a second server (OIDC, remote-mode self test).
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, cpSync, rmSync, statSync, readdirSync, readFileSync, existsSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { root } from "./env.mjs";
import { buildShell, buildExt } from "../../scripts/build.mjs";

export const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});

/** Ids (directory names under extensions/) of the required core extensions: manifest `coreExtension: true`. */
export function coreExtensions() {
  const base = join(root, "extensions");
  return readdirSync(base).filter((d) => {
    const f = join(base, d, "nebula.json");
    return existsSync(f) && JSON.parse(readFileSync(f, "utf8")).coreExtension === true;
  });
}

/** A cross-process lock per extension (an atomic mkdir in the temp dir); stale locks older than two minutes are taken over. */
async function buildLock(id) {
  const lock = join(tmpdir(), `nebula-ui-build-${id}.lock`);
  for (let i = 0; ; i++) {
    try { mkdirSync(lock); return () => rmSync(lock, { recursive: true, force: true }); } catch (e) {
      if (e.code !== "EEXIST") throw e;
      try { if (Date.now() - statSync(lock).mtimeMs > 120000) rmSync(lock, { recursive: true, force: true }); } catch { /* released meanwhile */ }
      if (i > 1200) throw new Error("timed out waiting for the build lock of " + id);
      await new Promise((r) => setTimeout(r, 100));
    }
  }
}

/**
 * Copy an extension directory into the server's registry and check the copy is whole: nebula.json parses and the web entry it names exists.
 * The server scans that directory once at start and skips a directory without a readable nebula.json without a word (manifest.Scan), so a copy
 * taken while something else rewrote the source tree (a merge, a rebuild on a loaded box) made `install nebula.x` fail later with 404 "not in any
 * registry" (flake-22). A bad copy is redone; a source that stays bad is an error that names the file.
 */
export async function copyComplete(src, dst, attempts = 20) {
  let why = "";
  for (let i = 0; i < attempts; i++) {
    cpSync(src, dst, { recursive: true, force: true });
    try {
      const m = JSON.parse(readFileSync(join(dst, "nebula.json"), "utf8"));
      const entry = m.web && m.web.entry;
      if (entry && !existsSync(join(dst, entry))) throw new Error("web entry " + entry + " is missing");
      return;
    } catch (e) { why = e.message; }
    await new Promise((r) => setTimeout(r, 100 * (i + 1)));
  }
  throw new Error(`the copy of ${src} stayed incomplete: ${why}`);
}

/** Build the shell (embedded into the binary) and the binary. NEBULA_BIN skips the build and uses that binary. `signal` (an AbortSignal) stops the Go build when aborted:
 * the build runs as an asynchronous child, so a caller that is told to stop (a SIGTERM) can stop it instead of waiting for it (R121-02). */
export async function buildBinary(dir, { signal } = {}) {
  if (process.env.NEBULA_BIN) return process.env.NEBULA_BIN;
  await buildShell();
  if (signal?.aborted) throw new Error("the build was stopped");
  const bin = join(dir, "nebula");
  await new Promise((resolve, reject) => {
    const c = spawn("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit", signal });
    let stopped = false;
    c.once("error", (e) => { if (e.name === "AbortError") stopped = true; else reject(e); });
    // settle only when the child has exited, so a caller that removes the output directory afterwards never races a build that is still writing into it
    c.once("exit", (code, sig) => (stopped ? reject(new Error("the build was stopped")) : code === 0 ? resolve() : reject(new Error(`go build failed (${sig ?? "exit " + code})`))));
  });
  return bin;
}

/**
 * Start `nebula serve`. Options: bin (default NEBULA_UI_BIN), basePath, args (extra flags, or a function of {port,url,origin} returning them), env (extra
 * environment), testMode (default true: sets NEBULA_TEST_MODE=1), extensions (ids of directories under
 * extensions/ to copy and prebuild into the server's registry). The required core extensions (coreExtensions()) are always added to the
 * registry, so installCoreExtensions() can install them; `core: false` leaves them out. `fixtures` are absolute paths of ready-made extension
 * directories (no build) copied into the registry as they are, for test extensions that must not live under extensions/.
 */
export async function startServer(opts = {}) {
  // The harness picks a free port, releases it and starts the server on it: a parallel worker can take that port in between, and the server then
  // exits with "address already in use". That is a race of the harness, not of the server: start again on a new port (up to three times).
  for (let attempt = 0; ; attempt++) {
    try { return await startServerOnce(opts); }
    catch (e) { if (attempt >= 2 || !/address already in use/.test(String(e && e.message))) throw e; }
  }
}

/** X25.p28-4: a fixture that is hostile on purpose (page-sbx-hostile, viz-sbx-hostile) is refused by the install scan, so a server that holds one starts with the scan in warn mode unless the caller chose a mode. */
export function fixtureEnv(fixtures, env = {}) {
  const hostile = fixtures.some((f) => /sbx-hostile/.test(basename(f)));
  return hostile && env.NEBULA_EXTENSIONS_SCAN_MODE === undefined ? { ...env, NEBULA_EXTENSIONS_SCAN_MODE: "warn" } : env;
}
async function startServerOnce({ bin = process.env.NEBULA_UI_BIN, basePath = "", args = [], env = {}, testMode = true, extensions = [], core = true, fixtures = [], isolateEnv = false, onSpawn = null } = {}) {
  if (!bin) throw new Error("startServer: no binary (the global setup sets NEBULA_UI_BIN)");
  const dir = mkdtempSync(join(tmpdir(), "nebula-ui-"));
  let p = null;
  try {
    const extDir = join(dir, "extensions");
    mkdirSync(extDir, { recursive: true });
    const ids = [...new Set([...(core ? coreExtensions() : []), ...extensions])];
    for (const id of ids) {
      // Specs run in parallel workers and several build the same extension in the source tree: build and copy under a lock, so nobody copies a half written bundle.
      const release = await buildLock(id);
      try {
        await buildExt(`extensions/${id}`, root);
        await copyComplete(join(root, "extensions", id), join(extDir, id));
      } finally { release(); }
    }
    for (const f of fixtures) cpSync(f, join(extDir, basename(f)), { recursive: true });
    const port = await freePort();
    const url = `http://127.0.0.1:${port}${basePath}`;
    const extra = typeof args === "function" ? args({ port, url, origin: `http://127.0.0.1:${port}` }) : args; // a function when flags need the URL (OIDC redirect)
    const full = ["serve", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--db", join(dir, "nebula.db"), "--allow-unsigned", ...(basePath ? ["--base-path", basePath] : []), ...extra];
    let log = "", out = "", bootMs = 0;
    // isolateEnv: the child gets a short allowlist of the parent's environment instead of all of it (a server that a hostile client may reach must not hold the parent's secrets)
    const base = isolateEnv ? Object.fromEntries(["PATH", "LANG", "LC_ALL", "TZ", "TMPDIR"].filter((k) => process.env[k] !== undefined).map((k) => [k, process.env[k]])) : process.env;
    /** Start the process (again): `tm` is the test mode of this run. */
    const launch = async (tm, over = {}) => {
      const childEnv = { ...base, ...fixtureEnv(fixtures, env), ...over };
      for (const [k, v] of Object.entries(over)) if (v === null) delete childEnv[k]; // null drops a variable for this run
      childEnv.NEBULA_DEV_LOCAL_ONLY = "1"; // the harness binds 127.0.0.1 only; needed with a base path or proxy auth (R49-03b)
      if (tm) childEnv.NEBULA_TEST_MODE = "1"; else delete childEnv.NEBULA_TEST_MODE;
      const t0 = performance.now(); // X2: boot time is spawn until /healthz answers
      p = spawn(bin, full, { stdio: ["ignore", "pipe", "pipe"], env: childEnv });
      if (onSpawn && p.pid) onSpawn(p.pid); // the caller records the pid at once (a caller that is stopped while the server boots can still stop it)
      p.stdout.on("data", (d) => (out += d)); // the auth module prints its one-time setup token here
      p.stderr.on("data", (d) => (log += d));
      for (let i = 0; ; i++) {
        try { if ((await fetch(url + "/healthz")).ok) { bootMs = performance.now() - t0; break; } } catch { /* not up yet */ }
        // up to 60 s (it was 15): a cold start takes 10 s or more when nine browser groups share the box (the parallel runner); a server that is up answers at once
        if (i > 600 || p.exitCode !== null) throw new Error("server did not start: " + log.slice(-2000));
        await new Promise((r) => setTimeout(r, 100));
      }
      // an extension the harness copied that the server skipped at its scan will never be installable: say so now, not as a 404 later (flake-22)
      const skipped = (log + out).split("\n").filter((l) => /extension skipped/.test(l) && ids.some((id) => l.includes(join(extDir, id))));
      if (skipped.length) { await end(p); throw new Error("the server skipped an extension at start: " + skipped.join("; ")); }
    };
    await launch(testMode);
    return {
      url, dir, extDir, get pid() { return p.pid; }, /** milliseconds from spawn to the first /healthz 200 of the latest start (poll step 100 ms at most) */ get bootMs() { return bootMs; }, logs: () => log, stdout: () => out,
      /** Stop the process and start it again on the same data directory and port, with the given test mode (a restart tests that state survives). `env` overrides variables for the new run; a null value drops one. */
      restart: async ({ testMode: tm = testMode, env: over = {} } = {}) => { await end(p); await launch(tm, over); },
      stop: async () => { await end(p); rmSync(dir, { recursive: true, force: true }); },
    };
  } catch (e) {
    await end(p);
    rmSync(dir, { recursive: true, force: true });
    throw e;
  }
}

/** End a child process and wait for it: SIGTERM, then SIGKILL after 5 s (a server that ignores SIGTERM must not hang the caller). */
async function end(p) {
  if (!p || p.exitCode !== null || p.signalCode !== null) return;
  const gone = new Promise((r) => p.once("exit", r));
  p.kill("SIGTERM");
  const t = setTimeout(() => p.kill("SIGKILL"), 5000);
  await gone;
  clearTimeout(t);
}

/** Install and enable an extension in a tenant through the real API. `token` must be an admin token of that tenant. */
export async function installExtension(url, token, id, grant = [], io = {}) {
  const doFetch = io.fetch ?? fetch, wait = io.wait ?? 1500;
  const call = (method, path, body) => doFetch(url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: JSON.stringify(body) });
  // flake-31: a first call at load can fail to connect or time out. One retry after a wait; a 409 already_installed (the first call landed, or the id was installed before) counts as installed.
  let r;
  try { r = await call("POST", "/v1/extensions", { id, allowUnsigned: true }); } catch { await new Promise((res) => setTimeout(res, wait)); r = await call("POST", "/v1/extensions", { id, allowUnsigned: true }); }
  if (r.status === 409 && /already_installed/.test(await r.text())) { /* installed: go on to enable it */ }
  else if (r.status !== 201) throw new Error(`install ${id}: ${r.status} ${await r.text()}`);
  r = await call("PATCH", "/v1/extensions/" + id, { policy: "default-on", grantPermissions: grant });
  if (r.status !== 200) throw new Error(`enable ${id}: ${r.status} ${await r.text()}`);
}

/** Start the mock identity provider (core/server/auth/oidctest). Returns issuer, clientId, secretFile and control calls. */
export async function startOidcMock() {
  const dir = mkdtempSync(join(tmpdir(), "nebula-oidc-"));
  const secretFile = join(dir, "client-secret");
  const bin = join(dir, "oidcmock");
  execFileSync("go", ["build", "-o", bin, "./tests/harness/oidcmock"], { cwd: root, stdio: "inherit" });
  const p = spawn(bin, ["--secret-file", secretFile], { stdio: ["pipe", "pipe", "inherit"] });
  const lines = [];
  const waiters = [];
  let buf = "";
  p.stdout.on("data", (d) => {
    buf += d;
    let i;
    while ((i = buf.indexOf("\n")) >= 0) {
      const l = buf.slice(0, i); buf = buf.slice(i + 1);
      const w = waiters.shift();
      if (w) w(l); else lines.push(l);
    }
  });
  const next = () => new Promise((res, rej) => {
    if (lines.length) return res(lines.shift());
    const t = setTimeout(() => rej(new Error("oidcmock did not answer")), 15000);
    waiters.push((l) => { clearTimeout(t); res(l); });
  });
  const info = JSON.parse(await next());
  const send = async (cmd, v) => {
    p.stdin.write(cmd + " " + JSON.stringify(v) + "\n");
    const r = await next();
    if (r !== "ok") throw new Error("oidcmock: " + r);
  };
  return {
    issuer: info.issuer, clientId: info.clientId, secretFile,
    /** The identity the next browser login signs in as. */
    setUser: (claims) => send("user", claims),
    behave: (m) => send("behave", m),
    stop: async () => { p.stdin.end(); await new Promise((r) => p.once("exit", r)); rmSync(dir, { recursive: true, force: true }); },
  };
}


/** Install the required core extensions default-on for the tenant of `token` (what `nebula provision` does on a real deployment). */
export async function installCoreExtensions(url, token) {
  for (const d of coreExtensions()) {
    const id = JSON.parse(readFileSync(join(root, "extensions", d, "nebula.json"), "utf8")).id;
    const perms = JSON.parse(readFileSync(join(root, "extensions", d, "nebula.json"), "utf8")).permissions ?? [];
    await installExtension(url, token, id, perms);
  }
}
