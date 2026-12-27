import { useEffect, useRef, useState } from "preact/hooks";
import { Button, Icon, Skeleton } from "@nebula/ui";
import { clock, parseStory, stepAt, type Story } from "./story";

/**
 * Story mode: the steps of the tour as a timeline and a step by step view next to the video. Driven by the same source as the video and the captions
 * (the recorder writes the story file from the tour). The video follows the steps (choosing a step shows that moment) and the steps follow the video.
 * Nothing moves by itself: no autoplay, no auto-advance; keys: Left and Right (or Up and Down) step, Home and End jump.
 */
export function StoryMode({ url, video }: { url: string; video: () => HTMLVideoElement | null }) {
  const [story, setStory] = useState<Story | null | undefined>();
  const [i, setI] = useState(0);
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    let live = true;
    fetch(url, { credentials: "same-origin" }).then((r) => (r.ok ? r.json() : null)).then((j) => { if (live) setStory(parseStory(j) ?? null); }, () => { if (live) setStory(null); });
    return () => { live = false; };
  }, [url]);
  // the steps follow the video while it plays or is dragged
  useEffect(() => {
    const v = video();
    if (!v || !story) return;
    const on = () => setI(stepAt(story.steps, v.currentTime));
    for (const e of ["timeupdate", "seeked"]) v.addEventListener(e, on);
    return () => { for (const e of ["timeupdate", "seeked"]) v.removeEventListener(e, on); };
  }, [story]);
  useEffect(() => { list.current?.querySelector<HTMLElement>('[aria-current="step"]')?.scrollIntoView({ block: "nearest" }); }, [i]);
  if (story === undefined) return <Skeleton />;
  if (!story) return null; // no story file: the video, captions and transcript are still there
  const n = story.steps.length;
  const go = (k: number) => { const j = Math.max(0, Math.min(n - 1, k)); setI(j); const v = video(); if (v) v.currentTime = story.steps[j]!.start; };
  const key = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement;
    if (t.closest("video")) return;
    const k = e.key === "ArrowRight" || e.key === "ArrowDown" ? i + 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? n - 1 : -1;
    if (k < 0 || e.ctrlKey || e.metaKey || e.altKey) return;
    e.preventDefault(); go(k);
  };
  const s = story.steps[i]!;
  return (
    <section class="hp-story" aria-label="Step by step" data-testid="help-story" onKeyDown={key}>
      <div class="hp-st-now" aria-live="polite">
        <span class="hp-dim" data-testid="story-count">Step {i + 1} of {n} · {clock(s.start)}</span>
        <p class="hp-st-cap" data-testid="story-caption">{s.caption}</p>
        <div class="hp-st-btns">
          <Button variant="outline" data-testid="story-prev" aria-disabled={i === 0 ? "true" : undefined} onClick={() => go(i - 1)}><Icon name="chevron-left" size={14} /> Previous</Button>
          <Button variant="outline" data-testid="story-next" aria-disabled={i === n - 1 ? "true" : undefined} onClick={() => go(i + 1)}>Next <Icon name="chevron-right" size={14} /></Button>
          <Button variant="ghost" data-testid="story-play" onClick={() => { const v = video(); if (v) { v.currentTime = s.start; void v.play().catch(() => {}); } }}>Play from this step</Button>
        </div>
        <span class="hp-dim hp-st-hint">Arrow keys move between steps. The video only plays when you press play.</span>
      </div>
      <ol class="hp-st-list" ref={list} aria-label="Timeline">
        {story.steps.map((x, k) => (
          <li key={x.id}><button type="button" class="hp-st-item" data-testid={"story-step-" + x.id} aria-current={k === i ? "step" : undefined} onClick={() => go(k)}>
            <span class="hp-st-t">{clock(x.start)}</span><span>{x.caption}</span></button></li>
        ))}
      </ol>
    </section>
  );
}
