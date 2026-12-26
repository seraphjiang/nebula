// The agent side of Metrics: the PromQL tool, the chart renderer and the /promql slash command (M2g extension points; declared in nebula.json).
// The tool runs in the user's browser with the user's session, read-only, through the same API the page uses, so scopes, the datasource
// allowlist, cost guards and audit apply unchanged.
import type { ExtensionContext } from "@nebula/sdk";
import { findDs, listProm, runPromql } from "./api";
import { rangeMs, seriesOf, statsOf, type Mode, type SeriesStat } from "./logic";

export interface ToolInput { expr: string; datasource?: string; mode?: Mode; from?: string; to?: string; step?: string }
export interface ToolOutput { datasource: string; expr: string; mode: Mode; from: string; to: string; step: string; executedQuery?: string; seriesCount: number; series: SeriesStat[]; warnings: string[]; truncated: boolean }

export async function promqlTool(ctx: ExtensionContext, input: ToolInput, signal?: AbortSignal): Promise<ToolOutput> {
  const expr = String(input.expr ?? "").trim();
  if (!expr) throw new Error("expr is required");
  const list = await listProm(ctx);
  const d = findDs(list, input.datasource);
  if (!d) throw new Error(input.datasource ? `no Prometheus datasource ${input.datasource}` : "no Prometheus datasource is available");
  const range = { from: input.from ?? "now-1h", to: input.to ?? "now" };
  if (!rangeMs(range)) throw new Error("invalid time range: from must be before to, as RFC 3339 or now-1h");
  const mode: Mode = input.mode === "instant" ? "instant" : "range";
  const r = await runPromql(ctx, { datasource: d.id, expr, mode, range, step: input.step, maxRows: 500, signal });
  const series = seriesOf("A", r.frames, false);
  return { datasource: d.name, expr, mode, from: range.from, to: range.to, step: input.step || "auto", executedQuery: r.executed, seriesCount: series.length, series: statsOf(series, 20), warnings: r.warnings, truncated: r.truncated };
}

/** One line per series for the slash command and for logs. */
export function summaryText(o: ToolOutput): string {
  if (!o.seriesCount) return `No series for ${o.expr}.`;
  const lines = o.series.slice(0, 8).map((s) => `${s.name}: last ${s.last}, min ${s.min}, max ${s.max}, avg ${s.avg} (${s.points} points)`);
  return `${o.seriesCount} series${o.seriesCount > 8 ? ", first 8" : ""}:\n` + lines.join("\n");
}
