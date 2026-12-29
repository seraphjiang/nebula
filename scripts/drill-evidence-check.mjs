// Evidence check of a drill run folder (spec: evidence rules): at most 3 MB and 300 files, and nothing that leaks credentials, hostnames or paths.
// Problems are `<relative path>: <rule>`; the matched text is never echoed. File and directory names are checked with the same rules as contents.
// Symlinks are problems (never followed); stat/read errors are problems, not exceptions.
import { readdirSync, readFileSync, lstatSync } from "node:fs";
import { join, relative } from "node:path";

export const MAX_BYTES = 3 * 1024 * 1024;
export const MAX_FILES = 300;
const TEXT_EXT = /\.(?:json|jsonl|txt|md|html?|ass|srt|log|csv|ya?ml|svg|js|mjs)$/i;

// Literal rules apply to every file (binary-safe: bytes read as latin1) and to names; compared case-insensitively.
const LITERAL = [
  ["Bearer token marker", "bearer "], ["absolute path /home/", "/home/"], ["absolute path /tmp/", "/tmp/"], ["absolute path /Users/", "/users/"],
  ["absolute path /root/", "/root/"], ["absolute path /var/", "/var/"], ["absolute path /opt/", "/opt/"], ["absolute path C:\\", "c:\\"],
  ["session cookie name nebula_session", "nebula_session"],
];
const CRED_BEFORE = /(?:bearer|token|secret|key|cookie|password|authorization).{0,12}$/is; // a credential word ending within 12 characters before a value

// Hostname rule (text only): any IPv4 address (even glued to other characters), any host:port (host is `localhost` or contains a dot) and any URL whose host
// is not exactly the placeholder `localhost`. A bare `localhost` is allowed. All scans are single-pass patterns of bounded repetition (no nested quantifiers).
function hostProblem(s) {
  for (const m of s.matchAll(/(?<!\d)(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?!\d)/g)) if (m.slice(1).every((o) => Number(o) <= 255)) return true;
  for (const m of s.matchAll(/https?:\/\/([^\s/"'<>?#]+)/gi)) if (!/^localhost$/i.test(m[1])) return true;
  for (const m of s.matchAll(/[A-Za-z0-9.-]{1,253}:(\d{2,5})(?!\d)/g)) {
    const host = m[0].slice(0, m[0].lastIndexOf(":")).replace(/\.+$/, "");
    if (host.toLowerCase() === "localhost" || host.includes(".")) return true;
  }
  return false;
}

// Token rule (text only). Ids: a 32- or 16-character lowercase hex piece, bounded by non-alphanumerics (a trace or span id, also in `/traces/<id>`, `trace=<id>`),
// is fine on its own, but a problem when a credential word (bearer, token, secret, key, cookie, password, authorization) ends within the 12 characters before it.
// After removing the fine ids, any run of 32+ base64/hex-looking characters containing a letter and a digit is a problem.
const ID = /(?<![A-Za-z0-9])(?:[0-9a-f]{32}|[0-9a-f]{16})(?![A-Za-z0-9])/g;
function tokenProblem(s) {
  for (const m of s.matchAll(ID)) if (CRED_BEFORE.test(s.slice(Math.max(0, m.index - 25), m.index))) return true;
  for (const m of s.replace(ID, " ").matchAll(/[A-Za-z0-9+/=_-]{32,}/g)) if (/\d/.test(m[0]) && /[A-Za-z]/.test(m[0])) return true;
  return false;
}

function walk(dir, rel, out, problems) {
  let ents;
  try { ents = readdirSync(dir, { withFileTypes: true }); } catch { problems.push(`${rel || "."}: cannot read directory`); return; }
  for (const e of ents) {
    const p = join(dir, e.name), r = rel ? join(rel, e.name) : e.name;
    out.names.push(r);
    if (e.isSymbolicLink()) problems.push(`${r}: symlink (not followed)`);
    else if (e.isDirectory()) walk(p, r, out, problems);
    else if (e.isFile()) out.files.push([p, r]);
    else problems.push(`${r}: not a regular file`);
  }
}

/** @param {string} dir @param {{ secrets?: string[], cookie?: string }} [opts] */
export function checkEvidence(dir, { secrets = [], cookie } = {}) {
  const problems = [];
  const out = { files: [], names: [] };
  try { if (!lstatSync(dir).isDirectory()) return { ok: false, problems: [".: not a folder"] }; } catch { return { ok: false, problems: [".: cannot read folder"] }; }
  walk(dir, "", out, problems);
  const secs = [...new Set([...secrets, cookie].filter((s) => typeof s === "string" && s.length > 0).flatMap((s) => [s, encodeURIComponent(s)]))];
  const rules = (rel, s, buf, text, suffix) => {
    const low = s.toLowerCase();
    const shown = secs.reduce((a, v) => a.split(v).join("[redacted]"), rel).replace(/[A-Za-z0-9+/=_-]{32,}/g, "[redacted]"); // a name can itself be the leak
    const hit = (rule) => problems.push(`${shown}: ${rule}${suffix}`);
    for (const [rule, lit] of LITERAL) if (low.includes(lit)) hit(rule);
    if (secs.some((v) => s.includes(v) || (buf && buf.includes(Buffer.from(v))))) hit("contains a known secret value");
    if (!text) return;
    if (hostProblem(s)) hit("hostname or IP address (only the placeholder localhost is allowed)");
    if (tokenProblem(s)) hit("long token-like string (32+ characters)");
  };
  let total = 0;
  const sized = [];
  for (const [p, rel] of out.files) {
    try { const n = lstatSync(p).size; total += n; sized.push([p, rel, n]); } catch { problems.push(`${rel}: cannot stat`); }
  }
  if (total > MAX_BYTES) problems.push(`.: folder is ${total} bytes, over the 3 MB limit`);
  if (out.files.length > MAX_FILES) problems.push(`.: ${out.files.length} files, over the ${MAX_FILES} files limit`);
  for (const rel of out.names.sort()) rules(rel, rel, null, true, " (in the file name)");
  for (const [p, rel, n] of sized.sort((a, b) => (a[1] < b[1] ? -1 : 1))) {
    if (n > MAX_BYTES) continue; // already over the size limit; not scanned
    let buf;
    try { buf = readFileSync(p); } catch { problems.push(`${rel}: cannot read`); continue; }
    rules(rel, buf.toString("latin1"), buf, TEXT_EXT.test(rel) || !buf.subarray(0, 8000).includes(0), "");
  }
  return { ok: problems.length === 0, problems };
}
