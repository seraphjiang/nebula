// The player's only hands: node scripts/drill/cli.mjs <port> <cmd> [args] [--expected "what I expect to see"]
// Commands: look | click <number|text> | type <number> <text> | key <name> | back | wait <seconds> | say <text> | answer service=<s> cause=<c> first_bad=<HH:MM>
// The control token is read from the driver's private directory (found through the pointer file in the temp dir, or DRILL_CTL); it is never printed.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { TOKEN_FILE, pointerFile } from "./steps.mjs";

const [port, cmd, ...rest] = process.argv.slice(2);
if (!port || !cmd) { console.error("usage: cli.mjs <port> <look|click|type|key|back|wait|say|answer> [args] [--expected <text>]"); process.exit(2); }
let expected = "";
const i = rest.indexOf("--expected");
if (i >= 0) { expected = rest.slice(i + 1).join(" "); rest.length = i; }
try {
  const dir = process.env.DRILL_CTL || readFileSync(pointerFile(port), "utf8");
  const token = readFileSync(join(dir, TOKEN_FILE), "utf8");
  const r = await fetch(`http://127.0.0.1:${port}/cmd`, { method: "POST", headers: { "x-drill-token": token, "content-type": "application/json" }, body: JSON.stringify({ cmd, args: rest, expected }) });
  if (!r.ok) { console.error(`driver refused the request (HTTP ${r.status})`); process.exit(1); }
  console.log((await r.json()).out);
} catch (e) {
  console.error(`cannot reach the driver on port ${port}: ${e.code ?? e.message}`);
  process.exit(1);
}
