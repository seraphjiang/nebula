// Records the quick tour videos of the Help extension (X30.3), one command:
//   node scripts/record-tours.mjs [explorer|metrics|traces|migrate ...] [--out=extensions/help/web/media] [--budget-kb=600] [--check]
// Boots the real binary with fake data sources (scripts/lib/ux-env.mjs), drives the real UI along scripts/lib/tours.mjs with Playwright
// recordVideo, trims to the tour, re-encodes to a small VP9 webm (the quality ladder stops at the first file under the budget), and writes next to it
// <name>-tour.vtt (WebVTT captions, one cue per step) and <name>-tour.txt (the transcript). It also updates "seconds" of the video in extensions/help/nebula.json.
// --check runs every step without recording or pauses (what tests/ui/help-tours.spec.mjs does): it fails when the UI has drifted away from a tour.
// The files are served from the extension's web/ directory, same origin (CSP media-src 'self'); videos have no sound, never autoplay, and always have captions and a transcript.
// Needs bin/nebula (npm run build) and ffmpeg. Loopback only.
import { mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { bootEnv } from "./lib/ux-env.mjs";
import { TOURS, runTour, vtt, transcript } from "./lib/tours.mjs";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=").slice(1).join("=");
const names = args.filter((a) => !a.startsWith("--"));
const check = args.includes("--check");
const out = resolve(flag("out", "extensions/help/web/media"));
const budget = Number(flag("budget-kb", 600)) * 1024;
const todo = names.length ? names : Object.keys(TOURS);
for (const n of todo) if (!TOURS[n]) { console.error(`no tour called ${n}; tours: ${Object.keys(TOURS).join(", ")}`); process.exit(2); }

/** VP9, no audio, 12 fps; try better-to-smaller settings until the file fits the budget. */
function encode(raw, dest, start, seconds) {
  const ladder = [[1280, 36], [1280, 42], [1152, 44], [1024, 46], [1024, 52], [960, 56]];
  for (const [w, crf] of ladder) {
    execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-ss", start.toFixed(2), "-t", String(seconds), "-i", raw, "-an", "-c:v", "libvpx-vp9", "-crf", String(crf), "-b:v", "0", "-deadline", "good", "-cpu-used", "2", "-row-mt", "1",
      "-vf", `scale=${w}:-2:flags=lanczos,fps=12`, "-pix_fmt", "yuv420p", dest]);
    if (statSync(dest).size <= budget) return { w, crf, bytes: statSync(dest).size };
  }
  throw new Error(`${dest} is still ${statSync(dest).size} bytes after the last setting (budget ${budget})`);
}

const env = await bootEnv({ exts: ["explorer", "trace", "metrics", "migrate", "sample-data"], withBare: false, seedFeedback: false }); // no seeded feedback: an admin would get a "new feedback" notice in the middle of a tour
let failed = false;
try {
  mkdirSync(out, { recursive: true });
  for (const name of todo) {
    const tour = TOURS[name];
    if (check) {
      const r = await runTour(env, name, { slow: false });
      await r.close();
      console.log(`tour ${name}: ${r.cues.length} steps ok`);
      continue;
    }
    const raw = join(tmpdir(), `tour-${process.pid}-${name}`);
    mkdirSync(raw, { recursive: true });
    const r = await runTour(env, name, { slow: true, video: { dir: raw, size: { width: 1280, height: 720 } } });
    const seconds = r.cues[r.cues.length - 1].end + 0.8;
    await r.close();
    const file = readdirSync(raw).find((x) => x.endsWith(".webm"));
    const dest = join(out, `${name}-tour.webm`);
    const e = encode(join(raw, file), dest, Math.max(0, r.offset - 0.1), Math.ceil(seconds));
    rmSync(raw, { recursive: true, force: true });
    writeFileSync(join(out, `${name}-tour.vtt`), vtt(r.cues));
    writeFileSync(join(out, `${name}-tour.txt`), transcript(tour.title, r.cues));
    // keep the manifest's duration in step with the recording
    const mf = resolve("extensions/help/nebula.json"), src = readFileSync(mf, "utf8");
    const re = new RegExp(`("src": "web/media/${name}-tour\\.webm")`);
    const lineRe = new RegExp(`("seconds": )\\d+(, "src": "web/media/${name}-tour\\.webm")`);
    if (lineRe.test(src)) writeFileSync(mf, src.replace(lineRe, `$1${Math.round(seconds)}$2`)); else if (!re.test(src)) console.error(`warning: ${name}-tour.webm is not in extensions/help/nebula.json`);
    console.log(`tour ${name}: ${r.cues.length} steps, ${Math.round(seconds)} s, ${(e.bytes / 1024).toFixed(0)} KB (${e.w} px, crf ${e.crf}) -> ${dest}`);
    if (seconds < 30 || seconds > 90) { console.error(`  ${name}: ${Math.round(seconds)} s is outside 30 to 90 s`); failed = true; }
  }
} catch (e) { console.error(String(e.diagnostics ? e.message + "\n" + JSON.stringify(e.diagnostics) : e.stack ?? e)); failed = true; }
finally { await env.stop(); }
process.exit(failed ? 1 : 0);
