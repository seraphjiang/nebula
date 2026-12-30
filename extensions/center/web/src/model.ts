import { looksSecret, rateLimited, SECRET_KEY_TEXT } from "../../../_shared/src/plain";
// Pure logic of the Extension center page: roles, plain words for states and permissions, the permission diff, the scan summary, form checks and
// plain refusals. No DOM, no calls (store.ts makes those), so tests/ext/center.test.mjs can run it as it is.

export interface Key { keyId: string; state: "active" | "retired" | "revoked"; createdAt: string }
export interface Namespace { prefix: string; state: "pending" | "verified"; method?: string; domain?: string; challenge?: string; claimedAt: string; verifiedAt?: string }
export interface Publisher { id: string; userId: string; displayName: string; contact?: string; status: "pending" | "verified" | "suspended"; statusReason?: string; createdAt: string; keys: Key[]; namespaces: Namespace[] }
export interface Comment { id: string; author: string; role: "publisher" | "reviewer"; kind: "comment" | "changes_requested" | "rejected"; text: string; at: string }
export interface Diff { first?: boolean; previous?: string; addedPermissions?: string[]; removedPermissions?: string[]; addedHosts?: string[]; newServer?: boolean; addedProvides?: string[]; addedDependencies?: string[]; safeActions?: string[]; addedSafeActions?: string[]; addedEgressHosts?: string[]; removedEgressHosts?: string[]; addedContributions?: string[]; raisedLimits?: string[] }
export interface Finding { rule: string; severity: string; file?: string; line?: number; message: string; fix?: string }
export interface Scan { status?: string; rulesVersion?: string; counts?: Record<string, number>; findings?: Finding[]; truncated?: boolean }
export type SubState = "submitted" | "approved" | "changes_requested" | "rejected" | "published";
export interface Submission { id: string; publisherId: string; extensionId: string; version: string; digest: string; keyId: string; size: number; name?: string; description?: string; permissions: string[]; state: SubState; reason?: string; approvalId?: string; createdAt: string; updatedAt: string; scan?: Scan; diff?: Diff; comments?: Comment[] }
export interface VersionInfo { version: string; digest: string; publishedAt: string; yanked: boolean; yankReason?: string; yankedBy?: "publisher" | "reviewer"; deprecated?: string; revoked: boolean; revokeReason?: string; revokedBy?: "publisher" | "reviewer" }
export interface CenterExt { id: string; publisherId: string; versions: VersionInfo[] }
export interface Info { /** false: the center is not switched on (the server answers 200, not 404) */ enabled?: boolean; configured: boolean; indexKeyId?: string; indexKey?: string; serial: number; extensions: number; publishers: number; openSubmissions: number }
export interface Said { code: string; text: string; status: number; /** seconds the server asked to wait (429 only) */ retryAfter?: number }

type Tone = "neutral" | "primary" | "success" | "warning" | "danger" | "info";

/** Administrators run the center today (the server's `admin` scope); everyone else with an account is a publisher. */
export const isAdmin = (u: { roles: readonly string[]; scopes?: readonly string[] }): boolean => (u.scopes ?? []).includes("admin") || u.roles.includes("admin");

export const PUBLISHER_STATUS: Record<string, { label: string; tone: Tone; text: string }> = {
  pending: { label: "Waiting for verification", tone: "warning", text: "An administrator has to verify this publisher before anything can be submitted." },
  verified: { label: "Verified", tone: "success", text: "May submit versions inside verified namespaces." },
  suspended: { label: "Suspended", tone: "danger", text: "Nothing new can be submitted. Published versions stay as they are." },
};
export const publisherStatus = (s?: string) => PUBLISHER_STATUS[s ?? ""] ?? { label: "Unknown", tone: "neutral" as Tone, text: "" };

