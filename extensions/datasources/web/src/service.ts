import { cleanReason } from "../../../_shared/src/reason";
// The five mutations of the page. The buttons and the extension's commands (ext.nebula.datasources.*) both call these, so a click and
// a scripted call take the same path. Credentials are only ever passed by the on-screen form (a click); the command wrappers in
// index.ts refuse them (secrets_not_allowed).
import type { Api } from "./api";

export interface DsType { id: string; label: string; source?: string; configSchema: unknown; credentialSchema: unknown; queryLanguages?: string[]; capabilities?: string[]; testConnection?: boolean; datasourceCount?: number; defaultDatasourceId?: string }
export interface Ds { id: string; name: string; type: string; default?: boolean; /** read only: `nebula provision` manages it (G7.2), so an ordinary edit or delete is refused with 409 datasource_provisioned */ provisioned?: boolean; config?: Record<string, unknown>; queryLanguages?: string[]; capabilities?: string[] }
export interface Draft { name: string; type: string; config: Record<string, unknown>; secrets?: Record<string, unknown>; default?: boolean }

const enc = encodeURIComponent;
export const brief = (x: Ds) => ({ id: x.id, name: x.name, type: x.type, default: x.default === true, config: x.config ?? {}, queryLanguages: x.queryLanguages ?? [] });

export function createService(api: Api) {
  return {
    create: (i: Draft) => api.request<Ds>("POST", "/v1/datasources", { body: { name: i.name, type: i.type, config: i.config ?? {}, ...(i.secrets ? { secrets: i.secrets } : {}), ...(i.default ? { default: true } : {}) } }),
    update: (id: string, body: { name?: string; config?: Record<string, unknown>; secrets?: Record<string, unknown>; default?: boolean }) => api.request<Ds>("PATCH", `/v1/datasources/${enc(id)}`, { body }),
    setDefault: (id: string) => api.request<Ds>("PATCH", `/v1/datasources/${enc(id)}`, { body: { default: true } }),
    test: (id: string) => api.request<{ ok: boolean; message?: string }>("POST", `/v1/datasources/${enc(id)}/test`).then((r) => ({ ...r, message: cleanReason(r.message) })),
    remove: async (id: string) => { await api.request("DELETE", `/v1/datasources/${enc(id)}`); return { deleted: id }; },
  };
}
export type Service = ReturnType<typeof createService>;

/** Whether the signed-in user holds the admin scope (a custom role may carry it). The server decides every request anyway. */
export const isAdmin = (u: { roles: readonly string[]; scopes?: readonly string[] }) => u.roles.includes("admin") || (u.scopes ?? []).includes("admin");
