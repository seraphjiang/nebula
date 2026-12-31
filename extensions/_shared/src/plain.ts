/** User-facing text without developer detail: sentences that name an API path ("POST /v1/query/analyze checks ...") are dropped. */
export function plain(text: string | undefined): string {
  if (!text) return "";
  // split after sentence punctuation without a lookbehind (Safari before 16.4 fails to parse the whole bundle on one): the capture keeps the mark
  const parts = text.split(/([.!?])\s+/), sentences: string[] = [];
  for (let i = 0; i < parts.length; i += 2) sentences.push(parts[i] + (parts[i + 1] ?? ""));
  return sentences.filter((t) => !/\b(GET|POST|PUT|PATCH|DELETE) \/\w/.test(t)).join(" ").trim();
}

/** Seconds the server asked to wait (Retry-After, at most 60) for a 429 query-rate refusal; 0 for any other error, so a 503 with Retry-After never disables Try again (R125-02). */
export const retryAfterOf = (e: unknown): number => ((e as { status?: number } | null)?.status === 429 ? (e as { retryAfter?: number }).retryAfter || 0 : 0);
/** Retry-After as whole seconds, at most 60; anything else (absent, a date, negative, decimal) is 0. Same rule as parseRetryAfter in the SDK host. */
export const retryAfterSeconds = (v: string | null | undefined): number => (v != null && /^\s*\d+\s*$/.test(v) ? Math.min(60, parseInt(v, 10)) : 0);
/** The whole wait of Retry-After in seconds (digits only, at most a day), for a text that says when to come back; the button countdown uses the capped retryAfterSeconds (X25.p22-2). */
export const waitSeconds = (v: string | null | undefined): number => (v != null && /^\s*\d+\s*$/.test(v) ? Math.min(86400, parseInt(v, 10)) : 0);
/** "Try again in 16 minutes." from a wait in seconds; without one, `fallback`. */
export function tryAgainIn(seconds: number, fallback = "Try again in a few minutes."): string {
  if (!(seconds >= 1)) return fallback;
  if (seconds < 60) return `Try again in ${Math.ceil(seconds)} ${Math.ceil(seconds) === 1 ? "second" : "seconds"}.`;
  const m = Math.ceil(seconds / 60);
  return m === 1 ? "Try again in a minute." : m < 120 ? `Try again in ${m} minutes.` : `Try again in ${Math.ceil(m / 60)} hours.`;
}
/** A sign-in or password check that was held back, as full sentences with the time (X25.p22-1, p22-2): one builder for the sign-in page and the removal dialog.
 * `locked` is the lock after repeated wrong passwords, `rate` the limit on how often one may try. */
export function heldBackText(kind: "locked" | "rate", seconds: number, subject = "sign-in attempts"): string {
  return kind === "locked" ? `Too many wrong passwords in a row. ${tryAgainIn(seconds)}` : `Too many ${subject}. ${tryAgainIn(seconds, "Try again in a minute.")}`;
}
/** The error a failed ctx.api.fetch call throws: the server's message, code and hint, plus the status and the Retry-After wait, so humanError and retryAfterOf can read them. */
export const failedRequest = (r: { status: number; headers?: { get(n: string): string | null } }, j?: { message?: unknown; code?: unknown; hint?: unknown }, o?: { /** keep a missing code missing (a mapper that tests `!code`) instead of "http_<status>" */ rawCode?: boolean }): Error =>
  Object.assign(new Error(String(j?.message ?? `Request failed (${r.status}).`)), { status: r.status, retryAfter: retryAfterSeconds(r.headers?.get("Retry-After")), wait: r.status === 429 ? waitSeconds(r.headers?.get("Retry-After")) : 0, code: o?.rawCode ? (j?.code === undefined ? undefined : String(j.code)) : String(j?.code ?? "http_" + r.status), hint: j?.hint as string | undefined });
/** R126-02: a rate refusal (429) as the shared plain sentence and the wait the server asked for; null for every other error. Every extension's sentence mapper starts with this, so the same refusal reads the same everywhere and a Retry button can count down. */
/** The same words as the generic rate rule of humanError (the query-rate variants belong to the query paths of Explorer, Metrics and Trace, which use humanError). */
const RATE_SENTENCE = "Too many requests. Wait a few seconds and try again.";
export const rateLimited = (e: unknown): { text: string; retryAfter: number } | null => (e as { status?: number } | null)?.status === 429 ? { text: RATE_SENTENCE, retryAfter: retryAfterOf(e) } : null;
/** The text a store shows for a failed request: the shared sentence for a rate refusal, otherwise the server's own message. */
export const failureText = (e: unknown): { text: string; retryAfter: number } => { const rl = rateLimited(e); return rl ?? { text: String((e as Error)?.message ?? "Something went wrong."), retryAfter: 0 }; };
export interface Human { /** seconds to wait before asking again, from the server's Retry-After (at most 60); only for a 429 */ retryAfter?: number; /** One sentence a person can act on. */ summary: string; /** The original text, only when it differs from the summary (API paths, ids, JSON); shown behind a "Details" disclosure. */ detail: string }

