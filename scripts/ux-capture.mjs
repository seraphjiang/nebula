// Evidence for UX findings: screenshots of UI defects and short videos of flow problems, reproducible for later passes.
//   node scripts/ux-capture.mjs list
//   node scripts/ux-capture.mjs shot <id|all> [--out=docs/ux/review3/shots] [--theme=light]
//   node scripts/ux-capture.mjs video <flow|all> [--out=docs/ux/review3/video] [--width=1280|390]
// Screens come from scripts/lib/ux-findings.mjs, flows from scripts/lib/ux-flows.mjs (the same ones scripts/ux-metrics.mjs counts).
// Videos: Playwright recordVideo, trimmed to the flow (steps paced 600 ms so they can be followed), re-encoded with ffmpeg
// (VP9, CRF 42, max 1.5 MB target). Needs a built binary and ffmpeg. Loopback only.
import { mkdirSync, readdirSync, renameSync, rmSync, statSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { bootEnv, ready } from "./lib/ux-env.mjs";
import { FLOWS, Task } from "./lib/ux-flows.mjs";
import { SHOTS } from "./lib/ux-findings.mjs";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=").slice(1).join("=");
const pos = args.filter((a) => !a.startsWith("--"));
const [cmd, what] = pos;
const slug = (s) => s.replace(/[^a-z0-9]+/gi, "-").replace(/^-|-$/g, "").toLowerCase();
if (cmd === "list" || !cmd) { console.log("shots:", Object.keys(SHOTS).join(", ")); console.log("videos:", Object.keys(FLOWS).join(", ")); process.exit(0); }
const theme = flag("theme", "light");
const env = await bootEnv({ exts: ["hello-ext", "dashboards", "search", "agent-sample", "explorer", "trace", "metrics", "sample-data", "devtools", "migrate"] });
try {
  if (cmd === "shot") {
    const out = resolve(flag("out", "docs/ux/review3/shots")); mkdirSync(out, { recursive: true });
    for (const [id, s] of Object.entries(SHOTS)) {
      if (what !== "all" && what !== id) continue;
      const { ctx, url } = await env.context({ width: s.width ?? 1440, theme, bare: !!s.bare });
      const p = await ctx.newPage(); await p.goto(url + s.path); await ready(p);
      if (s.wait) await p.locator(s.wait).first().waitFor({ timeout: 10000 }).catch(() => {});
      if (s.act) await s.act(p);
      await p.waitForTimeout(300);
      await p.screenshot({ path: join(out, `${id}.jpg`), type: "jpeg", quality: 72 });
      await ctx.close(); console.log("shot", id);
    }
  } else if (cmd === "video") {
    const out = resolve(flag("out", "docs/ux/review3/video")); mkdirSync(out, { recursive: true });
    const width = +flag("width", 1280), size = width <= 480 ? { width: 390, height: 844 } : { width: 1280, height: 720 };
    for (const [name, f] of Object.entries(FLOWS)) {
      if (what !== "all" && what !== name) continue;
      if (f.env === "sandbox") { console.error(`video ${name}: skipped, needs the sandboxed pack workspace that only scripts/ux-metrics.mjs boots`); continue; }
      const raw = join(tmpdir(), "ux-video-" + process.pid + "-" + slug(name)); mkdirSync(raw, { recursive: true });
      const { ctx, url } = await env.context({ width: size.width, height: size.height, theme, bare: f.env === "bare", video: { dir: raw, size } });
      const p = await ctx.newPage(); const t0 = Date.now();
      await p.goto(url + "/"); await ready(p); await p.locator("h1").first().waitFor(); await p.waitForTimeout(800);
      const start = (Date.now() - t0) / 1000;
      const t = new Task(p, { pace: 600, mobile: size.width <= 480 }); t.dsUrl = env.promUrl;
      try { await f.run(t); await p.waitForTimeout(1200); } catch (e) { console.error(`flow ${name}: ${String(e.message).split("\n")[0]}`); }
      const end = (Date.now() - t0) / 1000;
      await ctx.close();
      const file = readdirSync(raw).find((x) => x.endsWith(".webm"));
      const dest = join(out, `${slug(name)}${size.width <= 480 ? "-390" : ""}.webm`);
      execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-ss", String(Math.max(0, start - 0.3)), "-t", String(Math.min(20, end - start + 1)), "-i", join(raw, file), "-an", "-c:v", "libvpx-vp9", "-crf", "42", "-b:v", "0", "-vf", "fps=15", dest]);
      rmSync(raw, { recursive: true, force: true });
      console.log("video", dest, Math.round(statSync(dest).size / 1024) + " KB");
    }
  }
} finally { await env.stop(); }
