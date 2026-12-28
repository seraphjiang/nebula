#!/usr/bin/env node
// Record the README animations of the architecture diagrams: node scripts/record-diagrams.mjs [--out docs/diagrams/img] [--only 01-system] [--scheme light|dark|both]
// Opens each interactive page (docs/diagrams/*.html, Live motion) in headless Chromium at a fixed viewport, enters the
// presentation stage (diagram only, no toolbar clutter), records a fixed window and encodes a looping animated WebP.
// Dependencies (nothing is installed by this script): playwright (the repo's devDependency) with its chromium, and
// ffmpeg with libwebp (`ffmpeg -encoders | grep libwebp_anim`). Output: img/<stem>-<scheme>.webp, each < 1.5 MB.
// The pages are static local files: no network, no application data. Deterministic apart from encoder timing jitter.
import { mkdirSync, mkdtempSync, readdirSync, rmSync, statSync } from "node:fs";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

export const VIEW = { width: 1280, height: 720 }, OUT_WIDTH = 1000, FPS = 10, SKIP_S = 2.5, SECONDS = 12, MAX_BYTES = 1.5 * 1024 * 1024;
const argv = process.argv.slice(2);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };

export function encodeArgs(inp, out, quality) {
  return ["-y", "-v", "error", "-ss", String(SKIP_S), "-t", String(SECONDS), "-i", inp, "-vf", `fps=${FPS},scale=${OUT_WIDTH}:-1:flags=lanczos`, "-loop", "0", "-an", "-c:v", "libwebp_anim", "-lossless", "0", "-quality", String(quality), "-compression_level", "6", "-preset", "drawing", out];
}

async function main() {
  const root = resolve(import.meta.dirname, "..");
  const dir = join(root, "docs", "diagrams"), out = resolve(val("out", join(dir, "img"))), only = val("only"), schemes = val("scheme", "both") === "both" ? ["light", "dark"] : [val("scheme")];
  const { chromium } = await import("playwright");
  mkdirSync(out, { recursive: true });
  const stems = readdirSync(dir).filter((f) => /^\d\d-.*\.html$/.test(f)).map((f) => f.slice(0, -5)).filter((s) => !only || s === only).sort();
  const tmp = mkdtempSync(join(tmpdir(), "diagrams-"));
  const browser = await chromium.launch();
  try {
    for (const stem of stems) for (const scheme of schemes) {
      const ctx = await browser.newContext({ viewport: VIEW, colorScheme: scheme, reducedMotion: "no-preference", deviceScaleFactor: 1, recordVideo: { dir: tmp, size: VIEW } });
      const page = await ctx.newPage();
      await page.goto(pathToFileURL(join(dir, stem + ".html")).href);
      await page.waitForSelector("#btn-motion");
      if ((await page.getAttribute("#btn-motion", "aria-pressed")) !== "true") throw new Error(`${stem}: not live by default (run scripts/diagrams-live.mjs)`);
      await page.click("#btn-present");
      await page.mouse.move(VIEW.width - 2, VIEW.height - 2); // park the pointer away from the diagram
      await page.waitForTimeout((SKIP_S + SECONDS + 0.5) * 1000);
      const video = page.video();
      await ctx.close();
      const src = await video.path();
      let q = 70, file = join(out, `${stem}-${scheme}.webp`);
      for (;;) {
        const r = spawnSync("ffmpeg", encodeArgs(src, file, q), { encoding: "utf8" });
        if (r.status !== 0) throw new Error(`ffmpeg failed for ${stem}: ${r.stderr}`);
        const size = statSync(file).size;
        if (size <= MAX_BYTES || q <= 30) { console.log(`${stem}-${scheme}.webp ${Math.round(size / 1024)} KB (quality ${q})`); if (size > MAX_BYTES) process.exitCode = 1; break; }
        q -= 10;
      }
    }
  } finally { await browser.close(); rmSync(tmp, { recursive: true, force: true }); }
}
if (import.meta.url === pathToFileURL(process.argv[1]).href) await main();
