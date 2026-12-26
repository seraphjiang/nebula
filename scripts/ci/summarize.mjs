// Merge every JUnit report in a directory into results.json and a Markdown summary (for $GITHUB_STEP_SUMMARY).
//   node scripts/ci/summarize.mjs --reports reports [--coverage coverage.out --module nebula.dev/nebula] [--json out.json] [--md out.md]
// Group name = report file name without extension (go.xml -> "go"). Exit code is always 0: the test steps own pass/fail.
import { readFileSync, writeFileSync, readdirSync, existsSync, appendFileSync } from "node:fs";
import { join, basename } from "node:path";
import { parseJUnit, aggregate, summaryMarkdown, parseCoverProfile } from "./lib.mjs";

const argv = process.argv.slice(2);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
const dir = val("reports", "reports");
const groups = {};
if (existsSync(dir)) for (const f of readdirSync(dir).filter((f) => f.endsWith(".xml")).sort()) groups[basename(f, ".xml")] = parseJUnit(readFileSync(join(dir, f), "utf8"));
const agg = aggregate(groups);
const cf = val("coverage");
const cov = cf && existsSync(cf) ? parseCoverProfile(readFileSync(cf, "utf8"), val("module", "")) : null;
const md = summaryMarkdown(agg, cov);
const result = { generatedAt: new Date().toISOString(), total: agg.total, passed: agg.passed, failed: agg.failed, skipped: agg.skipped, seconds: agg.seconds, groups: agg.groups, slowest: agg.slowest,
  failures: agg.failures.slice(0, 50).map((f) => ({ group: f.group, name: f.name, message: f.message.slice(0, 300), detail: f.detail.split("\n").slice(0, 8).join("\n").slice(0, 1200) })), coverage: cov };
if (val("json")) writeFileSync(val("json"), JSON.stringify(result, null, 2) + "\n");
if (val("md")) writeFileSync(val("md"), md);
if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, md + "\n");
else console.log(md);
