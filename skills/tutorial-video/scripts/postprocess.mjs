#!/usr/bin/env node
// Optional post-processing with ffmpeg: node postprocess.mjs <video.webm> [--out=dir] [--budget-kb=800] [--mp4] [--burn=captions.vtt] [--fontsdir=dir]
// Writes <name>.small.webm (VP9, no audio, a quality ladder that stops at the first file under the budget), optionally <name>.mp4 (H.264, plays everywhere),
// optionally <name>.burned.webm (captions drawn by ffmpeg from a vtt, needs the subtitles filter = libass) and <name>.thumb.jpg.
// Without ffmpeg it prints how to install it and exits 0: the raw recording from record.mjs is already usable.
import { spawnSync, execFileSync } from "node:child_process";
import { mkdirSync, statSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export const INSTALL_HINT = "ffmpeg not found (optional). Install: Debian/Ubuntu `sudo apt-get install -y ffmpeg`, macOS `brew install ffmpeg`, Windows `winget install ffmpeg`. The raw webm, vtt, transcript and poster from record.mjs are still usable.";
export const hasFfmpeg = (bin = "ffmpeg") => { try { return spawnSync(bin, ["-version"], { stdio: "ignore" }).status === 0; } catch { return false; } };
export const hasFilter = (name, bin = "ffmpeg") => { try { return new RegExp(`\\b${name}\\b`).test(execFileSync(bin, ["-hide_banner", "-filters"], { encoding: "utf8" })); } catch { return false; } };
const run = (args, bin) => execFileSync(bin, ["-y", "-loglevel", "error", ...args]);

/** Returns the list of files written. With no ffmpeg returns [] after printing the hint (or throws when opts.strict). */
export function postprocess(input, { out = dirname(input), budgetKb = 800, mp4 = false, burn, fontsdir, bin = "ffmpeg", log = console.log, strict = false } = {}) {
  if (!hasFfmpeg(bin)) { if (strict) throw new Error(INSTALL_HINT); log(INSTALL_HINT); return []; }
  mkdirSync(out, { recursive: true });
  const name = basename(input).replace(/\.[^.]+$/, ""), files = [];
  const budget = budgetKb * 1024, dest = join(out, `${name}.small.webm`);
  let fit = false;
  for (const [w, crf] of [[1280, 34], [1280, 40], [1152, 44], [1024, 48], [960, 54]]) {
    run(["-i", input, "-an", "-c:v", "libvpx-vp9", "-crf", String(crf), "-b:v", "0", "-deadline", "good", "-cpu-used", "2", "-row-mt", "1", "-vf", `scale='min(${w},iw)':-2:flags=lanczos,fps=15`, "-pix_fmt", "yuv420p", dest], bin);
    if (statSync(dest).size <= budget) { fit = true; break; }
  }
  if (!fit) log(`warning: ${dest} is ${Math.round(statSync(dest).size / 1024)} KB, over the ${budgetKb} KB budget at the lowest setting: shorten the tour`);
  files.push(dest);
  if (mp4) { const f = join(out, `${name}.mp4`); run(["-i", input, "-an", "-c:v", "libx264", "-crf", "26", "-preset", "slow", "-pix_fmt", "yuv420p", "-movflags", "+faststart", f], bin); files.push(f); }
  if (burn) {
    if (!hasFilter("subtitles", bin)) log("skipping --burn: this ffmpeg has no subtitles filter (libass). Use record.mjs --captions=burn instead, which needs no libass.");
    else { const f = join(out, `${name}.burned.webm`); const esc = resolve(burn).replace(/[\\:']/g, "\\$&"); run(["-i", input, "-an", "-vf", `subtitles='${esc}'${fontsdir ? `:fontsdir='${resolve(fontsdir)}'` : ""}`, "-c:v", "libvpx-vp9", "-crf", "36", "-b:v", "0", f], bin); files.push(f); }
  }
  const t = join(out, `${name}.thumb.jpg`);
  run(["-i", input, "-ss", "1", "-frames:v", "1", "-q:v", "3", t], bin);
  files.push(t);
  return files;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const args = process.argv.slice(2), file = args.find((a) => !a.startsWith("--"));
  const flag = (n) => { const a = args.find((x) => x.startsWith(`--${n}=`)); return a ? a.split("=").slice(1).join("=") : undefined; };
  if (!file) { console.error("usage: node postprocess.mjs <video.webm> [--out=dir] [--budget-kb=800] [--mp4] [--burn=captions.vtt] [--fontsdir=dir]"); process.exit(2); }
  try { for (const f of postprocess(file, { out: flag("out"), budgetKb: Number(flag("budget-kb") ?? 800), mp4: args.includes("--mp4"), burn: flag("burn"), fontsdir: flag("fontsdir") })) console.log(f); }
  catch (e) { console.error(String(e.message).split("\n")[0]); process.exit(1); }
}
