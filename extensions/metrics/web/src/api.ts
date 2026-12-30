// Calls to the platform used by both the page and the agent tool. Everything goes through ctx (permissions, tenant and audit are the server's).
import { failedRequest, humanError } from "../../../_shared/src/plain";
import type { ExtensionContext, Frame } from "@nebula/sdk";
import type { Mode, Range } from "./logic";
import { errMessage } from "./logic";

type Json = Record<string, unknown>;
export interface Ds { id: string; name: string; type: string; default?: boolean; queryLanguages?: string[] }
export interface PromResult { frames: Frame[]; warnings: string[]; ms: number; executed?: string; truncated: boolean }

export function makeCall(ctx: ExtensionContext) {
  return async <T,>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, signal, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json | undefined;
    try { j = (await r.json()) as Json; } catch { /* not json */ }
    if (!r.ok) throw failedRequest(r, j);
    return j as T;
  };
}

/** Prometheus datasources: any datasource that takes PromQL. */
export async function listProm(ctx: ExtensionContext): Promise<Ds[]> {
  const list = (await ctx.data.listDatasources()) as Ds[];
  return list.filter((d) => d.type === "prometheus" || (d.queryLanguages ?? []).includes("promql"));
}
export const findDs = (list: Ds[], v?: string): Ds | undefined => (v ? list.find((d) => d.id === v || d.name === v) : list.find((d) => d.default) ?? list[0]);

/** Run PromQL through POST /v1/query. A range query needs `range`; an instant one is evaluated at the end of it. */
export async function runPromql(ctx: ExtensionContext, p: { datasource: string; expr: string; mode: Mode; range: Range; step?: string; maxRows?: number; signal?: AbortSignal }): Promise<PromResult> {
  const call = makeCall(ctx), t0 = performance.now();
  const body: Json = { datasource: p.datasource, language: "promql", text: p.expr, mode: p.mode, timeRange: p.range };
  if (p.step && p.mode === "range") body.step = p.step;
  if (p.maxRows) body.maxRows = p.maxRows;
  const r = await call<{ frames: Frame[]; warnings?: string[] }>("POST", "/v1/query", body, p.signal);
  const frames = r.frames ?? [];
  const meta = frames[0]?.meta as { executedQuery?: string; truncated?: boolean } | undefined;
  return { frames, warnings: r.warnings ?? [], ms: Math.round(performance.now() - t0), executed: meta?.executedQuery, truncated: frames.some((f) => (f.meta as { truncated?: boolean } | undefined)?.truncated) };
}

/** Metric names and label names of a datasource, through the datasource's own query API (labelValues of __name__, labels). */
export async function loadNames(ctx: ExtensionContext, ds: string, signal?: AbortSignal): Promise<{ metrics: string[]; labels: string[]; note: string }> {
  const col = (f: Frame | undefined) => ((f?.values[0] ?? []) as unknown[]).map(String);
  const [m, l] = await Promise.allSettled([
    ctx.data.query(ds, { query: { type: "labelValues", label: "__name__" }, maxRows: 5000, signal }),
    ctx.data.query(ds, { query: { type: "labels" }, maxRows: 500, signal }),
  ]);
  const note = m.status === "rejected" && l.status === "rejected" ? "Metric and label names are not available: " + humanError(m.reason).summary.replace(/^./, (c) => c.toLowerCase()) /* X25.p18-2: the plain sentence, not the raw rate-limit text */ : "";
  return { metrics: m.status === "fulfilled" ? col(m.value.frames[0]) : [], labels: l.status === "fulfilled" ? col(l.value.frames[0]).filter((x) => x !== "__name__") : [], note };
}
export async function loadValues(ctx: ExtensionContext, ds: string, label: string, metric?: string, signal?: AbortSignal): Promise<string[]> {
  const q: Json = { type: "labelValues", label };
  if (metric) q.match = [metric];
  const r = await ctx.data.query(ds, { query: q, maxRows: 200, signal });
  return ((r.frames[0]?.values[0] ?? []) as unknown[]).map(String);
}
