// Run a command that is not a test runner (contract check, typecheck, build) and record it as a one-case JUnit
// report, while still printing its output and returning its exit code.
//   node scripts/ci/run-check.mjs NAME reports/check-NAME.xml -- node tests/contract/check.mjs
import { spawnSync } from "node:child_process";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { singleCaseJUnit } from "./lib.mjs";

const argv = process.argv.slice(2);
const sep = argv.indexOf("--");
if (sep < 2 || sep === argv.length - 1) { console.error("usage: run-check.mjs NAME OUT.xml -- command args..."); process.exit(2); }
const [name, out] = argv;
const [cmd, ...args] = argv.slice(sep + 1);
const t0 = Date.now();
const r = spawnSync(cmd, args, { encoding: "utf8", maxBuffer: 64 << 20, shell: false });
process.stdout.write(r.stdout ?? "");
process.stderr.write(r.stderr ?? "");
const ok = r.status === 0;
mkdirSync(dirname(out), { recursive: true });
writeFileSync(out, singleCaseJUnit(name, ok, ((r.stdout ?? "") + (r.stderr ?? "")).split("\n").slice(-60).join("\n") || (r.error?.message ?? ""), (Date.now() - t0) / 1000));
process.exit(r.status ?? 1);
