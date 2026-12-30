// "Changes around this time" (X25.dr-2): what was deployed or released near an incident, read from the log lines of the logs data source.
// No product name is built in: a change is a log line whose text contains one of a list of words (default: deploy, release, rollout, rollback, upgrade),
// and the list is the person's to change (user setting "changes.config", see docs/OBSERVABILITY.md). Pure builders here, one small loader at the end.
import type { ExtensionContext, Frame } from "@nebula/sdk";
import { cellText, frameLength } from "@nebula/sdk";
import { humanError } from "./plain";
import { readPref } from "./prefs";
import { stringLiteral } from "./ppl";

export type Backend = "opensearch" | "clickhouse";
export const DEFAULT_WORDS = ["deploy", "release", "rollout", "rollback", "upgrade"];
const LOGS: Record<Backend, string> = { opensearch: "otel-logs-demo", clickhouse: "otel.otel_logs" };
const SOURCE_RE: Record<Backend, RegExp> = { opensearch: /^[A-Za-z0-9_][A-Za-z0-9_.*-]{0,127}$/, clickhouse: /^[A-Za-z_]\w{0,63}(\.[A-Za-z_]\w{0,63})?$/ };
const WORD_RE = /^[A-Za-z0-9][\w.\-]{1,31}$/;
export interface Config { datasource?: string; source?: string; words: string[] }
export interface Change { timeMs: number; service: string; text: string }

/** The words that mark a change: 1 to 10 plain words, never a pattern. Anything else falls back to the default list. */
export const cleanWords = (v: unknown): string[] => {
  const l = Array.isArray(v) ? v.filter((x): x is string => typeof x === "string").map((x) => x.trim().toLowerCase()).filter((x) => WORD_RE.test(x)) : [];
  return l.length ? [...new Set(l)].slice(0, 10) : DEFAULT_WORDS;
};
const validSource = (b: Backend, s: string) => SOURCE_RE[b].test(s);
const validService = (s: string) => /^[\w.\-]{1,100}$/.test(s);

export interface Req { language: "ppl" | "sql"; text: string; params?: Record<string, string>; timeField?: string; maxRows: number }
/** The query for the change lines of a range (and one service), newest first. Words and names are validated and quoted; ClickHouse binds them. */
export function changesReq(b: Backend, source: string, words: string[], service?: string, limit = 8): Req | null {
  const src = validSource(b, source) ? source : null, ws = cleanWords(words), n = Math.max(1, Math.min(50, Math.floor(limit)));
  if (!src || (service && !validService(service))) return null;
  if (b === "opensearch") {
    const likes = ws.map((w) => `like(body, ${stringLiteral("%" + w + "%")})`).join(" or ");
    return { language: "ppl", timeField: "@timestamp", maxRows: n, text: [`source=${src}`, `where ${likes}`, ...(service ? [`where service = ${stringLiteral(service)}`] : []), "sort - @timestamp", `head ${n}`, "fields @timestamp, service, body"].join(" | ") };
  }
  const params: Record<string, string> = {};
  ws.forEach((w, i) => { params["w" + i] = w; });
  if (service) params.svc = service;
  return { language: "sql", maxRows: n, params, text: `SELECT Timestamp, ServiceName AS service, Body AS body FROM ${src} WHERE Timestamp >= {from:DateTime64(3)} AND Timestamp <= {to:DateTime64(3)} AND (${ws.map((_, i) => `positionCaseInsensitive(Body, {w${i}:String}) > 0`).join(" OR ")})${service ? " AND ServiceName = {svc:String}" : ""} ORDER BY Timestamp DESC LIMIT ${n}` };
}
const col = (f: Frame, ...names: string[]) => { for (const n of names) { const i = f.fields.findIndex((x) => x.name === n); if (i >= 0) return f.values[i]; } return undefined; };
const msOf = (v: unknown): number => { if (typeof v === "number") return v; const s = String(v ?? ""); const t = Date.parse(/Z|[+-]\d\d:?\d\d$/.test(s) ? s : s.replace(" ", "T") + "Z"); return Number.isFinite(t) ? t : NaN; };
export function changeRows(f: Frame | undefined, limit = 8): Change[] {
  if (!f) return [];
  const t = col(f, "@timestamp", "Timestamp"), sv = col(f, "service", "ServiceName"), b = col(f, "body", "Body"), out: Change[] = [];
  for (let i = 0; i < Math.min(frameLength(f), limit); i++) { const timeMs = msOf(t?.[i]); if (Number.isFinite(timeMs)) out.push({ timeMs, service: String(sv?.[i] ?? ""), text: cellText(b?.[i] ?? "").slice(0, 200) }); }
  return out.sort((a, z) => z.timeMs - a.timeMs);
}
/** The window to look in for an incident that began at `at`: the hours before it (a change precedes its effects) and a little after. */
export const windowAround = (at: number, beforeMs = 6 * 36e5, afterMs = 10 * 6e4): { from: string; to: string } => ({ from: new Date(at - beforeMs).toISOString(), to: new Date(at + afterMs).toISOString() });
/** A page range shorter than 6 hours is looked at from 6 hours back: a change precedes its effects. Other ranges are kept. */
export const lookback = (r: { from: string; to: string }): { from: string; to: string } => { const m = /^now-(\d+)([mhd])$/.exec(r.from); return m && Number(m[1]) * { m: 1, h: 60, d: 1440 }[m[2] as "m" | "h" | "d"] < 360 ? { from: "now-6h", to: r.to } : r; };
/** How a change reads against the incident: "35 min before". */
export function relation(change: number, at: number): string {
  const m = Math.round(Math.abs(at - change) / 6e4);
  const d = m < 1 ? "At the same time" : m < 60 ? `${m} min` : `${Math.round(m / 6) / 10} h`;
  return m < 1 ? d : `${d} ${change <= at ? "before" : "after"}`;
}

