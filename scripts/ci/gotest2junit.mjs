// Convert `go test -json` (stdin or a file) to JUnit XML.   go test -json ./... | node scripts/ci/gotest2junit.mjs reports/go.xml
import { readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { goTestToSuites, suitesToJUnit } from "./lib.mjs";

const [out, input] = process.argv.slice(2);
if (!out) { console.error("usage: gotest2junit.mjs OUT.xml [INPUT.json]  (reads stdin without INPUT)"); process.exit(2); }
const text = readFileSync(input ?? 0, "utf8");
const suites = goTestToSuites(text);
mkdirSync(dirname(out), { recursive: true });
writeFileSync(out, suitesToJUnit(suites, "go"));
const n = suites.reduce((a, s) => a + s.cases.length, 0), f = suites.reduce((a, s) => a + s.cases.filter((c) => c.status === "fail").length, 0);
console.error(`gotest2junit: ${n} test cases in ${suites.length} packages, ${f} failed -> ${out}`);
