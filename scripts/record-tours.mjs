// Records the quick tour videos of the Help extension (X30.3, X30.5), one command:
//   node scripts/record-tours.mjs [explorer|metrics|traces|migrate ...] [--out=extensions/help/web/media] [--budget-kb=600] [--tours=extensions/help/tours] [--check | --validate]
// The source is extensions/help/tours/<id>.tour.json (scripts/lib/tour-source.mjs: format, rule codes TOUR0xx). The order is fixed:
//   1. validate every tour (and its topic and video entry in extensions/help/nebula.json); a broken tour stops here, nothing is booted or written
//   2. boot the real binary with fake data (scripts/lib/ux-env.mjs) and drive the real UI along the steps with Playwright recordVideo
//   3. encode a silent VP9 webm into a scratch directory (the quality ladder stops at the first file under the budget) and write the captions
//      (<id>-tour.vtt), the transcript (<id>-tour.txt) and the story (<id>-tour.story.json, what the help page's story mode reads)
//   4. only now, with all four files complete and checked, move them over the old ones. A tour that fails to validate, to complete, to encode or to fit never
//      touches the files that are there: a broken tour cannot overwrite a good video.
// --validate stops after step 1. --check runs step 2 without recording or pauses (tests/ui/help-tours.spec.mjs): it fails when the UI has drifted.
// The files are served from the extension's web/ directory, same origin (CSP media-src 'self'); no sound, no autoplay, always captions and a transcript.
// Needs bin/nebula (npm run build) and ffmpeg. Loopback only.
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { bootEnv } from "./lib/ux-env.mjs";
import { TOURS_DIR, loadShippedTours, runTour, vtt, transcript, story } from "./lib/tours.mjs";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=").slice(1).join("=");
const names = args.filter((a) => !a.startsWith("--"));
const check = args.includes("--check");
const out = resolve(flag("out", "extensions/help/web/media"));
const budget = Number(flag("budget-kb", 600)) * 1024;

let tours;
try { tours = loadShippedTours(resolve(flag("tours", TOURS_DIR))); } catch (e) { console.error(e.message); process.exit(1); } // step 1
const todo = names.length ? names : Object.keys(tours);
for (const n of todo) if (!tours[n]) { console.error(`no tour called ${n}; tours: ${Object.keys(tours).join(", ")}`); process.exit(2); }
if (args.includes("--validate")) { console.log(`${Object.keys(tours).length} tours are valid: ${Object.keys(tours).join(", ")}`); process.exit(0); }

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
    const tour = tours[name];
    try {
      if (check) {
        const r = await runTour(env, tour, { slow: false });
        await r.close();
        console.log(`tour ${name}: ${r.cues.length} steps ok`);
        continue;
      }
      const scratch = mkdtempSync(join(tmpdir(), `tour-${name}-`));
      try {
        const r = await runTour(env, tour, { slow: true, video: { dir: scratch, size: { width: 1280, height: 720 } } }); // step 2: throws when a step fails
        const seconds = r.cues[r.cues.length - 1].end + 0.8;
        await r.close();
        if (seconds < 30 || seconds > 90) throw new Error(`${name}: ${Math.round(seconds)} s is outside 30 to 90 s`);
        const raw = join(scratch, readdirSync(scratch).find((x) => x.endsWith(".webm")));
        const staged = join(scratch, "staged");
        mkdirSync(staged);
        const e = encode(raw, join(staged, `${name}-tour.webm`), Math.max(0, r.offset - 0.1), Math.ceil(seconds)); // step 3
        writeFileSync(join(staged, `${name}-tour.vtt`), vtt(r.cues));
        writeFileSync(join(staged, `${name}-tour.txt`), transcript(tour.title, r.cues));
        writeFileSync(join(staged, `${name}-tour.story.json`), JSON.stringify(story(tour, r.cues, seconds), null, 1) + "\n");
        for (const f of readdirSync(staged)) if (!statSync(join(staged, f)).size) throw new Error(`${f} is empty`);
        for (const f of readdirSync(staged)) renameSync(join(staged, f), join(out, f)); // step 4: only now are the old files replaced
        const mf = resolve("extensions/help/nebula.json"), src = readFileSync(mf, "utf8");
        const lineRe = new RegExp(`("seconds": )\\d+(, "src": "web/media/${name}-tour\\.webm")`);
        if (lineRe.test(src)) writeFileSync(mf, src.replace(lineRe, `$1${Math.round(seconds)}$2`));
        console.log(`tour ${name}: ${r.cues.length} steps, ${Math.round(seconds)} s, ${(e.bytes / 1024).toFixed(0)} KB (${e.w} px, crf ${e.crf}) -> ${join(out, name + "-tour.webm")}`);
      } finally { rmSync(scratch, { recursive: true, force: true }); }
    } catch (e) {
      failed = true;
      console.error(`tour ${name} FAILED, the files of the last good recording are untouched: ${String(e.message ?? e)}`);
      if (e.cause?.diagnostics) console.error(JSON.stringify(e.cause.diagnostics));
    }
  }
} finally { await env.stop(); }
process.exit(failed ? 1 : 0);
