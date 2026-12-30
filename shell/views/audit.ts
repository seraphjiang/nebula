// The audit chain state (X25.p22-6): one GET /v1/audit/verify per page opening, shared by Settings and Home (the server allows one check per 30 s).
import { ApiError, type Api } from "./api";
import { tryAgainIn } from "../../extensions/_shared/src/plain";

export interface Audit { state: "ok" | "broken"; checkedAt: string; anchor: string; anchorConfigured?: boolean; reason?: string }
export type AuditResult = { ok: true; audit: Audit; at: number } | { ok: false; text: string; wait: number };

let last: { at: number; result: AuditResult } | null = null;
/** Checks the chain; within 30 s of the last answer the cached answer is returned (no second request). `force` is the Check again button. */
export async function checkAudit(api: Api, force = false): Promise<AuditResult> {
  if (!force && last && last.result.ok && Date.now() - last.at < 30_000) return last.result;
  try {
    const audit = await api.get<Audit>("/v1/audit/verify");
    const result: AuditResult = { ok: true, audit, at: Date.now() };
    last = { at: Date.now(), result };
    return result;
  } catch (e) {
    if (e instanceof ApiError && e.status === 429) return { ok: false, text: `The chain was checked a moment ago. ${tryAgainIn(e.wait, "Try again in a few seconds.")}`, wait: e.wait || 30 };
    return { ok: false, text: e instanceof Error ? e.message.replace(/[.\s]*$/, ".") : "The check could not be run.", wait: 0 };
  }
}
export const forgetAudit = () => { last = null; };
export const anchorOn = (a: Audit) => a.anchorConfigured ?? a.anchor !== "none";
export const auditState = (a: Audit) => (a.state === "ok" ? "Sound" : "Broken");
export const anchorText = (a: Audit) => anchorOn(a)
  ? (a.anchor === "mismatch" ? "An external anchor is configured and does not match the chain." : "An external anchor is configured.")
  : "No external anchor is configured: if the end of the log were cut off, it would not be seen. The operator sets one in the server configuration (audit.anchor_file or audit.anchor_command).";