export const SUB_STATE: Record<string, { label: string; tone: Tone; text: string }> = {
  submitted: { label: "Waiting for review", tone: "info", text: "It passed the automated checks and waits for a reviewer." },
  approved: { label: "Approved, not published", tone: "primary", text: "A reviewer approved exactly this package. Publishing signs it into the index." },
  changes_requested: { label: "Changes requested", tone: "warning", text: "Sent back. This version is closed; submit a changed package as a new version." },
  rejected: { label: "Rejected", tone: "danger", text: "Rejected for good. This package will not be published." },
  published: { label: "Published", tone: "success", text: "Live in the signed index." },
};
export const submissionState = (s?: string) => SUB_STATE[s ?? ""] ?? { label: "Unknown", tone: "neutral" as Tone, text: "" };
/** A submission a reviewer can still decide on. */
export const isOpen = (s: Submission): boolean => s.state === "submitted";

/** What a permission means, in words (the same permissions the install dialog explains). Unknown ones are shown as they are, so nothing is hidden by a missing entry. */
const PERMS: [RegExp, (m: RegExpExecArray) => string, boolean][] = [
  [/^kv$/, () => "Keep its own small key/value data", false],
  [/^kv:read:(.+)$/, (m) => `Read the key/value data of ${m[1]}`, false],
  [/^datasource:(.+)$/, (m) => (m[1] === "*" ? "Query all data sources" : `Query the data source "${m[1]}"`), false],
  [/^http:(.+)$/, (m) => `Call ${m[1]} over the network`, true],
  [/^events:(.+)$/, (m) => `Listen to the "${m[1]}" event`, false],
  [/^secret:(.+)$/, (m) => `Use the stored secret "${m[1]}"`, true],
  [/^agent:invoke$/, () => "Ask the AI assistant to act", false],
  [/^agent:contribute$/, () => "Add tools or views to the agent sidebar; the read only actions it lists run without asking", false],
  [/^page:capture$/, () => "Take pictures of the page you are on", true],
  [/^page:context$/, () => "Describe the page you are on", false],
  [/^journey:emit$/, () => "Record steps of what you do on its pages", false],
  [/^access:share$/, () => "Change who can open your documents", true],
  [/^access:admin$/, () => "Change who has which role in the workspace", true],
  [/^center:admin$/, () => "Run the extension center (approve and publish signed packages, verify publishers, revoke keys)", true],
  [/^agent:admin$/, () => "Change where your data and the provider key go (agent provider, endpoint, MCP servers)", true],
  [/^help:viewer$/, () => "Show the help pages of the product", false],
  [/^viz:render$/, () => "See the data shown in panels of its types", false],
  [/^notify:(provide|send)$/, (m) => (m[1] === "send" ? "Send notices" : "Provide a notice channel"), true],
  [/^mcp:(.+)$/, (m) => `Use the MCP server "${m[1]}"`, false],
];
export function permissionWord(p: string): { id: string; text: string; risky: boolean } {
  for (const [re, f, risky] of PERMS) { const m = re.exec(p); if (m) return { id: p, text: f(m), risky }; }
  return { id: p, text: "A permission this page does not know", risky: true };
}

