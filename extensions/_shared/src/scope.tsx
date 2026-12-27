// The scope bar pieces the data pages (Explorer, Metrics, Traces) share: the Shared range / Own range switch, the first-run banner, the
// "widened once" note, the options button and the page title. Presentation only; the range itself lives in ctx.time (docs/INTERFACES.md 2c).
import type { ComponentChildren } from "preact";
import { rangeLabel } from "@nebula/ui/data";
import type { Range } from "./timerange";

/** "last 15 minutes" reads as "the last 15 minutes" in a sentence. */
export const the = (l: string) => (/^last /i.test(l) ? "the " + l.toLowerCase() : l.toLowerCase());
export const theRange = (r: Range) => the(rangeLabel(r));

/** "Shared range" (the range follows you across pages) or "Own range" (this page keeps its own). */
export function RangeLinkToggle({ linked, onChange }: { linked: boolean; onChange: (linked: boolean) => void }) {
  return (
    <button type="button" class="sc-btn sc-link" data-testid="range-link" aria-pressed={!linked} onClick={() => onChange(!linked)}
      title={linked ? "This range is shared with other pages. Choose to keep a range of its own for this page." : "This page keeps its own range. Choose to follow the shared range again."}>{linked ? "Shared range" : "Own range"}</button>
  );
}
export function OptionsButton({ open, onToggle }: { open: boolean; onToggle: () => void }) {
  return <button type="button" class="sc-btn sc-opt" data-testid="options" aria-expanded={open} onClick={onToggle}>Options</button>;
}
export const PageTitle = ({ children }: { children: ComponentChildren }) => <h1 class="sc-h1">{children}</h1>;

/** The first-run banner (shown once, remembered by the page) and the one automatic widening, with the way back. */
export function ScopeNotes({ banner, widened, range, onDismiss, onUndo }: { banner: ComponentChildren | null; widened: { from: Range } | null; range: Range; onDismiss: () => void; onUndo: () => void }) {
  return (
    <>
      {banner && <p class="sc-banner" data-testid="defaults-banner">{banner}<button type="button" class="sc-btn" data-testid="dismiss-banner" onClick={onDismiss}>Got it</button></p>}
      {widened && (
        <p class="sc-banner" data-testid="widened-note">Nothing arrived in {theRange(widened.from)}, so this shows {theRange(range)}.
          <button type="button" class="sc-btn" data-testid="widen-undo" onClick={onUndo}>Back to {theRange(widened.from)}</button></p>
      )}
    </>
  );
}
