// Resolve the VizTheme a type receives from the kit's CSS variables at the place the panel is drawn (shadow roots included).
import type { VizThemeLike } from "./types.js";

const SERIES_FALLBACK = ["#2563eb", "#c2410c", "#0f766e", "#a16207", "#be185d", "#15803d", "#6d28d9", "#b91c1c"];
/** Nearest ancestor attribute, crossing shadow roots. */
export function closestAttr(el: Element | null, name: string): { el: Element; value: string } | undefined {
  let n: Element | null = el;
  while (n) {
    const v = n.getAttribute?.(name);
    if (v) return { el: n, value: v };
    n = n.parentElement ?? ((n.getRootNode?.() as ShadowRoot | undefined)?.host ?? null);
  }
  return undefined;
}

export function readTheme(el: Element, win: (Window & typeof globalThis) | null = el.ownerDocument?.defaultView as never): VizThemeLike {
  const cs = win?.getComputedStyle ? win.getComputedStyle(el) : undefined;
  const v = (name: string, fb: string) => (cs?.getPropertyValue(name) ?? "").trim() || fb;
  const attr = closestAttr(el, "data-theme")?.value ?? el.ownerDocument?.documentElement?.getAttribute("data-theme");
  const dark = attr ? attr === "dark" : !!win?.matchMedia?.("(prefers-color-scheme: dark)")?.matches;
  const dens = closestAttr(el, "data-density")?.value;
  return {
    mode: dark ? "dark" : "light",
    density: dens === "compact" ? "compact" : "comfortable",
    series: SERIES_FALLBACK.map((c, i) => v(`--nb-series-${i + 1}`, c)),
    text: v("--nb-fg", dark ? "#fafafa" : "#18181b"),
    grid: v("--nb-border", dark ? "#27272a" : "#e4e4e7"),
    status: { ok: v("--nb-success", "#15803d"), warn: v("--nb-warning", "#b45309"), error: v("--nb-danger", "#b91c1c"), info: v("--nb-info", "#0369a1") },
    reducedMotion: !!win?.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches,
  };
}
/** The page surface colour, for image export. */
export const surfaceColor = (el: Element, win: (Window & typeof globalThis) | null = el.ownerDocument?.defaultView as never): string =>
  (win?.getComputedStyle?.(el).getPropertyValue("--nb-card") ?? "").trim() || (closestAttr(el, "data-theme")?.value === "dark" ? "#111113" : "#ffffff");

/** Shallow default fill when the page gives no validator: top-level `properties[*].default` for keys the saved options lack. Lane 1's viz-schema replaces it (pass `validate`). */
export function fillDefaults(schema: Record<string, unknown> | undefined, options: unknown): unknown {
  const props = (schema?.properties ?? undefined) as Record<string, { default?: unknown }> | undefined;
  if (!props || typeof options !== "object" || Array.isArray(options)) return options ?? (schema && "default" in schema ? schema.default : {});
  const o = { ...(options as Record<string, unknown>) };
  for (const [k, d] of Object.entries(props)) if (!(k in o) && d && "default" in d) o[k] = d.default;
  return o;
}
