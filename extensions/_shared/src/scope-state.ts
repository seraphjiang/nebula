// The page side of ctx.time (docs/INTERFACES.md 2c) for a data page that runs a query over a time range: which range applies (the shared one,
// the page's own after unlinking, or a one-page override from a share link, a saved query or the one automatic widening), and the widening.
// Metrics and Traces use it; the Explorer predates it and keeps the same rules inline (docs/EXPLORER.md).
import { resolveRange, type ExtensionContext } from "@nebula/sdk";
import type { Range } from "./timerange";

export const WIDE_RANGE: Range = { from: "now-24h", to: "now" };
export interface ScopeState { range: Range; linked: boolean; /** a range of this page only: a link, a saved query, the automatic widening */ override: Range | null; widened: { from: Range } | null }
export const validRange = (r: Range): boolean => { try { const a = resolveRange(r); return Date.parse(a.to) > Date.parse(a.from); } catch { return false; } };

/** `onTime` runs when the shared range changed under the page (it should run the query again if it has a result). `notify` after every state change. */
export function createScope(ctx: ExtensionContext, defaultRange: Range, hooks: { onTime(): void; notify(): void }) {
  const time = ctx.time;
  let st: ScopeState = { range: defaultRange, linked: true, override: null, widened: null };
  let local: Range | null = null; // a host without ctx.time: the page keeps the range itself
  const eff = (): Range => st.override ?? (time?.range as Range | undefined) ?? local ?? defaultRange;
  const put = (p: Partial<ScopeState>) => { st = { ...st, ...p }; st = { ...st, range: eff(), linked: time?.linked ?? true }; hooks.notify(); };
  const off = time?.subscribe((t) => { put({ override: null, widened: null, range: t.range as Range, linked: t.linked }); hooks.onTime(); });
  const api = {
    get: () => st,
    /** The range a query runs over right now. */
    range: eff,
    /** Take the current state (call once the page starts). */
    init() { put({}); },
    /** The page's natural range is only a default (used while nobody has chosen one). Call it when the page is shown, not when a command or another route starts the extension. */
    useDefault() { time?.setDefault(defaultRange); put({}); },
    /** Choose a range: shared while linked, this page's own after unlinking. Throws when invalid. */
    set(r: Range) {
      if (!validRange(r)) throw new Error("invalid time range: use now-1h style times or RFC 3339, from before to");
      st = { ...st, override: null, widened: null };
      if (time) time.set(r); else local = r;
      put({}); hooks.onTime(); // also when the range itself did not change: an override or a widening was dropped
    },
    setLinked(linked: boolean) { if (!time) return; if (linked) time.link(); else time.unlink(); put({ override: null }); },
    /** A range of this page only (a share link, a saved query). */
    override(r: Range) { put({ override: r, widened: null }); },
    /** The one automatic widening of an empty first result: this page only, with the way back. */
    widen(from: Range) { put({ widened: { from }, override: WIDE_RANGE }); },
    undoWiden() { const w = st.widened; if (w) { st = { ...st, widened: null, override: null }; api.set(w.from); } },
    dispose() { off?.dispose(); },
  };
  return api;
}
export type Scope = ReturnType<typeof createScope>;
