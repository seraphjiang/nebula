import { rateLimited, retryAfterSeconds } from "../../../_shared/src/plain";
import { cleanReason } from "../../../_shared/src/reason";
// A small JSON client over ctx.api.fetch (the SDK's authenticated, same-origin fetch). One error type carries the server's apierr shape.
export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public hint?: string, public retryAfter = 0) { super(message); this.name = "ApiError"; }
}
export interface ReqOpts { body?: unknown; query?: Record<string, string | number | undefined>; signal?: AbortSignal }
export interface Api {
  request<T = unknown>(method: string, path: string, o?: ReqOpts): Promise<T>;
  get<T = unknown>(path: string, query?: ReqOpts["query"], signal?: AbortSignal): Promise<T>;
}
const key = () => (globalThis.crypto?.randomUUID?.() ?? Math.random().toString(36).slice(2) + Date.now().toString(36));

export function createApi(fetchApi: (path: string, init?: RequestInit) => Promise<Response>): Api {
  async function request<T>(method: string, path: string, o: ReqOpts = {}): Promise<T> {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(o.query ?? {})) if (v !== undefined && v !== "") q.set(k, String(v));
    const qs = q.toString();
    const headers: Record<string, string> = { Accept: "application/json" };
    let body: string | undefined;
    if (o.body !== undefined) { headers["Content-Type"] = "application/json"; body = JSON.stringify(o.body); }
    if (method !== "GET") headers["Idempotency-Key"] = key();
    let res: Response;
    try { res = await fetchApi(path + (qs ? "?" + qs : ""), { method, headers, body, signal: o.signal }); }
    catch (e) {
      if ((e as Error)?.name === "AbortError") throw e;
      throw new ApiError(0, "network", "Cannot reach the server.", "Check your connection and try again.");
    }
    if (res.status === 204) return undefined as T;
    let data: unknown = null;
    const text = await res.text();
    if (text) { try { data = JSON.parse(text); } catch { /* not JSON */ } }
    if (!res.ok) {
      const e = (data ?? {}) as { code?: string; message?: string; hint?: string };
      throw new ApiError(res.status, e.code ?? "http_" + res.status, e.message ?? "Request failed (HTTP " + res.status + ").", e.hint, retryAfterSeconds(res.headers?.get("Retry-After")));
    }
    return data as T;
  }
  return { request, get: (path, query, signal) => request("GET", path, { query, signal }) };
}

const ROLE_CODES = new Set(["permission_denied", "forbidden", "insufficient_scope", "admin_required", "scope_escalation"]);
/** A message a person can act on. 403s are an expected outcome for non-admins, not a crash. */
export function describeError(e: unknown): string {
  if (e instanceof ApiError) {
    const rl = rateLimited(e); if (rl) return rl.text; // R126-02: the shared sentence for a rate refusal
    if (e.status === 403 && ROLE_CODES.has(e.code)) return "Your role does not allow this." + (e.hint ? " " + e.hint : "");
    if (e.status === 401 && e.code === "unauthenticated") return "Your session has ended. Sign in again.";
    return cleanReason(e.message + (e.hint ? " " + e.hint : ""));
  }
  return cleanReason(e instanceof Error ? e.message : String(e));
}
