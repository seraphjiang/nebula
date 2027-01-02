// R196-02: navigation entries come from manifests and from extension code (ctx.ui.registerNav). The registry checks types at registration, but the
// list the sidebar sorts and matches must not depend on that alone: one entry with a Symbol route or order would make every later route() throw.
// Each entry is checked in its own try/catch; a bad one is left out and named once (not once per render).
export interface NavLike { id: string; title: string; route: string; order?: number; ext: string }

const reported = new Set<string>();
/** Log a failing entry one time per (extension, id, reason). */
export function reportOnce(ext: unknown, id: unknown, why: string, log: (m: string) => void = (m) => console.error(m)): void {
  let k: string;
  try { k = `${String(ext)}\u0000${String(id)}\u0000${why}`; } catch { k = "?\u0000?\u0000" + why; }
  if (reported.has(k)) return;
  reported.add(k);
  let name: string; try { name = `${String(ext)}:${String(id)}`; } catch { name = "an entry"; }
  log(`[nebula] navigation entry ${name} was left out: ${why}`);
}
export const _resetReported = () => reported.clear();

export const NAV_MAX_PER_EXT = 24, NAV_MAX_TITLE = 120, NAV_MAX_SECTION = 60, NAV_MAX_ROUTE = 200, NAV_MAX_ID = 64;
const clip = (v: string, n: number) => (v.length > n ? v.slice(0, n - 1) + "…" : v);
/** R200-01/02: the text the top bar shows for a page title. Anything that is not a string gives "" (a Symbol, a vnode, a Proxy never throws here); control and bidi characters are
 * removed so a runtime title cannot reorder the bar; the length is capped. */
export function chromeTitle(x: unknown, max = NAV_MAX_TITLE): string {
  if (typeof x !== "string") return "";
  // R201-05: an allow list in spirit: control, format (bidi, soft hyphen, tags, ALM), unassigned, private use and line separators go, and so do the blank looking fillers and variation selectors
  return x.slice(0, max * 4).replace(/[\p{Cc}\p{Cf}\p{Cn}\p{Co}\p{Zl}\p{Zp}\u115f\u1160\u3164\uffa0\u2800\u034f\u17b4\u17b5\ufe00-\ufe0f\u{e0100}-\u{e01ef}]/gu, "").trim().slice(0, max);
}
/** A copy with a long title or section clipped (the original object is not touched). */
function clipNav<T extends NavLike>(n: T): T {
  const clean = chromeTitle(n.title, NAV_MAX_TITLE * 2); // R201-05: cleaned once here, so every surface that draws a nav title (the sidebar, its tooltip and aria-label included) gets clean text
  if (clean !== n.title) n = { ...n, title: clean || n.id };
  const sec = (n as { section?: unknown }).section;
  const longSec = typeof sec === "string" && sec.length > NAV_MAX_SECTION;
  if (n.title.length <= NAV_MAX_TITLE && !longSec) return n;
  return { ...n, title: clip(n.title, NAV_MAX_TITLE), ...(longSec ? { section: clip(sec as string, NAV_MAX_SECTION) } : {}) };
}

/** The entries that can be listed safely (de-duplicated by extension and id first, then capped; string id, title, route starting with a slash and ext; finite order or none), each checked on its own. */
export function usableNav<T extends NavLike>(list: readonly T[], log?: (m: string) => void): T[] {
  const out: T[] = [];
  const perExt = new Map<string, number>();
  const seen = new Set<string>(); // R198-02: (extension, id) pairs already listed; the first one wins (the manifest entry comes before the registered one)
  for (const n of list) {
    try {
      if (typeof n.id !== "string" || typeof n.ext !== "string") { reportOnce(n.ext, n.id, "id and extension must be strings", log); continue; }
      if (typeof n.title !== "string") { reportOnce(n.ext, n.id, "title must be a string", log); continue; }
      if (typeof n.route !== "string" || !n.route.startsWith("/")) { reportOnce(n.ext, n.id, "route must be a string that starts with /", log); continue; }
      if (n.order !== undefined && (typeof n.order !== "number" || !Number.isFinite(n.order))) { reportOnce(n.ext, n.id, "order must be a finite number", log); continue; }
      // R197-01: second line behind the manifest caps (schema and manifest.Parse): at most NAV_MAX_PER_EXT entries per extension, a route over the cap is skipped, a long title or section is clipped.
      if (n.route.length > NAV_MAX_ROUTE || n.id.length > NAV_MAX_ID) { reportOnce(n.ext, n.id, "id or route is too long", log); continue; }
      const key = n.ext + "\u0000" + n.id;
      if (seen.has(key)) continue; // R198-02: a duplicate is not an entry, so it is not counted against the cap
      const c = (perExt.get(n.ext) ?? 0) + 1; perExt.set(n.ext, c);
      if (c > NAV_MAX_PER_EXT) { reportOnce(n.ext, "*", `more than ${NAV_MAX_PER_EXT} navigation entries; the rest are left out`, log); continue; }
      seen.add(key);
      out.push(clipNav(n));
    } catch (e) { reportOnce("?", "?", "could not be read: " + String((e as Error)?.message ?? e), log); }
  }
  return out;
}

/** The nav order: by `order` (default 100), then title. Entries are already checked; a comparison that still fails counts as equal, so the sort never throws. */
export function sortNav<T extends NavLike>(list: readonly T[]): T[] {
  return [...list].sort((a, b) => { try { return (a.order ?? 100) - (b.order ?? 100) || a.title.localeCompare(b.title); } catch { return 0; } });
}

/** The nav route that owns `path`: the longest matching prefix. A route that cannot be compared is skipped (and named once). */
export function ownerRouteOf(routes: readonly unknown[], path: string, isHere: (route: string, path: string) => boolean): string | undefined {
  const hits: string[] = [];
  for (const r of ["/", ...routes]) {
    try { if (typeof r === "string" && isHere(r, path)) hits.push(r); else if (typeof r !== "string") reportOnce("?", "route", "a route that is not a string was skipped"); }
    catch (e) { reportOnce("?", "route", "could not be matched: " + String((e as Error)?.message ?? e)); }
  }
  return hits.sort((a, b) => b.length - a.length)[0];
}
