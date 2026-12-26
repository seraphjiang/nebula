// Seed docs/perf/size-history.jsonl from past commits: each one is checked out into a scratch git worktree, built and
// measured with the CURRENT size tool (so the numbers are comparable), then recorded under the commit's own sha, subject
// and date. Commits that fail to build are skipped. The checkout you run this from is never touched.
//   node scripts/size-backfill.mjs [--count 10] [--ref main]
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { measureCheckout, record, root } from "../tests/perf/size-report.mjs";

const argv = process.argv.slice(2);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
const count = Number(val("count", 10)), ref = val("ref", "main");
const sh = (...a) => execFileSync("git", a, { cwd: root, encoding: "utf8" }).trim();
const commits = sh("log", "--first-parent", `-n${count}`, "--format=%H", ref).split("\n").reverse(); // oldest first, so the history stays in order

for (const full of commits) {
  const dir = mkdtempSync(join(tmpdir(), "nebula-size-bf-"));
  const short = sh("rev-parse", "--short", full);
  try {
    sh("worktree", "add", "--detach", join(dir, "wt"), full);
    const wt = join(dir, "wt");
    if (existsSync(join(root, "node_modules"))) symlinkSync(join(root, "node_modules"), join(wt, "node_modules"));
    const { report, go } = measureCheckout(wt, { build: true });
    go?.cleanup();
    const r = record(report, { sha: short, subject: sh("log", "-1", "--format=%s", full), ts: new Date(Number(sh("log", "-1", "--format=%ct", full)) * 1000).toISOString() });
    console.error(`${short}: ${r.added ? "recorded" : "already recorded"}`);
  } catch (e) {
    console.error(`${short}: skipped (${String(e.message ?? e).split("\n")[0]})`);
  } finally {
    spawnSync("git", ["worktree", "remove", "--force", join(dir, "wt")], { cwd: root });
    rmSync(dir, { recursive: true, force: true });
  }
}
