// X25.p13-2, X25.p14-1: what the shell says about alerts (the Home line and the Alerting nav badge). Read-only calls as the signed-in person: a person who may not read alerts
// gets an error from the server and sees nothing (null), so this needs no permission of its own. At most RULES rules are asked, one instance list each.
// "No alerts are firing" is only said when something is being checked: a group that waits for approval, is paused or has no job checks nothing (same rule as the Alerting coverage notice).
const RULES = 100; // the rules list has no pages: more than this are not all asked, and the answer says so (R101-05)
type Get = (path: string) => Promise<unknown>;
interface G { state?: string; hash?: string; approvedHash?: string; rules?: unknown[]; schedule?: { state?: string } }
export interface AlertState { firing: number; groups: number; waiting: number; idle: number; checked: number; /** rules not asked (over the cap) */ partial: number; /** instance lists that could not be read */ failed: number; total: number; reason?: string }
export async function alertState(get: Get): Promise<AlertState | null> {
  try {
    const groups = ((await get("/v1/alerting/groups")) as { items?: G[] } | undefined)?.items ?? [];
    const rules = ((await get("/v1/alerting/rules")) as { items?: { id: string }[] } | undefined)?.items ?? [];
    let failed = 0, reason = "";
    const lists = await Promise.all(rules.slice(0, RULES).map((r) => get(`/v1/alerting/rules/${encodeURIComponent(r.id)}/instances`).then((x) => (x as { items?: { state: string }[] } | undefined)?.items ?? [], (e) => { failed++; reason ||= e instanceof Error ? e.message.replace(/[.\s]+$/, "") : ""; return []; })));
    const waiting = groups.filter((g) => g.state === "pending_review" || (!!g.approvedHash && g.approvedHash !== g.hash && g.state !== "denied"));
    const running = groups.filter((g) => !waiting.includes(g) && (g.state === "active" || (g.state !== "paused" && !!g.approvedHash)) && (!g.schedule || g.schedule.state === "scheduled"));
    return { firing: lists.reduce((n, l) => n + l.filter((i) => i.state === "firing").length, 0), groups: groups.length, waiting: waiting.length, idle: groups.length - waiting.length - running.length, checked: running.filter((g) => (g.rules?.length ?? 1) > 0).length, partial: Math.max(0, rules.length - RULES), failed, total: rules.length, ...(reason ? { reason } : {}) };
  } catch { return null; }
}
const gr = (n: number) => `${n} group${n === 1 ? "" : "s"}`;
/** The sentence for Home and the badge tooltip; `all` is true only for a real all-clear. */
export function alertLine(s: AlertState): { text: string; tone: "danger" | "warning" | "ok"; link: "approvals" | "alerting" } {
  const link = s.waiting ? "approvals" : "alerting";
  const unread = s.failed > 0 || s.partial > 0; // part of the answer is missing: never an all-clear
  if (s.firing > 0 && unread) return { text: `At least ${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing; ${s.failed ? "some rules could not be read" : `only the first ${s.total - s.partial} of ${s.total} rules were asked`}`, tone: "danger", link };
  if (s.firing > 0) return { text: `${s.firing} ${s.firing === 1 ? "alert is" : "alerts are"} firing${s.waiting ? `; ${gr(s.waiting)} wait${s.waiting === 1 ? "s" : ""} for approval` : ""}${s.idle ? `; the count of ${gr(s.idle)} is not being updated` : ""}`, tone: "danger", link };
  if (!s.checked) return { text: s.waiting ? `Nothing is being checked yet: ${gr(s.waiting)} ${s.waiting === 1 ? "waits" : "wait"} for approval` : s.groups ? "Nothing is being checked: its groups are paused or have no job" : "Nothing is being checked: there is no alert group yet", tone: "warning", link };
  if (s.failed > 0) return { text: `Could not check what is firing${s.reason ? ": " + s.reason : ""}`, tone: "warning", link };
  if (s.partial > 0) return { text: `No alerts are firing in the first ${s.total - s.partial} of ${s.total} rules`, tone: "warning", link };
  if (s.waiting || s.idle) return { text: `No alerts are firing in what is checked; ${s.waiting ? `${gr(s.waiting)} ${s.waiting === 1 ? "waits" : "wait"} for approval` : `${gr(s.idle)} paused or without a job`}`, tone: "warning", link };
  return { text: "No alerts are firing", tone: "ok", link };
}