export interface DiffRow { key: string; label: string; items: string[]; tone: Tone }
/** The change against the previous published version, most important first. An empty result for a later version means: nothing changed that needs care. */
/** What a contribution of a new version lets it do, as a sentence (the server names them kind:id; a point entry is `points:<point id> <hash>`). */
export function contributionWord(c: string): string {
  const i = c.indexOf(":"), kind = i < 0 ? "" : c.slice(0, i), id = i < 0 ? c : c.slice(i + 1);
  switch (kind) {
    case "datasourceType": return `Adds a data source type: ${id}.`;
    case "queryLanguage": return `Adds a query language: ${id}.`;
    case "notification": return `Adds a way to send notifications: ${id}.`;
    case "detector": return `Adds a detector that looks for problems in your data: ${id}.`;
    case "visualization": return `Adds a chart type: ${id}.`;
    case "points": { const [pt, hash] = id.split(" "); return `Adds an entry to the extension point ${pt}${hash ? ` (content ${hash})` : ""}.`; }
    default: return `Adds ${c}.`;
  }
}
/** A raised server limit (`memoryMb 64 -> 256`) as a sentence. */
export function limitWord(l: string): string {
  const m = /^(\w+) (\d+) -> (\d+)$/.exec(l);
  if (!m) return l;
  const what: Record<string, [string, string]> = { memoryMb: ["Memory for its server part", " MB"], timeoutMs: ["Time allowed for one call", " ms"], maxConcurrent: ["Calls at the same time", ""], maxResponseKb: ["Size of one answer", " KB"] };
  const w = what[m[1]!];
  return w ? (m[2] === "0" ? `${w[0]} was not set, now ${m[3]}${w[1]}.` : `${w[0]} goes from ${m[2]}${w[1]} to ${m[3]}${w[1]}.`) : l;
}
export function diffRows(d?: Diff, published = false): DiffRow[] {
  if (!d) return [];
  const r: DiffRow[] = [];
  if (d.newServer) r.push({ key: "server", label: published && d.first ? "Has code that runs on the server" : "Adds code that runs on the server", items: [published && d.first ? "This version has a server part." : "This version has a server part the previous one did not have."], tone: "danger" });
  if (d.addedPermissions?.length) r.push({ key: "perm+", label: "New permissions", items: d.addedPermissions.map((p) => { const w = permissionWord(p); return `${w.text} (${p})`; }), tone: "danger" });
  if (d.addedHosts?.length) r.push({ key: "host+", label: "New hosts it may call", items: d.addedHosts, tone: "danger" });
  if (d.addedEgressHosts?.length) r.push({ key: "egress+", label: "Notifications now go to", items: d.addedEgressHosts.map((h) => (d.removedEgressHosts?.length ? `${h} (instead of ${d.removedEgressHosts.join(", ")})` : h)), tone: "danger" });
  if (d.addedContributions?.length) r.push({ key: "contrib+", label: "New things it contributes", items: d.addedContributions.map(contributionWord), tone: "warning" });
  if (d.raisedLimits?.length) r.push({ key: "limits+", label: "Higher limits for its server part", items: d.raisedLimits.map(limitWord), tone: "warning" });
  if (d.addedProvides?.length) r.push({ key: "prov+", label: "New things it adds to Nebula", items: d.addedProvides, tone: "warning" });
  if (d.addedDependencies?.length) r.push({ key: "dep+", label: "New dependencies", items: d.addedDependencies, tone: "warning" });
  const noClick = d.first ? d.safeActions : d.addedSafeActions;
  if (noClick?.length) r.push({ key: "safe+", label: d.first ? "Agent actions that run without a click" : "New agent actions that run without a click", items: noClick, tone: "warning" });
  if (d.removedPermissions?.length) r.push({ key: "perm-", label: "Permissions dropped", items: d.removedPermissions.map((p) => permissionWord(p).text + ` (${p})`), tone: "success" });
  return r;
}
/** One sentence on the diff for a list row or a result line. */
export function diffSummary(d?: Diff, published = false): string {
  if (!d) return "";
  if (d.first && published) return "This is the first published version.";
  if (d.first) return "First version of this extension: it needs a full read.";
  const n = diffRows(d, published).filter((x) => x.tone !== "success").length;
  return n ? `Changed since ${d.previous ?? "the last version"}: ${n} kind${n === 1 ? "" : "s"} of change that need${n === 1 ? "s" : ""} care.` : `Nothing new in permissions, hosts or server code since ${d.previous ?? "the last version"}.`;
}

