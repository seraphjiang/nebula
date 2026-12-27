// The journey between the data pages (X25.12): where the person came from, so each page can offer "Back to <previous signal>" instead of the browser Back
// button, and the same Related links (Logs, Traces, Metrics) everywhere. Pure strings and sessionStorage, shared by the three extensions (they run in one
// tab and one document; ctx.storage is per extension, so it cannot carry a trail from one extension to the next). The trail survives a reload of the
// page, is dropped when the person arrives some other way (sidebar, palette, pasted link), and never holds more than a label and an in-app address.
import { markPivot } from "./links";

export type Signal = "logs" | "traces" | "metrics";
/** A page the person left by a pivot: a short label for the chip and the exact address that restores it. */
export interface Hop { signal: Signal; label: string; href: string }
const KEY = "nebula.journey", MAX = 5, FRESH_MS = 15000;
interface Journey { trail: Hop[]; pending?: { page: string; t: number }; here?: string }

/** Pages of one signal share a key: /traces and /traces/<id> are both "traces". */
export const pageOf = (path: string): string => "/" + (path.split("?")[0]!.split("/")[1] ?? "");
const SIGNAL: Record<string, Signal> = { "/explorer": "logs", "/traces": "traces", "/metrics": "metrics" };
export const signalOf = (path: string): Signal | undefined => SIGNAL[pageOf(path)];
/** R37-05: a hop is only ever an in-app path to one of the three signal pages (no scheme, no "//host", no backslash, no dot segments, no control characters). The trail lives in sessionStorage, which any extension can write. */
export const safeHref = (h: unknown): h is string => {
  if (typeof h !== "string" || h.length > 2500 || !/^\/(explorer|traces|metrics)(?:[/?]|$)/.test(h) || /[\\\u0000-\u001f\u007f]|\/\/|\/\.\.?(?:[/?]|$)/.test(h.split("?")[0]!)) return false;
  try { const u = new URL(h, "http://nebula.invalid"); return u.origin === "http://nebula.invalid" && SIGNAL[pageOf(u.pathname)] !== undefined; } catch { return false; }
};
const PAGE = { logs: "Logs", traces: "Traces", metrics: "Metrics" } as const;
/** A short readable name for where a hop leads, for the back chip: the page and the start of what it will run ("Logs: service:api"). Never the raw address. */
export function describeHref(h: string): string {
  if (!safeHref(h)) return "";
  const u = new URL(h, "http://nebula.invalid"), sig = SIGNAL[pageOf(u.pathname)]!;
  const q = u.searchParams.get("q") ?? u.searchParams.get("query") ?? u.searchParams.get("expr") ?? u.searchParams.get("service") ?? "";
  const id = u.pathname.split("/")[2] ?? "";
  const what = (q || (id ? "trace " + id : "")).replace(/[\u0000-\u001f\u007f]/g, " ").replace(/\s+/g, " ").trim();
  return what ? `${PAGE[sig]}: ${what.length > 40 ? what.slice(0, 39) + "…" : what}` : PAGE[sig];
}

function read(): Journey {
  try {
    const v = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as Journey | null;
    if (v && Array.isArray(v.trail)) return { ...v, trail: v.trail.filter((h) => h && safeHref(h.href) && SIGNAL[pageOf(h.href)] === h.signal && typeof h.label === "string").slice(-MAX) };
  } catch { /* storage blocked */ }
  return { trail: [] };
}
function write(j: Journey): void { try { sessionStorage.setItem(KEY, JSON.stringify(j)); } catch { /* the journey just starts again */ } }

/** The person pivots from `from` (the page they are on, as an address that restores it) to `link`: remember where they were, mark the arrival. */
export function pivot(from: Hop, link: string): void {
  const j = read();
  const last = j.trail[j.trail.length - 1];
  if (safeHref(from.href) && last?.href !== from.href) j.trail = [...j.trail, { ...from, label: from.label.slice(0, 48) }].slice(-MAX);
  j.pending = { page: pageOf(link), t: Date.now() };
  write(j);
  markPivot(link);
}

/** The hops behind the page at `path`, nearest last. Call when the page shows: an arrival by a pivot (or a back) keeps the trail, a reload keeps it, anything else drops it. */
export function trailAt(path: string): Hop[] {
  const j = read(), page = pageOf(path);
  if (j.pending && j.pending.page === page && Date.now() - j.pending.t < FRESH_MS) { write({ trail: j.trail, here: page }); return j.trail; }
  if (j.here === page) return j.trail;
  write({ trail: [], here: page });
  return [];
}

/** Go back to hop `i` of the trail: drops it and everything after it, marks the arrival (the page runs, as it did when the person left it). Returns the address. */
export function backTo(i: number): string | undefined {
  const j = read(), hop = j.trail[i];
  if (!hop || !safeHref(hop.href)) return undefined;
  write({ trail: j.trail.slice(0, i), pending: { page: pageOf(hop.href), t: Date.now() }, here: j.here });
  markPivot(hop.href);
  return hop.href;
}
export function clearTrail(): void { write({ trail: [] }); }

export interface RelatedItem { kind: Signal; label: string; href: string; go: () => void }
