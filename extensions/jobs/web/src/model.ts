// Pure helpers of the Jobs page (X35.4b): plain words for states and reasons, schedules as sentences, who needs attention, the pause form
// check, and what a server refusal means for a person. No DOM, no network.

export interface Schedule { type: "cron" | "interval" | "once"; expr?: string; everySec?: number; at?: string; tz?: string; anchor?: string }
export interface RunRec {
  id: string; jobId: string; class?: string; state: string; reason?: string; triggerSource?: string; scheduledFor?: string; attempt?: number; startedBy?: string;
  createdAt?: string; startedAt?: string; finishedAt?: string; nextAttemptAt?: string; errorCode?: string; errorMessage?: string; resultSummary?: string;
}
import { groupLine } from "../../../_shared/src/group-state";
import { rateLimited } from "../../../_shared/src/plain";
export interface Job {
  id: string; name: string; description?: string; kind: string; state: string; stateReason?: string; stateUntil?: string; hash: string; version?: number;
  schedules?: Schedule[]; identity?: { type?: string; id?: string }; binding?: { approvedBy?: string; approvedAt?: string; expiresAt?: string; level?: string };
  policy?: { retryMax?: number; concurrency?: string; missed?: string; timeoutMs?: number }; owner?: string; createdBy?: string; expiresAt?: string;
  nextRun?: string; notScheduled?: boolean; workflowChanged?: boolean; lastRun?: RunRec;
}
export interface Health { state: string; detail?: string; refused?: string[] }
export interface Said { code: string; text: string; status: number; /** seconds the server asked to wait (429 only) */ retryAfter?: number }

type Tone = "neutral" | "primary" | "success" | "warning" | "danger" | "info";

export const JOB_STATE: Record<string, { label: string; tone: Tone }> = {
  active: { label: "Active", tone: "success" },
  paused: { label: "Paused", tone: "warning" },
  pending_review: { label: "Needs approval", tone: "warning" },
  expired: { label: "Expired", tone: "danger" },
  disabled: { label: "Ended", tone: "neutral" },
};
/** X25.p14-3: an ended job says why. One that was replaced names the live job of the same name, which the page links to. */
export function endedNote(j: Job, all: Job[]): { text: string; live?: Job } | null {
  if (j.state !== "disabled") return null;
  if (!/^replaced/i.test(j.stateReason ?? "")) return { text: reasonText(j.stateReason) || "This job was ended and never runs again." };
  const live = all.find((x) => x.id !== j.id && x.state !== "disabled" && x.name === j.name);
  return { text: live ? "Ended: replaced by the job below." : "Ended: replaced by a newer job.", live };
}
export const jobState = (s?: string) => JOB_STATE[s ?? ""] ?? { label: s ? s.replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone };

export const RUN_STATE: Record<string, { label: string; tone: Tone }> = {
  queued: { label: "Waiting", tone: "info" },
  running: { label: "Running", tone: "primary" },
  succeeded: { label: "Succeeded", tone: "success" },
  failed: { label: "Failed", tone: "danger" },
  denied: { label: "Not allowed", tone: "danger" },
  skipped: { label: "Skipped", tone: "neutral" },
  timed_out: { label: "Timed out", tone: "danger" },
  cancelled: { label: "Cancelled", tone: "neutral" },
  missed: { label: "Missed", tone: "warning" },
};
export const runState = (s?: string) => RUN_STATE[s ?? ""] ?? { label: s ? s.replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone };
export const isLive = (s?: string) => s === "queued" || s === "running";

export const KIND_LABEL: Record<string, string> = {
  heartbeat: "Heartbeat", "workflow.run": "Runs a workflow", "report.run": "Report", "alert.evaluate": "Alert rules", "export.run": "Export",
};
export const kindLabel = (k: string) => KIND_LABEL[k] ?? k;

