import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Button, EmptyState, Icon, Input, PageHeader, Skeleton } from "@nebula/ui";
import type { HelpApi, HelpTopic, HelpVideo } from "@nebula/sdk";
import { loadDoc, loadText, marks, search, type Doc } from "./docs";
import { Blocks, type LinkEnv } from "./render";
import { StoryMode } from "./story-mode";
import { pageLabel, type KnownPage } from "./page-label";

export interface Nav { go(path: string): void; base: string }
export const topicPath = (topic?: string, section?: string, from?: string, page?: string) => {
  const q = new URLSearchParams();
  if (section) q.set("s", section);
  if (from) q.set("from", from);
  if (page && !topic) q.set("page", page);
  const s = q.toString();
  return "/help" + (topic ? "/" + topic : "") + (s ? "?" + s : "");
};

/** Hooks: the docs of the topics that are loaded so far (all of them once a search starts). */
function useDocs(topics: readonly HelpTopic[], want: "all" | string | undefined) {
  const [docs, setDocs] = useState<ReadonlyMap<string, Doc>>(new Map());
  const [err, setErr] = useState<Record<string, string>>({});
  const [n, setN] = useState(0);
  useEffect(() => {
    let live = true;
    const list = want === "all" ? topics : topics.filter((t) => t.id === want);
    for (const t of list) {
      if (docs.has(t.id)) continue;
      loadDoc(t).then((d) => { if (live) setDocs((m) => new Map(m).set(t.id, d)); },
        (e) => { if (live) setErr((m) => ({ ...m, [t.id]: String((e as Error).message ?? e) })); });
    }
    return () => { live = false; };
  }, [want, topics, n]);
  return { docs, err, retry: () => { setErr({}); setN((x) => x + 1); } };
}

function Video({ v }: { v: HelpVideo }) {
  const [text, setText] = useState<string | undefined>();
  const [open, setOpen] = useState(false);
  // The length shown is the file's (P5-06): the manifest number is only the label until the metadata is there.
  const [secs, setSecs] = useState<number | undefined>(v.seconds);
  // The caption line sits under the picture, not on it, so it never covers what it explains (P5-06).
  const [cue, setCue] = useState("");
  const el = useRef<HTMLVideoElement>(null);
  useEffect(() => {
    const m = el.current;
    if (!m) return;
    const meta = () => { if (Number.isFinite(m.duration) && m.duration > 0) setSecs(Math.floor(m.duration)); };
    meta(); m.addEventListener("loadedmetadata", meta); m.addEventListener("durationchange", meta);
    let off: (() => void) | undefined;
    const hook = () => {
      const tr = m.textTracks[0];
      if (!tr || off) return;
      tr.mode = "hidden"; // still loaded and still driving cuechange, but the browser does not paint it over the picture
      const on = () => setCue([...(tr.activeCues ?? [])].map((c) => (c as VTTCue).text).join(" "));
      tr.addEventListener("cuechange", on); off = () => tr.removeEventListener("cuechange", on);
    };
    hook(); m.textTracks.addEventListener("addtrack", hook);
    return () => { m.removeEventListener("loadedmetadata", meta); m.removeEventListener("durationchange", meta); m.textTracks.removeEventListener("addtrack", hook); off?.(); };
  }, []);
  useEffect(() => { if (open && text === undefined) loadText(v.transcript).then(setText, () => setText("The transcript could not be loaded.")); }, [open]);
  return (
    <figure class="hp-video" data-testid="help-video">
      {/* No autoplay, no loop, no muted trick: the person starts it. Captions are on by default (the track is a WebVTT file of the same origin). */}
      <video ref={el} controls preload="metadata" playsInline poster={v.poster} aria-label={v.title} data-testid="help-video-el">
        <source src={v.src} type="video/webm" />
        <track kind="captions" srclang="en" label="English" src={v.captions} default />
        Your browser cannot play this video. The transcript below says the same.
      </video>
      <figcaption>
        <span class="hp-vt">{v.title}{secs ? <span class="hp-dim" data-testid="help-video-length"> ({Math.floor(secs / 60)}:{String(secs % 60).padStart(2, "0")})</span> : null}</span>
        <p class="hp-cue" data-testid="help-video-caption" aria-live="off">{cue || "\u00a0"}</p>
        <details class="hp-transcript" onToggle={(e) => setOpen((e.currentTarget as HTMLDetailsElement).open)}>
          <summary>Transcript</summary>
          <div class="hp-tx" data-testid="help-transcript">{text === undefined ? <Skeleton /> : text.split(/\n{2,}/).map((p, i) => <p key={i}>{p}</p>)}</div>
        </details>
      </figcaption>
      {v.story && <StoryMode url={v.story} video={() => el.current} />}
    </figure>
  );
}

