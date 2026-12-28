// Pure view logic: no DOM, no network. Unit tested in tests/views.
import type { Ext, ExtVersions, Me, SecurityScan, StoreEntry } from "./types";

/** Role-aware gating. The server enforces; this only decides what to show. */
export const isAdmin = (me: Pick<Me, "roles" | "scopes"> | null | undefined): boolean =>
  !!me && (me.scopes?.includes("admin") || me.roles?.includes("admin") || false);

export interface Diff { added: string[]; kept: string[]; removed: string[] }
/** Compare the permissions already granted with those an extension (or a new version) asks for. */
export function permDiff(granted: readonly string[] = [], requested: readonly string[] = []): Diff {
  const g = new Set(granted), r = new Set(requested);
  return { added: [...r].filter((p) => !g.has(p)).sort(), kept: [...r].filter((p) => g.has(p)).sort(), removed: [...g].filter((p) => !r.has(p)).sort() };
}

/** firstParty: the extension is one of the project's own packs. Anything else gets the plain statement of what viz:render means today (R44-01). */
export interface PermContext { firstParty?: boolean; vizOnly?: boolean }
const PERM_TEXT: [RegExp, (m: RegExpExecArray, o?: PermContext) => string][] = [
  [/^kv$/, () => "Keep its own small key/value data"],
  [/^datasource:(.+)$/, (m) => `Query the data source "${m[1]}"`],
  [/^http:(.+)$/, (m) => `Call ${m[1]} over the network`],
  [/^events:(.+)$/, (m) => `Listen to the "${m[1]}" event`],
  [/^secret:(.+)$/, (m) => `Use the stored secret "${m[1]}"`],
  [/^agent:invoke$/, () => "Ask the AI assistant to act"],
  [/^agent:contribute$/, () => "Add tools, context, renderers, commands or views to the agent sidebar"],
  [/^page:capture$/, () => "Take pictures of the page you are on, including what other extensions show, after a click or key press in it. You are told each time. Password and secret fields are hidden"],
  [/^page:context$/, () => "Describe the page you are on (route, versions, window size, errors) after a click or key press. You are told each time. Data other extensions publish about the page is shared only if you agree in a dialog the shell shows"],
  [/^journey:emit$/, () => "Record steps of what you do on its pages (page, action, expected and observed result; no typed text or data values) when the administrator turns journey recording on"],
  [/^access:share$/, () => "Change who can open your documents (share them with people or with everyone), as you, from its own pages"],
  [/^help:viewer$/, () => "Show the help pages of the product (the help window that opens from the Help button and the ? key)"],
  [/^viz:render$/, (_m, o) => o?.firstParty === true
    ? "Can see the data shown in panels of its types"
    : o?.vizOnly === true
      ? "Runs in a sandboxed frame without your session; sees the data of every panel that uses its charts"
      : "Its pages and commands run inside the application with your full session, and it sees the data of every panel that uses its charts"],
  [/^mcp:(.+)$/, (m) => `Use the MCP server "${m[1]}"`],
];
export function describePermission(p: string, o?: PermContext): string {
  for (const [re, f] of PERM_TEXT) { const m = re.exec(p); if (m) return f(m, o); }
  return "Unknown permission";
}

/** Display only: the nebula. namespace belongs to the project. The server decides what is first-party (core extension from the operator's directory, an operator source or the first-party key). */
export const isFirstPartyId = (id: string): boolean => id.startsWith("nebula.");

export type Tone = "neutral" | "primary" | "success" | "warning" | "danger";
export function stateBadge(e: Pick<Ext, "state" | "policy" | "pendingPermissions">): { text: string; tone: Tone } {
  if (e.state === "revoked") return { text: "Revoked", tone: "danger" };
  if (e.policy === "blocked") return { text: "Awaiting approval", tone: "warning" };
  if ((e.pendingPermissions?.length ?? 0) > 0) return { text: "Needs permission review", tone: "warning" };
  if (e.state === "enabled") return { text: "Active", tone: "success" };
  return { text: "Approved", tone: "primary" };
}
export const signedBadge = (verified: boolean | undefined): { text: string; tone: Tone } =>
  verified ? { text: "Signed", tone: "success" } : { text: "Unsigned", tone: "warning" };

