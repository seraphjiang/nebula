// Pure logic of the Explorer: field statistics, histogram buckets, query rewriting, share links, saved query model.
// No DOM and no network, so everything here is unit tested (tests/ext/explorer.test.mjs).
export { splitPipes } from "../../../_shared/src/ppl";
import { plainSearch, splitPipes, commandName, histogram as pplHistogram, filter as pplFilter, fieldRef, stringLiteral } from "../../../_shared/src/ppl";
import { cellText, frameLength, type Frame } from "@nebula/sdk";

export const LANGS = ["ppl", "sql"] as const;
export type Lang = (typeof LANGS)[number];
export const LANG_LABEL: Record<string, string> = { ppl: "PPL", sql: "SQL", promql: "PromQL" };
export interface Range { from: string; to: string }
/** Logs open on the last 15 minutes: fast and fresh (X24.0). Metrics and Traces want an hour. */
export const DEFAULT_RANGE: Range = { from: "now-15m", to: "now" };
export const WIDE_RANGE: Range = { from: "now-24h", to: "now" };
export const DEFAULT_TIME_FIELD = "@timestamp";

// ---------- frames ----------
export const shapeOf = (f: Frame): "table" | "timeseries" | "trace" => {
  const s = (f.meta as { shape?: string } | undefined)?.shape;
  return s === "timeseries" || s === "trace" ? s : "table";
};

export interface FieldStat { name: string; type: string; nonNull: number; distinct: number; top: { value: string; count: number; pct: number }[]; samples: boolean }
/** Per field of a frame: how many rows have a value, how many distinct values, and the most frequent ones. Objects are summarised, not counted. */
export function fieldStats(f: Frame, topN = 5): FieldStat[] {
  const n = frameLength(f);
  return f.fields.map((fld, i) => {
    const col = f.values[i] ?? [];
    let nonNull = 0;
    const counts = new Map<string, number>();
    const structured = fld.type === "json";
    for (let r = 0; r < n; r++) {
      const v = col[r];
      if (v === null || v === undefined || v === "") continue;
      nonNull++;
      if (!structured) { const k = cellText(v); counts.set(k, (counts.get(k) ?? 0) + 1); }
    }
    const top = [...counts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, topN).map(([value, count]) => ({ value, count, pct: nonNull ? Math.round((count / nonNull) * 100) : 0 }));
    return { name: fld.name, type: fld.type, nonNull, distinct: counts.size, top, samples: n > 0 && nonNull < n };
  });
}

export const timeFieldOf = (f: Frame | undefined, preferred = DEFAULT_TIME_FIELD): string | undefined => {
  if (!f) return undefined;
  if (f.fields.some((x) => x.name === preferred && x.type === "time")) return preferred;
  return f.fields.find((x) => x.type === "time")?.name;
};

export interface Bucket { t: number; count: number }
/** Rows per time bucket, computed from a result that carries a time field (what the table shows, not the whole index). */
export function bucketRows(f: Frame, timeField: string, from: number, to: number, n = 40): Bucket[] {
  const i = f.fields.findIndex((x) => x.name === timeField);
  if (i < 0 || !(to > from)) return [];
  const width = (to - from) / n;
  const out: Bucket[] = Array.from({ length: n }, (_, k) => ({ t: from + k * width, count: 0 }));
  for (const v of f.values[i] ?? []) {
    const t = typeof v === "number" ? v : Date.parse(String(v));
    if (!Number.isFinite(t) || t < from || t > to) continue;
    out[Math.min(n - 1, Math.floor((t - from) / width))]!.count++;
  }
  return out;
}
/** Buckets from a `stats count() by span(...)` result: one number field and one time field. */
export function bucketsFromStats(f: Frame): Bucket[] {
  const ti = f.fields.findIndex((x) => x.type === "time"), ci = f.fields.findIndex((x) => x.type === "number");
  if (ti < 0 || ci < 0) return [];
  const out: Bucket[] = [];
  const n = frameLength(f);
  for (let r = 0; r < n; r++) {
    const t = Date.parse(String(f.values[ti]![r])), c = Number(f.values[ci]![r]);
    if (Number.isFinite(t) && Number.isFinite(c)) out.push({ t, count: c });
  }
  return out.sort((a, b) => a.t - b.t);
}