export function scanSummary(s?: Scan): { tone: Tone; text: string } {
  if (!s || !s.status) return { tone: "neutral", text: "No scan result." };
  const c = s.counts ?? {};
  const bits = ["critical", "high", "medium", "low"].filter((k) => c[k]).map((k) => `${c[k]} ${k}`);
  const word = s.status === "pass" ? "No findings" : s.status === "warn" ? "Findings to read" : s.status === "fail" ? "Blocking findings" : "Scan skipped";
  return { tone: s.status === "pass" ? "success" : s.status === "warn" ? "warning" : s.status === "fail" ? "danger" : "neutral", text: word + (bits.length ? ": " + bits.join(", ") : "") + "." };
}

/** The state of a published version in one word, and which of the two withdrawals applied. */
export function versionState(v: VersionInfo): { label: string; tone: Tone; text: string } {
  if (v.revoked) return { label: "Revoked", tone: "danger", text: `Blocked on instances that follow this center${v.revokeReason ? ": " + v.revokeReason : ""}${v.revokedBy ? ` (by the ${v.revokedBy})` : ""}.` };
  if (v.yanked) return { label: "Yanked", tone: "warning", text: `Hidden from new installs; installed copies keep running${v.yankReason ? ". " + v.yankReason : ""}${v.yankedBy ? ` (by the ${v.yankedBy})` : ""}.` };
  return { label: "Available", tone: "success", text: "Offered to every instance that follows this center." };
}
/** What each person may do with a version here. The server decides; this only keeps the page from offering what it will refuse. */
export function versionActions(v: VersionInfo, admin: boolean): { yank: boolean; unyank: boolean; deprecate: boolean; revoke: boolean } {
  if (v.revoked) return { yank: false, unyank: false, deprecate: false, revoke: false };
  return { yank: !v.yanked, unyank: v.yanked && (admin || v.yankedBy !== "reviewer"), deprecate: true, revoke: true };
}

export const REASON_MIN = 3;
/** A reason the server will take; the message says what to fix. */
export function checkReason(t: string, what = "a reason"): string { return t.trim().length >= REASON_MIN ? "" : `Write ${what} of at least ${REASON_MIN} characters.`; }
export const PUBLISHER_ID = /^[a-z][a-z0-9]{2,31}$/;
export function checkSignup(f: { invite: string; id: string; displayName: string; contact: string; publicKey: string }): { field: string; text: string } | null {
  if (!f.invite.trim()) return { field: "invite", text: "Paste the invite code an administrator gave you." };
  if (!PUBLISHER_ID.test(f.id)) return { field: "id", text: "The publisher id is 3 to 32 characters: lower case letters and digits, starting with a letter." };
  if (!f.displayName.trim()) return { field: "name", text: "Give a display name." };
  if (!f.contact.trim()) return { field: "contact", text: "Give a contact address. Only administrators see it." };
  const k = checkPublicKey(f.publicKey);
  return k ? { field: "key", text: k } : null;
}
/** A minisign public key file: a comment line and one base64 line. Anything with a secret in it is refused before it leaves the page. */
export function checkPublicKey(t: string): string {
  const s = t.trim();
  if (!s) return "Paste the public key (the .pub file that `nebula ext keygen` wrote).";
  if (looksSecret(s)) return SECRET_KEY_TEXT;
  if (s.length > 512) return "That is too long for a public key.";
  const line = s.split(/\r?\n/).filter((l) => l && !/^untrusted comment:/i.test(l)).pop() ?? "";
  return /^[A-Za-z0-9+/=]{40,}$/.test(line) ? "" : "That is not a public key. It is the .pub file: one comment line and one line of letters and digits.";
}
export function checkClaim(prefix: string, publisherId: string): string {
  if (!/^[a-z0-9][a-z0-9.-]*\.$/.test(prefix)) return "A namespace ends with a dot, for example acme.";
  if (!prefix.startsWith(publisherId)) return `A namespace must start with your publisher id (${publisherId}).`;
  if (prefix.startsWith("nebula.")) return "nebula. belongs to the first party and cannot be claimed.";
  return "";
}
export function checkUpload(pkg?: { name: string; size: number } | null, sig?: string, max = 64 * 1048576): string {
  if (!pkg) return "Choose the .nebulaext package.";
  if (!/\.nebulaext$/i.test(pkg.name)) return "The package must be a .nebulaext file made by `nebula ext pack`.";
  if (pkg.size > max) return "That package is larger than this page sends.";
  if (!sig?.trim()) return "Choose the .minisig signature file made with your key.";
  if (!/^untrusted comment:/.test(sig.trim())) return "That is not a signature file. It is the .minisig written next to the package.";
  return "";
}

