// UX metrics for every screen and task (docs/UX-REVIEW-3.md). Deterministic numbers: information density per screen and navigation
// effort per task, measured in the real binary with fake data. Usage:
//   node scripts/ux-metrics.mjs [--out=docs/ux/review3] [--diag=<dir>] [--widths=1440,390] [--theme=light] [--only=density|tasks|grafana --grafana=<port>] [--reps=3] [--shots=<dir>] [--budget=ratchet|target] [--budget-file=<json>] [--screens=a,b] [--flows=a,b]
// A step that fails or times out records the page URL, a snippet of the visible text and a screenshot (in --diag, default <out>/diagnostics) with the failure in metrics.json and metrics.md (X25.30).
// Needs a built binary (npm run build) or NEBULA_BIN. Loopback only; stops everything it started. Writes <out>/metrics.json and <out>/metrics.md.
//
// X25.61: usedRatio = ink share of the used area (top of main to the lowest ink); it is the density floor at 1440 (contentRatio also counts the empty tail of the first screen).
// Density per screen (see scripts/lib/ux-metrics-lib.mjs): contentRatio = share of the viewport that is main-area 16 px cells touched by
// text, a control or a graphic; chromeShare = sidebar + top bar + agent panel; emptyShare = the rest (padding, gaps). Also visible text
// characters, interactive controls in the first screen, smallest font, median line height and row height.
// Navigation effort per task from Home: steps (click, typed field, key press, required decision), plus time from each action to the page
// showing the expected result (median of --reps runs for flows that do not change state; one run otherwise; includes Playwright overhead).
// --only=grafana --grafana=<port> measures a local Grafana the same way (grafana.json, grafana.md).
// --budget=ratchet|target exits 1 when a number leaves <out>/budget-ratchet.json (no regression) or budget-target.json (the bar).
import { mkdirSync, writeFileSync, readFileSync, existsSync } from "node:fs";
import { resolve, join } from "node:path";
import { bootEnv, ready } from "./lib/ux-env.mjs";
import { FLOWS, SCREENS, Task, Skip, openScreen } from "./lib/ux-flows.mjs";
import { diagLine, diagnose } from "./lib/ux-diag.mjs";
import { measurePage } from "./lib/ux-page.mjs";
import { combineRuns, checkBudget, densityTable, effortTable, densityClass } from "./lib/ux-metrics-lib.mjs";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=").slice(1).join("=");
const has = (n) => args.some((a) => a === `--${n}` || a.startsWith(`--${n}=`));
const out = resolve(flag("out", "docs/ux/review3"));
const widths = flag("widths", "1440,390").split(",").map(Number);
const theme = flag("theme", "light");
const only = flag("only", "");
const reps = Math.max(1, +flag("reps", 3));
const shots = flag("shots", "");
const screensOnly = flag("screens", "").split(",").filter(Boolean); // --screens=home,traces and --flows=send-feedback narrow a run (merged into the last result with --only)
const flowsOnly = flag("flows", "").split(",").filter(Boolean);
const diagDir = resolve(flag("diag", join(out, "diagnostics")));
const grafanaPort = flag("grafana", ""); // measure a local Grafana (loopback) the same way, for comparison
mkdirSync(out, { recursive: true });
if (shots) mkdirSync(shots, { recursive: true });

