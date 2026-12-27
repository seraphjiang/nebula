/** User-facing text without developer detail: sentences that name an API path ("POST /v1/query/analyze checks ...") are dropped. */
export function plain(text: string | undefined): string {
  if (!text) return "";
  // split after sentence punctuation without a lookbehind (Safari before 16.4 fails to parse the whole bundle on one): the capture keeps the mark
  const parts = text.split(/([.!?])\s+/), sentences: string[] = [];
  for (let i = 0; i < parts.length; i += 2) sentences.push(parts[i] + (parts[i + 1] ?? ""));
  return sentences.filter((t) => !/^\s*(GET|POST|PUT|PATCH|DELETE) \//.test(t)).join(" ").trim();
}

export interface Human { /** One sentence a person can act on. */ summary: string; /** The original text, only when it differs from the summary (API paths, ids, JSON); shown behind a "Details" disclosure. */ detail: string }

const RULES: [RegExp, string][] = [
  [/no such datasource|datasource .*(not found|does not exist|deleted)/i, "This panel's data source no longer exists. Choose another one."],
  [/no data source is selected/i, "No data source is chosen for this panel."],
  [/failed to fetch|networkerror|network error|load failed|econnrefused/i, "Could not reach Nebula. Check your connection and try again."],
  [/timed? ?out|deadline exceeded/i, "The data source took too long to answer. Try a shorter time range."],
  [/\b(401|unauthori[sz]ed)\b|not signed in|session expired/i, "Your session has ended. Sign in again."],
  [/\b403\b|forbidden|permission denied|not allowed|scope/i, "You do not have access to this. Ask an admin for permission."],
  [/\b404\b|not found/i, "That item could not be found. It may have been removed."],
  [/\b(5\d\d)\b|internal (server )?error/i, "Nebula had a problem answering. Try again in a moment."],
];

/** Turns an error or message into a plain sentence plus optional detail. Developer text (API paths, status codes, JSON, ids) goes to `detail`. */
export function humanError(e: unknown): Human {
  const raw = (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e ?? "")).trim();
  if (!raw) return { summary: "Something went wrong. Try again.", detail: "" };
  for (const [re, text] of RULES) if (re.test(raw)) return { summary: text, detail: raw };
  const p = plain(raw);
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+|\b[0-9a-f]{8}-[0-9a-f]{4}\b|\bHTTP \d{3}\b|\bcode=/.test(p);
  if (!p || dev) return { summary: "Something went wrong. Try again, or open the details for more.", detail: raw };
  return { summary: p, detail: p === raw ? "" : raw };
}
