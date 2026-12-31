// Calls of the Extension center page. Every call goes through ctx.api.fetch (the SDK host guard needs center:admin for /v1/center, and the server
// then decides by the signed-in person: a publisher reaches only own objects). Nothing here keeps a credential; errors become words in model.said().
import type { ExtensionContext } from "@nebula/sdk";
import type { CenterExt, Info, Publisher, Submission } from "./model";
import { failedRequest } from "../../../_shared/src/plain";

type Json = Record<string, unknown>;
const e = encodeURIComponent;

export function createApi(ctx: ExtensionContext) {
  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const headers: Record<string, string> = {};
    const form = typeof FormData !== "undefined" && body instanceof FormData;
    if (body !== undefined && !form) headers["Content-Type"] = "application/json";
    if (method !== "GET") headers["Idempotency-Key"] = crypto.randomUUID();
    const r = await ctx.api.fetch(path, { method, headers, body: body === undefined ? undefined : form ? (body as FormData) : JSON.stringify(body) });
    if (r.status === 204) return undefined as T;
    let j: Json = {};
    try { j = (await r.json()) as Json; } catch { /* no body */ }
    if (!r.ok) {
      const x = (j.error && typeof j.error === "object" ? j.error : j) as Json;
      throw failedRequest(r, x, { rawCode: true });
    }
    return j as T;
  };
  const P = "/v1/center";
  const sub = (id: string) => `${P}/submissions/${e(id)}`;
  const ver = (id: string, v: string) => `${P}/extensions/${e(id)}/versions/${e(v)}`;
  const items = async <T,>(path: string): Promise<T[]> => ((await call<{ items?: T[] }>("GET", path)).items ?? []);
  return {
    info: () => call<Info>("GET", P),
    /** The caller's own account, or null when there is none (optional=true answers 200 registered:false, so the console logs no 404). */
    me: async (): Promise<Publisher | null> => { // optional=true: no publisher account is a 200 { registered: false } (p23-5), not a 404 the console logs
      const r = await call<Publisher | { registered: false }>("GET", `${P}/publishers/me?optional=true`);
      return "registered" in r && r.registered === false ? null : (r as Publisher);
    },
    publishers: () => items<Publisher>(`${P}/publishers`),
    invite: (b: { boundUser?: string; note?: string; validitySeconds?: number }) => call<{ code: string; expiresAt: string; boundUser?: string }>("POST", `${P}/invites`, b),
    signup: (b: { invite: string; id: string; displayName: string; contact: string; publicKey: string }) => call<Publisher>("POST", `${P}/publishers`, b),
    setStatus: (id: string, status: string, reason: string) => call<Publisher>("POST", `${P}/publishers/${e(id)}/status`, { status, reason }),
    addKey: (publicKey: string) => call<Publisher>("POST", `${P}/publishers/me/keys`, { publicKey }),
    retireKey: (keyId: string) => call<Publisher>("DELETE", `${P}/publishers/me/keys/${e(keyId)}`),
    rotateKey: (keyId: string, publicKey: string, statements: { extension: string; expires: string; signature: string }[]) => call<Publisher>("POST", `${P}/publishers/me/keys/${e(keyId)}/rotate`, { publicKey, statements }),
    revokeKey: (keyId: string, reason: string) => call<Publisher>("POST", `${P}/publishers/keys/${e(keyId)}/revoke`, { reason }),
    claim: (prefix: string, domain?: string) => call<Publisher>("POST", `${P}/publishers/me/namespaces`, domain ? { prefix, domain } : { prefix }),
    checkClaim: (prefix: string) => call<Publisher>("POST", `${P}/publishers/me/namespaces/check`, { prefix }),
    verifyNamespace: (prefix: string, note: string) => call<Publisher>("POST", `${P}/namespaces/verify`, { prefix, note }),
    submissions: (state?: string) => items<Submission>(`${P}/submissions${state ? "?state=" + e(state) : ""}`),
    submission: (id: string) => call<Submission>("GET", sub(id)),
    submit: (pkg: File, signature: string) => { const f = new FormData(); f.append("package", pkg, pkg.name); f.append("signature", signature); return call<Submission>("POST", `${P}/submissions`, f); },
    comment: (id: string, text: string) => call<Submission>("POST", sub(id) + "/comment", { text }),
    requestChanges: (id: string, reason: string) => call<Submission>("POST", sub(id) + "/request-changes", { reason }),
    reject: (id: string, reason: string) => call<Submission>("POST", sub(id) + "/reject", { reason }),
    approve: (id: string) => call<Submission>("POST", sub(id) + "/approve"),
    publish: (id: string) => call<Submission>("POST", sub(id) + "/publish"),
    extensions: () => items<CenterExt>(`${P}/extensions`),
    yank: (id: string, v: string, reason: string) => call<CenterExt>("POST", ver(id, v) + "/yank", { reason }),
    unyank: (id: string, v: string) => call<CenterExt>("POST", ver(id, v) + "/unyank"),
    deprecate: (id: string, v: string, message: string) => call<CenterExt>("POST", ver(id, v) + "/deprecate", { message }),
    revoke: (id: string, v: string, reason: string) => call<CenterExt>("POST", ver(id, v) + "/revoke", { reason }),
  };
}
export type Api = ReturnType<typeof createApi>;
