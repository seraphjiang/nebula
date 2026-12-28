// Calls of the Workflows page. Every call goes through ctx.api.fetch (the SDK host guard decides what an extension may change); nothing here
// keeps a credential, and errors are turned into plain words by model.said().
import type { ExtensionContext } from "@nebula/sdk";
import type { Access, Def, Json, Problem } from "./model";

export interface WorkflowRow { id: string; title: string; version: number; hash: string; owner?: string; updatedAt?: string; runAs?: string; definition?: Def }
export interface StepRec { key: string; stepId: string; state: string; attempts?: number; startedAt?: string; finishedAt?: string; error?: { class: string; message: string }; rowsWritten?: number; output?: unknown; outputTruncated?: boolean }
export interface RunRec {
  id: string; state: string; workflow?: { id: string; version: number }; trigger?: { type?: string; by?: string }; identity?: { kind?: string; id?: string };
  progress?: { stepsTotal?: number; stepsDone?: number; current?: string[] }; error?: { class: string; code?: string; message: string; stepId?: string };
  output?: unknown; outputTruncated?: boolean; steps?: StepRec[]; createdAt?: string; startedAt?: string; finishedAt?: string; rowsRead?: number; rowsWritten?: number; params?: Json;
}
export interface Delegation { children?: Record<string, string>; version?: number; bindingHash?: string; id: string; workflow: string; creator: string; ceiling?: string[]; level?: string; approvedAt?: string; expiresAt?: string; lastReviewedAt?: string; status: string }
export interface StepOut { key: string; state: string; truncated: boolean; output?: unknown; nextCursor?: string | null }

export interface Directory { me: string; byId: Record<string, string>; people: string[]; groups: string[]; listed: boolean }

export const TYPE = "core.workflow";

