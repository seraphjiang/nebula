// Typed operations over api/openapi.yaml for the store screens.
import type { Api } from "./api";
import type { AuditEvent, Registry, RegistryOffer, RegistryReview, Ext, ExtVersions, Me, Page, Policy, Revocation, StoreEntry, StorePolicy, TrustedKey } from "./types";

const enc = encodeURIComponent;

async function all<T>(api: Api, path: string, query: Record<string, string | undefined> = {}): Promise<T[]> {
  const out: T[] = [];
  let cursor: string | undefined;
  for (let i = 0; i < 50; i++) { // bounded: a runaway cursor must not hang the page
    const p = await api.get<Page<T>>(path, { ...query, limit: 200, cursor });
    out.push(...p.items);
    if (!p.nextCursor) break;
    cursor = p.nextCursor;
  }
  return out;
}

export const ops = (api: Api) => ({
  me: () => api.get<Me>("/v1/auth/me"),
  extensions: () => all<Ext>(api, "/v1/extensions"),
  versions: (id: string) => api.get<ExtVersions>(`/v1/extensions/${enc(id)}/versions`),
  store: (q: string, category: string) => all<StoreEntry>(api, "/v1/store/extensions", { q, category }),
  install: (id: string, allowUnsigned: boolean, deps: { withDependencies?: boolean; confirm?: string; registry?: string; trustSigner?: string } = {}) => api.request<Ext>("POST", "/v1/extensions", { body: { id, allowUnsigned, ...deps } }),
  registries: () => api.get<{ items: Registry[] }>("/v1/store/registries").then((r) => r.items),
  registryExtensions: (name: string) => api.get<{ items: RegistryOffer[] }>(`/v1/store/registries/${enc(name)}/extensions`).then((r) => r.items),
  /** Stores nothing: the checks of an install, as the dialog shows them. */
  reviewExtension: (name: string, id: string, version?: string) => api.get<RegistryReview>(`/v1/store/registries/${enc(name)}/extensions/${enc(id)}/review`, { version }),
  addCenter: (name: string, settings: { url: string; indexKey: string; namespaces: string[] }) => api.request<{ registry: Registry; check: { ok: boolean; error?: string; extensions: number } }>("POST", "/v1/store/registries", { body: { name, type: "center", settings } }),
  removeRegistry: (name: string) => api.request<void>("DELETE", `/v1/store/registries/${enc(name)}`),
  stageUpdate: (id: string, body: { registry: string; version?: string; trustSigner?: string }) => api.request<ExtVersions>("POST", `/v1/extensions/${enc(id)}/update`, { body }),
  plan: (body: { action: string; id: string; cascade?: boolean }) => api.request<import("./deps").Plan>("POST", "/v1/extensions/plan", { body }),
  approve: (id: string, policy: Policy, grantPermissions: string[]) => api.request<Ext>("PATCH", `/v1/extensions/${enc(id)}`, { body: { policy, grantPermissions } }),
  setPolicy: (id: string, policy: Policy) => api.request<Ext>("PATCH", `/v1/extensions/${enc(id)}`, { body: { policy } }),
  uninstall: (id: string, opts: { cascade?: boolean; confirm?: string } = {}) => api.request<void>("DELETE", `/v1/extensions/${enc(id)}`, { query: opts.cascade ? { cascade: "true", confirm: opts.confirm } : undefined }),
  approveUpdate: (id: string, version: string, grantPermissions: string[]) =>
    api.request<ExtVersions>("POST", `/v1/extensions/${enc(id)}/update/approve`, { body: { version, grantPermissions } }),
  rollback: (id: string) => api.request<ExtVersions>("POST", `/v1/extensions/${enc(id)}/rollback`),
  revocations: () => api.get<{ items: Revocation[] }>("/v1/store/revocations").then((r) => r.items),
  refreshRevocations: () => api.request<{ registries: number; errors: string[]; revoked: Revocation[]; affected: string[] }>("POST", "/v1/store/revocations/refresh"),
  audit: (filter: { action?: string; actor?: string; target?: string }, cursor?: string) =>
    api.get<Page<AuditEvent>>("/v1/audit", { ...filter, cursor, limit: 50 }),
  storePolicy: () => api.get<StorePolicy>("/v1/store/policy"),
  setAllowUnsigned: (allowUnsigned: boolean) => api.request<StorePolicy>("PUT", "/v1/store/policy", { body: { allowUnsigned } }),
  addKey: (publicKey: string, label: string) => api.request<TrustedKey>("POST", "/v1/store/trust", { body: { publicKey, label: label || undefined } }),
  removeKey: (keyId: string) => api.request<void>("DELETE", `/v1/store/trust/${enc(keyId)}`),
  setMine: (id: string, enabled: boolean) => api.request<Ext>("PUT", `/v1/me/extensions/${enc(id)}`, { body: { enabled } }),
});
export type Ops = ReturnType<typeof ops>;