/** X25.67 (P7-06): true on a phone, where the topic list folds behind a disclosure once a topic is open. */
function useNarrow(): boolean {
  const q = "(max-width: 760px)";
  const get = () => { try { return matchMedia(q).matches; } catch { return false; } };
  const [n, setN] = useState(get);
  useEffect(() => { try { const m = matchMedia(q), f = () => setN(m.matches); m.addEventListener("change", f); return () => m.removeEventListener("change", f); } catch { return undefined; } }, []);
  return n;
}

export function HelpApp({ help, nav, route, pages = [] }: { help: HelpApi; nav: Nav; pages?: KnownPage[]; route: { topic?: string; section?: string; from?: string; q?: string; page?: string } }) {
  const [, tick] = useState(0);
  useEffect(() => { const d = help.onChange(() => tick((x) => x + 1)); return () => d.dispose(); }, [help]);
  const topics = help.topics();
  const topic = route.topic ? help.topic(route.topic) : undefined;
  const [q, setQ] = useState(route.q ?? "");
  const searching = q.trim().length > 0;
  const narrow = useNarrow();
  const fold = narrow && !!topic && !searching; // topic first, the list behind "Topics"
  const { docs, err, retry } = useDocs(topics, searching ? "all" : topic?.id);
  const env: LinkEnv = useMemo(() => ({ base: nav.base, go: nav.go, helpHref: (t, s) => topicPath(t, s, route.from) }), [nav, route.from]);
  const article = useRef<HTMLDivElement>(null);
  const doc = topic ? docs.get(topic.id) : undefined;

  // A deep link (?s=section) scrolls to the section and puts focus on its heading once the text is there.
  useEffect(() => {
    if (!topic || !doc || searching) return;
    const el = route.section ? article.current?.querySelector<HTMLElement>(`[data-sec="${CSS.escape(route.section)}"]`) : null;
    if (el) { el.scrollIntoView({ block: "start" }); el.focus({ preventScroll: true }); }
  }, [topic?.id, doc, route.section, searching]);

  const back = route.from ? (
    <Button variant="ghost" data-testid="help-back" onClick={() => nav.go(route.from!)}><Icon name="chevron-left" size={14} /> Back to the page</Button>
  ) : null;
  const results = searching ? search(q, topics, docs) : [];
  /** The page the person came from has no guide: say so, by name, and say what the guides do cover (P5-01, P6-01). */
  const coveredHere = !!route.from && help.forRoute(route.from.split(/[?#]/)[0]) !== undefined;
  const pageName = pageLabel(route.page, route.from, pages); // R54-08: only a label the shell shows, never text from the address
  const loadingAll = searching && topics.some((t) => !docs.has(t.id) && !err[t.id]);

  return (
    <div class="hp" data-testid="help">
      <PageHeader title={topic && !searching ? topic.title : "Help"} description={topic && !searching ? topic.summary : "Short guides and quick tour videos for each part of Nebula."} actions={back} />
      <div class="hp-cols" data-fold={fold ? "true" : undefined}>
        <nav class="hp-nav" aria-label="Help topics">
          <Input label="Search help" type="search" data-testid="help-search" placeholder="for example: import, trace, range" value={q}
            onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
          {fold ? <details class="hp-more" data-testid="help-topics-more"><summary>Topics ({topics.length})</summary>
          <ul class="hp-topics">
            {topics.map((t) => (
              <li key={t.id}><a class="hp-topic" href={nav.base + topicPath(t.id, undefined, route.from)} data-testid={"help-topic-" + t.id} aria-current={!searching && topic?.id === t.id ? "page" : undefined}
                onClick={(e) => { if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) { e.preventDefault(); setQ(""); nav.go(topicPath(t.id, undefined, route.from)); } }}>
                <span>{t.title}</span>{t.videos.length > 0 && <span class="hp-vid" title="Has a quick tour video"><Icon name="monitor" size={13} /><span class="hp-sr"> Has a video</span></span>}</a></li>
            ))}
          </ul>
          </details> : (
          <ul class="hp-topics">
            {topics.map((t) => (
              <li key={t.id}><a class="hp-topic" href={nav.base + topicPath(t.id, undefined, route.from)} data-testid={"help-topic-" + t.id} aria-current={!searching && topic?.id === t.id ? "page" : undefined}
                onClick={(e) => { if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) { e.preventDefault(); setQ(""); nav.go(topicPath(t.id, undefined, route.from)); } }}>
                <span>{t.title}</span>{t.videos.length > 0 && <span class="hp-vid" title="Has a quick tour video"><Icon name="monitor" size={13} /><span class="hp-sr"> Has a video</span></span>}</a></li>
            ))}
          </ul>
          )}
        </nav>
        <div class="hp-main" ref={article} aria-live="polite">
          {topics.length === 0 ? <EmptyState icon="info" title="No help yet" description="No installed extension has added help pages." />
            : searching ? (
              <section aria-label="Search results" data-testid="help-results">
                <h2 class="hp-rh">{loadingAll ? "Searching…" : results.length ? `${results.length} ${results.length === 1 ? "result" : "results"} for “${q.trim()}”` : `Nothing found for “${q.trim()}”`}</h2>
                {!loadingAll && results.length === 0 && <p class="hp-dim">Try a shorter word, or pick a topic on the left.</p>}
                <ul class="hp-hits">{results.map((h) => (
                  <li key={h.topic.id + "#" + h.section}><a class="hp-hit" href={nav.base + topicPath(h.topic.id, h.section || undefined, route.from)} data-testid="help-hit"
                    onClick={(e) => { if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) { e.preventDefault(); setQ(""); nav.go(topicPath(h.topic.id, h.section || undefined, route.from)); } }}>
                    <span class="hp-crumb" data-testid="help-hit-crumb">{h.crumb}</span>
                    <strong>{marks(h.title, q).map((m, i) => m.hit ? <mark key={i}>{m.v}</mark> : m.v)}</strong>
                    <span class="hp-snip">{marks(h.snippet, q).map((m, i) => m.hit ? <mark key={i}>{m.v}</mark> : m.v)}</span></a></li>
                ))}</ul>
              </section>
            ) : !topic ? (
              <section aria-label="All topics">
                {route.topic && <p class="hp-dim" data-testid="help-unknown">There is no help page with that name. Pick one below.</p>}
                {!route.topic && route.from && !coveredHere && <p class="hp-note" role="status" data-testid="help-no-guide"><strong>No guide for this page yet.</strong> {pageName ? <>There is no guide for “{pageName}”. </> : null}Pick one of the guides below.</p>}
                <p class="hp-dim" data-testid="help-covers">{topics.length === 1 ? "1 guide covers" : `${topics.length} guides cover`} these parts of Nebula: {topics.map((t) => t.title.split(":")[0]).join(", ")}. Pages that are not listed have no guide yet.</p>
                <ul class="hp-cards">{topics.map((t) => (
                  <li key={t.id} class="hp-card"><a href={nav.base + topicPath(t.id, undefined, route.from)} onClick={(e) => { if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) { e.preventDefault(); nav.go(topicPath(t.id, undefined, route.from)); } }}><strong>{t.title}</strong><span>{t.summary}</span>{!t.firstParty && <span class="hp-dim" data-testid="help-source">Added by {t.extensionId}</span>}</a></li>
                ))}</ul>
              </section>
            ) : (
              <article data-testid="help-article" data-topic={topic.id}>
                {!topic.firstParty && <p class="hp-dim" data-testid="help-source">This page was added by the extension {topic.extensionId}, not by Nebula.</p>}
                {topic.videos.map((v) => <Video key={v.id} v={v} />)}
                {topic.sections.length > 1 && (
                  <nav class="hp-toc" aria-label="On this page"><span class="hp-dim">On this page</span>
                    {topic.sections.map((s) => <a key={s.id} href={nav.base + topicPath(topic.id, s.id, route.from)} data-testid={"help-toc-" + s.id} onClick={(e) => { if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) { e.preventDefault(); nav.go(topicPath(topic.id, s.id, route.from)); } }}>{s.title}</a>)}
                  </nav>
                )}
                {err[topic.id] ? <EmptyState icon="alert-triangle" tone="danger" title="This help page could not be loaded" description={err[topic.id]} actions={<Button onClick={retry}>Try again</Button>} />
                  : !doc ? <Skeleton /> : doc.sections.map((s) => <section key={s.id || "intro"} class="hp-sec"><Blocks blocks={s.blocks} env={env} anchor={(id) => topicPath(topic.id, id, route.from)} /></section>)}
              </article>
            )}
        </div>
      </div>
    </div>
  );
}
