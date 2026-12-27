// Links between the data pages (logs, metrics, traces). Pure strings: the pages navigate with ctx.ui.navigate, never with a raw assignment.
import { compileBuilder, groupLabel, templatesFor } from "../../metrics/web/src/builder";
export interface LinkRange { from: string; to: string }

/** Field names that carry a service name in OpenTelemetry-shaped logs and spans. */
const SERVICE_KEYS = ["service", "service.name", "service_name", "ServiceName", "serviceName"];
const SERVICE_RE = /^[\w.\- /:]{1,128}$/;
export const validService = (v: unknown): v is string => typeof v === "string" && SERVICE_RE.test(v);
export function serviceOf(row: Record<string, unknown>): string | undefined {
  for (const k of SERVICE_KEYS) { const v = row[k]; if (validService(v)) return v; }
  return undefined;
}
/** What a Prometheus datasource reports about itself (metric names and label names), as the Metrics page reads them. */
export interface MetricNames { datasourceId?: string; metrics: string[]; labels: string[] }
/**
 * The Metrics page with a query for one service over a time range. The metric and the service label come from the names the datasource reports
 * (the request-rate template of the Metrics first-open logic, grouped by its service-like label); with no names known it is that logic's own
 * fallback, the targets that are up, filtered by the label `service`. The label value is escaped by the builder (backslash, quote, newline),
 * never concatenated raw. The text is exactly the builder's shape, so the Metrics page reads it back as a builder.
 */
export function metricsLink(service: string, range: LinkRange, names?: MetricNames): string {
  const tpl = templatesFor(names?.metrics ?? [], names?.labels ?? []);
  const base = (tpl.find((t) => t.id === "request-rate") ?? tpl[0])!.builder;
  const label = groupLabel(names?.labels ?? [])[0] ?? "service";
  const text = compileBuilder({ ...base, filters: [{ label, op: "=", value: service }] });
  const p = new URLSearchParams({ q: text, from: range.from, to: range.to });
  if (names?.datasourceId) p.set("ds", names.datasourceId);
  return `/metrics?${p}`;
}
/** The Traces page filtered to one service (it reads `service` from the address). */
export const tracesLink = (service: string, range?: LinkRange) => `/traces?${new URLSearchParams({ service, ...(range ? { from: range.from, to: range.to } : {}) })}`;

/** The Explorer with a plain search for one service (`service:payment`, quoted when it has spaces) over a time range. No language is sent: the page infers the search mode. */
export function logsLink(service: string, range?: LinkRange): string {
  const text = /^[\w.\-]+$/.test(service) ? `service:${service}` : `service:"${service}"`;
  return `/explorer?${new URLSearchParams({ q: text, ...(range ? { from: range.from, to: range.to } : {}) })}`;
}

// A link must never run a query by itself (a shared or hostile link only fills the form). A pivot made by the person inside the app is different:
// the page they come from leaves a short-lived one-shot mark in this tab's sessionStorage, bound to a hash of the exact destination (path plus
// canonical query). The page they arrive on runs only if the arriving address hashes the same. Any arrival consumes the mark, match or not, so a
// different or pasted link opened within the window fills the form and waits for Run.
const PIVOT_KEY = "nebula.pivot";
type PivotTarget = "metrics" | "traces" | "explorer";
function hashOf(target: PivotTarget, q: URLSearchParams): string {
  const canon = target + "?" + [...q.entries()].map(([k, v]) => `${k}=${v}`).sort().join("&");
  let h = 2166136261;
  for (let i = 0; i < canon.length; i++) { h ^= canon.charCodeAt(i); h = Math.imul(h, 16777619) >>> 0; }
  return `${canon.length}.${h.toString(36)}`;
}
/** Mark the pivot to `link` (a `/metrics?...`, `/traces?...` or `/explorer?...` address from metricsLink, tracesLink or logsLink) just before navigating to it. */
export function markPivot(link: string): void {
  try {
    const u = new URL(link, "http://x.invalid");
    const target = u.pathname.replace(/^\//, "") as PivotTarget;
    if (target !== "metrics" && target !== "traces" && target !== "explorer") return;
    sessionStorage.setItem(PIVOT_KEY, JSON.stringify({ target, h: hashOf(target, u.searchParams), t: Date.now() }));
  } catch { /* storage blocked: the pivot just waits for Run */ }
}
/** Called on every arrival at `target` with the arriving query. Consumes the mark; true only when it was fresh and made for exactly this address. */
export function takePivot(target: PivotTarget, query: URLSearchParams): boolean {
  try {
    const v = JSON.parse(sessionStorage.getItem(PIVOT_KEY) ?? "null") as { target?: string; h?: string; t?: number } | null;
    sessionStorage.removeItem(PIVOT_KEY);
    return !!v && v.target === target && v.h === hashOf(target, query) && typeof v.t === "number" && Date.now() - v.t < 15000;
  } catch { return false; }
}
