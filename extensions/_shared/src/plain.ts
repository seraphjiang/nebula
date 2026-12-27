/** User-facing text without developer detail: sentences that name an API path ("POST /v1/query/analyze checks ...") are dropped. */
export function plain(text: string | undefined): string {
  if (!text) return "";
  // split after sentence punctuation without a lookbehind (Safari before 16.4 fails to parse the whole bundle on one): the capture keeps the mark
  const parts = text.split(/([.!?])\s+/), sentences: string[] = [];
  for (let i = 0; i < parts.length; i += 2) sentences.push(parts[i] + (parts[i + 1] ?? ""));
  return sentences.filter((t) => !/^\s*(GET|POST|PUT|PATCH|DELETE) \//.test(t)).join(" ").trim();
}
