// ctx.time: the shared time range, a small core host service (X24.0). A platform primitive like the theme: the shell owns ONE range
// per session; an extension opts in by using it (there is no shell UI for time) and a page can unlink to keep its own range.
// The picker itself is the kit component (`RangePicker` in @nebula/ui/data); this module only holds and validates the value.

export interface TimeRange {
  /** RFC 3339 or relative: now, now-15m (units s m h d w). */
  from: string;
  to: string;
}
export interface ResolvedRange { from: number; to: number }

/** The range a fresh session starts with, until a page or the person chooses one. */
export const DEFAULT_TIME_RANGE: Readonly<TimeRange> = Object.freeze({ from: "now-1h", to: "now" });

const UNIT: Record<string, number> = { s: 1e3, m: 6e4, h: 36e5, d: 864e5, w: 6048e5 };
const parseTime = (v: string, now: number): number | null => {
  const t = v.trim();
  const m = /^now(?:-(\d{1,6})([smhdw]))?$/.exec(t);
  if (m) return m[1] ? now - Number(m[1]) * UNIT[m[2]!]! : now;
  if (!/^\d{4}-\d\d-\d\dT\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)$/.test(t)) return null;
  const ms = Date.parse(t);
  return Number.isFinite(ms) ? ms : null;
};
/** Resolve a range to epoch milliseconds, or null when a time is malformed or from is not before to. */
export function resolveTimeRange(r: TimeRange, now = Date.now()): ResolvedRange | null {
  if (!r || typeof r.from !== "string" || typeof r.to !== "string") return null;
  const from = parseTime(r.from, now), to = parseTime(r.to, now);
  return from === null || to === null || from >= to ? null : { from, to };
}

export interface TimeApi {
  /** The range this page uses: the shared one while linked, its own after unlink(). A copy; never mutate it. */
  readonly range: Readonly<TimeRange>;
  /** True while the page follows the shared range. */
  readonly linked: boolean;
  /** Choose a range. Linked: it becomes the shared range for every linked page. Unlinked: only this page changes. Throws on an invalid range. */
  set(range: TimeRange): void;
  /** Start from the shared range but stop following it: later shared changes do not reach this page, and set() stays local. */
  unlink(): void;
  /** Follow the shared range again (this page's own range is dropped). */
  link(): void;
  /** Only when nobody has chosen a range yet in this session (and none was remembered): use `range` as the starting value, for a page whose natural default differs (Logs: 15 minutes). Never marks the range as chosen. */
  setDefault(range: TimeRange): void;
  /** Epoch milliseconds for a range (default: this page's), or null when invalid. */
  resolve(range?: TimeRange): ResolvedRange | null;
  /** Called after range or linked changes. */
  subscribe(fn: (state: { range: Readonly<TimeRange>; linked: boolean }) => void): { dispose(): void };
}

/** Where the shell remembers the shared range (per tenant and user). Absent or failing storage just means "not remembered". */
export interface TimePersist { load(): TimeRange | null; save(range: TimeRange): void }

export interface TimeService {
  readonly range: Readonly<TimeRange>;
  /** Has a range been chosen or remembered (a default does not count)? */
  readonly chosen: boolean;
  set(range: TimeRange): void;
  setDefault(range: TimeRange): void;
  subscribe(fn: () => void): { dispose(): void };
  /** A page's handle. Disposing it drops its subscriptions. */
  handle(): { api: TimeApi; dispose(): void };
}

const copy = (r: TimeRange): Readonly<TimeRange> => Object.freeze({ from: r.from, to: r.to });
const check = (r: TimeRange): TimeRange => {
  if (!resolveTimeRange(r)) throw new Error("ctx.time: invalid time range, use now-15m style times or RFC 3339 with from before to");
  return { from: r.from.trim(), to: r.to.trim() };
};

export function newTimeService(persist?: TimePersist): TimeService {
  let range: Readonly<TimeRange> = copy(DEFAULT_TIME_RANGE);
  let chosen = false;
  const subs = new Set<() => void>();
  try {
    const saved = persist?.load();
    if (saved && resolveTimeRange(saved)) { range = copy(saved); chosen = true; }
  } catch { /* not remembered */ }
  const emit = () => { for (const f of [...subs]) { try { f(); } catch (e) { console.error("[nebula] time listener failed", e); } } };
  const svc: TimeService = {
    get range() { return range; },
    get chosen() { return chosen; },
    set(r) {
      const v = check(r);
      chosen = true;
      if (v.from === range.from && v.to === range.to) return;
      range = copy(v);
      try { persist?.save(v); } catch { /* not remembered */ }
      emit();
    },
    setDefault(r) {
      if (chosen) return;
      const v = check(r);
      if (v.from === range.from && v.to === range.to) return;
      range = copy(v); emit();
    },
    subscribe(fn) { subs.add(fn); return { dispose: () => void subs.delete(fn) }; },
    handle() {
      let own: Readonly<TimeRange> | null = null; // non-null = unlinked
      const mine = new Set<(s: { range: Readonly<TimeRange>; linked: boolean }) => void>();
      const state = () => ({ range: own ?? range, linked: own === null });
      const tell = () => { for (const f of [...mine]) { try { f(state()); } catch (e) { console.error("[nebula] time listener failed", e); } } };
      const off = svc.subscribe(() => { if (own === null) tell(); });
      const api: TimeApi = {
        get range() { return own ?? range; },
        get linked() { return own === null; },
        set(r) { if (own === null) svc.set(r); else { own = copy(check(r)); tell(); } },
        unlink() { if (own !== null) return; own = range; tell(); },
        link() { if (own === null) return; own = null; tell(); },
        setDefault(r) { if (own === null) svc.setDefault(r); },
        resolve(r) { return resolveTimeRange(r ?? own ?? range); },
        subscribe(fn) { mine.add(fn); return { dispose: () => void mine.delete(fn) }; },
      };
      return { api, dispose() { off.dispose(); mine.clear(); } };
    },
  };
  return svc;
}
