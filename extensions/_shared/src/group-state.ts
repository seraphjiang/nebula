// X25.p16-2: one sentence per alert group state, used identically on Approvals, Alerts, Rules, Home and Jobs. Pure: no UI, no network.
// Whether a group is checked is decided here and nowhere else: only an active group whose evaluation job is active checks anything.
export interface GroupLike { state?: string; hash?: string; approvedHash?: string; schedule?: { state?: string; reason?: string } }
export type GroupKind = "never" | "review" | "changed" | "running" | "jobwaits" | "jobpaused" | "unscheduled" | "unknown" | "paused" | "denied";

export function groupKind(g: GroupLike): GroupKind {
  if (g.state === "denied") return "denied";
  if (g.state === "paused") return "paused";
  if (g.state === "pending_review") return g.approvedHash ? "review" : "never";
  if (g.state !== "active") return "unscheduled";
  const s = g.schedule?.state;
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
export function groupLine(g: GroupLike, name?: string): GroupLine {
  const k = groupKind(g), who = name ? name : "this group", job = name ? `the job that checks ${name}` : "the job that checks this group";
  const reason = (g.schedule?.reason ?? "").trim();
  switch (k) {
    case "never": return { kind: k, label: "Needs approval", tone: "warning", text: `Not checked: ${who} waits for its first approval. Approve it in Access.`, checks: false, link: "approvals" };
    case "review": return { kind: k, label: "Needs approval", tone: "warning", text: `Not checked: ${who} needs to be approved again. Approve it in Access.`, checks: false, link: "approvals" };
    case "changed": return { kind: k, label: "Running, a change waits", tone: "warning", text: `A change to ${who} waits for approval; the approved version keeps running.`, checks: true, link: "approvals" };
    case "running": return { kind: k, label: "Running", tone: "success", text: "Checked on its schedule.", checks: true, link: null };
    case "jobwaits": return { kind: k, label: "Approved, waiting for the job", tone: "warning", text: `Not checked: ${job} is waiting for approval. Open Jobs.`, checks: false, link: "jobs" };
    case "jobpaused": return { kind: k, label: "Approved, checks paused", tone: "warning", text: `Not checked: ${job} is paused. Resume it on the Jobs page.`, checks: false, link: "jobs" };
    case "unknown": return { kind: k, label: "Approved, not confirmed", tone: "warning", text: `It is not known whether ${who} is checked: you cannot read its job.`, checks: false, link: "jobs" };
    case "unscheduled": return { kind: k, label: "Approved, not scheduled", tone: "warning", text: `Not checked: no job runs ${who}.${reason ? " " + (/[.!?]$/.test(reason) ? reason : reason + ".") : ""}`, checks: false, link: "jobs" };
    case "paused": return { kind: k, label: "Paused", tone: "warning", text: `Paused: ${who} is not checked until someone resumes it.`, checks: false, link: "rules" };
    case "denied": return { kind: k, label: "Not approved", tone: "danger", text: `Not checked: the approval of ${who} was refused.`, checks: false, link: "approvals" };
  }
}
