import { ErrText } from "../../../_shared/src/errdetails";
// The renderer `chart`: a time series chart the agent can place in the conversation. Either ready series, or an expression it runs itself.
import { useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Skeleton } from "@nebula/ui";
import { TimeSeries, type SeriesLike } from "@nebula/ui/charts";
import { findDs, listProm, runPromql } from "./api";
import { errMessage, rangeMs, seriesOf, uniqueNames } from "./logic";

export interface ChartProps { title?: string; expr?: string; datasource?: string; from?: string; to?: string; step?: string; unit?: string; kind?: "line" | "area" | "bars"; series?: { name: string; points: [number, number][] }[] }

export function ChartBlock({ ctx, p }: { ctx: ExtensionContext; p: ChartProps }) {
  const [state, setState] = useState<{ status: "loading" | "ok" | "error"; series: SeriesLike[]; error: string }>({ status: p.series ? "ok" : p.expr ? "loading" : "error", series: (p.series ?? []).map((s) => ({ name: s.name, points: s.points.map(([t, v]) => ({ t, v })) })), error: p.series || p.expr ? "" : "Give expr or series." });
  useEffect(() => {
    if (p.series || !p.expr) return;
    const ac = new AbortController();
    (async () => {
      try {
        const d = findDs(await listProm(ctx), p.datasource);
        if (!d) throw new Error("no Prometheus datasource is available");
        const range = { from: p.from ?? "now-1h", to: p.to ?? "now" };
        if (!rangeMs(range)) throw new Error("invalid time range");
        const r = await runPromql(ctx, { datasource: d.id, expr: p.expr!, mode: "range", range, step: p.step, signal: ac.signal });
        if (!ac.signal.aborted) setState({ status: "ok", series: uniqueNames(seriesOf("A", r.frames, false)), error: "" });
      } catch (e) { if (!ac.signal.aborted) setState({ status: "error", series: [], error: errMessage(e) }); }
    })();
    return () => ac.abort();
  }, [ctx, p.expr, p.datasource, p.from, p.to, p.step, p.series]);
  return (
    <figure class="mx-block" data-testid="metrics-chart-block">
      {p.title && <figcaption class="mx-block-title">{p.title}</figcaption>}
      {state.status === "loading" && <Skeleton lines={4} />}
      {state.status === "error" && <p class="nb-error" role="alert"><ErrText error={state.error} /></p>}
      {state.status === "ok" && <TimeSeries series={state.series} label={p.title ?? p.expr ?? "Chart"} unit={p.unit} kind={p.kind} height={200} />}
    </figure>
  );
}
