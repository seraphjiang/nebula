// Fail unless every named test passed in `go test -json` output (a skipped or missing test is a failure).
//   node scripts/ci/require-ran.mjs reports/devdata.json core/server/sampledata:TestLiveDevStack TestOpenSearch ...
import { readFileSync } from "node:fs";
import { notPassed } from "./lib.mjs";

const [file, ...names] = process.argv.slice(2);
if (!file || names.length === 0) { console.error("usage: require-ran.mjs RESULT.json NAME..."); process.exit(2); }
const missing = notPassed(readFileSync(file, "utf8"), names);
if (missing.length) { console.error("these integration tests did not pass (skipped means no stack was reached):\n  " + missing.join("\n  ")); process.exit(1); }
console.error(`require-ran: all ${names.length} named tests passed`);
