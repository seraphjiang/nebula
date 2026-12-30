// Pure helpers of the Alerting page (X34.3a): plain words for states, a rule as a sentence, the checks of the editor and of a silence before anything is
// sent, and what a server or host refusal means for a person. No DOM, no network. Shapes follow api/openapi.yaml (AlertGroup, AlertRule, AlertInstance...).

export type Tone = "neutral" | "primary" | "success" | "warning" | "danger" | "info";
import { groupKind, groupLine, checks as kindChecks, needsPerson } from "../../../_shared/src/group-state";
import { rateLimited } from "../../../_shared/src/plain";
export { groupKind, groupLine };
export interface Group {
  id: string; name: string; interval: string; identity: string; state: string; hash: string; approvedHash?: string; version?: number;
  approved?: { name?: string; interval?: string; identity?: string }; rules: string[]; pausedUntil?: string; pauseReason?: string; lagging?: boolean;
  /** X25.p13-1: whether an evaluation job really runs the group (absent on a server older than that, or for a group nobody approved). */
  schedule?: { state: "scheduled" | "paused" | "waiting" | "not_scheduled" | "unknown"; jobId?: string; reason?: string; reasonGiven?: string; reasonDropped?: boolean; nextRun?: string; canReadJob?: boolean; canWriteJob?: boolean };
  /** X25.p17: what the caller may do with the group (offer only that), and how many of its rules they cannot read (an approval needs all of them). */
  access?: { mine: string[]; ownedByMe: boolean; workspace: boolean }; hiddenRules?: number; approve?: { can: boolean; reason?: "read_only" | "identity_use_missing" | "rules_not_readable" | "identity_unusable"; identityName?: string };
}
export interface Rule {
  id: string; group: string; name: string; expr: { kind?: string; datasource?: string; query?: string; id?: string }; condition: { op?: string; value?: number; reduce?: string; window?: string };
  for?: string; severity?: string; labels?: Record<string, string>; state: string; approved?: boolean; hash?: string; approvedHash?: string; version?: number;
}
export interface Instance { rule: string; fingerprint: string; state: string; since: string; labels?: Record<string, string>; masked?: boolean; ack?: { by: string; at: string; note?: string } }
export interface AlertEvent { id: string; rule: string; fingerprint: string; from: string; to: string; at: string; masked?: boolean; silenceIds?: string[]; sample?: { value?: number; labels?: Record<string, string> } }
export interface Silence { id: string; matchers: { key: string; op: string; value: string }[]; ruleIds?: string[]; scope?: string[]; startsAt: string; endsAt: string; reason: string; createdBy: string; active: boolean; broad: boolean; expiredAt?: string }
export interface Said { code: string; text: string; status: number; permission?: string; /** seconds the server asked to wait (429 only) */ retryAfter?: number }
/** What this extension was granted (alerts:write carries alerts:read), probed once; and whether the person is an administrator (a convenience: the server decides). */
export interface Can { read: boolean; write: boolean; silence: boolean; admin: boolean; /** X25.p19-4: the extension may change alerts here, the person's own role may not (a viewer) */ roleLimited?: boolean }

export const INSTANCE_STATE: Record<string, { label: string; tone: Tone; text: string }> = {
  firing: { label: "Firing", tone: "danger", text: "The condition is true and has been long enough to alert." },
  pending: { label: "Waiting", tone: "warning", text: "The condition is true but not yet for the whole waiting time, so nobody has been told." },
  resolving: { label: "Settling", tone: "info", text: "The condition cleared; the rule keeps it firing a little longer to avoid flapping." },
  resolved: { label: "Back to normal", tone: "success", text: "The condition cleared." },
  normal: { label: "Normal", tone: "success", text: "Nothing wrong." },
  nodata: { label: "No data", tone: "warning", text: "The query returned nothing, so the rule cannot tell." },
  error: { label: "Could not check", tone: "danger", text: "The query failed or was refused, so the rule could not be checked." },
};
export const instanceState = (s?: string) => INSTANCE_STATE[s ?? ""] ?? { label: s ? s.replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone, text: "" };
/** X25.p13-11: "Could not check" with what a person can do about it. The server does not say which query error it was, so the likely causes are named and the data source is pointed to (never a raw id). */
export const whyNotChecked = (state: string | undefined, expr?: { kind?: string; datasource?: string }): string => {
  if (state !== "error") return "";
  const ds = expr?.datasource && !/^ds_[a-z0-9]+$/i.test(expr.datasource) ? `the data source ${expr.datasource}` : "its data source";
  return ` Usual causes: ${ds} is down or slow, it no longer lets this rule's service identity query, or the query no longer fits the data. Check ${ds} on the Data sources page, then run the rule's query.`;
};
export const ATTENTION = new Set(["firing", "pending", "nodata", "error", "resolving"]);

