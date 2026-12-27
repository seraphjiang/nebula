/** User-facing text without developer detail: sentences that name an API path ("POST /v1/query/analyze checks ...") are dropped. */
export function plain(text: string | undefined): string {
  if (!text) return "";
  return text.split(/(?<=[.!?])\s+/).filter((t) => !/^\s*(GET|POST|PUT|PATCH|DELETE) \//.test(t)).join(" ").trim();
}
