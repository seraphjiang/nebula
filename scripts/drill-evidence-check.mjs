// Evidence check of a drill run folder (spec: evidence rules): at most 3 MB and 300 files, and nothing that leaks credentials, hostnames or paths.
// Problems are `<relative file>: <rule>`; the matched text is never echoed.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

export const MAX_BYTES = 3 * 1024 * 1024;
export const MAX_FILES = 300;
const TEXT_EXT = /\.(?:json|jsonl|txt|md|html?|ass|srt|log|csv|ya?ml|svg|js|mjs)$/i;

// Literal rules apply to every file (binary-safe: the bytes are read as latin1). Pattern rules apply to text files only, where they mean something.
const LITERAL = [["Bearer token marker", "Bearer "], ["absolute path /home/", "/home/"], ["absolute path /tmp/", "/tmp/"], ["session cookie name nebula_session", "nebula_session"]];
// Hostname rule: any IPv4 address, any host:port (host with a dot, or localhost) and any URL whose host is not the placeholder `localhost` is a problem. A bare `localhost` is allowed.
const HOST = /\b(?:\d{1,3}\.){3}\d{1,3}\b|\b(?:localhost|[a-z0-9-]+(?:\.[a-z0-9-]+)+):\d{2,5}\b|https?:\/\/(?!localhost(?![\w.-]))[^\s/"']+/i;
// Token rule: 32 or more base64/hex-looking characters that include a digit.
const TOKEN = /[A-Za-z0-9+/=_-]{32,}/g;
const looksTokenish = (s) => /\d/.test(s) && /[A-Za-z]/.test(s);

function walk(dir, out = []) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name);
    if (e.isDirectory()) walk(p, out); else if (e.isFile()) out.push(p);
  }
  return out;
}

/** @param {string} dir @param {{ secrets?: string[], cookie?: string }} [opts] */
export function checkEvidence(dir, { secrets = [], cookie } = {}) {
  const problems = [];
  let files;
  try { files = walk(dir); } catch { return { ok: false, problems: [`.: cannot read folder`] }; }
  const secs = [...new Set([...secrets, cookie].filter((s) => typeof s === "string" && s.length > 0).flatMap((s) => [s, encodeURIComponent(s)]))];
  let total = 0;
  for (const f of files) total += statSync(f).size;
  if (total > MAX_BYTES) problems.push(`.: folder is ${total} bytes, over the 3 MB limit`);
  if (files.length > MAX_FILES) problems.push(`.: ${files.length} files, over the ${MAX_FILES} files limit`);
  for (const f of files.sort()) {
    const rel = relative(dir, f);
    const buf = readFileSync(f);
    const s = buf.toString("latin1");
    const text = TEXT_EXT.test(f) || !buf.subarray(0, 8000).includes(0);
    const hit = (rule) => problems.push(`${rel}: ${rule}`);
    for (const [rule, lit] of LITERAL) if (s.includes(lit)) hit(rule);
    if (secs.some((v) => s.includes(v) || buf.includes(Buffer.from(v)))) hit("contains a known secret value");
    if (!text) continue;
    if (HOST.test(s)) hit("hostname or IP address (only the placeholder localhost is allowed)");
    if ((s.match(TOKEN) ?? []).some(looksTokenish)) hit("long token-like string (32+ characters)");
  }
  return { ok: problems.length === 0, problems };
}
