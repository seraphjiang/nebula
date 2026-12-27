#!/usr/bin/env node
// Static security scan of the repository and of every extension (X29.2). A thin wrapper around `nebula scan repo` and
// `nebula ext scan`; the scanner itself is core/secscan (docs/SECURITY-SCANNING.md). Needs Go (or NEBULA_BIN).
//
//   node scripts/security-scan.mjs [--fail-on high] [--format text|json|sarif] [--out-dir dir] [--only repo|ext] [--ext dir]...
//
// Without --ext every extensions/<name>/ with a nebula.json is scanned as the server would at admission (built bundle,
// the allowlist compiled into the binary for first-party extensions). Build the extensions first (npm run build:ext) so
// their bundles are scanned; sources only are scanned with a warning otherwise. Exit status 1 when any scan has a finding
// at or above --fail-on that no allowlist entry covers, 2 on a usage or setup error.
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

export function parseArgs(argv) {
  const o = { failOn: "high", format: "text", outDir: "", only: "", exts: [] };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i], next = () => { if (i + 1 >= argv.length) throw new Error(`${a} needs a value`); return argv[++i]; };
    if (a === "--fail-on") o.failOn = next();
    else if (a === "--format") o.format = next();
    else if (a === "--out-dir") o.outDir = next();
    else if (a === "--only") o.only = next();
    else if (a === "--ext") o.exts.push(next());
    else throw new Error(`unknown argument ${a}`);
  }
  if (!["text", "json", "sarif"].includes(o.format)) throw new Error(`--format must be text, json or sarif, not ${o.format}`);
  if (!["", "repo", "ext"].includes(o.only)) throw new Error("--only must be repo or ext");
  if (o.format !== "text" && !o.outDir) throw new Error("--format json|sarif needs --out-dir (one file per scan)");
  return o;
}

/** The extension directories to scan (extensions/<name> with a nebula.json, not _shared). */
export function extensionDirs(repo = root) {
  const base = join(repo, "extensions");
  return readdirSync(base, { withFileTypes: true })
    .filter((d) => d.isDirectory() && !d.name.startsWith("_") && existsSync(join(base, d.name, "nebula.json")))
    .map((d) => join(base, d.name)).sort();
}

function binary() {
  if (process.env.NEBULA_BIN) return process.env.NEBULA_BIN;
  const dir = join(tmpdir(), "nebula-secscan"); mkdirSync(dir, { recursive: true });
  const bin = join(dir, "nebula");
  const r = spawnSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: root, stdio: "inherit" });
  if (r.status !== 0) throw new Error("go build failed (set NEBULA_BIN to use a prebuilt nebula)");
  return bin;
}

function run(bin, args, label, o, outName) {
  const a = [...args, "--fail-on", o.failOn, "--format", o.format];
  if (o.outDir) { mkdirSync(o.outDir, { recursive: true }); a.push("--out", join(o.outDir, `${outName}.${o.format === "sarif" ? "sarif" : "json"}`)); }
  console.log(`== ${label}`);
  const r = spawnSync(bin, a, { cwd: root, stdio: "inherit" });
  return r.status ?? 2;
}

export function main(argv) {
  let o;
  try { o = parseArgs(argv); } catch (e) { console.error(`security-scan: ${e.message}`); return 2; }
  let bin;
  try { bin = binary(); } catch (e) { console.error(`security-scan: ${e.message}`); return 2; }
  let worst = 0;
  const note = (s) => { worst = Math.max(worst, s); };
  if (o.only !== "ext") note(run(bin, ["scan", "repo", "--root", root], "repository", o, "repo"));
  if (o.only !== "repo") {
    const dirs = o.exts.length ? o.exts.map((d) => resolve(d)) : extensionDirs();
    for (const d of dirs) {
      const name = d.split("/").pop();
      const m = (() => { try { return JSON.parse(readFileSync(join(d, "nebula.json"), "utf8")).web?.entry; } catch { return undefined; } })();
      if (m && !existsSync(join(d, m))) console.warn(`warning: ${name} is not built (${m} is missing); only its manifest and static files are scanned. Run npm run build:ext.`);
      note(run(bin, ["ext", "scan", d, "--first-party"], `extension ${name}`, o, `ext-${name}`));
    }
  }
  return worst;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) process.exit(main(process.argv.slice(2)));
