// nebula.viz-controls: the input controls type. `ctx.viz` is absent on a host without the visualization registry; the pack then does nothing.
import { defineExtension, type VizType } from "@nebula/sdk";
import controls from "./controls";

export const TYPES: Record<string, VizType> = { "nebula.viz.controls": controls };

export default defineExtension({
  activate(ctx) {
    const viz = ctx.viz;
    if (!viz) return;
    const ds = Object.entries(TYPES).map(([id, impl]) => viz.register(id, impl));
    return { dispose: () => ds.forEach((d) => d.dispose()) };
  },
});
