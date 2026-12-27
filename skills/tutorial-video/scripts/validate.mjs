#!/usr/bin/env node
// Validate tour files: node validate.mjs <file-or-dir> [...]   Exit 1 when any file has an error (warnings are printed, never fail).
import { readFileSync, readdirSync, statSync } from "node:fs";
import { basename, join } from "node:path";
import { parseTour, formatIssues } from "./lib/tour.mjs";

const files = process.argv.slice(2).flatMap((p) => (statSync(p).isDirectory() ? readdirSync(p).filter((f) => f.endsWith(".tour.json")).map((f) => join(p, f)) : [p]));
if (!files.length) { console.error("usage: node validate.mjs <tour.json | dir> [...]"); process.exit(2); }
let bad = 0;
for (const f of files) {
  const { errors, warnings } = parseTour(readFileSync(f, "utf8"), basename(f));
  if (warnings.length) console.warn(formatIssues(basename(f), warnings));
  if (errors.length) { bad++; console.error(formatIssues(basename(f), errors)); } else console.log(`${basename(f)}: ok`);
}
process.exit(bad ? 1 : 0);
