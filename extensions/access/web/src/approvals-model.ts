// Pure parts of the approvals of alert groups (X34.3a): which groups wait, what changed, refusals as sentences, and the calls (a dry run, then the
// approval with the hash that was shown). No DOM.
import type { ExtensionContext } from "@nebula/sdk";
import { plainError } from "./model";

export interface AlertGroup { id: string; name: string; interval: string; identity: string; state: string; hash: string; approvedHash?: string; approved?: { identity?: string; interval?: string; name?: string }; rules: string[]; createdBy?: string; schedule?: { state?: string; reason?: string; reasonGiven?: string; jobId?: string; canReadJob?: boolean }; /** The server's answer (GroupView.approve): whether this caller can approve it and, when not, why (read_only, identity_use_missing, rules_not_readable, identity_unusable) and the identity's name (only when the caller may see it). Absent means the page does not know, and does not offer the button (R129-01). */ approve?: { can: boolean; reason?: string; identityName?: string }; /** what the caller may do with the group (the server's access model) */ access?: { mine: string[]; ownedByMe: boolean; workspace: boolean }; /** rules of the group the caller may not read */ hiddenRules?: number }
export interface AlertRule { id: string; group: string; name: string; expr?: { kind?: string; datasource?: string; query?: string; id?: string }; hash?: string; approvedHash?: string; approved?: boolean; state?: string }
type Json = Record<string, unknown>;

/** A group waits for a person when it is new, or when its identity, interval or a query changed after the last approval (the approved version keeps running meanwhile). */
import { groupLine } from "../../../_shared/src/group-state";
import { failedRequest, rateLimited } from "../../../_shared/src/plain";
/** X25.p16-2: what the person is told after approving, from what the server says about the job (`scheduled` only when the job really is active), in the one shared sentence. */
export const approvedText = (g: AlertGroup): string => {
  // R117-02: built from what the server answered (state, hashes, schedule), nothing is assumed
  const l = groupLine({ state: g.state, hash: g.hash, approvedHash: g.approvedHash, schedule: g.schedule }, g.name);
  if (g.state !== "active" || !g.approvedHash) return `"${g.name}" was not approved. ${l.text}`;
  return l.kind === "running" ? `"${g.name}" is approved and is being checked.` : `"${g.name}" is approved. ${l.text}`;
};
export const waiting = (g: AlertGroup): boolean => g.state === "pending_review" || (!!g.approvedHash && g.approvedHash !== g.hash && g.state !== "denied");
export const queryOf = (r: AlertRule): string => (r.expr?.kind === "savedQuery" ? `Saved query ${r.expr.id ?? ""}`.trim() : r.expr?.query ?? "");
/** What changed in one rule since the approval, in words. */
export const ruleChange = (r: AlertRule): string => (r.approved === false || (!r.approvedHash && r.state === "pending_review") ? "New: never approved" : r.approvedHash && r.hash && r.approvedHash !== r.hash ? "Changed since the last approval" : "");

/** X25.p17-5: why this person is not offered the approval, or "" when they are. The server decides; this only keeps the page from offering what it refuses. */
/** X25.p18-1: the sentence for a group whose service identity this person may not use. The identity is named; its owner is the one to ask. */
export const identityUseText = (identity: string): string => `This group runs as ${identity}, which you may not use yet. Ask its owner to share it with you.`;
/** X25.p17-5, p18-1, R129-01: why this person is not offered the approval, or "" when they are. It reads only the server's `approve` answer and fails closed: an answer that is
 *  missing (an older server, a renamed field) is "not offered", never "offered". The server still decides every approval. `identity` is the readable name from the identity list. */
