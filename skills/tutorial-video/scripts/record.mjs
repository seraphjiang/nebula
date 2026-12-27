#!/usr/bin/env node
// Record a tour: node record.mjs <tour.json> (--url=http://host:port | --serve=dir) [options]   (see README.md)
//   --out=dir            output directory (default ./tour-out)
//   --scheme=light|dark  --viewport=desktop|phone|WIDTHxHEIGHT
//   --captions=burn|none burn: captions are drawn into the video; none: only the vtt and transcript (use with a <track> in a page)
//   --theme=file.json    overrides of the dot, cursor and caption style (keys: see DEFAULT_THEME in lib/tour.mjs)
//   --storage-state=file Playwright storage state of a signed-in session (or env TUTORIAL_STORAGE_STATE); or env TUTORIAL_USER and TUTORIAL_PASSWORD with tour.login
//   --pace=1.0           multiplier for the reading time (1.3 = slower)
//   --check              run the steps without recording or pauses: fails when the page drifted from the tour
//   --headed             show the browser
import { readFileSync } from "node:fs";
import { basename, resolve } from "node:path";
import { parseTour, formatIssues } from "./lib/tour.mjs";
import { record, parseViewport, serveDir } from "./lib/record.mjs";

const args = process.argv.slice(2), file = args.find((a) => !a.startsWith("--"));
const flag = (n, d) => { const a = args.find((x) => x.startsWith(`--${n}=`)); return a ? a.split("=").slice(1).join("=") : d; };
if (!file || (!flag("url") && !flag("serve"))) { console.error("usage: node record.mjs <tour.json> (--url=http://host:port | --serve=dir) [--out=dir] [--scheme=light|dark] [--viewport=desktop|phone|WxH] [--captions=burn|none] [--theme=file.json] [--storage-state=file] [--pace=1] [--check] [--headed]"); process.exit(2); }
const { tour, errors, warnings } = parseTour(readFileSync(file, "utf8"), basename(file));
if (warnings.length) console.warn(formatIssues(basename(file), warnings));
if (errors.length) { console.error(formatIssues(basename(file), errors)); process.exit(1); }
const server = flag("serve") ? await serveDir(flag("serve")) : null;
try {
  const r = await record({
    tour, baseUrl: server?.url ?? flag("url"), outDir: resolve(flag("out", "tour-out")), viewport: parseViewport(flag("viewport", "desktop")), scheme: flag("scheme", "light"),
    captions: flag("captions", "burn"), theme: flag("theme") ? JSON.parse(readFileSync(flag("theme"), "utf8")) : undefined,
    storageState: flag("storage-state", process.env.TUTORIAL_STORAGE_STATE), check: args.includes("--check"), headed: args.includes("--headed"), pace: Number(flag("pace", 1)),
  });
  if (args.includes("--check")) console.log(`${tour.id}: ${r.cues.length} steps ok`);
  else { console.log(`${tour.id}: ${r.cues.length} steps, ${Math.round(r.seconds)} s`); for (const f of r.files) console.log("  " + f); console.log("next: node postprocess.mjs <the webm> to compress it (optional, needs ffmpeg)"); }
} catch (e) { console.error(e.message); process.exitCode = 1; } finally { await server?.close(); }