const RULES: [RegExp, string][] = [
  [/not_implemented|not implemented yet|\b501\b/i, "This is not available on this server yet. Ask your administrator."],
  [/no such datasource|datasource .*(not found|does not exist|deleted)/i, "This panel's data source no longer exists. Choose another one."],
  [/does not match the datasource's query schema/i, "The data source cannot read this query. Check that the language and the query text fit each other, and that every required field is filled in."],
  [/cannot reach datasource|connection refused|no such host/i, "Nebula could not reach this data source. Check its address under Data sources."],
  [/no data source is selected/i, "No data source is chosen for this panel."],
  [/failed to fetch|networkerror|network error|load failed|econnrefused/i, "Could not reach Nebula. Check your connection and try again."],
  // R117-05: each cause its own words (the server's messages: guard.go, the connectors, the MCP proxy); the generic line is last
  [/this token exceeded its query rate/i, "Too many queries from you in the last minute. Wait a few seconds and try again."],
  [/this (tenant|workspace) exceeded its query cost budget/i, "This workspace used up its query budget for the last minute. Wait a few seconds, or make the query cheaper."],
  [/this (tenant|workspace) exceeded its query rate/i, "Too many queries from this workspace in the last minute. Wait a few seconds and try again."],
  [/upstream_rate_limited|aws throttled|datadog rate limit|upstream.*(rate limit|throttl)/i, "The service behind this data source is limiting requests. Wait a little and try again."],
  [/too many mcp requests/i, "You sent too many MCP requests in the last minute. Try again in a moment."],
  [/too many mcp calls/i, "Too many MCP calls are running in this workspace. Try again in a moment."],
  [/exceeded its query rate|rate[_ ]?limit|too many requests|\b429\b/i, "Too many requests. Wait a few seconds and try again."],
  [/timed? ?out|deadline exceeded/i, "The data source took too long to answer. Try a shorter time range."],
  [/\b(401|unauthori[sz]ed)\b|not signed in|session expired/i, "Your session has ended. Sign in again."],
  [/\b403\b|forbidden|permission denied|not allowed|scope/i, "You do not have access to this. Ask an admin for permission."],
  [/\b404\b|not found/i, "That item could not be found. It may have been removed."],
  [/\b(5\d\d)\b|internal (server )?error/i, "Nebula had a problem answering. Try again in a moment."],
];

/** Turns an error or message into a plain sentence plus optional detail. Developer text (API paths, status codes, JSON, ids) goes to `detail`. */
export function humanError(e: unknown): Human {
  const h = humanSentence(e), ra = retryAfterOf(e);
  return ra ? { ...h, retryAfter: ra } : h; // R125-02: the one 429-only value, whichever sentence was chosen
}
function humanSentence(e: unknown): Human {
  const raw = (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e ?? "")).trim();
  if (!raw) return { summary: "Something went wrong. Try again.", detail: "" };
  // X25.p19-2: the sentence that sends a developer to an API path is not detail for a person either
  for (const [re, text] of RULES) if (re.test(raw)) return { summary: text, detail: raw === text ? "" : /query schema/.test(raw) ? raw.replace(/\s*(GET|POST|PUT|PATCH|DELETE) \/\S+.*$/s, "").trim() || raw : raw };
  // a query the data source refused: its own words ("1:1: parse error: unexpected ...") are what the person needs
  const rej = /^bad_request:\s*(?:bad_data:\s*)?(.+?)(?:\s*\(upstream status \d+\))?(?:\s+Check the datasource settings.*)?$/s.exec(raw);
  if (rej?.[1] && rej[1].length < 240) return { summary: `The data source did not accept this query: ${rej[1].replace(/(:\s*){2,}/g, ": ").replace(/^[:\s]+/, "").trim()}` /* X25.p15-9: an empty field left ": :" in the connector's text */, detail: raw };
  const p = plain(raw).replace(/^(upstream|blocked): /i, ""); // X25.p24-2: the code word in front of a connection failure is not for a person
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+|\b[0-9a-f]{8}-[0-9a-f]{4}\b|\bHTTP \d{3}\b|\bcode=/.test(p);
  if (!p || dev) return { summary: "Something went wrong. Try again, or open the details for more.", detail: raw };
  return { summary: p, detail: "" };
}

/** Whether asking again can help: the network, a timeout or a server-side failure. A rejected query (4xx) or a missing source is fixed by editing, not by retrying. */
export function canRetry(e: unknown): boolean {
  const st = (e as { status?: number } | null)?.status, code = (e as { code?: string } | null)?.code;
  const raw0 = e instanceof Error ? e.message : String(e ?? "");
  if (/^(bad_request|invalid|validation)\b/.test(raw0)) return false; // the connector's message starts with the kind of the rejection
  if (typeof code === "string" && /^(bad_request|invalid|validation|not_found|forbidden|unauthori[sz]ed|conflict)/.test(code)) return false; // the server judged the request itself, whatever status carries it
  if (typeof st === "number") return st >= 500 || st === 408 || st === 429;
  const raw = e instanceof Error ? e.message : String(e ?? "");
  return /failed to fetch|networkerror|network error|load failed|econnrefused|timed? ?out|deadline exceeded|\b5\d\d\b/i.test(raw);
}

/** A pasted key that is a secret key (X25.p22-7): the same words in the Center join form and in Trust key. */
export const looksSecret = (t: string): boolean => /secret/i.test(t);
export const SECRET_KEY_TEXT = "That looks like a secret key. Paste only the .pub file; the secret key never leaves your machine.";