/** X25.p16-2: the label and sentence of a group come from the one shared table (extensions/_shared/src/group-state.ts), the same on every screen. */
export const groupState = (s?: string, schedule?: Group["schedule"], h?: { hash?: string; approvedHash?: string; pausedUntil?: string; pauseReason?: string }, name?: string, opts?: { onJobs?: boolean }) => {
  const l = groupLine({ state: s, schedule, ...h }, name, opts);
  return { label: l.label, tone: l.tone as Tone, text: l.text };
};

export const RULE_STATE: Record<string, { label: string; tone: Tone }> = {
  active: { label: "Active", tone: "success" }, paused: { label: "Paused", tone: "warning" }, draft: { label: "Draft", tone: "neutral" },
  pending_review: { label: "Waits for approval", tone: "warning" }, denied: { label: "Not approved", tone: "danger" },
};
export const ruleState = (s?: string) => RULE_STATE[s ?? ""] ?? { label: s ? s.replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone };
export const SEVERITY: Record<string, Tone> = { info: "info", warning: "warning", critical: "danger" };

/** A group needs a person when its current definition is not the approved one (a new group, or a changed identity, interval or query). */
/** X25.p14-2: every group that waits has a version approved before, which keeps running. */
/** X25.p15-3: only an active group whose approved version differs from the waiting one keeps running; a group in review (never approved, or sent back with no change) runs nothing. */
export const keepsRunning = (waiting: Group[], failing: ReadonlySet<string> = new Set()): boolean => waiting.length > 0 && waiting.every((g) => groupKind(g) === "changed" && !failing.has(g.id));
export const needsApproval = (g: Group): boolean => g.state === "pending_review" || (!!g.approvedHash && g.approvedHash !== g.hash && g.state !== "denied");

const OPS: Record<string, string> = { gt: "is above", gte: "is at or above", lt: "is below", lte: "is at or below", eq: "equals", ne: "is not" };
const REDUCE: Record<string, string> = { last: "the last value", avg: "the average", min: "the lowest value", max: "the highest value", sum: "the sum", count: "the number of values" };
/** A rule as one sentence: "Alert when the average is above 5 over 5m, for 10m". */
export function conditionText(r: Pick<Rule, "condition" | "for">): string {
  const c = r.condition ?? {};
  if (c.op === "absent") return "Alert when the query returns no series at all" + (r.for ? `, held for ${r.for} before it fires` : "");
  if (c.op === "outside_band") return "Alert when the value leaves its normal band" + (r.for ? `, held for ${r.for} before it fires` : "");
  const op = OPS[c.op ?? ""]; if (!op) return "Condition not shown here";
  return `Alert when ${REDUCE[c.reduce ?? "last"] ?? "the value"} ${op} ${c.value ?? 0}${c.window ? ` over ${c.window}` : ""}${r.for ? `, held for ${r.for} before it fires` : ""}`;
}
export const queryText = (r: Pick<Rule, "expr">): string => r.expr?.kind === "savedQuery" ? `Saved query ${r.expr.id ?? ""}`.trim() : (r.expr?.query ?? "");

