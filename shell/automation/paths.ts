/** App-internal paths only: absolute, no scheme-relative form, no traversal, no control characters or backslashes. */
export function isSafePath(p: unknown): p is string {
  return typeof p === "string" && p.length <= 512 && p.startsWith("/") && !p.startsWith("//") && !/[\\\u0000-\u001f\u007f]/.test(p) && !/(^|\/)\.\.?(\/|\?|#|$)/.test(p);
}
