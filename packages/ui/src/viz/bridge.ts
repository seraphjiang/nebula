// How a page's `ctx.viz` (a facade with no implementation accessor, R41-01) reaches the host side that can mount types. The shell, which owns the
// VizRegistry, binds each extension's facade to the host api once (`bindVizHost`). There is deliberately NO exported way to read the binding back:
// only VizHost (same module graph, below) looks it up, so an extension that imports this entry can bind its own facade to something else
// (affecting only itself, and only once) but can never obtain the host api, the implementations or `load`. This relies on the shared kit being one
// module instance (import map); an extension built with its own bundled copy of the kit has its own, empty, WeakMap and so gets the fallback panel.
import type { VizHostApi } from "./types.js";

/** What a page hands VizHost: its ctx.viz. */
export type VizFacadeLike = Pick<VizHostApi, "list" | "get" | "resolve" | "onChange">;

const bound = new WeakMap<object, VizHostApi>();

/** Shell only. The first binding of a facade wins; later calls are ignored. */
export function bindVizHost(facade: VizFacadeLike, host: VizHostApi): void {
  if (facade && typeof facade === "object" && !bound.has(facade)) bound.set(facade, host);
}

/** Internal to the kit (not re-exported from the entry): the host api for a facade, or a host api written by hand (tests, a fake). */
export function hostApiFor(viz: VizFacadeLike | VizHostApi | undefined): VizHostApi | undefined {
  if (!viz || typeof viz !== "object") return undefined;
  const b = bound.get(viz);
  if (b) return b;
  return typeof (viz as VizHostApi).impl === "function" ? (viz as VizHostApi) : undefined;
}