/** Why a job or a run is in the state it is in, in words a person can act on. */
const REASON: Record<string, string> = {
  binding_not_approved: "Nobody has approved what this job will do yet.",
  binding_missing: "The approval of this job is missing.",
  binding_changed: "The job or the workflow it runs was edited after it was approved.",
  level_raised: "The security level of the workspace was raised after this job was approved.",
  level_lowered: "The security level changed.",
  expired: "The approval or the lifetime of this job ended.",
  lifetime: "The lifetime of this job ended.",
  kind_missing: "Nothing is installed that can run this kind of job.",
  job_paused: "The job is paused.",
  pending_review: "The job waits for approval.",
  overlap: "The previous run was still going.",
  quota: "The identity of this job reached its hourly limit.",
  scheduler_off: "Scheduled jobs are switched off for this workspace.",
  principal_unavailable: "The person who approved this job cannot be found.",
  author_gone: "The person who made this job has lost access.",
  workflow_changed: "The workflow was edited after the job was approved.",
  workflow_missing: "The workflow this job runs no longer exists.",
  delegation_invalid: "The stored approval of the workflow is missing, revoked or out of date.",
  identity_denied: "The identity of the workflow cannot be used right now.",
  run_as_user: "A workflow that runs as the person who starts it cannot be scheduled.",
  trigger_not_enabled: "The workflow does not list a schedule trigger.",
  binder_demoted: "The person who bound the identity no longer has the right to.",
  identity_disabled: "The service identity was disabled.",
  binding_revoked: "The binding of the identity was ended.",
  timeout: "The run took longer than its time limit.",
  executor_lost: "The server stopped while the run was going.",
  audit_unavailable: "The audit log was not available.",
  unavailable: "A part of Nebula was not available.",
  busy: "Too many runs were waiting.",
  missed: "The scheduler was not running when this was due.",
  replaced: "A newer run replaced it.",
  cancelled: "A person cancelled it.",
  server_stopped: "The server stopped while the run was going. It is not started again, because it may have done part of its work.",
};
export const reasonText = (code?: string): string => {
  if (!code) return "";
  if (REASON[code]) return REASON[code];
  if (code.startsWith("workflow_")) return "The workflow run ended as " + code.slice(9).replace(/_/g, " ") + ".";
  return code.replace(/_/g, " ").replace(/^./, (c) => c.toUpperCase()) + ".";
};

// ---------- schedules as sentences ----------

const two = (n: number) => String(n).padStart(2, "0");
const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
function every(sec: number): string {
  if (sec % 86400 === 0) return sec === 86400 ? "Every day" : `Every ${sec / 86400} days`;
  if (sec % 3600 === 0) return sec === 3600 ? "Every hour" : `Every ${sec / 3600} hours`;
  if (sec % 60 === 0) return sec === 60 ? "Every minute" : `Every ${sec / 60} minutes`;
  return `Every ${sec} seconds`;
}
export function scheduleText(s: Schedule): string {
  const tz = s.tz && s.tz !== "UTC" ? " (" + s.tz + ")" : " (UTC)";
  if (s.type === "interval") return every(s.everySec ?? 0);
  if (s.type === "once") return "Once, " + (s.at ? new Date(s.at).toISOString().slice(0, 16).replace("T", " ") + " UTC" : "at a set time");
  const f = (s.expr ?? "").trim().split(/\s+/);
  if (f.length !== 5) return "On a schedule";
  const [mi, hr, dom, mon, dow] = f;
  const plain = (x: string) => /^\d+$/.test(x);
  if (mi === "*" && hr === "*" && dom === "*" && mon === "*" && dow === "*") return "Every minute";
  const step = /^\*\/(\d+)$/.exec(mi);
  if (step && hr === "*" && dom === "*" && mon === "*" && dow === "*") return `Every ${step[1]} minutes`;
  if (plain(mi) && hr === "*" && dom === "*" && mon === "*" && dow === "*") return `Every hour at minute ${Number(mi)}`;
  if (plain(mi) && plain(hr) && dom === "*" && mon === "*") {
    const at = `${two(Number(hr))}:${two(Number(mi))}`;
    if (dow === "*") return `Every day at ${at}${tz}`;
    if (plain(dow)) return `Every ${DAYS[Number(dow) % 7]} at ${at}${tz}`;
    if (dow === "1-5") return `Weekdays at ${at}${tz}`;
  }
  return "Cron " + (s.expr ?? "") + tz;
}
export const schedulesText = (j: Job): string => (j.schedules?.length ? j.schedules.map(scheduleText).join("; ") : "No schedule");

// ---------- time ----------

