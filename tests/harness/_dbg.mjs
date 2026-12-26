import { startServer, installExtension } from "./server.mjs";
import { httpLogin } from "./auth.mjs";
import { spawnSync } from "node:child_process";
const s = await startServer({ extensions: ["hello-ext"] });
const { token } = await httpLogin(s.url, "admin", "acme");
await installExtension(s.url, token, "nebula.hello", ["kv"]);
const r = spawnSync("npx", ["playwright","test","-c","tests/harness/playwright.config.mjs","--grep","accessibility","--reporter=list"], { env: { ...process.env, BASE_URL: s.url, NEBULA_UI_TEST_LOGIN: "1", NEBULA_UI_WORKERS: "1", NEBULA_UI_REPORT_DIR: "/tmp/dbgrep" }, encoding: "utf8" });
console.log(r.stdout.slice(-2500));
await s.stop();
