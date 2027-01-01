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

/** A plain nav route: a leading slash, segments of letters, digits and `._~:*{}-`, no dot segment. */
export function routeClean(r: string): boolean {
  if (!r.startsWith("/")) return false;
  return r.split("/").every((s) => s !== "." && s !== ".." && /^[A-Za-z0-9._~:*{}-]*$/.test(s));
}

/** Whether a canonical route is `base` or below it. */
export function routeUnder(route: string, base: string): boolean {
  return base === "/" || route === base || route.startsWith(base + "/");
}
