// What the shell can say about the page a person is on, for the extension that sends feedback (X26, ctx.page.context). It reuses the agent
// context machinery (buildContextParts: extension snapshots and providers are sensitive by default and only included when the person
// opted in; a snapshot or provider is non-sensitive only if its reviewed manifest says so; secret-like fields are masked at every depth)
// and adds the facts that help a maintainer: route, which extensions at which versions, viewport, theme, browser, recent client errors
// and the ids (never inputs) of the last commands. Pure: every input is passed in.
import type { HostRegistry } from "../packages/sdk/src/host";
import type { PageContextEntry, PageContextReport } from "../packages/sdk/src/index";
import { buildContextParts } from "./agent/context";
import { maskSecrets } from "./automation/mask";
import { scrubDeep, scrubQuery, type ClientError } from "./pagelog";

export interface PageFacts {
  path: string; query: string;
  extensions: { id: string; version: string }[];
  viewport: { width: number; height: number; dpr: number };
  theme: string; density?: string; userAgent: string; language: string;
  errors: ClientError[]; commands: { id: string; ok: boolean; source: string }[];
  registry: Pick<HostRegistry, "contexts" | "providers">;
}
const clip = (j: string, n = 1200) => (j.length > n ? j.slice(0, n) + "\n…" : j);

export function buildPageContext(f: PageFacts, o: { includeSensitive?: boolean } = {}): PageContextReport {
  const sens = o.includeSensitive === true;
  const entries: PageContextEntry[] = [];
  const data: Record<string, unknown> = {};
  const add = (id: string, label: string, v0: unknown, sensitive = false, included = true) => {
    const v = scrubDeep(v0);
    const j = JSON.stringify(v, null, 2) ?? "null";
    const inc = included && (!sensitive || sens);
    entries.push({ id, label, sensitive, included: inc, json: inc ? clip(j) : "", bytes: inc ? JSON.stringify(v).length : 0 });
    if (inc) data[id] = v;
  };
  add("route", "Page", { path: f.path });
  if (f.query) add("route.query", "Page address options", { query: scrubQuery(f.query) }, true);
  add("app", "Extensions and versions", { extensions: f.extensions.slice(0, 40) });
  add("screen", "Screen", { viewport: f.viewport, theme: f.theme, ...(f.density ? { density: f.density } : {}) });
  add("browser", "Browser", { userAgent: f.userAgent.slice(0, 200), language: f.language });
  add("errors", "Recent errors on this page", { errors: f.errors.slice(-5) }, false, f.errors.length > 0);
  add("commands", "Recent actions (names only)", { commands: f.commands.slice(-10) }, false, f.commands.length > 0);
  // Extension page data goes through the same rule the agent panel uses.
  const { entries: parts } = buildContextParts({ path: f.path, query: "", registry: f.registry, actions: [], components: [], sendPageData: sens });
  for (const p of parts) {
    if (!p.id.startsWith("extensions.")) continue;
    const key = p.id.slice("extensions.".length);
    const c = [...f.registry.contexts.values()].find((x) => x.extensionId + ":" + x.key === key);
    const pr = [...(f.registry.providers?.values() ?? [])].find((x) => x.extensionId + ":" + x.id === key);
    const sensitive = (c ? c.sensitive : pr ? pr.sensitive !== false : true);
    let value: unknown = null;
    if (p.sent) { try { value = scrubDeep(maskSecrets(c ? c.snapshot : pr?.provide())); } catch { value = "(unavailable)"; } }
    const j = p.sent ? clip(JSON.stringify(value, null, 2) ?? "null") : "";
    entries.push({ id: "snapshot." + key, label: p.label, sensitive, included: p.sent, json: j, bytes: p.sent ? (JSON.stringify(value) ?? "").length : 0 });
    if (p.sent) data["snapshot." + key] = value;
  }
  return { entries, data };
}
