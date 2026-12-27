import type { Datasource, DatasourceType, ExtensionContext } from "@nebula/sdk";
import { DASH_PREFIX, QUERY_PREFIX, type Dashboard, type SavedQuery } from "../../../_shared/src/models";
import { buildIndex, type Doc, type Index } from "../../../_shared/src/search-core";
import { humanError } from "../../../_shared/src/plain";
import { dashboardDoc, datasourceDoc, queryDoc } from "./docs";

export interface Problem { what: string; why: string; detail: string }
export const EXPLORE = "nebula.explore", DASHBOARDS = "nebula.dashboards";

/** Gathers everything searchable. A source that fails (permission not granted, extension not installed) is reported, not fatal. */
export async function loadCorpus(ctx: ExtensionContext): Promise<{ index: Index; docs: Doc[]; problems: Problem[] }> {
  const problems: Problem[] = [];
  const guard = async <T,>(what: string, f: () => Promise<T>, empty: T): Promise<T> => { try { return await f(); } catch (e) { { const h = humanError(e); problems.push({ what: what[0]!.toUpperCase() + what.slice(1), why: h.summary, detail: h.detail }); }  return empty; } };
  const [dashes, queries, dss] = await Promise.all([
    guard("dashboards", () => ctx.storage.listFrom<Dashboard>(DASHBOARDS, "user", DASH_PREFIX, 1000), []),
    guard("saved queries", () => ctx.storage.listFrom<SavedQuery>(EXPLORE, "user", QUERY_PREFIX, 1000), []),
    guard("datasources", () => ctx.data.listDatasources(), [] as Datasource[]),
  ]);
  const byId = new Map(dss.map((d) => [d.id, d]));
  const types = new Map<string, DatasourceType | undefined>();
  await Promise.all([...new Set(dss.map((d) => d.type))].map(async (t) => { types.set(t, await guard("data source type " + t, () => ctx.data.datasourceType(t), undefined)); }));
  const docs: Doc[] = [
    ...dashes.map((e) => dashboardDoc(e.value)),
    ...queries.map((e) => queryDoc(e.value, byId.get(e.value.datasourceId))),
    ...dss.map((d) => datasourceDoc(d, types.get(d.type))),
  ];
  return { index: buildIndex(docs), docs, problems };
}
