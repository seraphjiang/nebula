// What the agent is told about the screen. Sent as `context` with each message; the gateway wraps it as untrusted
// data and truncates it at 4 KiB, so it is kept compact: route, selected datasource, extension snapshots, and the
// frontend actions / UI components available.
import type { HostRegistry } from "../../packages/sdk/src/host";
import type { ActionSpec } from "./actions";

export const MAX_CONTEXT_CHARS = 3600;
export const PROVIDER_MAX = 1000;

export interface ContextInput {
  path: string; query: string; datasource?: string;
  registry: Pick<HostRegistry, "contexts"> & Partial<Pick<HostRegistry, "providers">>;
  actions: ActionSpec[]; components: string[];
}

export function buildContext(i: ContextInput): Record<string, unknown> {
  const extensions: Record<string, unknown> = {};
  for (const c of i.registry.contexts.values()) extensions[c.extensionId + ":" + c.key] = c.snapshot;
  // Context providers run now, one at a time, each isolated: a provider that throws or returns too much is skipped or cut.
  // The result is keyed by the owning extension; no extension receives another's output (only the shell calls provide()).
  for (const p of i.registry.providers?.values() ?? []) {
    try {
      const v = p.provide();
      const j = JSON.stringify(v);
      extensions[p.extensionId + ":" + p.id] = j === undefined ? null : j.length > PROVIDER_MAX ? { truncated: j.slice(0, PROVIDER_MAX) } : v;
    } catch { extensions[p.extensionId + ":" + p.id] = "(provider failed)"; }
  }
  const full = {
    route: { path: i.path, ...(i.query ? { query: i.query } : {}) },
    ...(i.datasource ? { selectedDatasource: i.datasource } : {}),
    extensions,
    frontendActions: i.actions.map((a) => ({ id: a.id, description: a.description.slice(0, 160), safe: a.safe, schema: a.schema })),
    uiComponents: i.components,
    howToUse: "Call the render_ui tool: component \"frontend_action\" with props {actionId, input, reason} proposes a browser action (the user confirms), any other component name shows a UI block.",
  };
  const size = (v: unknown) => JSON.stringify(v).length;
  if (size(full) <= MAX_CONTEXT_CHARS) return full;
  // Too big: drop schemas first, then extension snapshots, never the route.
  const slim = { ...full, frontendActions: full.frontendActions.map(({ schema: _s, ...r }) => r) };
  if (size(slim) <= MAX_CONTEXT_CHARS) return slim;
  const slimmer = { ...slim, extensions: Object.fromEntries(Object.keys(extensions).map((k) => [k, "(omitted: too large)"])) };
  if (size(slimmer) <= MAX_CONTEXT_CHARS) return slimmer;
  return { route: full.route, ...(full.selectedDatasource ? { selectedDatasource: full.selectedDatasource } : {}), note: "context truncated" };
}