// ---------- time ----------
const UNIT_MS: Record<string, number> = { s: 1e3, m: 6e4, h: 36e5, d: 864e5, w: 6048e5 };
/** Absolute ms for "now", "now-15m" or an RFC 3339 time; NaN when it is none of them. */
export function parseTime(s: string, now = Date.now()): number {
  const t = s.trim();
  if (t === "now") return now;
  const m = /^now([+-])(\d+)([smhdw])$/.exec(t);
  if (m) return now + (m[1] === "-" ? -1 : 1) * Number(m[2]) * UNIT_MS[m[3]!]!;
  return /^\d{4}-\d\d-\d\d/.test(t) ? Date.parse(t) : NaN;
}
export function resolve(r: Range, now = Date.now()): { from: number; to: number } | null {
  const from = parseTime(r.from, now), to = parseTime(r.to, now);
  return Number.isFinite(from) && Number.isFinite(to) && to > from ? { from, to } : null;
}
/** A PPL span interval giving about 60 buckets for the range. */
export function intervalFor(ms: number, target = 60): string {
  const steps: [number, string][] = [[1e3, "1s"], [5e3, "5s"], [1.5e4, "15s"], [3e4, "30s"], [6e4, "1m"], [3e5, "5m"], [9e5, "15m"], [18e5, "30m"], [36e5, "1h"], [108e5, "3h"], [216e5, "6h"], [432e5, "12h"], [864e5, "1d"]];
  const want = ms / target;
  return (steps.find(([w]) => w >= want) ?? steps[steps.length - 1]!)[1];
}

/** Milliseconds of a span interval such as "5m" or "1h"; 0 when it is not one. */
export const intervalMs = (i: string): number => { const m = /^(\d+)([smhdw])$/.exec(i); return m ? Number(m[1]) * UNIT_MS[m[2]!]! : 0; };
/** Fill the empty buckets of a `stats ... by span()` result, so the histogram covers the whole range instead of stretching a few bars. */
export function densify(b: Bucket[], from: number, to: number, width: number, cap = 400): Bucket[] {
  if (!(width > 0) || (to - from) / width > cap) return b;
  const by = new Map(b.map((x) => [Math.floor(x.t / width) * width, x.count]));
  const out: Bucket[] = [];
  for (let t = Math.floor(from / width) * width; t <= to; t += width) out.push({ t, count: by.get(t) ?? 0 });
  return out;
}

