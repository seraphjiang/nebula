// Calls of the Jobs page. Every call goes through ctx.api.fetch (the SDK host guard decides what an extension may change); nothing here keeps
// a credential, and errors are turned into plain words by model.said().
import type { ExtensionContext } from "@nebula/sdk";
import type { Health, Job, ReportRun, RunRec } from "./model";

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
    /** The name of a service identity; null when the person may not read it. */
    identityName: async (id: string): Promise<string | null> => { try { return (await call<{ name?: string }>("GET", "/v1/service-identities/" + encodeURIComponent(id))).name ?? null; } catch { return null; } },
    runs: async (id: string, cursor?: string | null): Promise<{ items: RunRec[]; nextCursor: string }> => {
      const j = await call<{ items?: RunRec[]; nextCursor?: string }>("GET", job(id) + "/runs?limit=25" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
      return { items: j.items ?? [], nextCursor: j.nextCursor ?? "" };
    },
    runNow: (id: string) => call<RunRec>("POST", job(id) + "/runs"),
    cancel: (runId: string) => call<RunRec>("POST", "/v1/job-runs/" + encodeURIComponent(runId) + "/cancel"),
    pause: (id: string, until: string, reason: string) => call<Job>("POST", job(id) + "/pause", { until, reason }),
    resume: (id: string) => call<Job>("POST", job(id) + "/resume"),
    /** Approves exactly the version that was shown: the hash is the one the page loaded; a job changed since answers 409. */
    /** The page behind the link of a delivered report: metadata only (the person needs read on the report now). */
    reportRun: (runId: string) => call<ReportRun>("GET", "/v1/report-runs/" + encodeURIComponent(runId)),
    /** The file of a run: fetched through the SDK (so the base path and the session are right) and saved as a download. */
    async downloadReport(runId: string): Promise<void> {
      const r = await ctx.api.fetch("/v1/report-runs/" + encodeURIComponent(runId) + "/artifact");
      if (!r.ok) {
        let j: Json = {};
        try { j = (await r.json()) as Json; } catch { /* no body */ }
        const e = (j.error && typeof j.error === "object" ? j.error : j) as Json;
        throw Object.assign(new Error(String(e.message ?? `Request failed (${r.status}).`)), { code: e.code as string | undefined, hint: e.hint as string | undefined, status: r.status });
      }
      const name = /filename="([A-Za-z0-9._-]{1,100})"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? "report";
      const url = URL.createObjectURL(await r.blob());
      const a = document.createElement("a"); a.href = url; a.download = name; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
    },
    /** The checks of an approval without the approval (dry run): rejects with the server's plain refusal when approving cannot work here (P11-05). */
    checkApprove: (id: string, hash: string) => call<unknown>("POST", job(id) + "/approve?dryRun=true", { hash }),
    approve: (id: string, hash: string) => call<Job>("POST", job(id) + "/approve", { hash }),
  };
}
export type Api = ReturnType<typeof createApi>;
