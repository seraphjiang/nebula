// Global setup of the vanilla suite: the real binary, test mode, NO extensions in its directory and none installed.
// (The server has no extension bootstrap list yet, X17.2; when it does, this setup must leave it empty.)
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { stateDir } from "../harness/env.mjs";
import { buildBinary } from "../harness/server.mjs";
import { startServer } from "../../packages/testkit/src/index.mjs";

let server, binDir;

export default async function globalSetup() {
  rmSync(stateDir, { recursive: true, force: true });
  mkdirSync(stateDir, { recursive: true });
  binDir = mkdtempSync(join(tmpdir(), "nebula-vanilla-bin-"));
  process.env.NEBULA_UI_BIN = await buildBinary(binDir);
  server = await startServer({ bin: process.env.NEBULA_UI_BIN });
  if (server.ids.length) throw new Error("the vanilla server must start without extensions");
  process.env.NEBULA_UI_BASE_URL = server.url;
  console.log(`[vanilla] server ${server.url} (test mode, no extensions)`);
  writeFileSync(join(stateDir, "server.json"), JSON.stringify({ url: server.url }));
  return async () => {
    await server?.stop();
    rmSync(binDir, { recursive: true, force: true });
  };
}