// ---------- query rewriting ----------
// Done by the scanner in ppl.ts (quotes, brackets, comments understood), never by regex on the user's text.
/** The count-by-time query for a PPL search, or null when the text is not a plain search (it already aggregates or cuts rows, has comments, ...). */
export function histogramQuery(lang: string, text: string, timeField: string, interval: string): string | null {
  return lang === "ppl" ? pplHistogram(text, timeField, interval) : null;
}
// ---------- what the rows cover (X25.dr-1) ----------
export type Order = "newest" | "oldest";
/** What the shown rows are of the whole result: the row cap hides the rest, and the histogram (over the whole range) knows how many there are and when they began and ended. */
export interface Coverage { shown: number; total: number | null; capped: boolean; first: number | null; last: number | null; width: number; /** the start of the last bucket with events */ lastAt: number | null; /** the end of the range asked for (a bucket never runs past it, X25.p13-4) */ end: number | null }
export function coverageOf(shown: number, truncated: boolean, hist: { buckets: Bucket[]; from: number; to: number; source: string } | null): Coverage | null {
  if (!shown) return null;
  const q = hist && hist.source === "query" ? hist : null;
  const full = q?.buckets.filter((b) => b.count > 0) ?? [];
  const total = q ? full.reduce((n, b) => n + b.count, 0) : null;
  const width = q && q.buckets.length > 1 ? q.buckets[1]!.t - q.buckets[0]!.t : 0;
  return { shown, total, capped: truncated || (total !== null && total > shown), first: full[0]?.t ?? null, last: full.length ? Math.min(full[full.length - 1]!.t + width, q!.to) : null, width, lastAt: full.length ? full[full.length - 1]!.t : null, end: q ? q.to : null };
}
/** The PPL order of the rows asked for: only for a plain search (typed PPL and SQL keep the order the person wrote). */
export const canOrder = (lang: string, mode: string, text: string): boolean => {
  if (lang !== "ppl" || !text || /\|\s*sort\b/i.test(text)) return false;
  // R95-02: a sort goes right after the source and its filters. After fields, rename, eval or parse the time field may be gone (the server then fails), so those get no sort.
  const segs = mode === "search" || plainSearch(text) !== null ? splitPipes(text) : null;
  return !!segs && segs.slice(1).every((s) => commandName(s) === "where");
};
export const orderedText = (lang: string, mode: string, text: string, tf: string, order: Order): string => {
  const f = fieldRef(tf);
  return f && canOrder(lang, mode, text) ? `${text} | sort ${order === "oldest" ? "+" : "-"} ${f}` : text;
};
/** The words of a search that are not `field:value` terms: they are searched in the message text only. */
export const freeWords = (text: string): string[] => parseSearch(text).filter((t): t is Extract<Term, { kind: "text" }> => t.kind === "text").map((t) => t.value);
/** Add `field = 'value'` (or !=) to a PPL search. Other languages, and text or values that cannot be quoted safely, return null: the filter is typed by hand. */
export function addFilter(lang: string, text: string, field: string, value: string, negate = false): string | null {
  return lang === "ppl" ? pplFilter(text, field, value, negate) : null;
}

// ---------- rows ----------
const TRACE_KEYS = ["trace_id", "traceId", "TraceId", "traceid", "trace.id"];
export function traceIdOf(row: Record<string, unknown>): string | undefined {
  for (const k of TRACE_KEYS) { const v = row[k]; if (typeof v === "string" && /^[0-9a-fA-F-]{8,64}$/.test(v)) return v; }
  return undefined;
}
export const TRACE_ROUTE = "/traces";
export const traceLink = (id: string, ds?: string) => `${TRACE_ROUTE}/${encodeURIComponent(id)}${ds ? "?ds=" + encodeURIComponent(ds) : ""}`;

export { metricsLink, serviceOf } from "../../../_shared/src/links";
import { serviceOf as serviceOfRow } from "../../../_shared/src/links";
/** X25.p13-4: the service the Related links are about: the one most rows have (ties: the first by name), so the links do not change when only the order of the rows does. */
export function dominantService(rows: Record<string, unknown>[]): string | undefined {
  const n = new Map<string, number>();
  for (const r of rows.slice(0, 200)) { const s = serviceOfRow(r); if (s) n.set(s, (n.get(s) ?? 0) + 1); }
  return [...n].sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : 1))[0]?.[0];
}
export interface Starter { label: string; text: string; lang: "ppl" | "sql" }
/** One-click starter queries for a datasource type, built from the same source name as the example query. */
export function startersFor(lang: string, example: string): Starter[] {
  if (lang === "sql") {
    const m = /FROM\s+([\w.\-]+)/i.exec(example);
    if (!m) return [];
    const t = m[1]!;
    return [
      { label: "Latest events", text: `SELECT * FROM ${t} LIMIT 100`, lang: "sql" },
      { label: "Count by service", text: `SELECT service, count(*) AS events FROM ${t} GROUP BY service ORDER BY events DESC LIMIT 20`, lang: "sql" },
    ];
  }
  const m = /source\s*=\s*([\w.*\-]+)/i.exec(example);
  if (!m) return [];
  const src = m[1]!;
  return [
    { label: "Latest events", text: `source=${src} | head 100`, lang: "ppl" },
    { label: "Errors only", text: `source=${src} | where severity_text = 'ERROR' | head 100`, lang: "ppl" },
    { label: "Count by service", text: `source=${src} | stats count() by service`, lang: "ppl" },
    { label: "Errors by service", text: `source=${src} | where severity_text = 'ERROR' | stats count() by service`, lang: "ppl" },
  ];
}

