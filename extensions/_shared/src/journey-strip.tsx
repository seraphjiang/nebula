// The Related strip and the trail chip, drawn the same on Explorer, Metrics and Traces (X25.12). Presentation only: the page gives it addresses and callbacks.
import { useMemo } from "preact/hooks";
import { Icon } from "@nebula/ui";
import { backTo, describeHref, trailAt, type Hop, type RelatedItem } from "./journey";

const NAME = { logs: "Logs", traces: "Traces", metrics: "Metrics" } as const;
/** The destination in words, unless the label already says it. */
const dest = (h: Hop) => { const d = describeHref(h.href); return d && d !== h.label && !h.label.includes(d) ? d : ""; };
const plain = (e: MouseEvent) => !(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0);

/** `Related  Logs  Traces  Metrics` (what this page can open about the same service or trace) and, after a pivot, `Back to <previous>` plus the earlier hops. */
export function JourneyStrip({ path, related, navigate, hint, part = "both" }: { path: string; related: RelatedItem[]; navigate: (href: string) => void; hint?: string; /** "back" or "related" draws one half (a page may place them apart) */ part?: "both" | "back" | "related" }) {
  const trail = useMemo(() => trailAt(path), [path]);
  const last = trail[trail.length - 1];
  const back = (i: number) => { const h = backTo(i); if (h) navigate(h); };
  const showBack = part !== "related" && !!last, showRel = part !== "back" && related.length > 0;
  if (!showBack && !showRel) return null;
  return (
    <div class="jr" data-testid="journey" data-part={part}>
      {showBack && last && (
        <nav class="jr-back" aria-label="Where you came from">
          <button type="button" class="jr-chip" data-testid="back-chip" title={`Return to ${describeHref(last.href)} as you left it`} onClick={() => back(trail.length - 1)}><Icon name="chevron-left" size={14} /> Back to {last.label}{dest(last) && <span class="jr-dest" data-testid="back-dest"> ({dest(last)})</span>}</button>
          {trail.slice(0, -1).map((h: Hop, i) => <button key={i} type="button" class="jr-hop" data-testid={`back-hop-${NAME[h.signal].toLowerCase()}`} title={`Return to ${describeHref(h.href)}`} onClick={() => back(i)}>{NAME[h.signal]}</button>)}
        </nav>
      )}
      {showRel && (
        <nav class="jr-rel" aria-label="Related" data-testid="related">
          <span class="jr-k">Related</span>
          {related.map((r) => <a key={r.kind} class="jr-link" href={r.href} data-testid={`related-${r.kind}`} onClick={(e) => { if (!plain(e)) return; e.preventDefault(); r.go(); }}>{r.label}</a>)}
          {hint && <span class="jr-hint nb-hint">{hint}</span>}
        </nav>
      )}
    </div>
  );
}
