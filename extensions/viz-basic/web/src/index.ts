// nebula.viz-basic: attaches the implementation of every type this pack declares (nebula.json, generated from each type's folder).
// `ctx.viz` is absent on a host without the visualization registry; the pack then does nothing.
import { defineExtension, type VizType } from "@nebula/sdk";
import timeseries from "./timeseries";
import bar from "./bar";
import pie from "./pie";
import stat from "./stat";
import gauge from "./gauge";
import goal from "./goal";
import table from "./table";
import heatmap from "./heatmap";

export const TYPES: Record<string, VizType> = {
  "nebula.viz.timeseries": timeseries, "nebula.viz.bar": bar, "nebula.viz.pie": pie, "nebula.viz.stat": stat,
  "nebula.viz.gauge": gauge, "nebula.viz.goal": goal, "nebula.viz.table": table, "nebula.viz.heatmap": heatmap,
};

export default defineExtension({
  activate(ctx) {
    const viz = ctx.viz;
    if (!viz) return;
    const ds = Object.entries(TYPES).map(([id, impl]) => viz.register(id, impl));
    return { dispose: () => ds.forEach((d) => d.dispose()) };
  },
});
