// Calls of the Jobs page. Every call goes through ctx.api.fetch (the SDK host guard decides what an extension may change); nothing here keeps
// a credential, and errors are turned into plain words by model.said().
import type { ExtensionContext } from "@nebula/sdk";
import type { Health, Job, RunRec } from "./model";

type Json = Record<string, unknown>;

export function createApi(ctx: ExtensionContext) {
  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET") headers["Idempotency-Key"] = crypto.randomUUID();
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
  const job = (id: string) => "/v1/jobs/" + encodeURIComponent(id);
  return {
    list: async (): Promise<{ items: Job[]; health: Health }> => { const j = await call<{ items?: Job[]; health?: Health }>("GET", "/v1/jobs"); return { items: j.items ?? [], health: j.health ?? { state: "ok" } }; },
    get: (id: string) => call<Job>("GET", job(id)),
    runs: async (id: string, cursor?: string | null): Promise<{ items: RunRec[]; nextCursor: string }> => {
      const j = await call<{ items?: RunRec[]; nextCursor?: string }>("GET", job(id) + "/runs?limit=25" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
      return { items: j.items ?? [], nextCursor: j.nextCursor ?? "" };
    },
    runNow: (id: string) => call<RunRec>("POST", job(id) + "/runs"),
    cancel: (runId: string) => call<RunRec>("POST", "/v1/job-runs/" + encodeURIComponent(runId) + "/cancel"),
    pause: (id: string, until: string, reason: string) => call<Job>("POST", job(id) + "/pause", { until, reason }),
    resume: (id: string) => call<Job>("POST", job(id) + "/resume"),
    /** Approves exactly the version that was shown: the hash is the one the page loaded; a job changed since answers 409. */
    approve: (id: string, hash: string) => call<Job>("POST", job(id) + "/approve", { hash }),
  };
}
export type Api = ReturnType<typeof createApi>;