export const cannotApprove = (g: AlertGroup, identity = "a service identity"): string => {
  const a = g.approve;
  if (!a || typeof a.can !== "boolean") return "This page could not tell whether you may approve this group. Reload it, or ask an administrator.";
  if (a.can) return "";
  switch (a.reason) {
    case "identity_use_missing": return identityUseText(a.identityName || identity);
    case "rules_not_readable": return g.hiddenRules ? `${g.hiddenRules} of its ${g.rules.length} rule${g.rules.length === 1 ? "" : "s"} ${g.hiddenRules === 1 ? "is" : "are"} not shared with you, so you cannot see what you would approve. Ask the person who made it to share them.` : SAYS.rules_not_readable!;
    case "read_only": return SAYS.forbidden_resource!;
    case "identity_unusable": return "This server cannot say whether you may use the service identity of this group, so approving is not offered here.";
    default: return "You cannot approve this group.";
  }
};
const SAYS: Record<string, string> = {
  rules_not_readable: "Some rules of this group are not shared with you, so you cannot see what you would approve. Ask the person who made it to share them.",
  forbidden_resource: "You can look at this group but not change it. Ask the person who made it, or a workspace administrator.",
  session_required: "Only a person signed in to the web app can approve, not an access token.",
  step_up_required: "You must confirm your identity again before this can be approved, and this server cannot ask for that yet.",
  four_eyes_unavailable: "A second person must approve as well, and this server cannot ask for that yet.",
  identity_cannot_query: "The service identity of this group cannot read the data of one of its rules, so the rule could never be checked. Give the identity \"Run queries\" and that data source under Service identities, or choose another identity for the group.",
  version_conflict: "Someone changed this group after you opened it. Reload and look again before you approve.",
  audit_unavailable: "The audit log is not available, so nothing was approved. Try again later.",
};
/** A refusal as a sentence; the codes a click cannot fix are flagged so the button stays off. */
export const said = (e: unknown, identity = "a service identity"): { code: string; text: string; final: boolean; retryAfter?: number } => {
  const x = (e ?? {}) as { code?: string; status?: number; hint?: string; details?: unknown };
  const code = x.code ?? "";
  const rl = rateLimited(e); if (rl) return { code, text: rl.text, final: false, retryAfter: rl.retryAfter }; // R126-02
  if (/needs the "alerts:read" permission/.test(String((e as Error)?.message ?? ""))) return { code: "permission", text: "Access was not given the right to read alerts, so the groups waiting for approval cannot be listed here. An administrator can allow it under Extensions.", final: true };
  // X25.p18-1: a 403 forbidden_resource that is about the service identity (the server's hint names it, p24a also sends the code) is not "you cannot change this group"
  if (code === "identity_use_missing" || (code === "forbidden_resource" && /identity/i.test(String(x.hint ?? "") + JSON.stringify(x.details ?? "")))) return { code: "identity_use_missing", text: identityUseText(identity), final: true };
  if (SAYS[code]) return { code, text: SAYS[code], final: code !== "version_conflict" && code !== "audit_unavailable" && code !== "identity_cannot_query" /* said after the click, not up front: see the p16 report (the server compares a data source name with the identity's ids) */ };
  if (x.status === 409) return { code, text: SAYS.version_conflict, final: false };
  if (x.status === 404) return { code, text: "That group was not found, or you cannot see it.", final: false };
  if (x.status === 403 && !code) return { code, text: "You do not have permission to approve this group.", final: true };
  return { code, text: plainError(e).text, final: false };
};

export function createApprovals(ctx: ExtensionContext) {
  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET") headers["Idempotency-Key"] = crypto.randomUUID();
    const r = await ctx.api.fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json = {};
    try { j = (await r.json()) as Json; } catch { /* no body */ }
    if (!r.ok) {
      const x = (j.error && typeof j.error === "object" ? j.error : j) as Json;
      throw Object.assign(failedRequest(r, x, { rawCode: true }), { details: x.details });
    }
    return j as T;
  };
  const P = "/v1/alerting/groups/";
  return {
    datasources: async () => ((await call<{ items?: { id: string; name: string }[] }>("GET", "/v1/datasources?limit=100")).items ?? []).map((d) => ({ id: d.id, name: d.name })),
    groups: async () => ((await call<{ items?: AlertGroup[] }>("GET", "/v1/alerting/groups")).items ?? []),
    rules: async (group: string) => ((await call<{ items?: AlertRule[] }>("GET", "/v1/alerting/rules?group=" + encodeURIComponent(group))).items ?? []),
    /** The server's checks without the approval (dry run): rejects when approving cannot work here. */
    check: (id: string, hash: string) => call<AlertGroup>("POST", P + encodeURIComponent(id) + "/approve?dryRun=true", { hash }),
    approve: (id: string, hash: string) => call<AlertGroup>("POST", P + encodeURIComponent(id) + "/approve", { hash }),
  };
}
export type ApprovalsApi = ReturnType<typeof createApprovals>;


/** The name of the service identity a group runs as. The raw id is never shown in a sentence: an identity this person cannot read is "a service identity". */
/** X25.p13-6: the data source a rule queries, by name. A raw id (`ds_...`) is never shown in a sentence: an id this person cannot read is "a data source". */
export const sourceLabel = (list: { id: string; name: string }[] | undefined, v: string): string => (list ?? []).find((d) => d.id === v)?.name || (/^ds_[a-z0-9]+$/i.test(v) ? "a data source" : v);

export const identityLabel = (list: { id: string; name: string }[] | undefined, id: string): string => (list ?? []).find((i) => i.id === id)?.name || "a service identity";