/** One plain sentence for the approval dialogs (X29.3). Null when there is no scan result (scanning off, or an older install). */
export function scanLine(sec: SecurityScan | undefined): { text: string; tone: Tone } | null {
  if (!sec || sec.status === "skipped") return null;
  const n = (k: string) => sec.counts?.[k] ?? 0;
  const high = n("high") + n("critical"), med = n("medium");
  if (sec.status === "fail") return { text: `Security scan found ${high} serious ${high === 1 ? "issue" : "issues"}. Do not approve unless you reviewed them.${SCAN_CAVEAT}`, tone: "danger" };
  if (sec.status === "warn") return { text: `Security scan: ${med} ${med === 1 ? "point" : "points"} to review (for example ${sec.findings?.[0]?.message ?? "see the details"}).${SCAN_CAVEAT}`, tone: "warning" };
  return { text: `Security scan: nothing found.${SCAN_CAVEAT}`, tone: "success" };
}

/**
 * The scan sentence an approval or install dialog always shows (X25.39, P4-08): the result when there is one (clean, points to review, serious issues), and a
 * plain statement when there is none, so a missing line never reads as a clean scan. `before-install` is the Store dialog: no result exists until the server scans the package.
 */
export function scanSentence(sec: SecurityScan | undefined, phase: "before-install" | "review"): { text: string; tone: Tone } {
  if (phase === "before-install") return { text: `Nebula scans this extension when you install it. A serious finding stops the install; the result is shown when you approve it.${SCAN_CAVEAT}`, tone: "neutral" };
  const l = scanLine(sec);
  if (l) return l;
  return { text: sec?.status === "skipped" ? "The security scan was turned off when this version was added, so there is no scan result." : "No security scan result is stored for this version.", tone: "neutral" };
}

/** R44-04: a scan is a screen, not a boundary; "nothing found" must not read as "safe". */
const SCAN_CAVEAT = " A scan is a screen, not proof that the extension is safe.";

/** Persistent notice for admins when the operator turned the extension scan down (extensions.scan.mode). Null when it enforces. */
export function scanModeNotice(mode: string | undefined): string | null {
  if (mode === "warn") return "The extension security scan is in warn mode: serious findings are shown but no longer refuse an extension. Ask the operator to set extensions.scan.mode to enforce.";
  if (mode === "off") return "The extension security scan is off: extensions are installed and updated with no scan. Ask the operator to set extensions.scan.mode to enforce.";
  return null;
}

/** What the admin still has to do for this extension. */
export function needsAction(e: Ext, v?: ExtVersions | null): "update" | "approve" | "revoked" | null {
  if (e.state === "revoked") return "revoked";
  if (v?.pending) return "update";
  if (e.policy === "blocked" || (e.pendingPermissions?.length ?? 0) > 0) return "approve";
  return null;
}

export function storeCategories(items: readonly StoreEntry[]): string[] {
  return [...new Set(items.flatMap((i) => i.categories ?? []))].sort((a, b) => a.localeCompare(b));
}

/** The user-facing list: approved extensions only, newest decisions first by name. */
export const myExtensions = (all: readonly Ext[]): Ext[] =>
  all.filter((e) => e.policy !== "blocked" && e.state !== "revoked").sort((a, b) => (a.name ?? a.id).localeCompare(b.name ?? b.id));
export const isEnabled = (e: Pick<Ext, "state">) => e.state === "enabled";
export const canToggle = (e: Pick<Ext, "policy">) => e.policy !== "required";

export function formatTime(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toISOString().replace("T", " ").slice(0, 19) + "Z";
}

/**
 * X25.23: on a phone, many extensions that belong together (the same publisher, or the same id namespace such as `acme.` in `acme.search`) fold into one group.
 * The key comes from the data only; this file never names an extension. A group needs at least `min` members.
 */
export const groupKey = (e: { id: string; publisher?: string }): string => (e.publisher && e.publisher.trim()) || (e.id.includes(".") ? e.id.slice(0, e.id.indexOf(".")) : "");
export function bundleGroups<T>(items: readonly T[], ext: (t: T) => { id: string; publisher?: string }, min = 4): { loose: T[]; groups: { key: string; label: string; items: T[] }[] } {
  const by = new Map<string, T[]>();
  for (const t of items) { const k = groupKey(ext(t)); if (k) (by.get(k) ?? by.set(k, []).get(k)!).push(t); }
  const groups = [...by].filter(([, v]) => v.length >= min).map(([key, v]) => ({ key, label: `${key.charAt(0).toUpperCase()}${key.slice(1)} extensions`, items: v }));
  const taken = new Set(groups.flatMap((g) => g.items));
  return { loose: items.filter((t) => !taken.has(t)), groups };
}
