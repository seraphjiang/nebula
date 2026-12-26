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
let done = 0, total = 0;
console.log("Nebula progress\n");
for (const s of withTasks) {
  const d = s.tasks.filter((t) => t.mark === "x").length;
  done += d;
  total += s.tasks.length;
  const bar = "#".repeat(Math.round((10 * d) / s.tasks.length)).padEnd(10, ".");
  console.log(`${s.name.padEnd(42).slice(0, 42)} [${bar}] ${d}/${s.tasks.length}`);
}
console.log(`\nTotal: ${done}/${total} tasks done (${Math.round((100 * done) / total)}%)`);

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
