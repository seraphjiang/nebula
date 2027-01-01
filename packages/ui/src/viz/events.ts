// Event mapping helpers (ADR 0002 section 4.5): a type emits events, the host decides what they mean. Pure, no DOM.
import type { VizEventLike, VizSelectionLike } from "./types.js";

/** What a page does with an event. `ignored` events (not declared by the type, or malformed) never reach a page callback. */
export type VizAction =
  | { kind: "range"; from: number; to: number }
  | { kind: "value-range"; field: string; min: number; max: number }
  | { kind: "filter"; field: string; value: unknown; selection: VizSelectionLike }
  | { kind: "select"; selections: VizSelectionLike[] }
  | { kind: "hover"; selection: VizSelectionLike | null }
  | { kind: "options"; patch: unknown }
  | { kind: "action"; id: string; payload?: unknown }
  | { kind: "ignored"; reason: "undeclared" | "invalid"; event: string };

/** The `interactions` / `capabilities` entry that allows each event type (manifest `interactions`, `capabilities`). */
const NEED: Record<VizEventLike["type"], { interaction?: string; capability?: string }> = {
  brush: { interaction: "timeRange", capability: "brush" }, click: { interaction: "filter", capability: "click" }, hover: { interaction: "hover" },
  select: { interaction: "select" }, action: { interaction: "action" }, options: { interaction: "options" },
};

/** True when the manifest of the type declares what the event needs (an interaction, or for brush and click the matching capability). */
export function declared(e: VizEventLike, interactions: readonly string[] = [], capabilities: readonly string[] = []): boolean {
  const n = Object.hasOwn(NEED, e.type) ? NEED[e.type] : undefined; // e.type is a pack's string: own keys only
  if (!n) return false;
  if (e.type === "brush" && e.axis === "value") return interactions.includes("filter") || capabilities.includes("brush");
  return (!!n.interaction && interactions.includes(n.interaction)) || (!!n.capability && capabilities.includes(n.capability));
}

const finite = (n: unknown): n is number => typeof n === "number" && Number.isFinite(n);
/** The first field of a selection that identifies the datum: a non-time field with a primitive value. */
export function primaryField(sel: VizSelectionLike): [string, unknown] | undefined {
  for (const [k, v] of Object.entries(sel.fields ?? {})) if (v !== null && v !== undefined && typeof v !== "object") return [k, v];
  return undefined;
}

/** Map one event to a page action. Never throws: a malformed event is `ignored`. */
export function mapEvent(e: VizEventLike, interactions: readonly string[] = [], capabilities: readonly string[] = []): VizAction {
  const type = String((e as { type?: unknown })?.type);
  if (!e || !NEED[type as VizEventLike["type"]]) return { kind: "ignored", reason: "invalid", event: type };
  if (!declared(e, interactions, capabilities)) return { kind: "ignored", reason: "undeclared", event: type };
  switch (e.type) {
    case "brush":
      if (e.axis === "time") {
        if (!finite(e.from) || !finite(e.to) || e.from === e.to) return { kind: "ignored", reason: "invalid", event: type };
        return { kind: "range", from: Math.min(e.from, e.to), to: Math.max(e.from, e.to) };
      }
      if (typeof e.field !== "string" || !finite(e.min) || !finite(e.max)) return { kind: "ignored", reason: "invalid", event: type };
      return { kind: "value-range", field: e.field, min: Math.min(e.min, e.max), max: Math.max(e.min, e.max) };
    case "click": {
      const f = e.selection && primaryField(e.selection);
      return f ? { kind: "filter", field: f[0], value: f[1], selection: e.selection } : { kind: "ignored", reason: "invalid", event: type };
    }
    case "hover": return { kind: "hover", selection: e.selection ?? null };
    case "select": return Array.isArray(e.selections) ? { kind: "select", selections: e.selections.slice(0, 1000) } : { kind: "ignored", reason: "invalid", event: type };
    case "options": return { kind: "options", patch: e.patch };
    case "action": return typeof e.id === "string" && e.id ? { kind: "action", id: e.id.slice(0, 100), payload: e.payload } : { kind: "ignored", reason: "invalid", event: type };
  }
}
