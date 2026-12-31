/** No `.` or `..` segment (also written %2e) and no backslash: the browser collapses dot segments, so such a path can turn into `//host` or leave the app's base (R165-01). */
export const dotFree = (p: string): boolean => !/(^|\/)(\.|%2e){1,2}(\/|\?|#|\\|$)/i.test(p) && !p.includes("\\");
/** App-internal paths only: absolute, no scheme-relative form, no traversal, no control characters or backslashes. */
export function isSafePath(p: unknown): p is string {
  return typeof p === "string" && p.length <= 512 && p.startsWith("/") && !p.startsWith("//") && !/[\u0000-\u001f\u007f]/.test(p) && dotFree(p);
}
