// Prints the extension directories that ship, one path per line (the Makefile reads it). `--check` verifies the list against extensions/.
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
export const list = JSON.parse(readFileSync(join(root, "scripts/dist/extensions.json"), "utf8"));

/** Problems between the list and the directories of extensions/ (every extension classified exactly once). */
export function problems() {
  const out = [];
  const dirs = readdirSync(join(root, "extensions")).filter((d) => existsSync(join(root, "extensions", d, "nebula.json")));
  const skip = Object.keys(list.skip);
  for (const d of dirs) {
    const n = list.ship.filter((x) => x === d).length + skip.filter((x) => x === d).length;
    if (n !== 1) out.push(`extensions/${d} is listed ${n} times in scripts/dist/extensions.json (it must be in ship or skip, once)`);
  }
  for (const d of [...list.ship, ...skip]) if (!dirs.includes(d)) out.push(`scripts/dist/extensions.json names ${d}, which is not an extension directory`);
  for (const [d, why] of Object.entries(list.skip)) if (!String(why).trim()) out.push(`skip ${d} has no reason`);
  return out;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  if (process.argv.includes("--check")) {
    const p = problems();
    for (const x of p) console.error(x);
    process.exit(p.length ? 1 : 0);
  }
  for (const d of list.ship) console.log(`extensions/${d}`);
}
