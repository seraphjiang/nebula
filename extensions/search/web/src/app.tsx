import { HelpLink } from "../../../_shared/src/help-link";
import { FriendlyError } from "../../../_shared/src/errdetails";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Button, EmptyState, Icon, Kbd, PageHeader, Skeleton } from "@nebula/ui";
import { Chips, ErrorState } from "@nebula/ui/data";
import { search, tokenize, type Hit, type Kind } from "../../../_shared/src/search-core";
import { loadCorpus } from "./corpus";
import { humanError } from "../../../_shared/src/plain";
import { ErrDetails } from "../../../_shared/src/errdetails";

const KINDS: { id: Kind; label: string; icon: string; noun: string }[] = [
  { id: "dashboard", label: "Dashboards", icon: "grid", noun: "dashboard" },
  { id: "query", label: "Saved queries", icon: "list", noun: "saved query" },
  { id: "datasource", label: "Data sources", icon: "layers", noun: "data source" },
];
const kindOf = (k: Kind) => KINDS.find((x) => x.id === k)!;

/** Splits text so the matched terms can be wrapped in <mark>. */
export function highlight(text: string, terms: readonly string[]) {
  if (!terms.length) return [text];
  const re = new RegExp("(" + terms.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "ig");
  return text.split(re).map((s, i) => (i % 2 ? <mark key={i}>{s}</mark> : s));
}

/** True when a query term shows in what the row displays (title or summary); otherwise the match came from indexed body text. */
const inText = (h: Hit, terms: readonly string[]) => { const t = (h.doc.title + " " + (h.doc.summary ?? "")).toLowerCase(); return terms.some((x) => t.includes(x)); };

