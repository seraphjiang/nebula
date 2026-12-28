// Loading and searching the help text. A topic's markdown is fetched from the extension that contributed it (same origin, text only),
// parsed by the safe subset in markdown.ts and cached for the page's life. Search runs in the browser over the loaded text.
import type { HelpTopic } from "@nebula/sdk";
import { parseMarkdown, splitSections, MAX_SOURCE, type DocSection } from "./markdown";

export interface Doc { sections: DocSection[] }
const cache = new Map<string, Promise<Doc>>();

export function loadDoc(t: HelpTopic): Promise<Doc> {
  let p = cache.get(t.contentUrl);
  if (!p) {
    p = fetch(t.contentUrl, { credentials: "same-origin", headers: { Accept: "text/markdown, text/plain" } }).then(async (r) => {
      if (!r.ok) throw new Error("This help page could not be loaded.");
      const text = await r.text();
      if (text.length > 4 * MAX_SOURCE) throw new Error("This help page is too large to show.");
      return { sections: splitSections(parseMarkdown(text)) };
    });
    p.catch(() => cache.delete(t.contentUrl)); // a failed load can be retried
    cache.set(t.contentUrl, p);
  }
  return p;
}
export const loadText = (url: string): Promise<string> =>
  fetch(url, { credentials: "same-origin" }).then(async (r) => { if (!r.ok) throw new Error("not available"); return (await r.text()).slice(0, 20_000); });

/** `crumb` says where the hit is ("Traces: find slow requests › Read a waterfall", or "Guide" for the topic itself), so two hits never look the same (P5-07). */
export interface Hit { topic: HelpTopic; section: string; title: string; crumb: string; snippet: string; score: number }
const norm = (s: string) => s.toLowerCase();

/** Words are ANDed; a title hit counts most, then keywords, the summary and the body. Pure: tests call it with docs they built. */
export function search(q: string, topics: readonly HelpTopic[], docs: ReadonlyMap<string, Doc>): Hit[] {
  const words = norm(q).split(/\s+/).filter(Boolean).slice(0, 6);
  if (!words.length) return [];
  const hits: Hit[] = [];
  for (const t of topics) {
    const head = norm([t.title, t.summary, ...t.keywords].join(" "));
    const doc = docs.get(t.id);
    const secs = doc?.sections ?? [];
    const topicScore = words.every((w) => head.includes(w)) ? words.reduce((n, w) => n + (norm(t.title).includes(w) ? 6 : 3), 0) : 0;
    if (topicScore) hits.push({ topic: t, section: "", title: t.title, crumb: "Guide", snippet: t.summary, score: topicScore });
    for (const s of secs) {
      const body = norm(s.text), title = norm(s.title + " " + t.title);
      if (!words.every((w) => body.includes(w) || title.includes(w))) continue;
      const score = words.reduce((n, w) => n + (norm(s.title).includes(w) ? 4 : 1), 0);
      const at = Math.max(0, body.indexOf(words.find((w) => body.includes(w)) ?? ""));
      hits.push({ topic: t, section: s.id, title: s.title || "Introduction", crumb: t.title + " › " + (s.title || "Introduction"), snippet: (at > 40 ? "… " : "") + s.text.slice(Math.max(0, at - 40), at + 120).trim() + (s.text.length > at + 120 ? " …" : ""), score });
    }
  }
  return hits.sort((a, b) => b.score - a.score || a.title.localeCompare(b.title)).slice(0, 30);
}

/** Split text around the search words so the view can wrap matches in <mark> (as nodes, never as HTML). */
export function marks(text: string, q: string): { v: string; hit: boolean }[] {
  const words = norm(q).split(/\s+/).filter((w) => w.length > 0).slice(0, 6);
  if (!words.length) return [{ v: text, hit: false }];
  const out: { v: string; hit: boolean }[] = [];
  const low = norm(text);
  let i = 0;
  while (i < text.length) {
    let best = -1, len = 0;
    for (const w of words) { const k = low.indexOf(w, i); if (k >= 0 && (best < 0 || k < best)) { best = k; len = w.length; } }
    if (best < 0) { out.push({ v: text.slice(i), hit: false }); break; }
    if (best > i) out.push({ v: text.slice(i, best), hit: false });
    out.push({ v: text.slice(best, best + len), hit: true });
    i = best + len;
  }
  return out;
}
