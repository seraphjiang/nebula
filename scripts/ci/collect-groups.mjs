// Flattens the per-group artifacts of the CI matrix (group-<id>/<id>.log, <id>/*.xml, <id>/coverage.out, junit.xml) into one reports/
// directory for scripts/ci/summarize.mjs: every JUnit file becomes reports/<group>[-<name>].xml, Go coverage profiles are merged into
// reports/coverage.out and the logs are copied next to them.
//   node scripts/ci/collect-groups.mjs group-reports reports
import { readdirSync, readFileSync, writeFileSync, mkdirSync, copyFileSync, existsSync, statSync } from "node:fs";
import { join, basename } from "node:path";

const [src, dst] = process.argv.slice(2);
mkdirSync(dst, { recursive: true });
const cover = [];
let mode = "mode: atomic";
for (const art of existsSync(src) ? readdirSync(src).sort() : []) {
  const base = join(src, art);
  if (!statSync(base).isDirectory()) continue;
  for (const name of readdirSync(base)) {
    const p = join(base, name);
    if (name.endsWith(".log")) copyFileSync(p, join(dst, name));
    if (!statSync(p).isDirectory()) continue;
    for (const f of readdirSync(p)) {
      if (f === "coverage.out") { const lines = readFileSync(join(p, f), "utf8").split("\n"); mode = lines[0] || mode; cover.push(...lines.slice(1).filter(Boolean)); }
      else if (f.endsWith(".xml")) copyFileSync(join(p, f), join(dst, `${name}-${basename(f, ".xml")}.xml`));
    }
  }
  // Groups whose tools write no JUnit of their own (typecheck, builds, gofmt) are represented by the runner's one-case-per-group report.
  const id = art.replace(/^group-/, "");
  if (existsSync(join(base, "junit.xml")) && !readdirSync(dst).some((f) => f.startsWith(id + "-") && f.endsWith(".xml"))) copyFileSync(join(base, "junit.xml"), join(dst, `${id}.xml`));
}
if (cover.length) writeFileSync(join(dst, "coverage.out"), mode + "\n" + cover.join("\n") + "\n");
console.log(`collected ${readdirSync(dst).length} files into ${dst}`);
