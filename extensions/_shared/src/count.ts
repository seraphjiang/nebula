// "1 error", "2 errors" (X25.29) and text cut with an ellipsis. Pure.
// `many` is only needed for irregular plurals ("series" stays "series": pass it).
/** The count and its noun in the right number: `plural(1, "error")` is "1 error", `plural(0, "error")` is "0 errors". */
export function plural(n: number, one: string, many = one + "s"): string {
  return `${n} ${n === 1 ? one : many}`;
}

/** The text cut to `max` characters with an ellipsis at the end (pure; SVG text cannot be cut by CSS). */
export function clip(text: string, max: number): string { return text.length <= max ? text : max <= 1 ? "\u2026" : text.slice(0, max - 1).trimEnd() + "\u2026"; }
