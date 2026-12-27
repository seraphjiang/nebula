// Turns saved dashboards, saved queries and datasource metadata into searchable documents. Pure.
import type { Datasource, DatasourceType } from "@nebula/sdk";
import type { Dashboard, SavedQuery } from "../../../_shared/src/models";
import type { Doc } from "../../../_shared/src/search-core";

/** Saved dashboards of either model version (v1 panels, or v2 with `viz.type` and `queries`); only the fields search reads. Kept structural so search does not bundle the Dashboards model. */
type AnyDashboard = Omit<Dashboard, "panels"> & { panels: { title: string; viz: unknown; datasourceId?: string; query?: unknown; queries?: { datasourceId: string; query: unknown }[] }[] };
const json = (v: unknown) => { try { return JSON.stringify(v) ?? ""; } catch { return ""; } };

const count = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;
const SHOWN = 3;
export function dashboardSummary(d: AnyDashboard): string {
  if (!d.panels.length) return "No panels yet";
  const names = d.panels.slice(0, SHOWN).map((p) => p.title);
  return `${count(d.panels.length, "panel")}: ${names.join(", ")}${d.panels.length > SHOWN ? `, +${d.panels.length - SHOWN} more` : ""}`;
}

export function dashboardDoc(d: AnyDashboard): Doc {
  const body = [d.description ?? "", ...d.panels.map((p) => `${p.title} ${typeof p.viz === "string" ? p.viz : (p.viz as { type?: string } | null)?.type ?? ""} ${(p.queries ?? [{ datasourceId: p.datasourceId ?? "", query: p.query }]).map((x) => `${x.datasourceId} ${json(x.query)}`).join(" ")}`)].join("\n");
  return { id: d.id, kind: "dashboard", title: d.name, summary: dashboardSummary(d), body, tags: d.tags, url: `/dashboards/${encodeURIComponent(d.id)}`, meta: { panels: d.panels.length, timeRange: d.timeRange, updatedAt: d.updatedAt } };
}

export function queryDoc(q: SavedQuery, ds?: Datasource): Doc {
  return { id: q.id, kind: "query", title: q.name, summary: ds ? `Saved query on ${ds.name}` : "Saved query", body: `${ds ? ds.name + " " + ds.type : q.datasourceId}\n${json(q.query)}`, url: `/explore?q=${encodeURIComponent(q.id)}`, meta: { datasourceId: q.datasourceId, datasourceType: ds?.type, updatedAt: q.updatedAt } };
}

export function datasourceDoc(ds: Datasource, t?: DatasourceType): Doc {
  const props = Object.entries((t?.querySchema?.properties ?? {}) as Record<string, { description?: string; enum?: unknown[] }>)
    .map(([k, p]) => `${k} ${p.description ?? ""} ${(p.enum ?? []).join(" ")}`);
  const ex = (t?.examples ?? []).map((e) => e.name);
  return { id: ds.id, kind: "datasource", title: ds.name, summary: `${ds.type} data source`, body: [ds.type, ...(ds.capabilities ?? []), ...props, ...ex].join("\n"), tags: [ds.type], url: `/explore?ds=${encodeURIComponent(ds.id)}`, meta: { type: ds.type, capabilities: ds.capabilities } };
}