/** The line of a public key file that holds the key (the comment line is left out). */
export const keyLine = (t: string): string => t.split(/\r?\n/).map((l) => l.trim()).filter((l) => l && !/^untrusted comment:/i.test(l)).pop() ?? t;
export const shortDigest = (d: string): string => (d || "").slice(0, 12);
export const bytesText = (n: number): string => (n < 1024 ? `${n} bytes` : n < 1048576 ? `${Math.round(n / 1024)} KB` : `${(n / 1048576).toFixed(1)} MB`);
export const isSet = (iso?: string): boolean => !!iso && !iso.startsWith("0001-");
export const stamp = (iso?: string): string => (isSet(iso) && Number.isFinite(Date.parse(iso!)) ? new Date(Date.parse(iso!)).toISOString().slice(0, 16).replace("T", " ") + " UTC" : "");
export const plural = (n: number, one: string, many = one + "s"): string => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;

/** The one line that says whether this instance serves a center. `info` is the administrator's view; `mine` when only the publisher call was possible. */
export type CenterStatus = { kind: "checking" } | { kind: "off" } | { kind: "error"; text: string } | { kind: "on"; info?: Info };
export function statusLine(s: CenterStatus): { tone: Tone; title: string; text: string } {
  if (s.kind === "checking") return { tone: "neutral", title: "Checking", text: "Asking this instance whether it serves a center." };
  if (s.kind === "off") return { tone: "warning", title: "This instance does not publish extensions", text: "To install extensions, open the Store on the Extensions page. Publishing works once your operator switches it on, so ask them if you need it; until then there is nothing to do here." };
  if (s.kind === "error") return { tone: "danger", title: "Could not tell", text: "Nebula could not check whether this instance has a center. The tab below says what failed." };
  const i = s.info;
  if (!i) return { tone: "success", title: "This instance serves an extension center", text: "Publishers can join, submit and manage their versions here." };
  if (!i.configured) return { tone: "warning", title: "This instance serves a center, but cannot publish", text: `Signups and submissions work. Publishing needs the index key (setting center.index_key_file). ${plural(i.publishers, "publisher")}, ${plural(i.openSubmissions, "open submission")}.` };
  return { tone: "success", title: "This instance serves an extension center", text: `Index serial ${i.serial}: ${plural(i.extensions, "extension")}, ${plural(i.publishers, "publisher")}, ${plural(i.openSubmissions, "open submission")}.` };
}

