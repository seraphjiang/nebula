// nebula.viz-text: markdown and tag cloud. `ctx.viz` is absent on a host without the visualization registry; the pack then does nothing.
import { defineExtension, type VizType } from "@nebula/sdk";
import markdown from "./markdown";
import tagcloud from "./tagcloud";

export const TYPES: Record<string, VizType> = { "nebula.viz.markdown": markdown, "nebula.viz.tagcloud": tagcloud };

export default defineExtension({
  activate(ctx) {
    const viz = ctx.viz;
    if (!viz) return;
    const ds = Object.entries(TYPES).map(([id, impl]) => viz.register(id, impl));
    return { dispose: () => ds.forEach((d) => d.dispose()) };
  },
});
