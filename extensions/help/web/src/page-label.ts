/** R54-08: the name of the page the person came from may appear in help copy only when it is a label the shell itself shows
 *  (a navigation entry title). Text taken from the address (`?page=`, `?from=`) is never shown as typed. */
export type KnownPage = { title: string; route: string };

/** The label to show, or "" for a generic sentence. `page` must equal a known title exactly; a `from` path is shown only
 *  as the title of the navigation entry whose route owns it. */
export function pageLabel(page: string | undefined, from: string | undefined, known: readonly KnownPage[]): string {
  if (page) {
    const hit = known.find((k) => k.title === page);
    if (hit) return hit.title;
  }
  if (from) {
    const path = from.split(/[?#]/)[0]!;
    const owner = known.filter((k) => k.route === path || (k.route !== "/" && path.startsWith(k.route + "/"))).sort((a, b) => b.route.length - a.route.length)[0];
    if (owner) return owner.title;
  }
  return "";
}

/** The shell's navigation entries as drawn in the page (anchors `.nb-nav-item`, title in aria-label, href = base + route). */
export function navPages(doc: Document, base: string): KnownPage[] {
  const out: KnownPage[] = [];
  for (const a of Array.from(doc.querySelectorAll<HTMLAnchorElement>("a.nb-nav-item"))) {
    const title = (a.getAttribute("aria-label") ?? "").trim();
    let path = a.getAttribute("href") ?? "";
    if (base && path.startsWith(base)) path = path.slice(base.length);
    if (title && path.startsWith("/")) out.push({ title, route: path.split(/[?#]/)[0]! });
  }
  return out;
}