export interface SpanRow { traceId: string; spanId: string; parentSpanId: string; service: string; operation: string; startMs: number; durationMs: number; status: string; depth: number }
/** Spans of a trace frame ordered as a tree (parents before children, by start time) with depth, for a simple waterfall. */
export function spanRows(f: Frame, limit = 500): SpanRow[] {
  const idx = (n: string) => f.fields.findIndex((x) => x.name === n);
  const [ti, si, pi, sv, op, st, du, ss] = ["traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs", "status"].map(idx);
  const n = Math.min(frameLength(f), limit);
  const spans: SpanRow[] = [];
  for (let r = 0; r < n; r++) {
    const g = (i: number | undefined) => (i !== undefined && i >= 0 ? f.values[i]?.[r] : undefined);
    spans.push({ traceId: String(g(ti) ?? ""), spanId: String(g(si) ?? ""), parentSpanId: String(g(pi) ?? ""), service: String(g(sv) ?? ""), operation: String(g(op) ?? ""),
      startMs: Date.parse(String(g(st))) || 0, durationMs: Number(g(du)) || 0, status: String(g(ss) ?? ""), depth: 0 });
  }
  const byId = new Map(spans.map((s) => [s.spanId, s]));
  const kids = new Map<string, SpanRow[]>();
  const roots: SpanRow[] = [];
  for (const s of spans) { if (s.parentSpanId && byId.has(s.parentSpanId) && s.parentSpanId !== s.spanId) (kids.get(s.parentSpanId) ?? kids.set(s.parentSpanId, []).get(s.parentSpanId)!).push(s); else roots.push(s); }
  const out: SpanRow[] = [], seen = new Set<string>();
  const walk = (s: SpanRow, d: number) => { if (seen.has(s.spanId)) return; seen.add(s.spanId); out.push({ ...s, depth: d }); for (const c of (kids.get(s.spanId) ?? []).sort((a, b) => a.startMs - b.startMs)) walk(c, d + 1); };
  for (const r of roots.sort((a, b) => a.startMs - b.startMs)) walk(r, 0);
  return out;
}

// ---------- saved and shared queries ----------
export const SAVED_PREFIX = "explorer.q:";
export interface Saved { id: string; name: string; datasourceId: string; language: string; text: string; range: Range; timeField?: string; updatedAt: string; createdBy?: string }
/** A saved query as listed: where it lives decides who may change it. */
export interface SavedItem extends Saved { scope: "user" | "tenant" }
/** Private queries belong to their user. A workspace query may be changed or deleted by its owner or an administrator (the server also requires admin to write the tenant scope). */
export const canModify = (q: SavedItem, user: { id: string; roles: readonly string[] }): boolean =>
  q.scope === "user" || user.roles.includes("admin") || (!!q.createdBy && q.createdBy === user.id);
export function newId(name: string, rnd: () => number = Math.random): string {
  const slug = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 24);
  const r = Math.floor(rnd() * 36 ** 6).toString(36).padStart(6, "0");
  return slug ? `${slug}-${r}` : r;
}
export interface Shareable { datasourceId: string; language: string; text: string; range: Range; timeField?: string }
export const MAX_SHARE_TEXT = 4000;
export function toParams(s: Shareable): URLSearchParams {
  const p = new URLSearchParams();
  if (s.datasourceId) p.set("ds", s.datasourceId);
  p.set("lang", s.language);
  p.set("q", s.text.slice(0, MAX_SHARE_TEXT));
  p.set("from", s.range.from); p.set("to", s.range.to);
  if (s.timeField && s.timeField !== DEFAULT_TIME_FIELD) p.set("tf", s.timeField);
  return p;
}
/** Reads a share link. Anything missing or malformed is left out; values are bounded. */
export function fromParams(p: URLSearchParams): Partial<Shareable> {
  const out: Partial<Shareable> = {};
  const ds = p.get("ds"), lang = p.get("lang"), q = p.get("q"), from = p.get("from"), to = p.get("to"), tf = p.get("tf");
  if (ds && ds.length <= 128) out.datasourceId = ds;
  if (lang && /^[a-z]{2,12}$/.test(lang)) out.language = lang;
  if (q) out.text = q.slice(0, MAX_SHARE_TEXT);
  if (from && to && resolve({ from, to })) out.range = { from, to };
  if (tf && tf.length <= 128) out.timeField = tf;
  return out;
}

