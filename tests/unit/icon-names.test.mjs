// X25.p35-4: an icon name that is not in the kit falls back to the grid icon (the one that means dashboards), so a typo reads as the wrong thing. Every literal icon name used by the shell, the
// extensions and the kit must exist in packages/ui/src/icons.ts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const known = new Set([...readFileSync(join(root, "packages/ui/src/icons.ts"), "utf8").matchAll(/^\s*"?([a-z0-9-]+)"?:\s*"/gm)].map((m) => m[1]));
function walk(d, out = []) {
  for (const n of readdirSync(d)) {
    if (n === "node_modules" || n === "dist") continue;
    const p = join(d, n), s = statSync(p);
    if (s.isDirectory()) walk(p, out); else if (/\.tsx?$/.test(n)) out.push(p);
  }
  return out;
}
test("every literal icon name used in the shell, the extensions and the kit exists in the icon set", () => {
  assert.ok(known.size > 40 && known.has("puzzle"), "the icon set was read");
  const bad = [];
  for (const dir of ["shell", "extensions", "packages/ui/src"]) for (const f of walk(join(root, dir))) {
    const s = readFileSync(f, "utf8");
    for (const m of s.matchAll(/(?:\bicon=|<Icon name=)"([a-z0-9-]+)"/g)) if (!known.has(m[1])) bad.push(`${f.slice(root.length + 1)}: ${m[1]}`);
  }
  assert.deepEqual(bad, []);
});
