#!/usr/bin/env node
// node scripts/diagrams-live.mjs [dir]   Patch every docs/diagrams/*.html (or the HTML files in dir) to start in Live motion.
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { makeLive } from "./lib/diagrams-live.mjs";

const dir = process.argv[2] ?? join(import.meta.dirname, "..", "docs", "diagrams");
for (const f of readdirSync(dir).filter((x) => x.endsWith(".html")).sort()) {
  const p = join(dir, f), a = readFileSync(p, "utf8"), b = makeLive(a, f);
  if (a !== b) writeFileSync(p, b);
  console.log(`${f}: ${a === b ? "already live" : "patched to live"}`);
}
