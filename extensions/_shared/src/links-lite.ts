// The two address builders that need nothing else (X25.dr-2): pages that only link to Traces or Explorer import these, not links.ts, which pulls in the metrics query builder.
export interface LinkRange { from: string; to: string }
/** The Traces page filtered to one service (it reads `service` from the address). */
export const tracesLink = (service: string, range?: LinkRange) => `/traces?${new URLSearchParams({ service, ...(range ? { from: range.from, to: range.to } : {}) })}`;

/** The Explorer with a plain search for one service (`service:payment`, quoted when it has spaces) over a time range. No language is sent: the page infers the search mode. */
export function logsLink(service: string, range?: LinkRange): string {
  const text = /^[\w.\-]+$/.test(service) ? `service:${service}` : `service:"${service}"`;
  return `/explorer?${new URLSearchParams({ q: text, ...(range ? { from: range.from, to: range.to } : {}) })}`;
}

