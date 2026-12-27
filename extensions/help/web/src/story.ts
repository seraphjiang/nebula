// The story of a tour video (X30.5): the same steps the recorder drove, with the times they were recorded at, as data. Read from the extension's own
// web/media (same origin) and checked strictly: only plain strings and finite numbers get through, the rest is dropped.
export interface StoryStep { id: string; caption: string; start: number; end: number }
export interface Story { id: string; title: string; seconds: number; steps: StoryStep[] }

const ID = /^[a-z][a-z0-9-]{0,40}$/;
export function parseStory(raw: unknown): Story | undefined {
  const r = raw as { format?: unknown; id?: unknown; title?: unknown; seconds?: unknown; steps?: unknown } | null;
  if (!r || typeof r !== "object" || r.format !== 1 || typeof r.id !== "string" || !ID.test(r.id) || typeof r.title !== "string" || !Array.isArray(r.steps) || r.steps.length < 1 || r.steps.length > 30) return undefined;
  const steps: StoryStep[] = [];
  let at = -1;
  for (const s of r.steps as Record<string, unknown>[]) {
    if (!s || typeof s.id !== "string" || !ID.test(s.id) || typeof s.caption !== "string" || !s.caption || s.caption.length > 200) return undefined;
    const start = s.start, end = s.end;
    if (typeof start !== "number" || typeof end !== "number" || !Number.isFinite(start) || !Number.isFinite(end) || start < at || end < start || end > 600) return undefined; // times only go forward
    at = start;
    steps.push({ id: s.id, caption: s.caption, start, end });
  }
  const seconds = typeof r.seconds === "number" && Number.isFinite(r.seconds) ? Math.min(600, Math.max(0, r.seconds)) : steps[steps.length - 1]!.end;
  return { id: r.id, title: r.title.slice(0, 80), seconds, steps };
}
/** The step shown at video time `t`: the last one that has started. */
export const stepAt = (steps: readonly StoryStep[], t: number): number => { let k = 0; for (let i = 0; i < steps.length; i++) if (steps[i]!.start <= t + 0.05) k = i; return k; };
export const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s) % 60).padStart(2, "0")}`;
