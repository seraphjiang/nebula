// Pure helpers for the size tooling (no I/O except reading the files it is pointed at). Covered by size-lib.test.mjs.
import { readFileSync, existsSync, readdirSync, statSync } from "node:fs";
import { gzipSync, brotliCompressSync, constants } from "node:zlib";
import { join } from "node:path";

export const METRIC_VERSION = 1;

/** Raw, gzip (level 9) and brotli (quality 11) sizes of a buffer. */
export function measureBuffer(buf) {
  return {
    raw: buf.length,
    gzip: gzipSync(buf, { level: 9 }).length,
    brotli: brotliCompressSync(buf, { params: { [constants.BROTLI_PARAM_QUALITY]: 11, [constants.BROTLI_PARAM_SIZE_HINT]: buf.length } }).length,
  };
}
export const measureFile = (p) => measureBuffer(readFileSync(p));

export const sumSizes = (rows) => rows.reduce((a, r) => ({ raw: a.raw + r.raw, gzip: a.gzip + r.gzip, brotli: a.brotli + r.brotli }), { raw: 0, gzip: 0, brotli: 0 });

/** Static `import ... from "./x.js"` edges of a built (minified) ES module, and dynamic `import("./x.js")` edges. */
export const staticImports = (src) => [...src.matchAll(/(?:^|[;}])\s*(?:import|export)\s*(?:[^"'`;]*?from)?\s*"\.\/([^"]+\.js)"/g)].map((m) => m[1]);
export const dynamicImports = (src) => [...src.matchAll(/import\("\.\/([^"]+\.js)"\)/g)].map((m) => m[1]);

/** Bare specifiers a built module imports statically (`from"preact"`, `from"@nebula/ui/data"`): the shared kit, resolved through kit.json. */
export const bareImports = (src) => [...src.matchAll(/(?:^|[;}])\s*(?:import|export)\s*(?:[^"'`;]*?from)?\s*"((?:@nebula\/|preact)[^"]*)"/g)].map((m) => m[1]);

/** The entry file plus everything it imports statically, as a sorted list of file names. `kit` ({ files: specifier -> file }, from kit.json) resolves the shared-kit specifiers. */
export function closure(dir, entry, kit) {
  const seen = new Set();
  const walk = (f) => {
    if (seen.has(f)) return;
    seen.add(f);
    const src = readFileSync(join(dir, f), "utf8");
    for (const c of staticImports(src)) walk(c);
    if (kit) for (const sp of bareImports(src)) if (kit.files?.[sp]) walk(kit.files[sp]);
  };
  walk(entry);
  return [...seen].sort();
}

export function listFiles(dir) {
  const out = [];
  const walk = (d) => { for (const n of readdirSync(d).sort()) { const p = join(d, n); statSync(p).isDirectory() ? walk(p) : out.push(p.slice(dir.length + 1)); } };
  if (existsSync(dir)) walk(dir);
  return out.filter((f) => f !== ".gitkeep" && !f.endsWith(".map"));
}

/** Median of numbers; undefined for an empty list. */
export function median(xs) {
  if (!xs.length) return undefined;
  const s = [...xs].sort((a, b) => a - b), m = s.length >> 1;
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
}

/**
 * Flatten a size report into { "home.gzip": n, "ext.explore.gzip": n, ... } (the numbers kept in the history).
 * Only numbers; anything not measured in this run is simply absent.
 */
export function flattenReport(r) {
  const f = {};
  const put = (k, v) => { if (typeof v === "number" && Number.isFinite(v)) f[k] = v; };
  for (const [name, g] of [["home", r.home], ["homeLoaded", r.homeLoaded], ["login", r.login]]) {
    if (!g) continue;
    put(`${name}.raw`, g.total.raw); put(`${name}.gzip`, g.total.gzip); put(`${name}.brotli`, g.total.brotli); put(`${name}.files`, g.files.length);
  }
  if (r.shell) { put("shell.raw", r.shell.total.raw); put("shell.gzip", r.shell.total.gzip); put("shell.brotli", r.shell.total.brotli); put("shell.files", r.shell.files.length); }
  for (const [id, e] of Object.entries(r.extensions ?? {})) { put(`ext.${id}.raw`, e.total.raw); put(`ext.${id}.gzip`, e.total.gzip); put(`ext.${id}.brotli`, e.total.brotli); }
  if (r.ui) { put("ui.raw", r.ui.total.raw); put("ui.gzip", r.ui.total.gzip); put("ui.brotli", r.ui.total.brotli); }
  if (r.go) { put("go.bytes", r.go.bytes); put("go.gzip", r.go.gzip); }
  const b = r.browser;
  if (b && !b.skipped) {
    put("browser.readyMs", b.readyMs); put("browser.fcpMs", b.fcpMs); put("browser.requestsToReady", b.requestsToReady); put("browser.transferToReady", b.transferToReady);
    put("browser.requestsTotal", b.requestsTotal); put("browser.transferTotal", b.transferTotal); put("browser.longTasks", b.longTasks); put("browser.longTaskMs", b.longTaskMs);
    if (b.wire) { put("browser.wireIdentity", b.wire.identity); put("browser.wireGzip", b.wire.gzip); put("browser.wireBrotli", b.wire.br); }
  }
  return f;
}

/** Parse a JSONL history file's text; malformed lines are skipped (an editor or a merge may leave a blank one). */
export function parseHistory(text) {
  const out = [];
  for (const l of text.split("\n")) { if (!l.trim()) continue; try { const e = JSON.parse(l); if (e && e.metrics) out.push(e); } catch { /* skip */ } }
  return out;
}

/**
 * Regression check on the homepage critical path: fail when gzip grew by more than maxPct versus the last recorded entry.
 * `allow` (the NEBULA_SIZE_ALLOW_GROWTH environment variable) turns the failure into an accepted, reported growth.
 */
export function checkRegression(current, history, { maxPct = 10, allow = false, key = "home.gzip" } = {}) {
  const last = [...history].reverse().find((e) => typeof e.metrics?.[key] === "number");
  if (!last || typeof current[key] !== "number") return { ok: true, key, note: "no recorded value to compare with" };
  const base = last.metrics[key], now = current[key];
  const pct = base === 0 ? 0 : ((now - base) / base) * 100;
  const grew = pct > maxPct;
  return { ok: !grew || allow, allowed: grew && allow, key, base, now, pct: Math.round(pct * 10) / 10, maxPct, sha: last.sha,
    note: grew ? `${key} grew ${pct.toFixed(1)}% (${base} -> ${now} B) versus ${last.sha}, limit ${maxPct}%${allow ? " (allowed by NEBULA_SIZE_ALLOW_GROWTH)" : "; set NEBULA_SIZE_ALLOW_GROWTH=1 to accept it deliberately"}` : `${key} ${base} -> ${now} B (${pct >= 0 ? "+" : ""}${pct.toFixed(1)}%), within ${maxPct}%` };
}

const BARS = "▁▂▃▄▅▆▇█";
/** Unicode sparkline of a number series (flat series render as the lowest bar). */
export function sparkline(xs) {
  if (!xs.length) return "";
  const lo = Math.min(...xs), hi = Math.max(...xs);
  return xs.map((x) => BARS[hi === lo ? 0 : Math.min(7, Math.floor(((x - lo) / (hi - lo)) * 7.999))]).join("");
}

const fmtBytes = (n) => (n >= 10240 ? (n / 1024).toFixed(1) + " KiB" : n + " B");
const fmtVal = (k, v) => (v === undefined ? "" : /(Bytes|bytes|\.raw|\.gzip|\.brotli|transfer|wire)/i.test(k) ? fmtBytes(v) : /Ms$/.test(k) ? v.toFixed(1) + " ms" : String(Math.round(v * 10) / 10));
const fmtDelta = (k, d) => (d === undefined ? "" : d === 0 ? "0" : (d > 0 ? "+" : "-") + fmtVal(k, Math.abs(d)));

export const TREND_GROUPS = [
  ["Homepage critical path (what a signed-in first load needs before the app is ready)", /^home\./],
  ["Homepage as loaded by the browser (every file Chromium requested until idle, including lazy chunks and the agent panel)", /^homeLoaded\./],
  ["Sign-in path", /^login\./],
  ["Whole shell build", /^shell\./],
  ["Extension bundles", /^ext\./],
  ["UI kit and Go binary", /^(ui|go)\./],
  ["Browser, headless Chromium, cold cache, loopback", /^browser\./],
];

/** Markdown trend page from the history: latest, delta vs the previous run and vs 10 runs ago, sparkline of the last 20. */
export function trendMarkdown(history) {
  const lines = ["# Size trend", "",
    "Generated by `npm run size -- --record` from `docs/perf/size-history.jsonl`. Do not edit. Gzip is level 9, brotli quality 11. See [PERF.md](../PERF.md#size-tracking).", ""];
  if (!history.length) return lines.concat(["No runs recorded yet.", ""]).join("\n");
  const last = history.at(-1), prev = history.at(-2), ten = history.length > 10 ? history.at(-11) : history[0];
  lines.push(`Latest: \`${last.sha}\` ${last.subject} (${last.ts}). ${history.length} run(s) recorded.`, "");
  const keys = [...new Set(history.flatMap((e) => Object.keys(e.metrics)))];
  for (const [title, re] of TREND_GROUPS) {
    const ks = keys.filter((k) => re.test(k) && !/\.files$/.test(k) && (!/\.raw$/.test(k) || /^(home|homeLoaded|login|shell)\./.test(k)));
    if (!ks.length) continue;
    lines.push(`## ${title}`, "", "| Metric | Latest | vs previous | vs 10 runs ago | Last 20 |", "|---|---:|---:|---:|---|");
    for (const k of ks) {
      const v = last.metrics[k];
      const series = history.slice(-20).map((e) => e.metrics[k]).filter((x) => typeof x === "number");
      const d = (ref) => (ref && typeof ref.metrics[k] === "number" && typeof v === "number" ? v - ref.metrics[k] : undefined);
      lines.push(`| \`${k}\` | ${fmtVal(k, v)} | ${fmtDelta(k, d(prev))} | ${history.length > 1 ? fmtDelta(k, d(ten)) : ""} | ${sparkline(series)} |`);
    }
    lines.push("");
  }
  return lines.join("\n");
}

/** Markdown of one size report (the per-file tables). */
export function reportMarkdown(r) {
  const row = (name, m) => `| ${name} | ${m.raw} | ${m.gzip} | ${m.brotli} |`;
  const head = ["| File | Raw B | Gzip B | Brotli B |", "|---|---:|---:|---:|"];
  const out = [`# Size report${r.sha ? ` (${r.sha})` : ""}`, ""];
  const group = (title, g) => { if (!g) return; out.push(`## ${title}`, "", ...head, ...g.files.map((f) => row(f.file, f)), row("**total**", g.total), ""); };
  group("Homepage critical path", r.home);
  group("Homepage as loaded by the browser (all requested files until network idle)", r.homeLoaded);
  group("Sign-in path", r.login);
  group("Shell (every file)", r.shell);
  for (const [id, e] of Object.entries(r.extensions ?? {})) group(`Extension ${id}`, e);
  group("@nebula/ui", r.ui);
  if (r.go) out.push("## Go binary (stripped, `-ldflags \"-s -w\"`)", "", `${r.go.bytes} B raw, ${r.go.gzip} B gzip`, "");
  if (r.browser) {
    out.push("## Browser (headless Chromium, cold cache, loopback)", "");
    if (r.browser.skipped) out.push(`Skipped: ${r.browser.skipped}`, "");
    else {
      const b = r.browser;
      out.push("| Metric | Value |", "|---|---:|", `| runs (median) | ${b.runs} |`, `| ready (navigation start to data-ready) | ${b.readyMs} ms |`, `| first contentful paint | ${b.fcpMs ?? "n/a"} ms |`,
        `| requests until ready | ${b.requestsToReady} |`, `| transfer until ready | ${b.transferToReady} B |`, `| requests total (network idle) | ${b.requestsTotal} |`, `| transfer total | ${b.transferTotal} B |`,
        `| long tasks (over 50 ms) | ${b.longTasks} (${b.longTaskMs} ms) |`);
      if (b.wire) out.push(`| wire bytes, no Accept-Encoding / gzip / br (same files, server negotiated) | ${b.wire.identity} / ${b.wire.gzip} / ${b.wire.br} B |`);
      out.push("");
    }
  }
  return out.join("\n");
}
