// X25.p13-2, X25.p14-1: what the shell says about alerts (the Home line and the Alerting nav badge). Read-only calls as the signed-in person: a person who may not read alerts
// gets an error from the server and sees nothing (null), so this needs no permission of its own. One aggregate read lists what is firing (R102-01).
// X25.p15-2: only an active group with a live job counts as checked (in review, denied, paused, ended or replaced check nothing: same rule as groupChecks in the Alerting extension).
// "No alerts are firing" is only said when something is being checked: a group that waits for approval, is paused or has no job checks nothing (same rule as the Alerting coverage notice).
import { checks, groupKind, groupLine, needsPerson } from "../extensions/_shared/src/group-state";
type Get = (path: string) => Promise<unknown>;
interface G { name?: string; state?: string; hash?: string; approvedHash?: string; pausedUntil?: string; rules?: unknown[]; schedule?: { state?: string; reasonGiven?: string } }
/** `unchecked`: rules the person may read whose last check failed (X25.p15-11): not an all-clear. `truncated`: the server listed only part of what is firing (never an all-clear). `failed`: the firing list could not be read. */
export interface AlertState { firing: number; groups: number; waiting: number; idle: number; checked: number; truncated: boolean; failed: boolean; unchecked: number; /** groups whose approved version is checked while a change waits (R117-03) */ changed: number; reason?: string; /** X25.p16-2: the shared sentence of every group that is not simply running */ lines: string[] }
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
    // X25.p16-2: one table for every screen (extensions/_shared/src/group-state.ts). A waiting change keeps the approved version running but is counted as waiting here, so Home never claims more than the page.
    const kinds = groups.map((g) => groupKind(g));
    const waiting = kinds.filter(needsPerson).length;
    const running = groups.filter((g, i) => checks(kinds[i]!));
    const lines = groups.map((g, i) => (checks(kinds[i]!) ? "" : groupLine(g, g.name).text)).filter(Boolean);
    return { firing, groups: groups.length, waiting, idle: kinds.filter((k) => !checks(k) && !needsPerson(k)).length, checked: running.filter((g) => (g.rules?.length ?? 1) > 0).length, truncated, failed, unchecked, changed: kinds.filter((k) => k === "changed").length, lines, ...(reason ? { reason } : {}) };
  } catch { return null; }
}
const rl = (n: number) => `${n} rule${n === 1 ? "" : "s"}`;
const gr = (n: number) => `${n} group${n === 1 ? "" : "s"}`;
/** The sentence for Home and the badge tooltip; `all` is true only for a real all-clear. */
export function alertLine(s: AlertState, admin = false): { text: string; tone: "danger" | "warning" | "ok"; link: "approvals" | "alerting"; word?: string } {
  const link = s.waiting ? "approvals" : "alerting";
  const unread = s.failed || s.truncated; // part of the answer is missing: never an all-clear
  if (s.firing > 0 && unread) return { text: `At least ${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing; ${s.failed ? "the list could not be read" : "the list was cut short"}`, tone: "danger", link };
  if (s.firing > 0) return { text: `${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing${s.waiting ? `; ${gr(s.waiting)} wait${s.waiting === 1 ? "s" : ""} for approval` : ""}${s.idle ? `; the count of ${gr(s.idle)} is not being updated` : ""}${s.unchecked ? `; ${rl(s.unchecked)} could not be checked` : ""}`, tone: "danger", link };
  const more = s.lines.length > 1 ? ` ${s.lines.length - 1} more group${s.lines.length === 2 ? " is" : "s are"} not checked either.` : "";
  if (!s.checked) return { text: s.groups ? (s.lines[0] ?? "Nothing is being checked.") + more : (admin ? "Nothing is being checked yet: no alert group exists. Create the first one in Alerting." : "Nothing is known to be checked: no alert group is shared with you yet"), tone: "warning", link, ...(!s.groups && admin ? { word: "Alerting" } : {}) }; // X25.p37-2: only this word is the link
  if (s.unchecked) return { text: `${rl(s.unchecked)} could not be checked, so nothing is known to be clear`, tone: "warning", link: "alerting" };
  if (s.failed) return { text: `Could not check what is firing${s.reason ? ": " + s.reason : ""}`, tone: "warning", link };
  if (s.truncated) return { text: "Not all firing alerts could be listed", tone: "warning", link };
  const changes = s.changed ? `${gr(s.changed)} ${s.changed === 1 ? "has" : "have"} changes waiting for approval; the approved ${s.changed === 1 ? "version keeps" : "versions keep"} being checked.` : "";
  if (s.waiting || s.idle) return { text: `No alerts are firing in what is checked. ${s.lines[0] ?? ""}${more}${s.lines.length && changes ? " " : ""}${changes}`.trim(), tone: "warning", link };
  return { text: "No alerts are firing", tone: "ok", link };
}