/** "in 5 min", "in 3 h", "tomorrow 09:30" for a time ahead; "" when there is none. */
export function until(iso: string | undefined, now = Date.now()): string {
  if (!isSet(iso)) return "";
  const t = Date.parse(iso!);
  const m = Math.round((t - now) / 60000);
  if (m < 1) return "in under a minute";
  if (m < 60) return `in ${m} min`;
  const h = Math.round(m / 60);
  if (h < 24) return `in ${h} h`;
  const d = Math.round(h / 24);
  return d === 1 ? "tomorrow" : `in ${d} days`;
}
/** A time limit in words: "30 s", "10 min", "2 h 30 min". */
export function limitText(ms?: number): string {
  if (!ms || ms < 1000) return "";
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s} s`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60), r = m % 60;
  return r ? `${h} h ${r} min` : `${h} h`;
}
/** A time the server really set: Go's zero time (`0001-01-01T00:00:00Z`, "never") is not one (P11-03). */
export const isSet = (iso?: string): boolean => { const t = iso ? Date.parse(iso) : NaN; return Number.isFinite(t) && t > Date.UTC(1971, 0, 1); };
export const stamp = (iso?: string): string => isSet(iso) ? new Date(Date.parse(iso!)).toISOString().slice(0, 16).replace("T", " ") + " UTC" : "";
/** When a run happened, for the history: the time it started, else when it was due, else when it was made; the zero time never. */
export const runWhen = (r: RunRec): string => stamp([r.startedAt, r.scheduledFor, r.createdAt].find(isSet));
/** Who a job runs as, in words (P11-07, P11-08): a heartbeat has no identity and nobody approved anything for it. */
export function runsAs(j: Job, notYet = false, name?: string): string {
  if (j.identity?.id) return name ? `${j.identity.type === "service_identity" || !j.identity.type ? "Service identity" : j.identity.type} ${name}` : /^si_/.test(j.identity.id) ? "A service identity" : `${j.identity.type ?? "identity"} ${j.identity.id}`; // a raw si_ id is never shown (X25.p14-3)
  return j.kind === "heartbeat" ? "Nothing (it only checks the clock)" : notYet ? "The person who approves it" : "The person who approved it";
}
export function took(r: RunRec): string {
  const a = r.startedAt ? Date.parse(r.startedAt) : NaN, b = r.finishedAt ? Date.parse(r.finishedAt) : NaN;
  if (!Number.isFinite(a) || !Number.isFinite(b) || b < a) return "";
  const s = Math.round((b - a) / 1000);
  return s < 1 ? "under a second" : s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}

// ---------- who needs attention ----------

export interface Attention { job: Job; why: string; action: "approve" | "open" }
/** Jobs that will not run on their own and need a person: waiting for approval, expired, without a handler, or refused by the clock. */
export function attention(jobs: Job[]): Attention[] {
  const out: Attention[] = [];
  for (const j of jobs) {
    if (j.state === "pending_review" && j.kind === "alert.evaluate") out.push({ job: j, why: groupLine({ state: "active", schedule: { state: "waiting" } }, undefined, { onJobs: true }).text, action: "approve" }); // X25.p16-2: the same sentence as the Alerting, Access and Home screens
    else if (j.state === "pending_review") out.push({ job: j, why: reasonText(j.stateReason) || reasonText("pending_review"), action: j.stateReason === "binding_not_approved" || !j.stateReason ? "approve" : "open" });
    else if (j.state === "expired") out.push({ job: j, why: reasonText("expired"), action: "open" });
    else if (j.state === "paused" && j.stateReason === "kind_missing") out.push({ job: j, why: reasonText("kind_missing"), action: "open" });
    else if (j.state === "active" && j.notScheduled) out.push({ job: j, why: "The clock did not take this job, so nothing will start it.", action: "open" });
  }
  return out;
}

// ---------- pause form ----------

export const PAUSE_PRESETS = [{ label: "1 hour", hours: 1 }, { label: "1 day", hours: 24 }, { label: "1 week", hours: 168 }];
export function checkPause(reason: string, hours: number, maxHours: number): { error?: string; field?: "reason" | "until" } {
  const r = reason.trim();
  if (!r) return { error: "Say why you pause it, so the next person knows.", field: "reason" };
  if ([...r].length > 200) return { error: "Keep the reason under 200 characters.", field: "reason" };
  if (!Number.isFinite(hours) || hours <= 0) return { error: "Choose how long to pause it.", field: "until" };
  if (hours > maxHours) return { error: `A pause can last at most ${maxHours >= 48 ? Math.round(maxHours / 24) + " days" : maxHours + " hours"} at this security level.`, field: "until" };
  return {};
}

// ---------- history link ----------

/** The workflow run a run of a workflow job started, from its stored summary. */
export function workflowRunOf(r: RunRec): { id: string; workflow: string } | null {
  if (!r.resultSummary) return null;
  try {
    const v = JSON.parse(r.resultSummary) as { workflowRun?: unknown; workflow?: unknown };
    return typeof v.workflowRun === "string" && typeof v.workflow === "string" ? { id: v.workflowRun, workflow: v.workflow } : null;
  } catch { return null; }
}
export const workflowRunPath = (w: { id: string; workflow: string }) => `/workflows/${encodeURIComponent(w.workflow)}/runs/${encodeURIComponent(w.id)}`;

// ---------- refusals ----------

export function said(e: unknown): Said {
  const x = e as { code?: string; message?: string; hint?: string; status?: number };
  const code = x?.code ?? "", status = x?.status ?? 0;
  const rl = rateLimited(e); if (rl) return { code, text: rl.text, status, retryAfter: rl.retryAfter };
  const map: Record<string, string> = {
    session_required: "Only a signed-in person can do this, not an access token. Use the web app.",
    step_up_required: "You must confirm your identity again before this can be approved, and this server cannot ask for that yet.",
    four_eyes_unavailable: "A second person must approve as well, and this server cannot ask for that yet.",
    identity_unavailable: "Service identities are not available on this server yet, so this kind of job cannot be approved.",
    binding_required: "This job needs an approved binding to a service identity first. Set it up in Access, then approve here.",
    version_conflict: "Someone changed this job after you opened it. Reload and look again before you approve.",
    audit_unavailable: "The audit log is not available, so nothing was changed. Try again later.",
    job_not_active: "Only an active job can be paused.",
    job_not_paused: "This job is not paused.",
    limit_exceeded: "Too many runs were started by hand. Wait a while and try again.",
  };
  if (map[code]) return { code, text: map[code], status };
  if (status === 409) return { code, text: map.version_conflict, status };
  if (status === 403) { const m = String(x.message ?? "").trim(); return { code, text: "You do not have permission for this." + (m ? " " + m.replace(/^./, (c) => c.toUpperCase()) + (/[.!?]$/.test(m) ? "" : ".") : ""), status }; }
  if (status === 404) return { code, text: "That job or run was not found, or you cannot see it.", status };
  if (status === 401) return { code, text: "Your session has ended. Sign in again.", status };
  if (status >= 500) return { code, text: "Nebula had a problem answering. Try again in a moment.", status };
  const m = String(x?.message ?? "").trim();
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+/.test(m);
  const stop = (t: string) => (/[.!?]$/.test(t) ? t : t + ".");
  return { code, text: m && !dev ? stop(m.replace(/^./, (c) => c.toUpperCase())) + (x.hint ? " " + stop(String(x.hint).trim().replace(/^./, (c) => c.toUpperCase())) : "") : "Something went wrong. Try again.", status };
}

/** The page behind the link of a delivered report (GET /v1/report-runs/{runId}): metadata only, never the data. */
export interface ReportRun {
  reportId: string; reportName: string; expired: boolean;
  artifact: { id: string; runId: string; format: string; bytes: number; rows: number; truncated?: boolean; truncatedReason?: string; createdAt: string; expiresAt: string };
}

/** The sentence about the size of a file ("1,204 rows, 38 KB, CSV"); a file cut at a cap says so. */
export function reportFileText(a: ReportRun["artifact"]): string {
  const kb = a.bytes < 1024 ? `${a.bytes} bytes` : a.bytes < 1048576 ? `${Math.round(a.bytes / 1024)} KB` : `${(a.bytes / 1048576).toFixed(1)} MB`;
  return `${a.rows.toLocaleString("en")} row${a.rows === 1 ? "" : "s"}, ${kb}, ${a.format.toUpperCase()}${a.truncated ? ", cut at the size limit" : ""}`;
}
