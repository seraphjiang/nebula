// Correlation id and W3C trace context for calls from the browser (X43.2, docs/OBSERVABILITY-E2E.md section 3).
// One id per user action: the shell starts an action around a command, a click or a page load (`runInAction`) and every API
// call made while it runs carries the same correlation id; a call outside an action gets a fresh id. The id names the action
// only: it is never a credential, the server validates it strictly and replaces anything malformed, and the server (not this
// code) decides what is sampled, so the trace flags are always 00.

const B32 = "abcdefghijklmnopqrstuvwxyz234567";

const rnd = (n: number): Uint8Array => crypto.getRandomValues(new Uint8Array(n));
const hex = (b: Uint8Array): string => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

/** "c_" plus 16 random bytes in lower case base32 (28 characters), the format the server accepts. */
export function newCorrelationId(): string {
  const b = rnd(16);
  let bits = 0, acc = 0, out = "";
  for (const x of b) {
    acc = (acc << 8) | x;
    bits += 8;
    while (bits >= 5) { out += B32[(acc >>> (bits - 5)) & 31]; bits -= 5; }
  }
  if (bits > 0) out += B32[(acc << (5 - bits)) & 31];
  return "c_" + out;
}

const re = /^c_[a-z2-7]{26}$/;
export const isCorrelationId = (s: string): boolean => re.test(s);

let current: string | undefined;

/** The correlation id of the action running now, if one was started with `runInAction`. */
export function currentAction(): string | undefined { return current; }

/**
 * Runs fn inside a new action (or the given id). API calls started synchronously by fn, and by the part of an async fn
 * before its first await, carry the action's id; later continuations start their own. Returns fn's result.
 */
export function runInAction<T>(fn: () => T, id: string = newCorrelationId()): T {
  const prev = current;
  current = id;
  try { return fn(); } finally { current = prev; }
}

export interface TraceHeaders { correlation: string; traceparent: string }

/** Headers for one API call: the action's id (or a fresh one) and a new traceparent whose span id is this call's. */
export function traceHeaders(correlation: string | undefined = current): TraceHeaders {
  const id = correlation && re.test(correlation) ? correlation : newCorrelationId();
  return { correlation: id, traceparent: `00-${hex(rnd(16))}-${hex(rnd(8))}-00` };
}

/** What the server sent back for a call: the ids the shell and the journey recorder store. */
export interface TraceInfo { correlation: string; traceresponse: string; requestId: string; status: number }

const tr = /^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$/;

/** Reads the response headers; a value that does not have the expected shape is dropped, never kept. */
export function readTraceInfo(h: Headers, status: number): TraceInfo {
  const c = h.get("X-Nebula-Correlation") ?? "";
  const t = h.get("Traceresponse") ?? "";
  const r = h.get("X-Request-Id") ?? "";
  return { correlation: re.test(c) ? c : "", traceresponse: tr.test(t) ? t : "", requestId: /^[0-9a-f]{16}$/.test(r) ? r : "", status };
}