export const errMessage = (e: unknown): string => (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e));

export { plain } from "../../../_shared/src/plain";

// ---------- plain search (X24.2, S4) ----------
// The search bar takes plain words and field:value terms. They compile to PPL here (client side, with the quoting helpers of ppl.ts), so there is
// one backend. A text that starts with `source=` or `|` is PPL, one that starts with SELECT is SQL; the person never has to pick.

export type Mode = "search" | "ppl" | "sql";
export const MODE_LABEL: Record<Mode, string> = { search: "Search", ppl: "PPL", sql: "SQL" };
export function modeOf(text: string): Mode {
  const t = text.trimStart();
  if (/^source\s*=/i.test(t) || t.startsWith("|")) return "ppl";
  if (/^(select|with)\s/i.test(t)) return "sql";
  return "search";
}

export type Cmp = "=" | "!=" | ">" | ">=" | "<" | "<=";
export type Term =
  | { kind: "field"; raw: string; field: string; op: Cmp; values: string[] } // several values: field = a or field = b
  | { kind: "text"; raw: string; value: string };

/** Split on spaces, keeping "quoted phrases" and (parenthesised groups) in one piece. */
export function tokenize(text: string): string[] {
  const out: string[] = [];
  let cur = "", q = false, depth = 0;
  for (const ch of text) {
    if (ch === '"') q = !q;
    else if (!q && ch === "(") depth++;
    else if (!q && ch === ")" && depth > 0) depth--;
    if (/\s/.test(ch) && !q && depth === 0) { if (cur) out.push(cur); cur = ""; } else cur += ch;
  }
  if (cur) out.push(cur);
  return out;
}
const unq = (v: string) => (v.length >= 2 && v.startsWith('"') && v.endsWith('"') ? v.slice(1, -1) : v);
/** Parse a search into terms. `-field:value` excludes, `field:>500` compares, `field:(a OR b)` is any of, other words are free text. */
export function parseSearch(text: string): Term[] {
  const out: Term[] = [];
  for (const tok of tokenize(text)) {
    if (/^(and)$/i.test(tok)) continue;
    const m = /^(-?)([A-Za-z_@][\w.@-]*):(.+)$/.exec(tok);
    if (!m) { if (!/^or$/i.test(tok)) out.push({ kind: "text", raw: tok, value: unq(tok) }); continue; }
    const neg = m[1] === "-", field = m[2]!;
    let v = m[3]!;
    const cmp = /^(>=|<=|>|<)(.+)$/.exec(v);
    if (cmp) { out.push({ kind: "field", raw: tok, field, op: cmp[1] as Cmp, values: [unq(cmp[2]!)] }); continue; }
    if (v.startsWith("(") && v.endsWith(")")) {
      const vals = tokenize(v.slice(1, -1)).filter((x) => !/^or$/i.test(x)).map(unq);
      if (vals.length) { out.push({ kind: "field", raw: tok, field, op: neg ? "!=" : "=", values: vals }); continue; }
    }
    v = unq(v);
    out.push({ kind: "field", raw: tok, field, op: neg ? "!=" : "=", values: [v] });
  }
  return out;
}
/** Quote a value for a search when it has spaces or special characters. */
export const searchValue = (v: string): string | null => (/^[\w.@:/+-]+$/.test(v) && !/^[<>]/.test(v) ? v : v.includes('"') ? null : '"' + v + '"');
/** The term text `field:value` (or `-field:value`) as the sidebar adds it; null when the value has a double quote (the search has no escape, R34-02). */
export const termText = (field: string, value: string, negate = false): string | null => { const q = searchValue(value); return q === null ? null : `${negate ? "-" : ""}${field}:${q}`; };
/** Remove one raw term from a search text, keeping the rest. */
export const removeTerm = (text: string, raw: string): string => tokenize(text).filter((t) => t !== raw).join(" ");