const CODES: Record<string, string> = {
  already_revoked: "That key is already revoked.",
  key_not_active: "Only an active key can hand over to a new one. A revoked or retired key cannot.",
  center_disabled: "This instance does not serve an extension center.",
  session_required: "Only a signed-in person can do this, not an access token. Use the web app.",
  insufficient_scope: "Only an administrator can do this.",
  publisher_not_verified: "Your publisher has not been verified yet. An administrator does that first.",
  publisher_suspended: "This publisher is suspended.",
  version_exists: "That version already exists. A changed package needs a new version number.",
  version_not_newer: "The version must be higher than the highest one submitted before.",
  signature_invalid: "The signature does not match this package and one of your active keys. Sign it again with `nebula ext pack --key`.",
  namespace_not_verified: "That id is not inside a namespace that was verified for you.",
  last_key: "That is your only active key. Add another key first.",
  not_open: "That submission is no longer open for a decision.",
  payload_too_large: "That package is larger than this center accepts.",
};
export function said(e: unknown): Said {
  const x = e as { code?: string; message?: string; hint?: string; status?: number };
  const code = x?.code ?? "", status = x?.status ?? 0;
  const rl = rateLimited(e); if (rl) return { code, text: rl.text, status, retryAfter: rl.retryAfter };
  if (CODES[code]) return { code, text: CODES[code], status };
  if (status === 401) return { code, text: "Your session has ended. Sign in again.", status };
  if (status >= 500) return { code, text: "Nebula had a problem answering. Try again in a moment.", status };
  const m = String(x?.message ?? "").trim();
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+/.test(m);
  const stop = (t: string) => (/[.!?]$/.test(t) ? t : t + ".");
  const up = (t: string) => t.replace(/^./, (c) => c.toUpperCase());
  if (status === 403 && !m) return { code, text: "You do not have permission for this.", status };
  if (status === 404 && !m) return { code, text: "That was not found, or you cannot see it.", status };
  return { code, text: m && !dev ? stop(up(m)) + (x.hint ? " " + stop(up(String(x.hint).trim())) : "") : "Something went wrong. Try again.", status };
}

// ---------- keys: rotation and revoke (X45.6) ----------

/** The key id minisign prints for a public key text (a .pub file or its key line); null when it is not a minisign key. */
export function keyIdOf(text: string): string | null {
  const line = keyLine(text);
  if (!/^[A-Za-z0-9+/]{56}$/.test(line)) return null;
  let raw: string;
  try { raw = atob(line); } catch { return null; }
  if (raw.length !== 42 || raw.slice(0, 2) !== "Ed") return null;
  let out = "";
  for (let i = 9; i >= 2; i--) out += raw.charCodeAt(i).toString(16).padStart(2, "0");
  return out.toUpperCase();
}
/** What the old key signs, byte for byte (registry.KeyRotationMessage): the extension, both key ids and the end of validity. */
export const rotationMessage = (id: string, from: string, to: string, expires: string): string => `nebula-key-rotation\n${id}\n${from}\n${to}\n${expires}`;
export const ROTATION_DAYS = [30, 90, 365];
/** The end of validity of a statement, in the form the server reads (RFC 3339, whole seconds, UTC). At most a year ahead. */
export const rotationExpiry = (days: number, now = Date.now()): string => new Date(now + Math.min(days, 365) * 86400_000).toISOString().replace(/\.\d+Z$/, "Z");
export interface RotationInput { newKey: string; from: string; rows: { extension: string; signature: string }[]; expires: string }
/** The checks before a rotation is sent; the answer says which field and what to fix. */
export function checkRotation(i: RotationInput): { field: string; text: string } | null {
  const bad = checkPublicKey(i.newKey);
  if (bad) return { field: "key", text: bad };
  const to = keyIdOf(i.newKey);
  if (!to) return { field: "key", text: "That is not a minisign public key." };
  if (to === i.from) return { field: "key", text: "That is the key you are replacing. Make a new key with `nebula ext keygen`." };
  const given = i.rows.filter((r) => r.signature.trim());
  if (!given.length) return { field: "sig", text: "Add at least one signed statement. Without one, subscribers that pinned your old key cannot follow the new key and updates are refused." };
  const odd = given.find((r) => !/^untrusted comment:/.test(r.signature.trim()) || !/trusted comment:\s*key-rotation/.test(r.signature));
  if (odd) return { field: "sig", text: `The signature for ${odd.extension} is not a statement: it must be the whole .minisig text, signed with the old key and the trusted comment key-rotation.` };
  return null;
}
export const keyStateWord = (s: string): { label: string; tone: Tone } =>
  s === "active" ? { label: "active", tone: "success" } : s === "revoked" ? { label: "revoked", tone: "danger" } : { label: "retired", tone: "neutral" };