if (only === "grafana") {
  const { measureGrafana } = await import("./lib/ux-grafana.mjs");
  const g = await measureGrafana(+grafanaPort, { widths, theme });
  writeFileSync(join(out, "grafana.json"), JSON.stringify(g, null, 2) + "\n");
  writeFileSync(join(out, "grafana.md"), ["# Grafana comparison numbers", "", densityTable(g.density), "", effortTable(Object.fromEntries(Object.entries(g.tasks).filter(([, v]) => !v.failed)))].join("\n") + "\n");
  console.log("wrote grafana.json and grafana.md"); process.exit(0);
}
const EXTS = ["hello-ext", "dashboards", "search", "agent-sample", "explorer", "trace", "metrics", "sample-data", "devtools", "migrate"]; // the viz packs, Help and Feedback are core extensions: installCoreExtensions adds them
const env = await bootEnv({ exts: EXTS });
// X25.p18-7: Alerting is not part of the set every scene and task is measured in (Home grows an alerts step when it is installed, which would change the baseline of passes 1 to 18). Its own scene is measured on its own boot, with Alerting installed, once.
let alertingEnv = null;
const envFor = async (s) => (s.exts ? (alertingEnv ??= await bootEnv({ exts: s.exts, withBare: false })) : env);
const prev = (only || screensOnly.length || flowsOnly.length) && existsSync(join(out, "metrics.json")) ? JSON.parse(readFileSync(join(out, "metrics.json"), "utf8")) : null; // --only reruns merge into the last result
const result = { generated: new Date().toISOString().slice(0, 10), theme, density: { ...prev?.density }, tasks: { ...prev?.tasks }, class: { ...prev?.class } };
try {
  if (only !== "tasks") {
    for (const w of widths) for (const s of SCREENS.filter((x) => !screensOnly.length || screensOnly.includes(x.name))) {
      const key = `${s.name}@${w}`;
      try {
        const { page, ctx } = await openScreen(await envFor(s), s, { width: w, theme });
        const d = await measurePage(page);
        result.density[key] = d; result.class[key] = densityClass(d);
        if (shots) await page.screenshot({ path: join(shots, `${s.name}-${theme}-${w}.jpg`), type: "jpeg", quality: 72 });
        await ctx.close();
      } catch (e) { console.error(`density ${key}: ${String(e.message).split("\n")[0]}`); }
    }
  }
  if (only !== "density") {
    for (const w of widths) {
      // read-only flows first, then the ones that change state, so every flow sees the same seeded workspace
      const names = Object.keys(FLOWS).filter((n) => !flowsOnly.length || flowsOnly.includes(n)).sort((a, b) => !!FLOWS[a].mutates - !!FLOWS[b].mutates);
      for (const name of names) {
        const f = FLOWS[name], runs = [];
        let stopped = false; // a failed or skipped run is the result, whatever the earlier repetitions did
        // X25.25: a flow that changes state runs on its own fresh workspace, so the flows before it (a second Prometheus source, an installed sample, a changed policy) cannot change what it sees
        const own = f.mutates || f.fresh || f.env === "sandbox" ? await bootEnv({ exts: EXTS, withBare: f.env === "bare", sandboxPack: f.env === "sandbox" }) : null;
        const e = own ?? env;
        try {
          for (let i = 0; i < (f.mutates ? 1 : reps); i++) {
            const { ctx, url } = await e.context({ width: w, theme, bare: f.env === "bare" });
            const page = await ctx.newPage();
            try {
              await page.goto(url + "/"); await ready(page); await page.locator("h1").first().waitFor();
              const t = new Task(page, { mobile: w <= 480, diagDir, diagName: `${name.replace(/[^A-Za-z0-9]+/g, "_")}-${w}-run${i + 1}` }); t.dsUrl = e.promUrl;
              await f.run(t); runs.push(t.steps);
            } catch (err) {
              if (err instanceof Skip) { console.error(`task ${name}@${w}: skipped, ${err.message}`); result.tasks[`${name}@${w}`] = { skipped: err.message }; stopped = true; break; }
              err.diagnostics ??= await diagnose(page, { dir: diagDir, name: `${name.replace(/[^A-Za-z0-9]+/g, "_")}-${w}-run${i + 1}` }); // a wait outside a step (t.see) or a failed goto
              console.error(`task ${name}@${w}: ${String(err.message).split("\n")[0]}${err.diagnostics ? " | " + diagLine(err.diagnostics) : ""}`);
              result.tasks[`${name}@${w}`] = { failed: String(err.message).split("\n")[0], ...(err.diagnostics ? { diagnostics: err.diagnostics } : {}) }; stopped = true; break;
            } finally { await ctx.close(); }
          }
        } finally { await own?.stop(); }
        if (runs.length && !stopped) result.tasks[`${name}@${w}`] = combineRuns(runs);
      }
    }
  }
} finally { await env.stop(); await alertingEnv?.stop(); }

writeFileSync(join(out, "metrics.json"), JSON.stringify(result, null, 2) + "\n");
const okTasks = Object.fromEntries(Object.entries(result.tasks).filter(([, v]) => !v.failed && !v.skipped));
const md = ["# UX metrics (generated by scripts/ux-metrics.mjs)", "", `Theme: ${theme}. Content = share of viewport carrying content; Chrome = sidebar, top bar, agent panel; Empty = padding and gaps.`, "",
  `Task runs: ${Object.keys(okTasks).length} measured, ${Object.entries(result.tasks).filter(([, v]) => v.skipped).length} skipped (listed below with the reason), ${Object.entries(result.tasks).filter(([, v]) => v.failed).length} failed.`, "",
  "## Density", "", densityTable(result.density), "", "## Navigation effort from Home", "", effortTable(okTasks)];
const failed = Object.entries(result.tasks).filter(([, v]) => v.failed);
const skipped = Object.entries(result.tasks).filter(([, v]) => v.skipped);
if (skipped.length) md.push("", "## Flows skipped on this build", "", ...skipped.map(([k, v]) => `- ${k}: ${v.skipped}`));
if (failed.length) md.push("", "## Flows that did not complete", "", ...failed.map(([k, v]) => `- ${k}: ${v.failed}${v.diagnostics ? ` (${diagLine(v.diagnostics)})` : ""}`));
writeFileSync(join(out, "metrics.md"), md.join("\n") + "\n");
// X25.58: a skipped flow is a skip, not a run: the headline counts what was measured, then what was skipped and what failed
console.log(`wrote ${join(out, "metrics.json")} and metrics.md (${Object.keys(result.density).length} screens, ${Object.keys(okTasks).length} task runs measured, ${skipped.length} skipped, ${failed.length} failed)`);

if (has("budget")) {
  const f = has("budget-file") ? resolve(flag("budget-file", "")) : join(out, `budget-${flag("budget", "ratchet")}.json`); // --budget-file= reads the budget from another place (npm run test:ux writes its numbers to reports/)
  if (!existsSync(f)) { console.error("no " + f); process.exit(1); }
  const budget = JSON.parse(readFileSync(f, "utf8"));
  let bad = 0;
  for (const [k, rule] of Object.entries(budget.tasks ?? {})) { const m = result.tasks[k]; if (m && !m.failed && !m.skipped) for (const v of checkBudget(m, rule)) { console.error(`BUDGET ${k}: ${v.key}=${v.value} (${v.limit})`); bad++; } }
  for (const [k, rule] of Object.entries(budget.density ?? {})) { const m = result.density[k]; if (m) for (const v of checkBudget(m, rule)) { console.error(`BUDGET ${k}: ${v.key}=${v.value} (${v.limit})`); bad++; } }
  if (bad) process.exit(1);
}