export const stamp = (iso?: string): string => { const t = iso ? Date.parse(iso) : NaN; return Number.isFinite(t) ? new Date(t).toISOString().slice(0, 16).replace("T", " ") + " UTC" : ""; };
export function until(iso: string | undefined, now = Date.now()): string {
  const t = iso ? Date.parse(iso) : NaN; if (!Number.isFinite(t)) return "";
  const m = Math.round((t - now) / 60000);
  if (m <= 0) return "now";
  if (m < 60) return `in ${m} min`;
  const h = Math.round(m / 60); if (h < 48) return `in ${h} h`;
  return `in ${Math.round(h / 24)} days`;
}
export const labelsText = (l?: Record<string, string>): string => Object.entries(l ?? {}).map(([k, v]) => `${k}=${v}`).join(", ");

// ---------- the rule editor ----------

export const FOR_CHOICES = [["", "At once"], ["1m", "1 minute"], ["5m", "5 minutes"], ["10m", "10 minutes"], ["30m", "30 minutes"], ["1h", "1 hour"]] as const;
export const WINDOW_CHOICES = [["", "Latest values"], ["5m", "5 minutes"], ["15m", "15 minutes"], ["1h", "1 hour"]] as const;
export const OP_CHOICES = [["gt", "is above"], ["gte", "is at or above"], ["lt", "is below"], ["lte", "is at or below"], ["eq", "equals"], ["ne", "is not"], ["absent", "returns nothing"]] as const;
export const REDUCE_CHOICES = [["last", "last value"], ["avg", "average"], ["min", "lowest"], ["max", "highest"], ["sum", "sum"], ["count", "count"]] as const;
export interface RuleForm { group: string; name: string; datasource: string; query: string; op: string; value: string; reduce: string; window: string; for: string; severity: string; draft: boolean }
export const emptyRule = (group = ""): RuleForm => ({ group, name: "", datasource: "", query: "", op: "gt", value: "", reduce: "last", window: "", for: "5m", severity: "warning", draft: false });

/** The first thing wrong with the form, with the field it belongs to, before anything is sent. */
export function checkRule(f: RuleForm): { field: keyof RuleForm; text: string } | null {
  if (!f.group) return { field: "group", text: "Choose the group the rule belongs to. A group is what gets approved and checked on a schedule." };
  const n = f.name.trim();
  if ([...n].length < 3 || [...n].length > 80) return { field: "name", text: "Give the rule a name of 3 to 80 characters." };
  if (/[<>\u0000-\u001f\u202a-\u202e]/.test(n)) return { field: "name", text: "Use plain text in the name: no markup or control characters." };
  if (!f.datasource.trim()) return { field: "datasource", text: "Say which data source the query reads." };
  if (!f.query.trim()) return { field: "query", text: "Write the query that measures what you care about." };
  if (f.op !== "absent") {
    const v = f.value.trim();
    if (v === "" || !Number.isFinite(Number(v))) return { field: "value", text: "The limit has to be a number, for example 5." };
  }
  return null;
}
export function ruleInput(f: RuleForm) {
  const cond = f.op === "absent" ? { op: "absent" } : { op: f.op, value: Number(f.value), reduce: f.reduce, ...(f.window ? { window: f.window } : {}) };
  return { group: f.group, name: f.name.trim(), expr: { kind: "query" as const, datasource: f.datasource.trim(), query: f.query.trim() }, condition: cond as never, ...(f.for ? { for: f.for } : {}), severity: f.severity as never, ...(f.draft ? { draft: true } : {}) };
}
/** A rule opened from a panel or query elsewhere: /alerting/new?datasource=..&query=..&name=.. (text only; nothing is sent until the person checks and creates). */
export function prefill(q: URLSearchParams): Partial<RuleForm> {
  const o: Partial<RuleForm> = {};
  const g = (k: string, max: number) => { const v = (q.get(k) ?? "").slice(0, max); return v; };
  if (q.get("datasource")) o.datasource = g("datasource", 128);
  if (q.get("query")) o.query = g("query", 4000);
  if (q.get("name")) o.name = g("name", 80);
  return o;
}

// ---------- silences, pauses ----------

