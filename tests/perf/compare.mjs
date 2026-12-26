// Fail when a budget is exceeded or a metric regressed against a baseline.
// Usage: node tests/perf/compare.mjs --results perf-results.json [--budgets tests/perf/budgets.json] [--baseline baseline.json] [--out compare.json]
// The baseline is an earlier results file from the SAME kind of machine (the perf workflow takes the previous
// published run); without one only the absolute budgets are enforced.
import { readFileSync, writeFileSync, appendFileSync, existsSync } from "node:fs";
import { compare, compareMarkdown, flatten } from "./lib.mjs";

const args = Object.fromEntries(process.argv.slice(2).reduce((a, x, i, all) => (x.startsWith("--") ? [...a, [x.slice(2), all[i + 1]]] : a), []));
if (!args.results) { console.error("usage: compare.mjs --results FILE [--budgets FILE] [--baseline FILE] [--out FILE]"); process.exit(2); }
const budgets = JSON.parse(readFileSync(args.budgets ?? new URL("./budgets.json", import.meta.url), "utf8"));
const results = JSON.parse(readFileSync(args.results, "utf8"));
let baseline;
if (args.baseline && existsSync(args.baseline)) {
  try { baseline = flatten(JSON.parse(readFileSync(args.baseline, "utf8"))); } catch { console.error("baseline unreadable, ignoring it"); }
}
const res = compare(flatten(results), budgets, baseline);
res.baselineUsed = Boolean(baseline);
if (args.out) writeFileSync(args.out, JSON.stringify(res, null, 2) + "\n");
const md = compareMarkdown(res) + (baseline ? "" : "_No baseline available: only absolute budgets were checked._\n");
console.log(md);
if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, md + "\n");
process.exit(res.ok ? 0 : 1);