/** A source (index or table) is a plain name: letters, digits, underscore, dot, star, dash (R34-01). */
export const validSource = (v: unknown): v is string => typeof v === "string" && v.length <= 256 && /^[\w.*-]+$/.test(v);
/** A plain-language hint when the text has an open quote or bracket (R34-03), else "". */
export function balanceHint(text: string): string {
  let q = false, depth = 0;
  for (const ch of text) { if (ch === '"') q = !q; else if (!q && ch === "(") depth++; else if (!q && ch === ")" && depth > 0) depth--; }
  return q ? "A quotation mark is not closed, so the rest of the search reads as one phrase." : depth > 0 ? "A bracket is not closed, so the rest of the search reads as one group." : "";
}

export interface Compiled { text: string; lang: "ppl" | "sql"; notes: string[] }
const isNum = (v: string) => /^-?\d+(\.\d+)?$/.test(v);
/**
 * Compile a plain search. `source` is the index or table, `lang` what the datasource speaks. PPL: one `where` per term (free text matches the
 * message field with like). SQL: field terms only (free text needs PPL, which is said in `notes`). Never a head: the row cap is the request's maxRows,
 * so the histogram keeps working (it needs a plain search).
 */
export function compileSearch(terms: Term[], source: string, lang: "ppl" | "sql", messageField = "body", rawText = ""): Compiled {
  const notes: string[] = [];
  const hint = balanceHint(rawText);
  if (hint) notes.push(hint);
  if (!validSource(source)) return { lang, notes: [...notes, "The table or index name is not a plain name (letters, digits, dot, dash, star), so nothing was run."], text: "" };
  if (lang === "sql") {
    const where: string[] = [];
    for (const t of terms) {
      if (t.kind === "text") { notes.push(`"${t.value}" is free text; this data source takes field:value terms only.`); continue; }
      const f = /^[A-Za-z_][\w.]*$/.test(t.field) ? t.field : null;
      if (!f) { notes.push(`${t.field} cannot be used as a column name.`); continue; }
      // Dialects differ on backslash escapes, so a value with one (or a control character) is refused rather than guessed (R34-01).
      if (t.values.some((v) => /[\\\u0000-\u001f\u007f]/.test(v))) { notes.push(`The value of ${t.field} has a backslash or control character, which this data source search cannot quote safely. Use SQL to search for it.`); continue; }
      const lit = (v: string) => (isNum(v) ? v : "'" + v.replace(/'/g, "''") + "'");
      const one = (v: string) => `${f} ${t.op} ${lit(v)}`;
      where.push(t.values.length === 1 ? one(t.values[0]!) : t.op === "!=" ? `(${f} IS NULL OR ${f} NOT IN (${t.values.map(lit).join(", ")}))` : `(${t.values.map(one).join(" OR ")})`);
    }
    return { lang, notes, text: `SELECT * FROM ${source}${where.length ? " WHERE " + where.join(" AND ") : ""} LIMIT 100` };
  }
  const segs = [`source=${source}`];
  for (const t of terms) {
    if (t.kind === "text") {
      const lit = stringLiteral("%" + t.value.replace(/[%_]/g, "\\$&") + "%"), f = fieldRef(messageField);
      if (lit === null || !f) { notes.push(`"${t.value}" cannot be searched.`); continue; }
      segs.push(`where like(${f}, ${lit})`); continue;
    }
    const f = fieldRef(t.field);
    if (!f) { notes.push(`${t.field} is not a usable field name.`); continue; }
    const lits = t.values.map((v) => (t.op === "=" || t.op === "!=" ? stringLiteral(v) : isNum(v) ? v : stringLiteral(v)));
    if (lits.some((l) => l === null)) { notes.push(`The value of ${t.field} has characters that cannot be quoted.`); continue; }
    const cmp = (l: string | null) => `${f} ${t.op} ${l}`;
    segs.push("where " + (lits.length === 1 ? cmp(lits[0]!) : t.op === "!=" ? lits.map((l) => `${f} != ${l}`).join(" and ") : "(" + lits.map((l) => `${f} = ${l}`).join(" or ") + ")"));
  }
  return { lang, notes, text: segs.join(" | ") };
}

/** The remembered or default source of a datasource: the name after `source=` in PPL or `FROM` in SQL. */
export const sourceOfText = (text: string): string | undefined => /^\s*source\s*=\s*([\w.*\-]+)/i.exec(text)?.[1] ?? /\bFROM\s+([\w.\-]+)/i.exec(text)?.[1];

/** Edit distance, for "Did you mean": names are short. */
export function distance(a: string, b: string): number {
  const d = Array.from({ length: a.length + 1 }, (_, i) => [i, ...Array(b.length).fill(0)] as number[]);
  for (let j = 1; j <= b.length; j++) d[0]![j] = j;
  for (let i = 1; i <= a.length; i++) for (let j = 1; j <= b.length; j++) d[i]![j] = Math.min(d[i - 1]![j]! + 1, d[i]![j - 1]! + 1, d[i - 1]![j - 1]! + (a[i - 1] === b[j - 1] ? 0 : 1));
  return d[a.length]![b.length]!;
}
/** The known field a typo most likely meant, or undefined (needs a close match, so a new field is not "corrected"). */
export function suggestField(name: string, known: string[]): string | undefined {
  if (!name || known.includes(name)) return undefined;
  let best: string | undefined, bd = 99;
  for (const k of known) { const x = distance(name.toLowerCase(), k.toLowerCase()); if (x < bd) { bd = x; best = k; } }
  return best !== undefined && bd <= Math.max(1, Math.floor(name.length / 3)) ? best : undefined;
}
/** Fields in search terms that no result has (and a close known one exists), with the suggestion. */
export function fieldTypos(terms: Term[], known: string[]): { field: string; suggestion: string }[] {
  if (!known.length) return [];
  const out: { field: string; suggestion: string }[] = [];
  for (const t of terms) if (t.kind === "field") { const s = suggestField(t.field, known); if (s && !out.some((o) => o.field === t.field)) out.push({ field: t.field, suggestion: s }); }
  return out;
}
export const replaceField = (text: string, from: string, to: string): string => tokenize(text).map((t) => t.replace(new RegExp("^(-?)" + from.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + ":"), `$1${to}:`)).join(" ");

// ---------- default columns and event rows (S3) ----------
const SEV = ["severity_text", "severity", "level", "log.level", "loglevel", "SeverityText"];
const SVC = ["service", "service.name", "service_name", "serviceName", "ServiceName", "app", "host"];
const MSG = ["body", "message", "msg", "log", "Body"];
export interface EventCols { time?: string; severity?: string; service?: string; message?: string }
/** Pick the columns an events list shows: OTel conventions first; for an unknown schema the first time field, a low-cardinality string, the longest string. */
export function autoColumns(f: Frame | undefined, preferredTime = DEFAULT_TIME_FIELD): EventCols {
  if (!f) return {};
  const names = f.fields.map((x) => x.name);
  const has = (list: string[]) => list.find((n) => names.includes(n));
  const time = timeFieldOf(f, preferredTime);
  let severity = has(SEV), service = has(SVC), message = has(MSG);
  const n = frameLength(f);
  if (!severity || !service || !message) {
    const strs = f.fields.map((x, i) => ({ name: x.name, type: x.type, i })).filter((x) => x.type === "string" && x.name !== time);
    const stat = strs.map((x) => { const col = f.values[x.i] ?? []; const vals = col.filter((v) => typeof v === "string" && v) as string[]; return { name: x.name, distinct: new Set(vals).size, avg: vals.length ? vals.reduce((a, v) => a + v.length, 0) / vals.length : 0 }; });
    const used = new Set([severity, service, message].filter(Boolean));
    if (!message) message = stat.filter((s) => !used.has(s.name)).sort((a, b) => b.avg - a.avg)[0]?.name;
    used.add(message);
    if (!service) service = stat.filter((s) => !used.has(s.name) && s.distinct > 0 && s.distinct <= Math.max(3, n / 2) && s.avg < 40).sort((a, b) => a.distinct - b.distinct)[0]?.name;
  }
  return { time, severity, service, message };
}
/** Columns for the Table view: the automatic ones, in reading order. */
export const tableColumns = (c: EventCols): string[] => [c.time, c.severity, c.service, c.message].filter((x): x is string => !!x);
/** Severity as a short class: error, warn or other (for the gutter). */
export const sevClass = (v: unknown): "error" | "warn" | "other" => { const s = String(v ?? "").toLowerCase(); return /^(err|error|fatal|crit|critical|severe|emerg|alert)/.test(s) ? "error" : /^warn/.test(s) ? "warn" : "other"; };
/** HH:mm:ss.SSS in the browser's zone; the full date goes in the tooltip. */
export function clock(v: unknown): string {
  const t = typeof v === "number" ? v : Date.parse(String(v).includes("T") ? String(v) : String(v).replace(" ", "T") + "Z");
  if (!Number.isFinite(t)) return String(v ?? "");
  const d = new Date(t), p = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`;
}

/** G4.1: one contribution to the point `explorer.row-actions` (version 1). */
export interface RowAction { id: string; label: string; route: string }
/** True when a path has a segment that is `.` or `..` once decoded (also `%2e`), a backslash, or an undecodable escape: the browser would collapse it and the path could leave the page's base or turn into `//host` (R165-01). The query and fragment are split off first; each segment between `/`, `?`, `&`, `=` and `#` is checked. */
export const hasDotSegment = (path: string): boolean => path.split(/[/?#&=]/).some((seg) => { try { const d = decodeURIComponent(seg); return d.includes("\\") || d.split("/").some((x) => x === "." || x === ".."); } catch { return true; } });
/** The route of a row action for one row: each `{field}` becomes the URL-encoded value of that field of the row (an own field only: `constructor` or `__proto__` of a row is nothing). Null when a field is missing or not a plain value, or the result is not an own path: a row must not turn a template into an outside address, a `//host` or a dot segment. */
export function fillRoute(template: string, row: Record<string, unknown>): string | null {
  let bad = false;
  const out = template.replace(/\{([\w.-]{1,64})\}/g, (_, n: string) => { const v = Object.prototype.hasOwnProperty.call(row, n) ? row[n] : undefined; if (v === null || v === undefined || v === "" || typeof v === "object") { bad = true; return ""; } return encodeURIComponent(String(v)); });
  return bad || hasDotSegment(out) || !/^\/(?!\/)[\w\-./?=&%#:,+@~]*$/.test(out) ? null : out;
}

/** R181-04b: how long the list waits before asking for correlation links again after a failed call (the 1st, 2nd and 3rd failure); then it stops until the list or the range changes. */
export const corrRetryMs = (failures: number): number | undefined => [2000, 6000, 15000][failures - 1];
/** R182-02: a failed correlation call is asked again only when asking again can change the answer: a refusal the server meant (400, 401, 403, 404, 422 and the like) is final; a lost connection, a 5xx, a timeout or a rate limit is not. */
export const corrRetryable = (e: unknown): boolean => { const st = (e as { status?: unknown } | null)?.status; return typeof st !== "number" || st < 400 || st >= 500 || st === 408 || st === 429; };
