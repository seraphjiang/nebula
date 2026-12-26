// Prints progress from docs/BACKLOG.md: per-section counts, what is in progress or blocked, and the next tasks.
// Run: npm run status
import { readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const lines = readFileSync(join(root, "docs", "BACKLOG.md"), "utf8").split("\n");

const sections = [];
let cur = null;
for (const line of lines) {
  const h = /^## (.+)$/.exec(line);
  if (h) {
    cur = { name: h[1], tasks: [] };
    sections.push(cur);
    continue;
  }
  const t = /^- \[( |x|~|!)\] (\S+) (.*)$/.exec(line);
  if (t && cur) cur.tasks.push({ mark: t[1], id: t[2], text: t[3] });
}

const withTasks = sections.filter((s) => s.tasks.length);
// "M2e UI decoupling, ..." -> key "M2e", label "UI decoupling, ..."; a section without a leading id keeps its full name.
const keyOf = (name) => {
  const m = /^(\S+)\s+(.*)$/.exec(name);
  return m && /^[A-Z][A-Za-z0-9]*$/.test(m[1]) ? { key: m[1], label: m[2] } : { key: "", label: name };
};
const clip = (str, n) => (str.length > n ? str.slice(0, n - 1) + "…" : str.padEnd(n));
let done = 0, total = 0, active = 0;
console.log("Nebula progress per milestone\n");
console.log(`${"milestone".padEnd(7)} ${"title".padEnd(40)} ${"progress".padEnd(12)}  done  wip  todo  %`);
for (const s of withTasks) {
  const n = s.tasks.length;
  const d = s.tasks.filter((t) => t.mark === "x").length;
  const w = s.tasks.filter((t) => t.mark === "~").length;
  done += d;
  active += w;
  total += n;
  const { key, label } = keyOf(s.name);
  const filled = Math.round((10 * d) / n);
  const part = !filled && w ? "+" : "";
  const bar = ("#".repeat(filled) + part).padEnd(10, ".");
  const pct = String(Math.round((100 * d) / n)).padStart(3);
  console.log(
    `${key.padEnd(7)} ${clip(label, 40)} [${bar}] ${String(d).padStart(4)} ${String(w).padStart(4)} ${String(n - d - w).padStart(5)} ${pct}%`,
  );
}
console.log(`\nTotal: ${done}/${total} tasks done (${Math.round((100 * done) / total)}%), ${active} in progress`);

const short = (s) => s.replace(/`/g, "").split(/\. |\(|\[!\]/)[0].trim().slice(0, 110);
const inProgress = withTasks.flatMap((s) => s.tasks.filter((t) => t.mark === "~"));
const blocked = withTasks.flatMap((s) => s.tasks.filter((t) => t.mark === "!" || /\[!\]/.test(t.text)));
const next = withTasks.flatMap((s) => s.tasks.filter((t) => t.mark === " ")).slice(0, 5);
const show = (title, list) => {
  if (!list.length) return;
  console.log(`\n${title}`);
  for (const t of list) console.log(`  ${t.id}  ${short(t.text)}`);
};
show("In progress", inProgress);
show("Blocked / needs you", blocked);
show("Next up", next);