export const SILENCE_HOURS = [[1, "1 hour"], [4, "4 hours"], [24, "1 day"], [72, "3 days"], [168, "1 week"]] as const;
export function checkSilence(reason: string, hours: number, ruleIds: string[], key: string, value: string): { field: string; text: string } | null {
  const r = reason.trim();
  if ([...r].length < 3) return { field: "reason", text: "Say why, in at least 3 characters, so the next person knows." };
  if ([...r].length > 200) return { field: "reason", text: "Keep the reason under 200 characters." };
  if (!Number.isFinite(hours) || hours <= 0) return { field: "hours", text: "Choose how long to mute." };
  if (!ruleIds.length && !(key.trim() && value.trim())) return { field: "rule", text: "Choose a rule to mute, or a label such as team=payments." };
  return null;
}
export function checkPause(reason: string, hours: number): string {
  const r = reason.trim();
  if ([...r].length < 3) return "Say why you pause it, in at least 3 characters.";
  if ([...r].length > 200) return "Keep the reason under 200 characters.";
  if (!Number.isFinite(hours) || hours <= 0) return "Choose how long to pause it.";
  return "";
}

// ---------- refusals ----------

/** Words for a refusal. A host refusal ("needs the alerts:write permission") and a server answer both end up as a sentence a person can act on. */
export function said(e: unknown): Said {
  const x = e as { code?: string; message?: string; hint?: string; status?: number };
  const code = x?.code ?? "", status = x?.status ?? 0, raw = String(x?.message ?? "");
  const rl = rateLimited(e); if (rl) return { code, text: rl.text, status, retryAfter: rl.retryAfter };
  const perm = /needs the "([a-z:]+)" permission/.exec(raw)?.[1];
  if (perm) return { code: "permission", status, permission: perm, text: perm === "alerts:silence" ? "This extension was not given the right to mute alerts." : perm === "alerts:write" ? "This extension was not given the right to change alert rules or acknowledge alerts." : "This extension was not given the right to read alerts." };
  const map: Record<string, string> = {
    session_required: "Only a signed-in person can do this, not an access token. Use the web app.",
    step_up_required: "You must confirm your identity again before this can be approved, and this server cannot ask for that yet.",
    four_eyes_unavailable: "A second person must approve as well, and this server cannot ask for that yet.",
    version_conflict: "Someone changed this after you opened it. Reload and look again before you approve.",
    audit_unavailable: "The audit log is not available, so nothing was changed. Try again later.",
    label_not_allowed: "A label is not in the workspace's label list.",
    identity_cannot_query: "The service identity of this group cannot read the data of one of its rules, so the rule could never be checked. In Access, give the identity \"Run queries\" and that data source, or choose another identity.",
  };
  if (map[code]) return { code, text: map[code], status };
  if (status === 409) return { code, text: map.version_conflict, status };
  if (status === 403) { const m = raw.trim(); return { code, text: "You do not have permission for this." + (m && !/\/v1\//.test(m) ? " " + m.replace(/^./, (c) => c.toUpperCase()) + (/[.!?]$/.test(m) ? "" : ".") : ""), status }; }
  if (status === 404) return { code, text: "That was not found, or you cannot see it.", status };
  if (status === 401) return { code, text: "Your session has ended. Sign in again.", status };
  if (status === 429) return { code, text: "Too many requests. Try again in a moment.", status };
  if (status >= 500) return { code, text: "Nebula had a problem answering. Try again in a moment.", status };
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+/.test(raw);
  const stop = (t: string) => (/[.!?]$/.test(t) ? t : t + ".");
  const m = raw.trim();
  return { code, text: m && !dev ? stop(m.replace(/^./, (c) => c.toUpperCase())) + (x.hint ? " " + stop(String(x.hint).trim().replace(/^./, (c) => c.toUpperCase())) : "") : "Something went wrong. Try again.", status };
}
export const isAdmin = (u: { roles: readonly string[]; scopes?: readonly string[] }): boolean => !!u.scopes?.includes("admin") || u.roles.includes("admin");

/** X25.p12-01: is anything actually being checked? "Nothing is firing" is only true when something is checked and nothing is wrong. */
export interface Coverage { kind: "none" | "waiting" | "paused" | "jobpaused" | "unscheduled" | "jobwaits" | "unknown" | "empty" | "partial" | "ok" | "failing"; waiting: Group[]; checked: number; /** rules of a running group whose last check failed */ failing: number; /** ids of the groups that have such a rule */ failingGroups: Set<string> }
/** Does anything check this group right now? Only an active group with a live job: in review (never approved, or sent back), paused, ended or replaced groups check nothing (X25.p15-2). */
export const groupChecks = (g: Group): boolean => kindChecks(groupKind(g));
export function coverage(groups: Group[], rules: Rule[], instances: Pick<Instance, "rule" | "state">[] = []): Coverage {
  const waiting = groups.filter((g) => needsPerson(groupKind(g))); // X25.p17-3: a paused group or job with a change waiting is paused first; only a group that really waits for a person is counted here
  const running = groups.filter(groupChecks);
  const bad = new Set(instances.filter((i) => i.state === "error").map((i) => i.rule));
  const live = rules.filter((r) => running.some((g) => g.id === r.group) && r.state !== "draft" && r.state !== "paused");
  const failed = live.filter((r) => bad.has(r.id));
  const failing = failed.length, failingGroups = new Set(failed.map((r) => r.group));
  const checked = live.length - failing;
  if (!groups.length) return { kind: "none", waiting, checked, failing, failingGroups };
  if (checked > 0) return { kind: waiting.length ? "partial" : failing ? "failing" : "ok", waiting, checked, failing, failingGroups };
  if (waiting.length) return { kind: "waiting", waiting, checked, failing, failingGroups };
  if (failing) return { kind: "failing", waiting, checked, failing, failingGroups };
  if (groups.every((g) => g.state === "paused")) return { kind: "paused", waiting, checked, failing, failingGroups };
  if (groups.some((g) => groupKind(g) === "jobwaits")) return { kind: "jobwaits", waiting, checked, failing, failingGroups }; // X25.p16-2: approved, the job waits for a person
  if (groups.some((g) => g.state === "active" && g.schedule?.state === "paused")) return { kind: "jobpaused", waiting, checked, failing, failingGroups }; // X25.p14-5: the job is paused: Resume is the action, not another approval
  if (groups.some((g) => groupKind(g) === "unscheduled")) return { kind: "unscheduled", waiting, checked, failing, failingGroups }; // approved, but no job checks it
  if (groups.some((g) => groupKind(g) === "unknown")) return { kind: "unknown", waiting, checked, failing, failingGroups }; // R118-01, R119-01: after `unscheduled`, which is known and has an action; the job cannot be seen, so nothing is said about it: no "nothing is checked", no Open Jobs
  return { kind: "empty", waiting, checked, failing, failingGroups };
}

// ---------- a new group (X25.p12-02) ----------

export interface Identity { id: string; name: string; purpose?: string; purposeKind?: string; state?: string; scopes?: string[]; datasources?: string[] }
/** X25.p16-3: why an identity could never check a rule (empty when it can, or when the list does not say). */
export const cannotQuery = (i?: Identity): string => !i || !i.scopes ? "" : !i.scopes.includes("query") ? `${i.name} may not run queries` : i.datasources && i.datasources.length === 0 ? `${i.name} has no data source` : "";
export const INTERVALS = [["1m", "every minute"], ["5m", "every 5 minutes"], ["15m", "every 15 minutes"], ["1h", "every hour"]] as const;
/** Only an active identity made for alerts can run a group. */
export const alertIdentities = (l: Identity[]): Identity[] => l.filter((i) => i.purposeKind === "alert" && (!i.state || i.state === "active"));
export function checkGroup(name: string, interval: string, identity: string): { field: "name" | "interval" | "identity"; text: string } | null {
  const n = name.trim();
  if ([...n].length < 3 || [...n].length > 80) return { field: "name", text: "Give the group a name of 3 to 80 characters, for example Checkout health." };
  if (!/^[0-9]{1,6}[smhd]$/.test(interval)) return { field: "interval", text: "Choose how often the rules are checked." };
  if (!identity) return { field: "identity", text: "Choose who the group runs as. The checks run with that identity's rights, not yours." };
  return null;
}
/** Why "New rule" is off, in a sentence next to the button. */
export const newRuleOff = (groups: Group[]): string => (groups.length ? "" : "A rule belongs to a group. Create a group first.");

/** The name of the service identity a group runs as. The raw id is never shown in a sentence: an identity this person cannot read is "a service identity". */
export const identityLabel = (list: Identity[] | null | undefined, id: string): string => (list ?? []).find((i) => i.id === id)?.name || "a service identity";

/** The service an alert is about (X25.dr-2): the label the rule or the series carries, else the service named in the rule's query (service="payment"). A name that is not a plain service name is never used. */
export function alertService(i: Pick<Instance, "labels">, r?: Pick<Rule, "expr" | "labels">): string {
  const ok = (v: unknown): string => (typeof v === "string" && /^[\w.\-]{1,100}$/.test(v) ? v : "");
  for (const l of [i.labels, r?.labels]) for (const k of ["service", "service_name", "service.name", "ServiceName"]) { const v = ok(l?.[k]); if (v) return v; }
  const m = /\bservice(?:_name)?\s*(?:=|=~)\s*"([\w.\-]{1,100})"/.exec(r?.expr?.query ?? "");
  return m?.[1] ?? "";
}
/** When an alert's condition began to hold: the time it went firing, less the wait the rule asks for before it fires ("for 5m"). Null when the rule has no wait. */
export function beganAt(sinceIso: string, forDuration?: string): number | null {
  const t = Date.parse(sinceIso), m = /^(\d+)([smh])$/.exec(forDuration ?? "");
  return Number.isFinite(t) && m ? t - Number(m[1]) * { s: 1e3, m: 6e4, h: 36e5 }[m[2] as "s" | "m" | "h"] : null;
}

const HOLDS: Record<string, (v: number, x: number) => boolean> = { gt: (v, x) => v > x, gte: (v, x) => v >= x, lt: (v, x) => v < x, lte: (v, x) => v <= x, eq: (v, x) => v === x, ne: (v, x) => v !== x };
/** When the condition began to hold: the start of the unbroken run of samples that meet it and end at the last sample, over every series of the rule's own query. Null when it does not hold at the end or the condition is not a plain comparison. */
export function onsetOf(series: { points: { t: number; v: number }[] }[], cond: { op?: string; value?: number } | undefined): number | null {
  const holds = cond?.op ? HOLDS[cond.op] : undefined;
  if (!holds || typeof cond?.value !== "number") return null;
  let best: number | null = null;
  for (const s of series) {
    const p = s.points; let i = p.length - 1;
    if (i < 0 || !holds(p[i]!.v, cond.value)) continue;
    while (i > 0 && holds(p[i - 1]!.v, cond.value)) i--;
    if (best === null || p[i]!.t < best) best = p[i]!.t;
  }
  return best;
}

export interface Fr { fields: { name: string; type: string }[]; values: unknown[][] }
/** The (time, value) points of every numeric column of time series frames, in order. */
export function pointsOf(frames: Fr[]): { points: { t: number; v: number }[] }[] {
  const out: { points: { t: number; v: number }[] }[] = [];
  for (const f of frames) {
    const ti = f.fields.findIndex((x) => x.type === "time");
    if (ti < 0) continue;
    f.fields.forEach((x, c) => {
      if (c === ti || x.type !== "number") return;
      const points: { t: number; v: number }[] = [];
      f.values[ti]!.forEach((tv, r) => { const t = typeof tv === "number" ? tv : Date.parse(String(tv)), v = Number(f.values[c]![r]); if (Number.isFinite(t) && Number.isFinite(v)) points.push({ t, v }); });
      out.push({ points });
    });
  }
  return out;
}

/** R101-03: only a run that succeeded counts as a check: a failed, denied or skipped run did not look at anything. */
export const lastCheckedOf = (r?: { state?: string; finishedAt?: string; startedAt?: string; scheduledFor?: string }): string | null => (r && r.state === "succeeded" ? r.finishedAt ?? r.startedAt ?? r.scheduledFor ?? null : null);
