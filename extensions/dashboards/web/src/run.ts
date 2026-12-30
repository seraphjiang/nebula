// How a dashboard panel (and a query variable) runs its query (M8.10): through POST /v1/query, the call Explorer and Metrics use, so the
// language checks, the viewer's own datasource rights, the rate limit (Retry-After) and the audit are the server's. Variable values travel
// beside the text and the server binds them (core/server/query/vars.go); this file never puts a value into query text.
import type { ExtensionContext, Frame, QueryResult } from "@nebula/sdk";
import { failedRequest } from "../../../_shared/src/plain";
import { languageBody } from "../../../_shared/src/panel-query";
import type { PanelQuery, VarValues } from "../../../_shared/src/panel-model";
import type { Range } from "../../../_shared/src/timerange";

type Json = Record<string, unknown>;

async function post(ctx: ExtensionContext, body: Json, signal?: AbortSignal): Promise<QueryResult> {
  const r = await ctx.api.fetch("/v1/query", { method: "POST", signal, headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: JSON.stringify(body) });
  let j: Json | undefined;
  try { j = (await r.json()) as Json; } catch { /* not json */ }
  if (!r.ok) throw failedRequest(r, j);
  return { frames: (j?.frames as Frame[]) ?? [], warnings: j?.warnings as string[] | undefined };
}

/** One panel query. A query that is not in a language the server binds (a custom datasource type) runs natively, and only when it uses no variable. */
export async function runPanelQuery(ctx: ExtensionContext, q: PanelQuery, values: VarValues, range: Range, signal?: AbortSignal): Promise<QueryResult> {
  const body = languageBody(q, values, range, q.maxRows ?? 1000);
  if (body instanceof Error) {
    if (body.message) throw body;
    return ctx.data.query(q.datasourceId, { query: q.query, timeRange: range, maxRows: q.maxRows ?? 1000, signal });
  }
  return post(ctx, body, signal);
}

/** The choices of a query variable: the first text column (else the first non time column) of the first frame, distinct, at most 200. Runs as the viewer. */
export async function runVariableOptions(ctx: ExtensionContext, src: { datasourceId: string; language: string; text: string }, range: Range, signal?: AbortSignal): Promise<string[]> {
  const r = await post(ctx, { datasource: src.datasourceId, language: src.language, text: src.text, timeRange: range, maxRows: 200, ...(src.language === "promql" ? { mode: "instant" } : {}) }, signal);
  const f = r.frames[0];
  if (!f) return [];
  const str = f.fields.findIndex((x) => x.type === "string"), nonTime = str >= 0 ? str : f.fields.findIndex((x) => x.type !== "time");
  const column = f.values[nonTime >= 0 ? nonTime : 0] ?? []; // values[i] is column i
  const out: string[] = [];
  for (const v of column) { if (v !== null && v !== undefined && v !== "" && !out.includes(String(v))) out.push(String(v)); if (out.length >= 200) break; }
  return out;
}
