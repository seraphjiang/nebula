// Calls of the Alerting page. Reads and group controls go through ctx.api.fetch, rule, acknowledge and silence writes through ctx.alerts: both are
// checked by the SDK host against the granted alerts:read, alerts:write and alerts:silence, and then by the server for the signed-in person (read, write
// and create on each rule, group and silence). Nothing here keeps a credential; errors become words in model.said().
import type { AlertRuleInput, ExtensionContext, SilenceInput } from "@nebula/sdk";
import type { AlertEvent, Can, Group, Identity, Instance, Rule, Silence } from "./model";
import { isAdmin, lastCheckedOf, pointsOf, type Fr } from "./model";

type Json = Record<string, unknown>;
const e = encodeURIComponent;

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
      const x = (j.error && typeof j.error === "object" ? j.error : j) as Json;
      throw Object.assign(new Error(String(x.message ?? `Request failed (${r.status}).`)), { code: x.code as string | undefined, hint: x.hint as string | undefined, status: r.status });
    }
    return j as T;
  };
  const items = async <T,>(path: string): Promise<T[]> => ((await call<{ items?: T[] }>("GET", path)).items ?? []);
  const alerts = () => { if (!ctx.alerts) throw new Error("ctx.alerts: this host does not offer alerting to extensions"); return ctx.alerts; };
  const P = "/v1/alerting";
  let known: { at: number; names: Promise<string[] | null> } | undefined;
  /** A refusal of the host about a missing permission, not an answer of the server. */
  const refused = (x: unknown) => /needs the "alerts:/.test(String((x as Error)?.message ?? ""));
  return {
    ctx,
    /** The samples of a rule's own query in the hours before an alert fired, for "when did it begin" (a range query, nothing stored). */
    async samples(r: { expr: { datasource?: string; query?: string; kind?: string } }, sinceMs: number): Promise<{ points: { t: number; v: number }[] }[]> {
      if (r.expr.kind !== "query" || !r.expr.datasource || !r.expr.query) return [];
      // X25.p19-7: a rule whose data source is gone (or not one this person may list) answered 404 on every Alerting load. The list of sources is read once (it is the same read the rest of the page uses); a source that is not in it is not asked.
      // R136-02: the list is read again when it is more than a minute old (a source made after the page opened is found within a minute), and a failed read skips nothing
      const read = () => (known = { at: Date.now(), names: ctx.data?.listDatasources ? ctx.data.listDatasources().then((l) => l.map((d) => [d.id, d.name]).flat(), () => null) : Promise.resolve(null) }).names;
      const have = await (known && Date.now() - known.at < 6e4 ? known.names : read());
      if (have && !have.includes(r.expr.datasource)) return [];
      const res = await ctx.api.fetch("/v1/query", { method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
        body: JSON.stringify({ datasource: r.expr.datasource, language: "promql", text: r.expr.query, mode: "range", step: "1m", timeRange: { from: new Date(sinceMs - 6 * 36e5).toISOString(), to: new Date(sinceMs + 5 * 6e4).toISOString() } }) });
      if (!res.ok) return [];
      return pointsOf(((await res.json()) as { frames?: Fr[] }).frames ?? []);
    },
    /** What this extension may do, read from the permissions the host reports (ctx.permissions). It used to be found by calling the server with made up ids,
     *  which wrote two `alerting.denied` audit rows and two 404s into the console on every visit (X25.p13-9); nothing is called now. A host that predates
     *  ctx.permissions falls back to the old probe. */
    async can(): Promise<Can> {
      const a = ctx.alerts;
      const base = { admin: isAdmin(ctx.user) };
      if (!a) return { read: false, write: false, silence: false, ...base };
      const has = (p: string) => ctx.permissions?.includes(p) === true;
      // X25.p17-2: the extension holds alerts:write, but a person whose own scopes lack write (a viewer) is not offered what the server refuses
      if (ctx.permissions) { const w = has("alerts:write") && (!ctx.user.scopes || ctx.user.scopes.some((s) => s === "write" || s === "admin")); return { read: has("alerts:read") || w, write: w, silence: has("alerts:silence"), ...base, ...(has("alerts:write") && !w ? { roleLimited: true } : {}) }; }
      const [r, w, s] = await Promise.all([
        a.groups().then(() => true, (x) => !refused(x)),
        a.ack("ar_aaaaaaaaaaaaaaaaaaaaaaaaaa", "0000000000000000").then(() => true, (x) => !refused(x)),
        a.expireSilence("as_aaaaaaaaaaaaaaaaaaaaaaaaaa").then(() => true, (x) => !refused(x)),
      ]);
      return { read: r || w, write: w, silence: s, ...base };
    },
    groups: () => items<Group>(`${P}/groups`),
    /** The service identities a group may run as (read only; Access manages them). */
    identities: () => items<Identity>("/v1/service-identities"),
    /** X25.p14-7: when the job that checks a group last ran (its last finished run); null when the person may not read jobs or none has run. */
    lastChecked: async (jobId: string): Promise<string | null> => { try { const j = await call<{ lastRun?: { state?: string; finishedAt?: string; startedAt?: string; scheduledFor?: string } }>("GET", "/v1/jobs/" + encodeURIComponent(jobId)); return lastCheckedOf(j.lastRun); } catch { return null; } },
    /** X25.p17-2: may this person read the job? A sentence only sends them to Jobs when they can (a hidden or missing job answers 403 or 404; any other failure counts as visible). */
    jobSeen: async (jobId: string): Promise<boolean> => { try { await call("GET", "/v1/jobs/" + encodeURIComponent(jobId)); return true; } catch (x) { const e = x as { status?: number; message?: string }; return !(e.status === 403 || e.status === 404 || /\b(403|404)\b|not found|forbidden/i.test(String(e.message ?? ""))); } },
    /** Dry run first: the server checks the name, interval and identity and nothing is stored. */
    checkGroup: (g: { name: string; interval: string; identity: string; shared?: boolean }) => call<Group>("POST", `${P}/groups?dryRun=true`, g),
    createGroup: (g: { name: string; interval: string; identity: string; shared?: boolean }) => call<Group>("POST", `${P}/groups`, g),
    rules: () => items<Rule>(`${P}/rules`),
    /** The alerts of every rule the person may read (the first 100 rules, like ctx.alerts.instances). */
    async instances(rules: Rule[]): Promise<Instance[]> {
      const out = await Promise.all(rules.slice(0, 100).map((r) => items<Instance>(`${P}/rules/${e(r.id)}/instances`).then((l) => l.map((x) => ({ ...x, rule: x.rule ?? r.id })), () => [] as Instance[])));
      return out.flat();
    },
    history: (rule: string) => items<AlertEvent>(`${P}/rules/${e(rule)}/history?limit=50`),
    silences: () => items<Silence>(`${P}/silences`),
    datasources: async (): Promise<{ id: string; name: string; type?: string }[]> => { try { return await items(`/v1/datasources`); } catch { return []; } },
    /** Dry run: the server checks the rule and nothing is stored. */
    checkRule: (r: AlertRuleInput) => alerts().createRule(r, { dryRun: true }),
    createRule: (r: AlertRuleInput) => alerts().createRule(r),
    ack: (rule: string, fingerprint: string, note?: string) => alerts().ack(rule, fingerprint, note),
    checkSilence: (s: SilenceInput) => alerts().createSilence(s, { dryRun: true }) as Promise<Silence>,
    createSilence: (s: SilenceInput) => alerts().createSilence(s) as Promise<Silence>,
    expireSilence: (id: string) => alerts().expireSilence(id),
    pause: (id: string, until: string, reason: string) => call<Group>("POST", `${P}/groups/${e(id)}/pause`, { until, reason }),
    resume: (id: string) => call<Group>("POST", `${P}/groups/${e(id)}/resume`),
  };
}
export type Api = ReturnType<typeof createApi>;
