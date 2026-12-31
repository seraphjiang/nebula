// Browser API client for the built-in views. Cookie sessions (credentials + CSRF header), bearer tokens, base path
// aware, and one error type that carries the server's apierr shape. No DOM access: everything is injected.

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public hint?: string, public retryAfter = 0, public wait = 0, /** the places a validation refusal names (path and issue), at most 20 */ public details: { path?: string; issue: string }[] = []) { super(message); this.name = "ApiError"; }
  get forbidden() { return this.status === 403; }
  get unauthenticated() { return this.status === 401; }
}

/** Retry-After as whole seconds: digits only, at most 60 (a date, a decimal or junk is no wait). Same rule as retryAfterSeconds in the extensions; only a 429 carries it (R140-02). */
const waitOf = (v: string | null | undefined): number => (v != null && /^\s*\d+\s*$/.test(v) ? Math.min(60, parseInt(v, 10)) : 0);

import { waitSeconds } from "../../extensions/_shared/src/plain";

export interface ApiDeps {
  /** URL prefix the app is served under, no trailing slash. */
  base: string;
  /** Extra headers per request: Authorization for token mode, X-CSRF-Token for cookie sessions. */
  headers(): Record<string, string>;
  fetchImpl?: typeof fetch;
  /** Called when the server says the session is gone (401). */
  onUnauthorized?(): void;
  newKey?(): string;
}

export interface ReqOpts { headers?: Record<string, string>; body?: unknown; /** multipart body (uploads); mutually exclusive with body */ form?: FormData; query?: Record<string, string | number | undefined>; signal?: AbortSignal }

export interface Api {
  request<T = unknown>(method: string, path: string, o?: ReqOpts): Promise<T>;
  get<T = unknown>(path: string, query?: ReqOpts["query"], signal?: AbortSignal): Promise<T>;
}

const randomKey = () => (globalThis.crypto?.randomUUID?.() ?? Math.random().toString(36).slice(2) + Date.now().toString(36));

export function createApi(d: ApiDeps): Api {
  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  async function request<T>(method: string, path: string, o: ReqOpts = {}): Promise<T> {
    if (!path.startsWith("/") || path.startsWith("//")) throw new Error("api: path must be absolute within the app");
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(o.query ?? {})) if (v !== undefined && v !== "") q.set(k, String(v));
    const qs = q.toString();
    const url = d.base + path + (qs ? "?" + qs : "");
    const headers: Record<string, string> = { Accept: "application/json", ...d.headers(), ...o.headers };
    let body: string | undefined;
    if (o.form) { body = o.form as unknown as string; } // the browser sets the multipart boundary itself
    else if (o.body !== undefined) { headers["Content-Type"] = "application/json"; body = JSON.stringify(o.body); }
    if (method !== "GET" && method !== "HEAD") headers["Idempotency-Key"] = (d.newKey ?? randomKey)();
    let res: Response;
    try { res = await f(url, { method, headers, body, credentials: "same-origin", signal: o.signal }); }
    catch (e) {
      if ((e as Error)?.name === "AbortError") throw e;
      throw new ApiError(0, "network", "Cannot reach the server.", "Check your connection and try again.");
    }
    if (res.status === 204) return undefined as T;
    let data: unknown = null;
    const text = await res.text();
    if (text) { try { data = JSON.parse(text); } catch { /* not JSON */ } }
    if (!res.ok) {
      const e = (data ?? {}) as { code?: string; message?: string; hint?: string; details?: unknown };
      const details = (Array.isArray(e.details) ? e.details : []).slice(0, 20).flatMap((x) => { const o = x as { path?: unknown; issue?: unknown }; return typeof o?.issue === "string" ? [{ path: typeof o.path === "string" ? o.path.slice(0, 120) : undefined, issue: o.issue.slice(0, 300) }] : []; });
      const err = new ApiError(res.status, e.code ?? "http_" + res.status, e.message ?? "Request failed (HTTP " + res.status + ").", e.hint, res.status === 429 ? waitOf(res.headers?.get("Retry-After")) : 0, res.status === 429 ? waitSeconds(res.headers?.get("Retry-After")) : 0, details);
      if (res.status === 401) d.onUnauthorized?.();
      throw err;
    }
    if (method !== "GET" && path.startsWith("/v1/ext")) globalThis.dispatchEvent?.(new Event("nebula:extensions-changed")); // G4.1: the shell reads the extension points again
    return data as T;
  }
  return { request, get: (path, query, signal) => request("GET", path, { query, signal }) };
}

/** Reads one cookie out of a document.cookie string. */
export function readCookie(cookies: string, name: string): string {
  for (const part of cookies.split(";")) {
    const i = part.indexOf("=");
    if (i > 0 && part.slice(0, i).trim() === name) { try { return decodeURIComponent(part.slice(i + 1).trim()); } catch { return ""; } }
  }
  return "";
}

/** Server codes that mean "your role lacks the scope" (other 403s, like a wrong setup token, keep their own message). */
const ROLE_CODES = new Set(["permission_denied", "forbidden", "insufficient_scope", "admin_required", "scope_escalation"]);

/** A message a person can act on. 403s are an expected outcome for non-admins, not a crash. */
export function describeError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 403 && ROLE_CODES.has(e.code)) return "Your role does not allow this." + (e.hint ? " " + e.hint : "");
    if (e.status === 401 && e.code === "unauthenticated") return "Your session has ended. Sign in again.";
    return e.message + (e.hint ? " " + e.hint : "");
  }
  return e instanceof Error ? e.message : String(e);
}
