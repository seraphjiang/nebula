// Links between the data pages (logs, metrics, traces). Pure strings: the pages navigate with ctx.ui.navigate, never with a raw assignment.
export interface LinkRange { from: string; to: string }

/** Field names that carry a service name in OpenTelemetry-shaped logs and spans. */
const SERVICE_KEYS = ["service", "service.name", "service_name", "ServiceName", "serviceName"];
const SERVICE_RE = /^[\w.\- /:]{1,128}$/;
export const validService = (v: unknown): v is string => typeof v === "string" && SERVICE_RE.test(v);
export function serviceOf(row: Record<string, unknown>): string | undefined {
  for (const k of SERVICE_KEYS) { const v = row[k]; if (validService(v)) return v; }
  return undefined;
}
/** The Metrics page with a request-rate query for one service over a time range. The label value is escaped, never concatenated raw. */
export function metricsLink(service: string, range: LinkRange): string {
  const lit = service.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  const p = new URLSearchParams({ q: `sum by (service) (rate(http_requests_total{service="${lit}"}[5m]))`, from: range.from, to: range.to });
  return `/metrics?${p}`;
}
/** The Traces page filtered to one service (it reads `service` from the address). */
export const tracesLink = (service: string, range?: LinkRange) => `/traces?${new URLSearchParams({ service, ...(range ? { from: range.from, to: range.to } : {}) })}`;
