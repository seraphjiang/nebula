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

/** The entries that can be listed safely (string id, title, route starting with a slash and ext; finite order or none), each checked on its own. */
export function usableNav<T extends NavLike>(list: readonly T[], log?: (m: string) => void): T[] {
  const out: T[] = [];
  for (const n of list) {
    try {
      if (typeof n.id !== "string" || typeof n.ext !== "string") { reportOnce(n.ext, n.id, "id and extension must be strings", log); continue; }
      if (typeof n.title !== "string") { reportOnce(n.ext, n.id, "title must be a string", log); continue; }
      if (typeof n.route !== "string" || !n.route.startsWith("/")) { reportOnce(n.ext, n.id, "route must be a string that starts with /", log); continue; }
      if (n.order !== undefined && (typeof n.order !== "number" || !Number.isFinite(n.order))) { reportOnce(n.ext, n.id, "order must be a finite number", log); continue; }
      out.push(n);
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
