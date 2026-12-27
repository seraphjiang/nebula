// Markdown panel: text with ${variable} interpolation from the dashboard variables, rendered through the pack's own parser into nodes.
import { interpolate, blocks } from "../md";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export interface Options { text: string; interpolate: boolean; fontSize: "small" | "medium" | "large" }
export const defaults: Options = { text: "", interpolate: true, fontSize: "medium" };
const SIZE = { small: "var(--nb-text-xs)", medium: "var(--nb-text-sm)", large: "var(--nb-text-lg)" };

function View(p: ViewProps<Options>) {
  if (!hasRoom(p.size)) return <div />;
  const src = p.o.interpolate ? interpolate(p.o.text, p.input.variables) : p.o.text;
  if (!src.trim()) return <div class="nbc nbc-empty" role="status" data-testid="viz-markdown">Nothing to show. Write some text in the panel options.</div>;
  return <div class="nbv-md" data-testid="viz-markdown" role="region" aria-label="Text panel" tabIndex={0} style={{ fontSize: SIZE[p.o.fontSize] ?? SIZE.medium, height: `${p.size.height}px` }}>{blocks(src)}</div>;
}
export default defineType<Options>({ defaults, view: View });