export function createApi(ctx: ExtensionContext) {
  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const write = method !== "GET";
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (write && method !== "DELETE") headers["Idempotency-Key"] = crypto.randomUUID();
    if (method === "DELETE") headers["Idempotency-Key"] = crypto.randomUUID();
    const r = await ctx.api.fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    if (r.status === 204) return undefined as T;
    let j: Json = {};
    try { j = (await r.json()) as Json; } catch { /* no body */ }
    if (!r.ok) {
      const e = (j.error && typeof j.error === "object" ? j.error : j) as Json;
      throw Object.assign(new Error(String(e.message ?? `Request failed (${r.status}).`)), { code: e.code as string | undefined, hint: e.hint as string | undefined, status: r.status });
    }
    return j as T;
  };
  const wf = (id: string) => "/v1/workflows/" + encodeURIComponent(id);
  // names for the people and groups of this workspace: only administrators may list them, so anyone else gets empty lists (and "you" still works)
  let dir: Promise<Directory> | null = null;
  const directory = (): Promise<Directory> => (dir ??= (async () => {
    const get = async (path: string): Promise<Json[] | null> => { try { const r = await ctx.api.fetch(path); return r.ok ? (((await r.json()) as Json).items as Json[] | undefined) ?? [] : null; } catch { return null; } };
    // the user list answers 403 to anyone but an administrator (and each refusal is audited), so only an administrator asks (R74-02)
    const admin = !!ctx.user?.scopes?.includes("admin") || !!ctx.user?.roles?.includes("admin");
    const [users, roles] = await Promise.all([admin ? get("/v1/auth/users") : Promise.resolve(null), get("/v1/auth/roles")]);
    const byId: Record<string, string> = {};
    for (const u of users ?? []) if (typeof u.id === "string" && typeof u.username === "string") byId[u.id] = u.username;
    return { me: String(ctx.user?.id ?? ""), byId, people: (users ?? []).filter((u) => !u.disabled).map((u) => String(u.username)), groups: [...new Set([...(ctx.user?.roles ?? []), ...(roles ?? []).map((r) => String(r.name))])].slice(0, 200), listed: users !== null };
  })());
  return {
    directory,
    list: async (): Promise<WorkflowRow[]> => (await call<{ items?: WorkflowRow[] }>("GET", "/v1/workflows")).items ?? [],
    lastRun: async (id: string): Promise<RunRec | null> => ((await call<{ items?: RunRec[] }>("GET", wf(id) + "/runs?limit=1")).items ?? [])[0] ?? null,
    get: (id: string) => call<WorkflowRow>("GET", wf(id)),
    create: (def: Def) => call<WorkflowRow>("POST", "/v1/workflows", def),
    update: (id: string, def: Def, version: number) => call<WorkflowRow>("PUT", wf(id) + "?expectVersion=" + version, def),
    remove: (id: string) => call<void>("DELETE", wf(id)),
    validate: async (def: Def): Promise<Problem[]> => (await call<{ problems?: Problem[] }>("POST", "/v1/workflows/validate", def)).problems ?? [],
    start: (id: string, params: Json) => call<RunRec>("POST", wf(id) + "/runs", { params }),
    run: (runId: string) => call<RunRec>("GET", "/v1/workflow-runs/" + encodeURIComponent(runId)),
    runs: (id: string, o: { state?: string; cursor?: string | null } = {}) => call<{ items?: RunRec[]; nextCursor?: string | null }>("GET", wf(id) + "/runs?limit=25" + (o.state ? "&state=" + encodeURIComponent(o.state) : "") + (o.cursor ? "&cursor=" + encodeURIComponent(o.cursor) : "")),
    cancel: (runId: string) => call<RunRec>("POST", "/v1/workflow-runs/" + encodeURIComponent(runId) + "/cancel"),
    stepOutput: (runId: string, key: string, cursor?: string | null) => call<StepOut>("GET", "/v1/workflow-runs/" + encodeURIComponent(runId) + "/steps/" + encodeURIComponent(key) + "/output?limit=50" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : "")),
    access: (id: string) => call<Access>("GET", `/v1/resources/${TYPE}/${encodeURIComponent(id)}/access`),
    grant: (id: string, kind: "user" | "group", principal: string) => call<Access>("PUT", `/v1/resources/${TYPE}/${encodeURIComponent(id)}/grants`, { kind, principal, level: "execute" }),
    ungrant: (id: string, kind: string, principal: string) => call<Access>("DELETE", `/v1/resources/${TYPE}/${encodeURIComponent(id)}/grants?kind=${kind}&principal=${encodeURIComponent(principal)}`),
    delegations: async (id: string): Promise<Delegation[]> => (await call<{ items?: Delegation[] }>("GET", wf(id) + "/delegations")).items ?? [],
    /** What the server would record for this version (nothing is recorded): its ceiling, the pinned children and the end date. 409 when a newer version is stored. */
    previewApproval: (id: string, version: number, days?: number) => call<Delegation>("POST", wf(id) + "/delegations?dryRun=true", { version, ...(days ? { expiresInDays: days } : {}) }),
    /** Approves exactly what was shown: the version and the hash (and children map) the preview returned. 409 when either has changed since. */
    approve: (id: string, shown: { version: number; bindingHash: string; children?: Record<string, string> }, days?: number) => call<Delegation>("POST", wf(id) + "/delegations", { version: shown.version, bindingHash: shown.bindingHash, ...(shown.children ? { children: shown.children } : {}), ...(days ? { expiresInDays: days } : {}) }),
    revoke: (id: string, delegationId: string) => call<void>("DELETE", wf(id) + "/delegations/" + encodeURIComponent(delegationId)),
    datasources: async (): Promise<DataSourceRef[]> => { try { return ((await call<{ items?: { id: string; name?: string }[] }>("GET", "/v1/datasources?limit=200")).items ?? []).map((d) => ({ id: d.id, name: d.name || d.id })); } catch { return []; } },
  };
}
export type Api = ReturnType<typeof createApi>;

/** A data source as the step form offers it: the name a person knows and the id the definition stores. */
export interface DataSourceRef { id: string; name: string }