/** What the look for changes found. `none`, `nosource` and `failed` are said in words by the strip: an empty answer is never a vanished one. */
const REFUSED_MS = 60_000;
const refused = new Map<string, { at: number; reason: string }>();
const rfKey = (who: string, ds: string, source: string) => `${who}|${ds}|${source}`; // R136-02: per person, so the memory never crosses people on a shared tab
/** Statuses that say the source itself is not there or not reachable: asking again at once changes nothing. 400, 401, 403, 422, 429 and timeouts are not among them. */
const settled = (status: number) => status === 404 || status === 502; // R136-01: only the answers about the source itself; 400 and 422 (query_too_expensive) depend on the row limit and the time range
/** The reason this datasource and source gave less than a minute ago, or undefined. Exported for tests. */
export function refusedRecently(who: string, ds: string, source: string, now = Date.now()): string | undefined { const t = refused.get(rfKey(who, ds, source)); return t && now - t.at < REFUSED_MS ? t.reason : undefined; }
function rememberRefused(who: string, ds: string, source: string, reason: string, now = Date.now()) { refused.set(rfKey(who, ds, source), { at: now, reason }); if (refused.size > 50) for (const [k, t] of refused) if (now - t.at >= REFUSED_MS) refused.delete(k); }
/** Forget what was remembered (tests). */
export const forgetRefused = () => refused.clear();
export interface Looked { status: "found" | "none" | "nosource" | "failed"; changes: Change[]; /** "all": nothing changed for the service asked about, these are other services. */ scope: "service" | "all"; service?: string; datasource?: string; source?: string; words: string[]; reason?: string }
interface Ds { id: string; name: string; type: string; default?: boolean }
/** Look for change lines in the logs data source (the one set in "changes.config", else the default or first OpenSearch or ClickHouse source). Asks about one service first; when that service has none, asks about every service, because a change of one service explains the alert of another. Never throws. */
export async function findChanges(ctx: ExtensionContext, range: { from: string; to: string }, service?: string, prefer?: { datasource?: string; source?: string }, alive: () => boolean = () => true): Promise<Looked> {
  const words = DEFAULT_WORDS;
  try {
    const list = (await ctx.data.listDatasources()) as Ds[];
    const usable = list.filter((d) => d.type === "opensearch" || d.type === "clickhouse");
    let cfg: Partial<Config> = {};
    try { const p = await readPref<Partial<Config>>(ctx, "changes.config"); if (p && typeof p === "object") cfg = p; } catch { /* a setting is a convenience */ }
    const want = prefer?.datasource || cfg.datasource;
    const ds = usable.find((d) => d.id === want || d.name === want) ?? usable.find((d) => d.default) ?? usable[0];
    const w = cleanWords(cfg.words);
    if (!alive()) return { status: "failed", changes: [], scope: "all", words, reason: "superseded" }; // a newer question replaced this one while it was getting ready: it asks nothing
    if (!ds) return { status: "nosource", changes: [], scope: "all", words: w };
    const b = ds.type as Backend, pick = prefer?.source || cfg.source, source = pick && validSource(b, pick) ? pick : LOGS[b];
    // R135-01/02: no listing is asked first. A name list cannot say whether a source works (an alias or a data stream is never listed by its own name), so only the query itself can tell.
    // What the query told is remembered for a minute: a source that answered 404 or 502 is not asked again by the next look (no second audited, rate counted query and no second failed request in the console).
    const who = ctx.user?.id; // R137-01: no person id, no memory (never one shared bucket)
    const again = who ? refusedRecently(who, ds.id, source) : undefined;
    if (again) return { datasource: ds.id, source, words: w, service, status: "failed", changes: [], scope: "all", reason: again };
    const ask = async (svc?: string): Promise<Change[] | string> => {
      if (!alive()) return "superseded";
      const req = changesReq(b, source, w, svc);
      if (!req) return "the log source or service name is not a plain name";
      const r = await ctx.api.fetch("/v1/query", { method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
        body: JSON.stringify({ datasource: ds.id, language: req.language, text: req.text, maxRows: req.maxRows, timeRange: range, ...(req.timeField ? { timeField: req.timeField } : {}), ...(req.params ? { params: req.params } : {}) }) });
      if (!r.ok) {
        if (r.status === 403 || r.status === 401) return "you may not query this data source";
        if (r.status === 429) return "too many queries were sent just now; wait a few seconds and try again"; // X25.p18-2: not "the data source answered 429"
        const why = `the data source answered ${r.status}`;
        if (who && settled(r.status)) rememberRefused(who, ds.id, source, why); // R135-02: not asked again for a minute
        return why;
      }
      return changeRows(((await r.json()) as { frames?: Frame[] }).frames?.[0]);
    };
    const base = { datasource: ds.id, source, words: w, service };
    if (service) { const one = await ask(service); if (typeof one === "string") return { ...base, status: "failed", changes: [], scope: "service", reason: one }; if (one.length) return { ...base, status: "found", changes: one, scope: "service" }; }
    const all = await ask();
    if (typeof all === "string") return { ...base, status: "failed", changes: [], scope: "all", reason: all };
    return { ...base, status: all.length ? "found" : "none", changes: all, scope: "all" };
  } catch (e) { return { status: "failed", changes: [], scope: "all", words, reason: e instanceof Error ? humanError(e).summary.replace(/\.$/, "").replace(/^./, (c) => c.toLowerCase()) : "an unexpected error" }; }
}
