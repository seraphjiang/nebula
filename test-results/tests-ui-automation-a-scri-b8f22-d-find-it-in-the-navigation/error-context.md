# Instructions

- Following Playwright test failed.
- Explain why, be concise, respect Playwright best practices.
- Provide a snippet of code with the fix, if possible.

# Test info

- Name: tests/ui/automation.spec.mjs >> a scripted model completes tasks through commands only >> install an extension from the store, approve its permissions, and find it in the navigation
- Location: tests/ui/automation.spec.mjs:169:3

# Error details

```
Error: startServer: no binary (the global setup sets NEBULA_UI_BIN)
```

# Test source

```ts
  1   | // Build and launch the real nebula binary on an ephemeral loopback port. Used by the global setup and by tests
  2   | // that need a second server (OIDC, remote-mode self test).
  3   | import { spawn, execFileSync } from "node:child_process";
  4   | import { mkdtempSync, mkdirSync, cpSync, rmSync } from "node:fs";
  5   | import { createServer } from "node:net";
  6   | import { tmpdir } from "node:os";
  7   | import { join } from "node:path";
  8   | import { root } from "./env.mjs";
  9   | import { buildShell, buildExt } from "../../scripts/build.mjs";
  10  | 
  11  | export const freePort = () => new Promise((res, rej) => {
  12  |   const s = createServer();
  13  |   s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  14  |   s.on("error", rej);
  15  | });
  16  | 
  17  | /** Build the shell (embedded into the binary) and the binary. NEBULA_BIN skips the build and uses that binary. */
  18  | export async function buildBinary(dir) {
  19  |   if (process.env.NEBULA_BIN) return process.env.NEBULA_BIN;
  20  |   await buildShell();
  21  |   const bin = join(dir, "nebula");
  22  |   execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  23  |   return bin;
  24  | }
  25  | 
  26  | /**
  27  |  * Start `nebula serve`. Options: bin (default NEBULA_UI_BIN), basePath, args (extra flags, or a function of {port,url,origin} returning them), env (extra
  28  |  * environment), testMode (default true: sets NEBULA_TEST_MODE=1), extensions (ids of directories under
  29  |  * extensions/ to copy and prebuild into the server's registry).
  30  |  */
  31  | export async function startServer({ bin = process.env.NEBULA_UI_BIN, basePath = "", args = [], env = {}, testMode = true, extensions = [] } = {}) {
> 32  |   if (!bin) throw new Error("startServer: no binary (the global setup sets NEBULA_UI_BIN)");
      |                   ^ Error: startServer: no binary (the global setup sets NEBULA_UI_BIN)
  33  |   const dir = mkdtempSync(join(tmpdir(), "nebula-ui-"));
  34  |   const extDir = join(dir, "extensions");
  35  |   mkdirSync(extDir, { recursive: true });
  36  |   for (const id of extensions) {
  37  |     await buildExt(`extensions/${id}`, root);
  38  |     cpSync(join(root, "extensions", id), join(extDir, id), { recursive: true });
  39  |   }
  40  |   const port = await freePort();
  41  |   const url = `http://127.0.0.1:${port}${basePath}`;
  42  |   const extra = typeof args === "function" ? args({ port, url, origin: `http://127.0.0.1:${port}` }) : args; // a function when flags need the URL (OIDC redirect)
  43  |   const full = ["serve", "--addr", `127.0.0.1:${port}`, "--home", dir, "--extensions", extDir, "--db", join(dir, "nebula.db"), "--allow-unsigned", ...(basePath ? ["--base-path", basePath] : []), ...extra];
  44  |   const childEnv = { ...process.env, ...env };
  45  |   if (testMode) childEnv.NEBULA_TEST_MODE = "1"; else delete childEnv.NEBULA_TEST_MODE;
  46  |   const p = spawn(bin, full, { stdio: ["ignore", "pipe", "pipe"], env: childEnv });
  47  |   let log = "", out = "";
  48  |   p.stdout.on("data", (d) => (out += d)); // the auth module prints its one-time setup token here
  49  |   p.stderr.on("data", (d) => (log += d));
  50  |   for (let i = 0; ; i++) {
  51  |     try { if ((await fetch(url + "/healthz")).ok) break; } catch { /* not up yet */ }
  52  |     if (i > 150 || p.exitCode !== null) { p.kill("SIGTERM"); throw new Error("server did not start: " + log.slice(-2000)); }
  53  |     await new Promise((r) => setTimeout(r, 100));
  54  |   }
  55  |   return { url, dir, extDir, pid: p.pid, logs: () => log, stdout: () => out, stop: async () => { if (p.exitCode === null) { p.kill("SIGTERM"); await new Promise((r) => p.once("exit", r)); } rmSync(dir, { recursive: true, force: true }); } };
  56  | }
  57  | 
  58  | /** Install and enable an extension in a tenant through the real API. `token` must be an admin token of that tenant. */
  59  | export async function installExtension(url, token, id, grant = []) {
  60  |   const call = (method, path, body) => fetch(url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: JSON.stringify(body) });
  61  |   let r = await call("POST", "/v1/extensions", { id, allowUnsigned: true });
  62  |   if (r.status !== 201) throw new Error(`install ${id}: ${r.status} ${await r.text()}`);
  63  |   r = await call("PATCH", "/v1/extensions/" + id, { policy: "default-on", grantPermissions: grant });
  64  |   if (r.status !== 200) throw new Error(`enable ${id}: ${r.status} ${await r.text()}`);
  65  | }
  66  | 
  67  | /** Start the mock identity provider (core/server/auth/oidctest). Returns issuer, clientId, secretFile and control calls. */
  68  | export async function startOidcMock() {
  69  |   const dir = mkdtempSync(join(tmpdir(), "nebula-oidc-"));
  70  |   const secretFile = join(dir, "client-secret");
  71  |   const bin = join(dir, "oidcmock");
  72  |   execFileSync("go", ["build", "-o", bin, "./tests/harness/oidcmock"], { cwd: root, stdio: "inherit" });
  73  |   const p = spawn(bin, ["--secret-file", secretFile], { stdio: ["pipe", "pipe", "inherit"] });
  74  |   const lines = [];
  75  |   const waiters = [];
  76  |   let buf = "";
  77  |   p.stdout.on("data", (d) => {
  78  |     buf += d;
  79  |     let i;
  80  |     while ((i = buf.indexOf("\n")) >= 0) {
  81  |       const l = buf.slice(0, i); buf = buf.slice(i + 1);
  82  |       const w = waiters.shift();
  83  |       if (w) w(l); else lines.push(l);
  84  |     }
  85  |   });
  86  |   const next = () => new Promise((res, rej) => {
  87  |     if (lines.length) return res(lines.shift());
  88  |     const t = setTimeout(() => rej(new Error("oidcmock did not answer")), 15000);
  89  |     waiters.push((l) => { clearTimeout(t); res(l); });
  90  |   });
  91  |   const info = JSON.parse(await next());
  92  |   const send = async (cmd, v) => {
  93  |     p.stdin.write(cmd + " " + JSON.stringify(v) + "\n");
  94  |     const r = await next();
  95  |     if (r !== "ok") throw new Error("oidcmock: " + r);
  96  |   };
  97  |   return {
  98  |     issuer: info.issuer, clientId: info.clientId, secretFile,
  99  |     /** The identity the next browser login signs in as. */
  100 |     setUser: (claims) => send("user", claims),
  101 |     behave: (m) => send("behave", m),
  102 |     stop: async () => { p.stdin.end(); await new Promise((r) => p.once("exit", r)); rmSync(dir, { recursive: true, force: true }); },
  103 |   };
  104 | }
  105 | 
  106 | 
```