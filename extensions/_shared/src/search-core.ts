// Full-text-like search over a small in-memory corpus: tokenising, BM25 with field weights, prefix matching,
// phrase and exact-title bonuses, snippets. No dependencies. Everything is deterministic and unit tested.

export type Kind = "dashboard" | "query" | "datasource";
export interface Doc {
  id: string;
  kind: Kind;
  title: string;
  /** Free text: descriptions, panel titles, query text, schema field names. */
  body: string;
  tags?: string[];
  /** One human line shown under the title (never raw body text); defaults to nothing. */
  summary?: string;
  /** Route inside the shell, e.g. /dashboards/abc. */
  url: string;
  /** Small structured extras returned to callers (datasource id, type, ...). */
  meta?: Record<string, unknown>;
}
export interface Hit {
  doc: Doc;
  score: number;
  /** Query terms that matched (after normalisation). */
  matched: string[];
  snippet: string;
}

export const tokenize = (s: string): string[] =>
  s.replace(/([a-z0-9])([A-Z])/g, "$1 $2").toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);

const W_TITLE = 3, W_TAGS = 2, W_BODY = 1;
const K1 = 1.2, B = 0.75;

interface Entry { doc: Doc; tf: Map<string, number>; len: number; title: string[]; lower: string }
export interface Index { entries: Entry[]; df: Map<string, number>; avg: number }

export function buildIndex(docs: readonly Doc[]): Index {
  const entries: Entry[] = docs.map((doc) => {
    const tf = new Map<string, number>();
    let len = 0;
    const add = (toks: string[], w: number) => { for (const t of toks) { tf.set(t, (tf.get(t) ?? 0) + w); len += w; } };
    const title = tokenize(doc.title);
    add(title, W_TITLE); add(tokenize((doc.tags ?? []).join(" ")), W_TAGS); add(tokenize(doc.body), W_BODY);
    return { doc, tf, len, title, lower: (doc.title + " " + (doc.tags ?? []).join(" ") + " " + doc.body).toLowerCase() };
  });
  const df = new Map<string, number>();
  for (const e of entries) for (const t of e.tf.keys()) df.set(t, (df.get(t) ?? 0) + 1);
  return { entries, df, avg: entries.reduce((a, e) => a + e.len, 0) / Math.max(1, entries.length) };
}

/** Terms of a document matching a query term: exact, or by prefix (query term is a prefix of a document term). */
function expand(ix: Index, q: string): { term: string; w: number }[] {
  const out: { term: string; w: number }[] = [];
  if (ix.df.has(q)) out.push({ term: q, w: 1 });
  if (q.length >= 2) for (const t of ix.df.keys()) if (t !== q && t.startsWith(q)) out.push({ term: t, w: 0.6 });
  return out;
}

export function snippet(text: string, terms: readonly string[], width = 120): string {
  const lower = text.toLowerCase();
  let at = -1;
  for (const t of terms) { const i = lower.indexOf(t); if (i >= 0 && (at < 0 || i < at)) at = i; }
  if (at < 0) return text.slice(0, width) + (text.length > width ? "…" : "");
  const start = Math.max(0, at - 30), end = Math.min(text.length, start + width);
  return (start > 0 ? "…" : "") + text.slice(start, end) + (end < text.length ? "…" : "");
}

export function search(ix: Index, query: string, opts: { limit?: number; kinds?: readonly Kind[] } = {}): Hit[] {
  const qs = tokenize(query);
  if (!qs.length) return [];
  const N = ix.entries.length;
  const exp = qs.map((q) => expand(ix, q));
  const phrase = qs.length > 1 ? qs.join(" ") : "";
  const hits: Hit[] = [];
  for (const e of ix.entries) {
    if (opts.kinds && !opts.kinds.includes(e.doc.kind)) continue;
    let score = 0, got = 0;
    const matched: string[] = [];
    qs.forEach((q, i) => {
      let best = 0;
      for (const { term, w } of exp[i]!) {
        const f = e.tf.get(term);
        if (!f) continue;
        const n = ix.df.get(term)!;
        const idf = Math.log(1 + (N - n + 0.5) / (n + 0.5));
        best = Math.max(best, w * idf * ((f * (K1 + 1)) / (f + K1 * (1 - B + (B * e.len) / (ix.avg || 1)))));
      }
      if (best > 0) { score += best; got++; matched.push(q); }
    });
    if (!got) continue;
    score *= (got / qs.length) ** 2; // documents matching every term outrank partial matches
    const title = e.doc.title.toLowerCase();
    if (title === query.trim().toLowerCase()) score *= 3;
    else if (qs.every((q, i) => e.title.some((t) => t === q || (i === qs.length - 1 && t.startsWith(q))))) score *= 1.5;
    if (phrase && e.lower.includes(phrase)) score *= 1.3;
    hits.push({ doc: e.doc, score: +score.toFixed(4), matched, snippet: snippet(e.doc.body || e.doc.title, matched) });
  }
  hits.sort((a, b) => b.score - a.score || a.doc.title.localeCompare(b.doc.title) || a.doc.id.localeCompare(b.doc.id));
  return hits.slice(0, opts.limit ?? 20);
}
