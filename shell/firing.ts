// X25.p13-2, X25.p14-1: what the shell says about alerts (the Home line and the Alerting nav badge). Read-only calls as the signed-in person: a person who may not read alerts
// gets an error from the server and sees nothing (null), so this needs no permission of its own. One aggregate read lists what is firing (R102-01).
// X25.p15-2: only an active group with a live job counts as checked (in review, denied, paused, ended or replaced check nothing: same rule as groupChecks in the Alerting extension).
// "No alerts are firing" is only said when something is being checked: a group that waits for approval, is paused or has no job checks nothing (same rule as the Alerting coverage notice).
type Get = (path: string) => Promise<unknown>;
interface G { state?: string; hash?: string; approvedHash?: string; rules?: unknown[]; schedule?: { state?: string } }
/** `unchecked`: rules the person may read whose last check failed (X25.p15-11): not an all-clear. `truncated`: the server listed only part of what is firing (never an all-clear). `failed`: the firing list could not be read. */
export interface AlertState { firing: number; groups: number; waiting: number; idle: number; checked: number; truncated: boolean; failed: boolean; unchecked: number; reason?: string }
export async function alertState(get: Get): Promise<AlertState | null> {
  try {
    const groups = ((await get("/v1/alerting/groups")) as { items?: G[] } | undefined)?.items ?? [];
    // R102-01: one aggregate read of what is firing (was one /instances request per rule, up to 100 in parallel every minute)
    let firing = 0, unchecked = 0, truncated = false, failed = false, reason = "";
    try {
      const r = (await get("/v1/alerting/instances?state=firing")) as { items?: { state?: string }[]; truncated?: boolean; unchecked?: number } | undefined;
      firing = (r?.items ?? []).filter((i) => !i.state || i.state === "firing").length;
      truncated = r?.truncated === true;
      unchecked = Math.max(0, Math.floor(Number(r?.unchecked) || 0));
    } catch (e) { failed = true; reason = e instanceof Error ? e.message.replace(/[.\s]+$/, "") : ""; }
    const waiting = groups.filter((g) => g.state === "pending_review" || (!!g.approvedHash && g.approvedHash !== g.hash && g.state !== "denied"));
    const running = groups.filter((g) => !waiting.includes(g) && g.state === "active" && (!g.schedule || g.schedule.state === "scheduled"));
    return { firing, groups: groups.length, waiting: waiting.length, idle: groups.length - waiting.length - running.length, checked: running.filter((g) => (g.rules?.length ?? 1) > 0).length, truncated, failed, unchecked, ...(reason ? { reason } : {}) };
  } catch { return null; }
}
const rl = (n: number) => `${n} rule${n === 1 ? "" : "s"}`;
const gr = (n: number) => `${n} group${n === 1 ? "" : "s"}`;
/** The sentence for Home and the badge tooltip; `all` is true only for a real all-clear. */
export function alertLine(s: AlertState): { text: string; tone: "danger" | "warning" | "ok"; link: "approvals" | "alerting" } {
  const link = s.waiting ? "approvals" : "alerting";
  const unread = s.failed || s.truncated; // part of the answer is missing: never an all-clear
  if (s.firing > 0 && unread) return { text: `At least ${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing; ${s.failed ? "the list could not be read" : "the list was cut short"}`, tone: "danger", link };
  if (s.firing > 0) return { text: `${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing${s.waiting ? `; ${gr(s.waiting)} wait${s.waiting === 1 ? "s" : ""} for approval` : ""}${s.idle ? `; the count of ${gr(s.idle)} is not being updated` : ""}${s.unchecked ? `; ${rl(s.unchecked)} could not be checked` : ""}`, tone: "danger", link };
  if (!s.checked) return { text: s.waiting ? `Nothing is being checked yet: ${gr(s.waiting)} ${s.waiting === 1 ? "waits" : "wait"} for approval` : s.groups ? "Nothing is being checked: its groups are paused or have no job" : "Nothing is being checked: there is no alert group yet", tone: "warning", link };
  if (s.unchecked) return { text: `${rl(s.unchecked)} could not be checked, so nothing is known to be clear`, tone: "warning", link: "alerting" };
  if (s.failed) return { text: `Could not check what is firing${s.reason ? ": " + s.reason : ""}`, tone: "warning", link };
  if (s.truncated) return { text: "Not all firing alerts could be listed", tone: "warning", link };
  if (s.waiting || s.idle) return { text: `No alerts are firing in what is checked; ${s.waiting ? `${gr(s.waiting)} ${s.waiting === 1 ? "waits" : "wait"} for approval` : `${gr(s.idle)} paused or without a job`}`, tone: "warning", link };
  return { text: "No alerts are firing", tone: "ok", link };
}
