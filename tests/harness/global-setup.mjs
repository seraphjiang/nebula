// Global setup: unless BASE_URL points at an existing target, build the shell and the real binary and start it on
// an ephemeral loopback port in test mode, with the sample extension installed for every test tenant.
// State is handed to workers through environment variables (inherited by the worker processes).
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { remoteBase, stateDir, tenants } from "./env.mjs";
import { buildBinary, startServer, installExtension, installCoreExtensions } from "./server.mjs";
import { httpLogin } from "./auth.mjs";

let server, binDir;

export default async function globalSetup() {
  rmSync(stateDir, { recursive: true, force: true }); // stale logins from an earlier run must never be reused
  mkdirSync(stateDir, { recursive: true });
  if (remoteBase()) {
    console.log(`[harness] remote target ${remoteBase()}, no local server`);
    return;
  }
  binDir = mkdtempSync(join(tmpdir(), "nebula-ui-bin-"));
  process.env.NEBULA_UI_BIN = await buildBinary(binDir);
  server = await startServer({ extensions: ["hello-ext"] });
  process.env.NEBULA_UI_BASE_URL = server.url;
  console.log(`[harness] local server ${server.url} (test mode)`);
  for (const t of tenants()) {
    const { token } = await httpLogin(server.url, "admin", t);
    await installExtension(server.url, token, "nebula.hello", ["kv"]);
    await installCoreExtensions(server.url, token); // required core extensions (datasources): default-on, as `nebula provision` does
  }
  writeFileSync(join(stateDir, "server.json"), JSON.stringify({ url: server.url }));
  return async () => {
    await server?.stop();
    if (binDir) rmSync(binDir, { recursive: true, force: true });
  };
}
