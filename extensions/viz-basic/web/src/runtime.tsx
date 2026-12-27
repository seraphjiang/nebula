// Glue between the visualization contract and a Preact view: merges options over defaults (so `{}` always draws), owns the container
// size, exports SVG, destroys cleanly. Every type of the pack is `defineType({ defaults, view })`.
import type { VizInput, VizProps, VizType } from "@nebula/sdk";
import type { VNode } from "preact";
import { adoptChartStyles, adoptCss, chartsCssText, mountPreact } from "./kit";
import packCss from "./viz.css";

export type ViewProps<O> = Omit<VizProps, "options"> & { o: O };

const plain = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
/** `value` over `defaults`: same type as the default or the default wins (a saved option of the wrong type never reaches the view). A null default means number or null. */
export function withDefaults<O>(defaults: O, value: unknown): O {
  if (!plain(defaults)) return (typeof value === typeof defaults && value !== null && !Number.isNaN(value) ? value : defaults) as O;
  const v = plain(value) ? value : {}, out: Record<string, unknown> = {};
  for (const k of Object.keys(defaults)) {
    const d = (defaults as Record<string, unknown>)[k];
    out[k] = d === null ? (v[k] === null || (typeof v[k] === "number" && Number.isFinite(v[k])) ? v[k] : null) : plain(d) ? withDefaults(d, v[k]) : Array.isArray(d) ? (Array.isArray(v[k]) ? v[k] : d) : v[k] === undefined || typeof v[k] !== typeof d ? d : v[k];
  }
  for (const k of Object.keys(v)) if (!(k in out)) out[k] = v[k];
  return out as O;
}

export interface TypeSpec<O> {
  defaults: O;
  view: (p: ViewProps<O>) => VNode;
  /** Offer the `svg` export (the first <svg> of the view). */
  exportSvg?: boolean;
}

export function defineType<O>(spec: TypeSpec<O>): VizType {
  return {
    mount(root, props) {
      let cur: VizProps = props;
      const toView = (p: VizProps): ViewProps<O> => { const { options, ...rest } = p; return { ...rest, o: withDefaults(spec.defaults, options) }; };
      const m = mountPreact<ViewProps<O>>(root, toView(cur), spec.view, [{ key: "nbc", text: chartsCssText }, { key: "viz-pack", text: packCss }]);
      adoptChartStyles(m.el);
      const fit = () => { m.el.style.width = `${Math.max(0, cur.size.width)}px`; m.el.style.height = `${Math.max(0, cur.size.height)}px`; };
      fit();
      let dead = false;
      return {
        update(patch) { if (dead) return; cur = { ...cur, ...patch }; fit(); m.update(toView(cur)); },
        resize(size) { if (dead) return; cur = { ...cur, size }; fit(); m.update(toView(cur)); },
        async export(kind) {
          if (kind === "svg" && spec.exportSvg) {
            const svg = m.el.querySelector("svg");
            if (!svg) throw new Error("nothing to export");
            const W = svg.ownerDocument.defaultView as (Window & typeof globalThis) | null; // the realm that owns the node (a test window has its own)
            const text = W?.XMLSerializer ? new W.XMLSerializer().serializeToString(svg) : svg.outerHTML;
            return new Blob([text.includes("xmlns=") ? text : text.replace("<svg", '<svg xmlns="http://www.w3.org/2000/svg"')], { type: "image/svg+xml" });
          }
          if (kind === "json") return new Blob([JSON.stringify(cur.options ?? {})], { type: "application/json" });
          throw new Error(`export ${kind} is not offered by this type`);
        },
        focus() { (m.el.querySelector("[tabindex='0']") as HTMLElement | null)?.focus(); },
        destroy() { dead = true; m.destroy(); },
      };
    },
  };
}

/** Drawing is skipped (not an error) when the host has no room, e.g. a hidden tab. */
export const hasRoom = (s: { width: number; height: number }) => s.width > 0 && s.height > 0;
export type { VizInput };