export function Search({ ctx, initial }: { ctx: ExtensionContext; initial: string }) {
  const [q, setQ] = useState(initial);
  const [kinds, setKinds] = useState<Kind[]>([]);
  const [corpus, setCorpus] = useState<Awaited<ReturnType<typeof loadCorpus>> | null>(null);
  const [failed, setFailed] = useState("");
  const [active, setActive] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const load = () => { setFailed(""); setCorpus(null); loadCorpus(ctx).then(setCorpus, (e) => setFailed(String((e as Error)?.message ?? e))); };
  useEffect(load, [ctx]); // eslint-disable-line react-hooks/exhaustive-deps
  // With no query the page lists everything that is indexed (newest source order, grouped by kind) so the first screen is useful, not a blank box.
  const raw = useMemo(() => {
    if (!corpus) return [];
    if (!q.trim()) return corpus.docs.filter((d) => !kinds.length || kinds.includes(d.kind)).slice(0, 60).map((doc): Hit => ({ doc, score: 0, matched: [], snippet: doc.summary ?? "" }));
    return search(corpus.index, q, { limit: 30, kinds: kinds.length ? kinds : undefined });
  }, [corpus, q, kinds]);
  // Grouped by kind (dashboards first), best match first inside each group; the arrow keys walk this same order.
  const hits: Hit[] = useMemo(() => KINDS.flatMap((k) => raw.filter((h) => h.doc.kind === k.id)), [raw]);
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
  // Starters drawn from what exists: the first title of each kind, so the examples always return something.
  const examples = useMemo(() => KINDS.flatMap((k) => (corpus?.docs ?? []).filter((d) => d.kind === k.id).slice(0, 1).map((d) => d.title)).slice(0, 4), [corpus]);
  const total = corpus?.docs.length ?? 0;
  const searching = q.trim().length > 0;
  const browsing = !searching && hits.length > 0;
  let flat = -1;
  const list = (
    <ul id="sx-list" class="sx-list" role="listbox" aria-label={searching ? "Search results" : "Everything indexed"}>
      {KINDS.map((k) => {
        const group = hits.filter((h) => h.doc.kind === k.id);
        if (!group.length) return null;
        return (
          <li key={k.id} role="presentation" class="sx-group">
            <div class="sx-gh" aria-hidden="true">{k.label}<span class="sx-n"> {group.length}</span></div>
            <ul role="group" aria-label={k.label}>
              {group.map((h) => {
                const i = ++flat;
                return (
                  <li key={h.doc.kind + h.doc.id} id={"sr-" + i} role="option" aria-selected={i === active} class={"sx-item" + (i === active ? " sx-active" : "")} data-kind={h.doc.kind}
                    onMouseEnter={() => setActive(i)} onClick={() => open(h)}>
                    <span class="sx-ico"><Icon name={k.icon} size={16} /></span>
                    <span class="sx-main">
                      <span class="sx-title">{highlight(h.doc.title, terms)}</span>
                      <span class="sx-snip">{highlight(h.doc.summary ?? "", terms)}{searching && !inText(h, terms) && <i class="sx-via"> · matches {h.doc.kind === "datasource" ? "its fields" : "the query text"}</i>}</span>
                    </span>
                    <span class="sx-kind">{k.noun}</span>
                    <span class="sx-go" aria-hidden="true">{i === active ? <Kbd>Enter</Kbd> : <Icon name="chevron-right" size={14} />}</span>
                  </li>
                );
              })}
            </ul>
          </li>
        );
      })}
    </ul>
  );
  return (
    <div class="sx" data-testid="search" onKeyDown={(e) => { if (e.key === "/" && e.target !== input.current && !(e.target as HTMLElement).closest?.("input,textarea,select")) { e.preventDefault(); input.current?.focus(); } }}>
      <PageHeader title="Search" description="Find dashboards, saved queries and data sources by name or by what is inside them." actions={<HelpLink topic="search" section="search" />} />
      <div class="sx-bar">
        <div class="sx-field">
          <Icon name="search" size={16} />
          <input id="sx-q" ref={input} class="sx-input" type="text" role="combobox" aria-label="Search dashboards, saved queries and data sources" aria-expanded={hits.length > 0} aria-controls="sx-list" aria-autocomplete="list" aria-activedescendant={hits.length ? "sr-" + active : undefined}
            placeholder="Search by name, panel title or query text" autocomplete="off" spellcheck={false} value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} onKeyDown={onKey} />
          {q ? <button type="button" class="sx-clear" aria-label="Clear search" onClick={() => { setQ(""); input.current?.focus(); }}><Icon name="x" size={14} /></button> : <span class="sx-slash" title="Press / to focus"><Kbd>/</Kbd></span>}
        </div>
        <div class="sx-kinds" role="group" aria-label="Filter by kind">
          {KINDS.map((k) => (
            <button key={k.id} type="button" class="sx-chip" aria-pressed={kinds.includes(k.id)} onClick={() => setKinds((cur) => (cur.includes(k.id) ? cur.filter((x) => x !== k.id) : [...cur, k.id]))}>{k.label}{counts[k.id] !== undefined ? <span class="sx-n"> {counts[k.id]}</span> : null}</button>
          ))}
        </div>
      </div>
      {corpus?.problems.map((p) => <p key={p.what} class="nb-hint sx-problem"><Icon name="alert-triangle" size={14} />{p.what} could not be searched. {p.why}<ErrDetails detail={p.detail} /></p>)}
      <div class="nb-sr" role="status" aria-live="polite">{!corpus ? "Loading index" : searching ? `${hits.length} result${hits.length === 1 ? "" : "s"}` : ""}</div>
      {failed ? <FriendlyError title="Search could not load" error={failed} onRetry={load} />
        : !corpus ? <div class="sx-skel" role="status" aria-label="Loading index">{[0, 1, 2].map((i) => <Skeleton key={i} lines={2} />)}</div>
        : total === 0 ? <EmptyState icon="search" title="Nothing to search yet" description="Search covers dashboards, saved queries and data sources. Create one and it shows up here."
            actions={<><Button onClick={() => ctx.ui.navigate("/dashboards")}>Create a dashboard</Button><Button variant="outline" onClick={() => ctx.ui.navigate("/explorer")}>Open Explorer</Button></>} />
        : browsing ? (
          <div class="sx-cols">
            <div class="sx-start">
              <p class="sx-count" data-testid="sx-count">{total} {total === 1 ? "item" : "items"} indexed{KINDS.some((k) => counts[k.id]) ? ": " + KINDS.filter((k) => counts[k.id]).map((k) => `${counts[k.id]} ${k.label.toLowerCase()}`).join(", ") : ""}.</p>
              {list}
            </div>
            <aside class="sx-side" aria-label="Search tips" data-testid="sx-tips">
              {examples.length > 0 && <Chips label="Example searches" lead="Try" items={examples.map((t) => ({ label: t, onPick: () => { setQ(t); input.current?.focus(); } }))} />}
              <h2 class="sx-sh">What is searched</h2>
              <ul class="sx-tips">
                <li>Names, tags and descriptions.</li>
                <li>Panel titles and query text inside dashboards and saved queries.</li>
                <li>Data source types and connection fields (never secrets).</li>
              </ul>
              <h2 class="sx-sh">Keys</h2>
              <ul class="sx-tips">
                <li><Kbd>/</Kbd> focus the search box</li>
                <li><Kbd>Up</Kbd> <Kbd>Down</Kbd> move, <Kbd>Enter</Kbd> open</li>
                <li><Kbd>Esc</Kbd> clear</li>
              </ul>
            </aside>
          </div>
        ) : !hits.length ? <EmptyState icon="search" title={`No results for "${q}"`} description={kinds.length ? "Try removing a kind filter or a word." : "Check the spelling, or try a shorter word."}
            actions={<>{kinds.length > 0 && <Button variant="outline" size="sm" onClick={() => setKinds([])}>Search all kinds</Button>}<Button variant="ghost" size="sm" onClick={() => setQ("")}>Clear search</Button></>} />
        : list}
    </div>
  );
}
