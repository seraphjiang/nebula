import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Badge } from "@nebula/ui";
import { search, tokenize, type Hit, type Kind } from "../../../_shared/src/search-core";
import { loadCorpus } from "./corpus";

const KINDS: { id: Kind; label: string }[] = [{ id: "dashboard", label: "Dashboards" }, { id: "query", label: "Queries" }, { id: "datasource", label: "Datasources" }];

/** Splits text so the matched terms can be wrapped in <mark>. */
export function highlight(text: string, terms: readonly string[]) {
  if (!terms.length) return [text];
  const re = new RegExp("(" + terms.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "ig");
  return text.split(re).map((s, i) => (i % 2 ? <mark key={i}>{s}</mark> : s));
}

export function Search({ ctx, initial }: { ctx: ExtensionContext; initial: string }) {
  const [q, setQ] = useState(initial);
  const [kinds, setKinds] = useState<Kind[]>([]);
  const [corpus, setCorpus] = useState<Awaited<ReturnType<typeof loadCorpus>> | null>(null);
  const [active, setActive] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => { void loadCorpus(ctx).then(setCorpus); }, [ctx]);
  const hits: Hit[] = useMemo(() => (corpus ? search(corpus.index, q, { limit: 30, kinds: kinds.length ? kinds : undefined }) : []), [corpus, q, kinds]);
  useEffect(() => setActive(0), [q, kinds]);
  useEffect(() => {
    const d = ctx.agent?.publishContext?.("search", { query: q, kinds, results: hits.slice(0, 10).map((h) => ({ kind: h.doc.kind, id: h.doc.id, title: h.doc.title })) });
    return () => d?.dispose();
  }, [ctx, q, kinds, hits]);
  const terms = tokenize(q);
  const open = (h: Hit | undefined) => { if (h) ctx.ui.navigate(h.doc.url); };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown") { e.preventDefault(); setActive((a) => Math.min(hits.length - 1, a + 1)); }
    else if (e.key === "ArrowUp") { e.preventDefault(); setActive((a) => Math.max(0, a - 1)); }
    else if (e.key === "Home" && e.ctrlKey) { setActive(0); }
    else if (e.key === "Enter") { e.preventDefault(); open(hits[active]); }
    else if (e.key === "Escape") { setQ(""); }
  };
  useEffect(() => { document.getElementById("sr-" + active)?.scrollIntoView?.({ block: "nearest" }); }, [active]);
  const counts = useMemo(() => { const c: Record<string, number> = {}; for (const d of corpus?.docs ?? []) c[d.kind] = (c[d.kind] ?? 0) + 1; return c; }, [corpus]);
  return (
    <div class="sx" onKeyDown={(e) => { if (e.key === "/" && e.target !== input.current) { e.preventDefault(); input.current?.focus(); } }}>
      <h1 class="sx-h">Search</h1>
      <div class="nb-field">
        <label class="nb-label" for="sx-q">Search dashboards, saved queries and datasources</label>
        <input id="sx-q" ref={input} class="nb-input sx-input" type="search" role="combobox" aria-expanded={hits.length > 0} aria-controls="sx-list" aria-autocomplete="list" aria-activedescendant={hits.length ? "sr-" + active : undefined}
          placeholder="Type to search (press / to focus)" autocomplete="off" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} onKeyDown={onKey} />
      </div>
      <div class="sx-kinds" role="group" aria-label="Filter by kind">
        {KINDS.map((k) => (
          <button key={k.id} type="button" class="sx-chip" aria-pressed={kinds.includes(k.id)} onClick={() => setKinds((cur) => (cur.includes(k.id) ? cur.filter((x) => x !== k.id) : [...cur, k.id]))}>{k.label}{counts[k.id] !== undefined ? ` (${counts[k.id]})` : ""}</button>
        ))}
      </div>
      {corpus?.problems.map((p) => <p key={p} class="nb-hint">Not searched: {p}</p>)}
      <div class="nb-sr" role="status" aria-live="polite">{!corpus ? "Loading index" : q.trim() ? `${hits.length} result${hits.length === 1 ? "" : "s"}` : ""}</div>
      {!corpus ? <p class="nb-hint">Loading index...</p> : !q.trim() ? <p class="nb-hint">{corpus.docs.length} items indexed. Start typing.</p> : !hits.length ? <p class="nb-hint">No results for "{q}".</p> : (
        <ul id="sx-list" class="sx-list" role="listbox" aria-label="Search results">
          {hits.map((h, i) => (
            <li key={h.doc.kind + h.doc.id} id={"sr-" + i} role="option" aria-selected={i === active} class={"sx-item" + (i === active ? " sx-active" : "")} data-kind={h.doc.kind}
              onMouseEnter={() => setActive(i)} onClick={() => open(h)}>
              <div class="sx-top"><Badge tone={h.doc.kind === "dashboard" ? "primary" : h.doc.kind === "query" ? "success" : "neutral"}>{h.doc.kind}</Badge><span class="sx-title">{highlight(h.doc.title, terms)}</span><span class="sx-score" title="relevance score">{h.score.toFixed(2)}</span></div>
              <div class="sx-snip">{highlight(h.snippet, terms)}</div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
