// X25.p16-2: one sentence per alert group state, used identically on Approvals, Alerts, Rules, Home and Jobs. Pure: no UI, no network.
// Whether a group is checked is decided here and nowhere else: only an active group whose evaluation job is active checks anything.
export interface GroupLike { state?: string; hash?: string; approvedHash?: string; schedule?: { state?: string; reason?: string; reasonGiven?: string; reasonDropped?: boolean; canReadJob?: boolean; canWriteJob?: boolean }; pausedUntil?: string; pauseReason?: string }
export type GroupKind = "never" | "review" | "changed" | "running" | "jobwaits" | "jobpaused" | "unscheduled" | "unknown" | "paused" | "denied";

export function groupKind(g: GroupLike): GroupKind {
  if (g.state === "denied") return "denied";
  if (g.state === "paused") return "paused";
  const s = g.schedule?.state;
  // The evaluator runs only the approved version (the approved rules, identity and interval) while the group is approved and its job is scheduled; an edit
  // (or, for an identity or interval change, pending_review) waits without stopping it. Never approved: nothing runs. Job not scheduled: nothing runs either.
  // R117-04: a job state that cannot be seen is not "not checked"; R117-02: no schedule on an approved group is not "running" either (no evidence, no green sentence).
  if (g.state === "pending_review") return !g.approvedHash ? "never" : s === "scheduled" ? "changed" : !s || s === "unknown" ? "unknown" : "review";
  if (g.state !== "active") return "unscheduled";
  if (!s) return "unknown";
  if (s === "waiting") return "jobwaits";
  if (s === "paused") return "jobpaused";
  if (s === "unknown") return "unknown";
  if (s && s !== "scheduled") return "unscheduled";
  return g.approvedHash && g.approvedHash !== g.hash ? "changed" : "running";
}
/** Does anything check this group right now? (A waiting change does not stop the approved version.) */
export const checks = (k: GroupKind): boolean => k === "running" || k === "changed";
/** The group needs a person to approve it (or approve it again). */
export const needsPerson = (k: GroupKind): boolean => k === "never" || k === "review" || k === "changed";

export interface GroupLine { kind: GroupKind; label: string; tone: "success" | "warning" | "danger" | "neutral"; text: string; checks: boolean; link: "approvals" | "jobs" | "rules" | null }
/** The one sentence. `name` is the group's name when the surface has it. */
/** `opts.onJobs`: the sentence is shown on the Jobs page itself, so it does not send the person to Jobs. `now` is for tests. */
export function groupLine(g: GroupLike, name?: string, opts: { onJobs?: boolean; now?: number } = {}): GroupLine {
  const k = groupKind(g), who = name ? name : "this group", job = name ? `the job that checks ${name}` : "the job that checks this group";
  // X25.p17-2: the server says whether this person may read or change the job; only then is a sentence about Jobs true for them
  const noJobs = opts.onJobs || g.schedule?.canReadJob === false, noWrite = noJobs || g.schedule?.canWriteJob === false;
  const reason = (g.schedule?.reason ?? "").trim();
  // the pause text a person typed (the server cleans it and caps it at 200): plain text after Nebula's own fixed sentence
  // R123-02: a reason was typed but nothing readable was left of it (symbols or blanks only): say so, so a paused job is not shown with no reason and no explanation
  const given = said(g.schedule?.reasonGiven) || (g.schedule?.reasonDropped ? " A reason was given but it has no readable text." : "");
  const why = reason ? " " + (/[.!?]$/.test(reason) ? reason : reason + ".") : "";
  switch (k) {
    case "never": return { kind: k, label: "Needs approval", tone: "warning", text: `Not checked: ${who} waits for its first approval. Approve it in Access.${why}`, checks: false, link: "approvals" };
    case "review": return { kind: k, label: "Needs approval", tone: "warning", text: `Not checked: ${who} needs to be approved again. Approve it in Access.${why}`, checks: false, link: "approvals" };
    case "changed": return { kind: k, label: "Running, a change waits", tone: "warning", text: `Changes to ${who} wait for approval; the approved version keeps being checked, and a rule added since is not checked until approved.`, checks: true, link: "approvals" };
    case "running": return { kind: k, label: "Running", tone: "success", text: "Checked on its schedule.", checks: true, link: null };
    case "jobwaits": return { kind: k, label: "Approved, waiting for the job", tone: "warning", text: `Not checked: ${job} is waiting for approval.${noJobs ? "" : " Open Jobs."}${why}`, checks: false, link: "jobs" };
    case "jobpaused": return { kind: k, label: "Approved, checks paused", tone: "warning", text: `Not checked: ${job} is paused.${noWrite ? "" : " Resume it on the Jobs page."}${given}`, checks: false, link: "jobs" };
    case "unknown": return { kind: k, label: "Not confirmed", tone: "warning", text: `You cannot see whether ${who} is being checked.`, checks: false, link: "jobs" };
    case "unscheduled": return { kind: k, label: "Approved, not scheduled", tone: "warning", text: `Not checked: no job runs ${who}.${reason ? " " + (/[.!?]$/.test(reason) ? reason : reason + ".") : ""}`, checks: false, link: "jobs" };
    case "paused": return { kind: k, label: "Paused", tone: "warning", text: pausedText(g, who, opts.now) + said(g.pauseReason), checks: false, link: "rules" };
    case "denied": return { kind: k, label: "Not approved", tone: "danger", text: `Not checked: the approval of ${who} was refused.`, checks: false, link: "approvals" };
  }
}

/** R117-04: a pause always has an end time and ends by itself (the evaluator checks the group again once it has passed). */
function pausedText(g: GroupLike, who: string, now = Date.now()): string {
  const t = g.pausedUntil ? Date.parse(g.pausedUntil) : NaN, at = Number.isFinite(t) ? new Date(t).toISOString().slice(0, 16).replace("T", " ") + " UTC" : "";
  return !at ? `Paused: ${who} is not checked until the pause ends, and then it resumes by itself.` : t > now ? `Paused until ${at}: ${who} is not checked until then, and then it resumes by itself.` : `The pause on ${who} ended at ${at}; it resumes by itself.`;
}
/** X25.p17-4: what a person typed when pausing, after Nebula's sentence: plain text, cut by code points, ending in a full stop. */
const said = (t?: string): string => (t ? " Reason given: " + Array.from(t).slice(0, 200).join("").replace(/([^.!?])$/, "$1.") : "");
