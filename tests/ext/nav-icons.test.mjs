// X25.p48-3: every first-party navigation entry has its own icon, so the icon-only Explorer rail can be read. Samples are drawn with the sample
// bolt by the shell, third-party pages are not judged here. Entries come from the manifests (contributes.nav), from registerNav in the bundled
// extensions' code and from the shell's own nav(...) calls; one route is one entry however many places name it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const iconsSrc = readFileSync(join(root, "packages/ui/src/icons.ts"), "utf8");
const kit = new Set([...iconsSrc.matchAll(/^\s*"?([a-z][a-z0-9-]*)"?:\s*"/gm)].map((m) => m[1]));

/** icon -> Set of entry labels */
const byIcon = new Map();
const add = (icon, label) => { (byIcon.get(icon) ?? byIcon.set(icon, new Set()).get(icon)).add(label); };
const byRoute = new Map(); // route -> icon (an entry named twice must agree)
const note = (route, icon, title) => {
  assert.ok(/^[a-z]+(-[a-z]+)*$/.test(icon) && icon.length <= 32, `${title}: icon name rule`);
  assert.ok(kit.has(icon), `${title}: "${icon}" is in the kit icon set`);
  if (byRoute.has(route)) assert.equal(byRoute.get(route), icon, `${title}: two icons for ${route}`);
  byRoute.set(route, icon);
  add(icon, route);
};

for (const d of readdirSync(join(root, "extensions"))) {
  const mp = join(root, "extensions", d, "nebula.json");
  if (!existsSync(mp)) continue;
  const m = JSON.parse(readFileSync(mp, "utf8"));
  if ((m.categories ?? []).includes("sample")) continue;
  for (const n of m.contributes?.nav ?? []) note(n.route, n.icon, `${d}/${n.id}`);
  const idx = join(root, "extensions", d, "web/src/index.ts");
  if (!existsSync(idx)) continue;
  for (const x of readFileSync(idx, "utf8").matchAll(/registerNav\(\{[^}]*?title:\s*([^,]+),\s*route:\s*"([^"]+)",\s*icon:\s*"([^"]+)"/g)) note(x[2], x[3], `${d} code`);
}
for (const x of readFileSync(join(root, "shell/views/install.ts"), "utf8").matchAll(/\bnav\("shell\.[^"]+",\s*"([^"]+)",\s*"([^"]+)",\s*\d+,\s*\{\s*icon:\s*"([^"]+)"/g)) note(x[2], x[3], "shell " + x[1]);

test("first-party nav entries have distinct icons", () => {
  assert.ok(byRoute.size >= 12, "found the entries: " + byRoute.size);
  const dup = [...byIcon].filter(([, s]) => s.size > 1).map(([i, s]) => `${i}: ${[...s].join(", ")}`);
  assert.deepEqual(dup, []);
});
