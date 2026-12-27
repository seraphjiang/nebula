// Tag cloud: one word per row of (term, weight), sized by weight. A list of buttons (never canvas), so every word is text, focusable and
// clickable; a click emits the term for the host to use as a filter.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { clamp, color, selection } from "../common";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { termField: string; weightField: string; minFont: number; maxFont: number; scale: "linear" | "sqrt" | "log"; limit: number }
export const defaults: Options = { termField: "", weightField: "", minFont: 13, maxFont: 40, scale: "sqrt", limit: 60 };

/** Terms with their weight, largest first; duplicates add up; zero and negative weights are dropped. */
export function terms(f: Frame | undefined, o: Pick<Options, "termField" | "weightField" | "limit">): { term: string; weight: number }[] {
  if (!f?.fields) return [];
  const ti = o.termField ? f.fields.findIndex((x) => x.name === o.termField) : f.fields.findIndex((x) => x.type === "string");
  const wi = o.weightField ? f.fields.findIndex((x) => x.name === o.weightField) : f.fields.findIndex((x) => x.type === "number");
  if (ti < 0 || wi < 0) return [];
  const m = new Map<string, number>();
  for (let r = 0; r < (f.values[ti]?.length ?? 0); r++) { const w = Number(f.values[wi]?.[r]), t = String(f.values[ti]![r] ?? ""); if (t && Number.isFinite(w) && w > 0) m.set(t, (m.get(t) ?? 0) + w); }
  return [...m].map(([term, weight]) => ({ term, weight })).sort((a, b) => b.weight - a.weight || a.term.localeCompare(b.term)).slice(0, Math.max(1, o.limit));
}
/** Font size for a weight between the smallest and the largest. */
export function fontSize(w: number, lo: number, hi: number, scale: Options["scale"], min: number, max: number): number {
  const f = (v: number) => (scale === "log" ? Math.log1p(v) : scale === "sqrt" ? Math.sqrt(v) : v);
  const t = hi === lo ? 1 : (f(w) - f(lo)) / (f(hi) - f(lo));
  return Math.round(min + clamp(t, 0, 1) * (max - min));
}

function View(p: ViewProps<Options>) {
  const { o, size: { width: w, height: h } } = p;
  const [cur, setCur] = useState(-1);
  const list = useMemo(() => terms(p.input.frames[0] as Frame | undefined, o), [p.input.frames, o.termField, o.weightField, o.limit]);
  if (!hasRoom(p.size)) return <div />;
  if (!list.length) return <div class="nbc nbc-empty" role="status" data-testid="viz-tagcloud">No terms to show.</div>;
  const lo = list[list.length - 1]!.weight, hi = list[0]!.weight, min = Math.max(12, o.minFont), max = Math.max(min, o.maxFont);
  const pick = (i: number) => p.emit({ type: "click", selection: selection(0, { term: list[i]!.term, weight: list[i]!.weight }, i) });
  const onKey = (e: KeyboardEvent, i: number) => {
    const go = (j: number) => { const n = clamp(j, 0, list.length - 1); setCur(n); (e.currentTarget as HTMLElement).parentElement?.parentElement?.querySelectorAll<HTMLElement>("button")[n]?.focus(); e.preventDefault(); };
    if (e.key === "ArrowRight" || e.key === "ArrowDown") go(i + 1); else if (e.key === "ArrowLeft" || e.key === "ArrowUp") go(i - 1); else if (e.key === "Home") go(0); else if (e.key === "End") go(list.length - 1);
  };
  return (
    <ul class="nbv-tags" data-testid="viz-tagcloud" aria-label={`Tag cloud of ${list.length} terms, largest ${list[0]!.term}`} style={{ width: `${w}px`, height: `${h}px` }}>
      {list.map((t, i) => (
        <li key={t.term}><button type="button" class="nbv-tag" data-testid="tag" tabIndex={cur === i || (cur < 0 && i === 0) ? 0 : -1} data-current={cur === i} title={`${t.term}: ${t.weight}`} aria-label={`${t.term}, ${t.weight}`}
          style={{ fontSize: `${fontSize(t.weight, lo, hi, o.scale, min, max)}px`, color: color(i) }} onFocus={() => setCur(i)} onKeyDown={(e) => onKey(e, i)} onClick={() => pick(i)}>{t.term}</button></li>
      ))}
    </ul>
  );
}
export default defineType<Options>({ defaults, view: View });
