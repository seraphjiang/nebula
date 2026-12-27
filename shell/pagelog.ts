// A short, in-memory list of recent client errors, kept for the page context a person may attach to feedback (X26). Only the message
// (cut to 160 characters, secret-like values masked) and a time: no stack, no URL with a query, nothing from a request or a response.
import { maskSecrets } from "./automation/mask";

export interface ClientError { at: number; message: string }
const MAX = 10;
const errors: ClientError[] = [];
const TOKENISH = /(bearer\s+[a-z0-9._~+/=-]{8,}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*|nbl_[a-z0-9]{8,})/gi;

/** Second pass over anything that leaves the page as feedback, on top of maskSecrets: blanks credential-looking strings and the values of keys such as authorization, cookie and session, at every depth. */
const EXTRA_KEY = /authorization|cookie|session|set-cookie|x-api/i;
export function scrubDeep(v: unknown, depth = 0): unknown {
  if (depth > 10) return "***";
  if (typeof v === "string") return v.replace(TOKENISH, "***");
  if (Array.isArray(v)) return v.map((x) => scrubDeep(x, depth + 1));
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v as Record<string, unknown>).map(([k, x]) => [k, EXTRA_KEY.test(k) && x ? "***" : scrubDeep(x, depth + 1)]));
  return v;
}

/** "a=1&api_key=x" -> "a=1&api_key=***": values of credential-like parameters and token-looking values are blanked. */
export function scrubQuery(q: string): string {
  return q.slice(0, 200).split("&").filter(Boolean).map((kv) => {
    const i = kv.indexOf("=");
    if (i < 0) return kv;
    let k = kv.slice(0, i); try { k = decodeURIComponent(k); } catch { /* keep raw */ }
    const v = kv.slice(i + 1);
    return /secret|passw|token|credential|key|bearer|dsn|auth|session|cookie|sig/i.test(k) || v.search(TOKENISH) >= 0 ? kv.slice(0, i) + "=***" : kv;
  }).join("&");
}

export const cleanMessage = (m: unknown): string => {
  const s = String((m as { message?: unknown })?.message ?? m ?? "error").replace(TOKENISH, "***").replace(/\?[^\s"')]*/g, "?…").replace(/\s+/g, " ").trim();
  return String(maskSecrets(s.slice(0, 160)));
};
export const note = (m: unknown, now = Date.now()) => { errors.push({ at: now, message: cleanMessage(m) }); if (errors.length > MAX) errors.splice(0, errors.length - MAX); };
export const recentErrors = (): ClientError[] => errors.map((e) => ({ ...e }));
export const clearErrors = () => { errors.length = 0; };

let hook: ((code: string) => void) | undefined;
/** Journey telemetry (X33.2d) learns that an error happened, by code only (never the message). */
export const setErrorHook = (f: ((code: string) => void) | undefined) => { hook = f; };
let on = false;
/** Start listening (idempotent). Listeners only record; they never change what the page does. */
export function watchErrors(w: Pick<Window, "addEventListener"> = window) {
  if (on) return; on = true;
  w.addEventListener("error", (e) => { note((e as ErrorEvent).message || (e as ErrorEvent).error); try { hook?.("client.error"); } catch { /* telemetry never changes what the page does */ } });
  w.addEventListener("unhandledrejection", (e) => { note((e as PromiseRejectionEvent).reason); try { hook?.("client.unhandled_rejection"); } catch { /* as above */ } });
}
