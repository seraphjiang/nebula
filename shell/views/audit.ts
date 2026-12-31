// The audit chain state (X25.p22-6, p63a): GET /v1/audit/verify, shared by Settings and Home. The server answers a result up to 5 minutes old (cached: true)
// and never an error for asking too soon; `fresh=1` asks for a new check and gets the cached one when the last is under 30 seconds old.
import { describeError, type Api } from "./api";
import { rateLimited } from "../../extensions/_shared/src/plain";

export interface Audit { state: "ok" | "broken"; checkedAt: string; cached: boolean; anchor: string; anchorConfigured: boolean; reason?: string; nextCheckAt?: string }
export type AuditResult = { ok: true; audit: Audit } | { ok: false; text: string; wait: number };

/** A failed request as one plain sentence and the wait the server asked for (Retry-After on a 429). The shell's own sentence (describeError) is used rather than humanError: that table would add 1.2 KB gzip to the first paint and the sign-in page. */
export function failure(e: unknown): { text: string; wait: number } {
  const rl = rateLimited(e);
  return rl ? { text: rl.text, wait: rl.retryAfter } : { text: describeError(e), wait: 0 };
}
export async function checkAudit(api: Api, fresh = false): Promise<AuditResult> {
  try { return { ok: true, audit: await api.get<Audit>("/v1/audit/verify", fresh ? { fresh: "1" } : undefined) }; }
  catch (e) { return { ok: false, ...failure(e) }; }
}
/** "just now", "5 minutes ago", "2 hours ago", "3 days ago" for an ISO time. */
export function ago(iso: string, now = Date.now()): string {
  const m = Math.floor((now - Date.parse(iso)) / 60000);
  if (!(m >= 1)) return "just now";
  if (m < 60) return `${m} ${m === 1 ? "minute" : "minutes"} ago`;
  const h = Math.floor(m / 60);
  return h < 48 ? `${h} ${h === 1 ? "hour" : "hours"} ago` : `${Math.floor(h / 24)} days ago`;
}
export const anchorText = (a: Audit) => a.anchorConfigured
  ? (a.anchor === "mismatch" ? "An external anchor is configured and does not match the chain." : "An external anchor is configured.")
  : "No external anchor is configured: if the end of the log were cut off, it would not be seen. The operator sets one in the server configuration (audit.anchor_file or audit.anchor_command).";
/** What a broken chain says, as full sentences (X25.p23-2): the server's reason (with or without its stop), then what to do. Settings and the Home banner both use it. */
export function brokenText(a: Pick<Audit, "reason">, advice = "Treat the log as altered and tell the person who runs this server."): string {
  const r = (a.reason ?? "").trim().replace(/[.\s]+$/, "");
  return `${r ? r + "." : "The audit log chain does not check out."} ${advice}`;
}
