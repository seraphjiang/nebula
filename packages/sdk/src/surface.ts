// R185-01/02: the two comparisons that decide whether one extension's command id or page route is another's. The Go twin is core/server/manifest/surface.go; both
// are tested against one table (core/server/manifest/testdata/surface-canon.json) so the server and the shell cannot disagree.

/** The one form a page route is compared in: empty segments and the trailing slash dropped, every `:name` segment made `:`, ASCII lower case. */
export function canonRoute(r: string): string {
  const out: string[] = [];
  for (let s of r.split("/")) {
    if (s === "") continue;
    if (s[0] === ":" && s.length > 1) s = ":";
    out.push(s.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) + 32)));
  }
  return "/" + out.join("/");
}

/** `acme.rep` owns `acme.rep` and `acme.rep.x`, never `acme.reports.x`. */
export function inNamespace(extId: string, key: string): boolean {
  return key === extId || key.startsWith(extId + ".");
}

/** A plain nav route: a leading slash, segments of letters, digits and `._~:-`, no dot segment. */
export function routeClean(r: string): boolean {
  if (!r.startsWith("/")) return false;
  return r.split("/").every((s) => s !== "." && s !== ".." && /^[A-Za-z0-9._~:-]*$/.test(s));
}

/** Whether a canonical route is `base` or below it. */
export function routeUnder(route: string, base: string): boolean {
  return route === base || route.startsWith(base + "/"); // the root is its own address only (R186-02)
}

/** Whether two canonical routes can answer the same address: over the shorter one each segment is equal or a `:` parameter (the same page, parent and child, a literal under a parameter). */
export function routesOverlap(a: string, b: string): boolean {
  if (a === "/" || b === "/") return a === b;
  const x = a.split("/").slice(1), y = b.split("/").slice(1);
  return x.slice(0, y.length).every((s, i) => s === y[i] || s === ":" || y[i] === ":");
}

/** The longest id of `ids` that `key` is in the namespace of ("" when none): the most specific extension id owns a key (R186-03). */
export function ownerOf(key: string, ids: readonly string[]): string {
  let best = "";
  for (const i of ids) if (inNamespace(i, key) && i.length > best.length) best = i;
  return best;
}

/** R187-01: the ids the manifest declares that no other extension's manifest declares too: an id two extensions both declare trusts neither of them. */
export const exclusive = (mine: readonly string[], others: readonly (readonly string[])[]): string[] => mine.filter((n) => !others.some((o) => o.includes(n)));

/** Whether an id lies in a namespace the platform keeps (`nebula`, `core`, or under `nebula.` / `core.`); the Go twin is manifest.ReservedNamespace (R188-01). One trim rule on both sides: Unicode white space plus U+0085 and U+FEFF, so a value wrapped in either is still reserved (R189-01). */
export const reservedNamespace = (id: string): boolean => /^(nebula|core)(\.|$)/.test(id.replace(/^[\s\u0085\ufeff]+|[\s\u0085\ufeff]+$/g, "").replace(/\.+$/, "").replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) + 32)));
