// The metric and label names of the workspace's Prometheus datasource, for pivots into Metrics from pages that have no Prometheus of their own (Explorer, Traces).
// Read through the datasource's own query API, cached per context for a few minutes; any failure just means "unknown" (metricsLink then uses its fallback).
import type { ExtensionContext, Frame } from "@nebula/sdk";
import type { MetricNames } from "./links";

const TTL = 5 * 60_000;
const cache = new WeakMap<object, { at: number; p: Promise<MetricNames | undefined> }>();
const col = (f: Frame | undefined) => ((f?.values[0] ?? []) as unknown[]).map(String);

export function metricNames(ctx: ExtensionContext): Promise<MetricNames | undefined> {
  const hit = cache.get(ctx);
  if (hit && Date.now() - hit.at < TTL) return hit.p;
  const p = (async (): Promise<MetricNames | undefined> => {
    try {
      const list = ((await ctx.data.listDatasources()) as { id: string; type?: string; default?: boolean; queryLanguages?: string[] }[])
        .filter((d) => d.type === "prometheus" || (d.queryLanguages ?? []).includes("promql"));
      const d = list.find((x) => x.default) ?? list[0];
      if (!d) return undefined;
      const [m, l] = await Promise.allSettled([
        ctx.data.query(d.id, { query: { type: "labelValues", label: "__name__" }, maxRows: 5000 }),
        ctx.data.query(d.id, { query: { type: "labels" }, maxRows: 500 }),
      ]);
      const metrics = m.status === "fulfilled" ? col(m.value.frames[0]) : [];
      if (!metrics.length) return undefined;
      return { datasourceId: d.id, metrics, labels: l.status === "fulfilled" ? col(l.value.frames[0]).filter((x) => x !== "__name__") : [] };
    } catch { return undefined; }
  })();
  cache.set(ctx, { at: Date.now(), p });
  return p;
}
