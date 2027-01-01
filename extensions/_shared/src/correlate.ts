// G8.2: the client of POST /v1/correlations/expand. A page sends the rows it shows and gets back, per row, the links the workspace's correlation records (and
// the defaults under them) make, and the records that matched but were refused. The credential check lives on the server, in one place (core/server/correlation):
// this file only shapes the request, caches the answer and reads it back, so a record can never put a link on a page that the server refused.
import { failedRequest } from "./plain";

export interface CorrLink { name: string; title: string; default?: boolean; field: string; page: string; params?: Record<string, string>; href: string }
export interface CorrRefusal { name: string; title: string; field: string; reason: string }
export interface CorrRow { links: CorrLink[]; refused?: CorrRefusal[] }
export interface CorrRequest { datasource: string; from?: string; to?: string; rows: Record<string, string>[] }
export type CorrFetch = (req: CorrRequest, signal?: AbortSignal) => Promise<CorrRow[]>;

export const CORR_CHUNK = 50, CORR_MAX_FIELDS = 64, CORR_MAX_VALUE = 256;

/** The scalar fields of a row as text, at most 64 of them and 256 characters each (a long message is never a link value; the server refuses over 1,024 anyway). */
export function corrFields(row: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {};
  let n = 0;
  for (const [k, v] of Object.entries(row)) {
    if (n >= CORR_MAX_FIELDS) break;
    if (v === null || v === undefined || typeof v === "object" || typeof v === "function") continue;
    const s = typeof v === "string" ? v : String(v);
    if (!s || s.length > CORR_MAX_VALUE) continue;
    out[k] = s; n++;
  }
  return out;
}

/** The first link of a row that opens `page` (a record's target page, for example "/traces"). */
export const linkTo = (r: CorrRow | undefined, page: string): CorrLink | undefined => r?.links.find((l) => l.page === page);
/** The records that matched a row and were refused, in words, for the row's detail. Never shows the value. */
export const refusalsOf = (r: CorrRow | undefined): CorrRefusal[] => r?.refused ?? [];

/** A request over ctx.api.fetch. The server answers 200 with a row per row sent; any failure gives no links (a link is a convenience, never a reason to fail a page). */
export function corrClient(fetchApi: (path: string, init?: RequestInit) => Promise<Response>): CorrFetch {
  return async (req, signal) => {
    const out: CorrRow[] = [];
    for (let i = 0; i < req.rows.length; i += CORR_CHUNK) {
      const chunk = req.rows.slice(i, i + CORR_CHUNK);
      const r = await fetchApi("/v1/correlations/expand", { method: "POST", signal, headers: { "Content-Type": "application/json" }, body: JSON.stringify({ datasource: req.datasource, ...(req.from ? { from: req.from } : {}), ...(req.to ? { to: req.to } : {}), rows: chunk }) });
      let j: { rows?: CorrRow[] } | undefined;
      try { j = (await r.json()) as { rows?: CorrRow[] }; } catch { /* not json */ }
      if (!r.ok) throw failedRequest(r, j as { message?: unknown } | undefined);
      for (let k = 0; k < chunk.length; k++) out.push(j?.rows?.[k] && Array.isArray(j.rows[k]!.links) ? j.rows[k]! : { links: [] });
    }
    return out;
  };
}
