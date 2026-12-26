// `nebula ext test [dir]`: run the conformance set against an extension directory. Exit code 0 when every check passes.
import { resolve } from "node:path";
import { existsSync } from "node:fs";
import { runConformance, formatResults } from "./conformance.mjs";

const USAGE = `usage: nebula-ext-test [dir] [--skip a11y,isolation,...] [--js-budget bytes] [--css-budget bytes] [--route /path] [--bin path/to/nebula]
  dir defaults to the current directory; it holds nebula.json and the built web files.
  checks: manifest, permissions, bundle-size, isolation, a11y, commands, no-secrets-in-commands, no-console-errors, uninstall-cleanup`;

export async function main(argv) {
  const o = { skip: [], budget: {} };
  let dir = ".";
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i], next = () => argv[++i];
    if (a === "-h" || a === "--help") { console.log(USAGE); return 0; }
    else if (a === "--skip") o.skip = next().split(",");
    else if (a === "--js-budget") o.budget.js = Number(next());
    else if (a === "--css-budget") o.budget.css = Number(next());
    else if (a === "--route") o.route = next();
    else if (a === "--bin") o.bin = next();
    else if (a.startsWith("-")) { console.error("unknown flag " + a + "\n" + USAGE); return 2; }
    else dir = a;
  }
  if (!existsSync(resolve(dir, "nebula.json"))) { console.error(`no nebula.json in ${resolve(dir)}\n${USAGE}`); return 2; }
  const results = await runConformance({ dir, ...o });
  console.log(formatResults(results));
  const bad = results.filter((r) => !r.ok).length;
  console.log(bad ? `\n${bad} check(s) failed` : `\nall ${results.filter((r) => !r.skipped).length} checks passed`);
  return bad ? 1 : 0;
}
