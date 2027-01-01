// State and API calls of the Access page. Reads come from the `/v1/access/*` list endpoints plus people and data sources; writes are
// session only, idempotent and are always sent as a dry run first (the server validates and refuses with its own plain codes) and only then
// for real. Nothing here keeps a credential; the page runs with the signed-in session.
import type { ExtensionContext } from "@nebula/sdk";
import { actorOf, emptyDirectory, plainError, svcPlainError, type SvcBinding, type SvcIdentity, type Actor, type AccType, type Binding, type Datasource, type Directory, type Group, type Person, type Plain, type Role, type Step, type Template } from "./model";
import { failedRequest } from "../../../_shared/src/plain";

/** What the server says about one identity's sharing: what the caller may do, who else may use it (only a caller who may share sees the list). */
export interface IdentityUse { ownedByMe: boolean; workspace: boolean; mine: string[]; grants?: { kind: "user" | "group" | "everyone"; id: string; name?: string; level: string }[] }
export interface Ui { mode: "person" | "resource"; pick: { kind: "user" | "group"; id: string } | null; group: string; identity: string }
export interface State { ui: Ui; loading: boolean; error: Plain | null; dir: Directory; actor: Actor; busy: boolean; loaded: boolean; truncated: boolean; identities: SvcIdentity[]; svc: { createBlocked: string; credentials: boolean } }
type Json = Record<string, unknown>;
/** R150-01: what removing a person erases or hands over, as numbers (DELETE /v1/auth/users/{id} answers `{ dryRun, counts }`). */
export type RemovalCounts = Partial<Record<"sessions" | "tokens" | "agentConversations" | "feedbackItems" | "personalStorage" | "privateDashboards" | "privateObjects" | "sharedDashboardsHandedOver" | "otherObjectsHandedOver" | "serviceIdentitiesRevoked" | "channelRecipientEntries", number>>;

export function createStore(ctx: ExtensionContext) {
  const mine = (): readonly string[] => ctx.user.scopes ?? [];
  let s: State = { ui: { mode: "person", pick: null, group: "", identity: "" }, loading: true, error: null, dir: emptyDirectory(), actor: actorOf(ctx.user.id, mine(), emptyDirectory()), busy: false, loaded: false, truncated: false, identities: [], svc: { createBlocked: "", credentials: true } };
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) { try { f(); } catch (e) { ctx.log.warn("access subscriber failed", { error: String((e as Error)?.message ?? e) }); } } };
  let seq = 0;

  const call = async <T,>(method: string, path: string, body?: unknown, dry = false): Promise<T> => {
    const url = dry ? path + (path.includes("?") ? "&" : "?") + "dryRun=true" : path;
    const r = await ctx.api.fetch(url, { method, headers: body === undefined ? (method === "GET" || method === "DELETE" ? {} : { "Idempotency-Key": crypto.randomUUID() }) : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    if (r.status === 204) return undefined as T;
    let j: Json = {};
    try { j = (await r.json()) as Json; } catch { /* no JSON body */ }
    if (!r.ok) {
      const e = (j.error && typeof j.error === "object" ? j.error : j) as Json;
      const wait = Number(r.headers?.get("Retry-After"));
      throw Object.assign(failedRequest(r, e, { rawCode: true }), r.status === 429 && Number.isFinite(wait) && wait > 0 ? { wait } : {}, Number.isInteger(e.triesLeft) ? { triesLeft: e.triesLeft } : {}); // X25.p63: triesLeft of a wrong confirmation password; R152-01: the whole wait of a lockout (the shared parser stops at 60 s)
    }
    return j as T;
  };
  const items = async <T,>(path: string): Promise<T[]> => ((await call<{ items?: T[] }>("GET", path)).items ?? []);

  const api = {
    get: () => s,
    /** Where the person is on the page. Kept here, not in the view, because changing tab opens another route and mounts the page again. */
    setUi(p: Partial<Ui>) { set({ ui: { ...s.ui, ...p } }); },
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    async load() {
      const my = ++seq;
      set({ loading: true, error: null });
      try {
        const [people, groups, roles, templates, bindings, types, ds] = await Promise.all([
          items<Person>("/v1/auth/users"), items<Group>("/v1/access/groups"), items<Role>("/v1/access/roles"), items<Template>("/v1/access/role-templates"),
          items<Binding>("/v1/access/bindings"), items<AccType>("/v1/access/types"), call<{ items?: Datasource[]; nextCursor?: string | null }>("GET", "/v1/datasources?limit=200"),
        ]);
        // member lists are only in the detail of one group: read the local groups that have members, a few at a time
        const withMembers: Group[] = groups.map((g) => ({ ...g }));
        const todo = withMembers.filter((g) => g.source === "local" && g.memberCount > 0);
        for (let i = 0; i < todo.length; i += 6) {
          await Promise.all(todo.slice(i, i + 6).map(async (g) => { const d = await call<Group>("GET", "/v1/access/groups/" + encodeURIComponent(g.id)); g.members = d.members ?? []; }));
        }
        // service identities are optional on a server: a failure to read them leaves the other tabs working
        const identities = await items<SvcIdentity>("/v1/service-identities").catch(() => [] as SvcIdentity[]);
        if (my !== seq) return;
        const dir: Directory = { people, groups: withMembers, roles, templates, bindings, types, datasources: ds.items ?? [] };
        set({ loading: false, loaded: true, identities, dir, actor: actorOf(ctx.user.id, mine(), dir), truncated: !!ds.nextCursor });
      } catch (e) { if (my === seq) set({ loading: false, error: plainError(e) }); }
    },
    /** X25.p23-3: clear a person's sign-in lock with the administrator's own password. Answers whether a lock was holding. Throws the plain refusal (wrong password with tries left, a lock). */
    async unlockPerson(id: string, password: string): Promise<{ signInLocked: boolean; stepUpLocked: boolean }> {
      try { const r = await call<{ signInLocked?: boolean; stepUpLocked?: boolean }>("POST", "/v1/auth/users/" + encodeURIComponent(id) + "/unlock", { password }); await api.load(); return { signInLocked: !!r?.signInLocked, stepUpLocked: !!r?.stepUpLocked }; } catch (e) { throw plainError(e); }
    },
    /** X25.p21-5: remove a person. dry = every check of the real call (password, person, successor, what you may remove, last administrator) and the counts of what it would do; the real call erases. Throws the plain refusal; reads the list again after the real one. */
    async removePerson(id: string, password: string, successor: string, dry: boolean): Promise<RemovalCounts> {
      let counts: RemovalCounts = {};
      try { counts = (await call<{ counts?: RemovalCounts }>("DELETE", "/v1/auth/users/" + encodeURIComponent(id), { password, successor }, dry))?.counts ?? {}; } catch (e) { throw plainError(e); }
      if (!dry) await api.load();
      return counts;
    },
    /** Run one change: first as a dry run (nothing changes, the server may refuse), then for real; then reload. Throws the plain refusal. */
    async commit(fn: (dry: boolean) => Promise<unknown>): Promise<void> {
      set({ busy: true });
      try {
        await fn(true);
        await fn(false);
      } catch (e) { set({ busy: false }); throw plainError(e); }
      set({ busy: false });
      await api.load();
    },
    createGroup: (name: string, description: string) => api.commit((dry) => call("POST", "/v1/access/groups", { name, ...(description ? { description } : {}) }, dry)),
    updateGroup: (id: string, description: string) => api.commit((dry) => call("PATCH", "/v1/access/groups/" + encodeURIComponent(id), { description }, dry)),
    deleteGroup: (id: string) => api.commit((dry) => call("DELETE", "/v1/access/groups/" + encodeURIComponent(id), undefined, dry)),
    addMember: (id: string, user: string) => api.commit((dry) => call("PUT", `/v1/access/groups/${encodeURIComponent(id)}/members/${encodeURIComponent(user)}`, undefined, dry)),
    removeMember: (id: string, user: string) => api.commit((dry) => call("DELETE", `/v1/access/groups/${encodeURIComponent(id)}/members/${encodeURIComponent(user)}`, undefined, dry)),
    putRole: (name: string, scopes: string[], datasources: string[]) => api.commit((dry) => call("PUT", "/v1/access/roles/" + encodeURIComponent(name), { scopes, datasources }, dry)),
    deleteRole: (name: string) => api.commit((dry) => call("DELETE", "/v1/access/roles/" + encodeURIComponent(name), undefined, dry)),
    bind: (kind: "user" | "group", principal: string, role: string) => api.commit((dry) => call("PUT", "/v1/access/bindings", { kind, principal, role }, dry)),
    unbind: (kind: "user" | "group", principal: string, role: string) => api.commit((dry) => call("DELETE", `/v1/access/bindings?kind=${kind}&principal=${encodeURIComponent(principal)}&role=${encodeURIComponent(role)}`, undefined, dry)),
    /** Service identities. Creating and enabling are session only and checked first as a dry run; the page never holds a credential except the one
     *  it has just been given to show once (issueCredential), and that is not kept in the store. */
    async createIdentity(b: { name: string; purpose: string; purposeKind: string; scopes: string[]; datasources: string[] }): Promise<void> {
      set({ busy: true });
      try { await call("POST", "/v1/service-identities", b, true); await call("POST", "/v1/service-identities", b); } catch (e) { set({ busy: false }); throw svcPlainError(e); }
      set({ busy: false }); await api.load();
    },
    /** What the server will allow, found by two dry runs (nothing is stored): making an identity (some security levels need a step up this server cannot ask
     *  for yet) and issuing a credential (a setting). Run when the Service identities tab opens, never while loading. A failed probe leaves the controls usable. */
    async probeIdentities(): Promise<void> {
      let createBlocked = ""; let credentials = true;
      await call("POST", "/v1/service-identities", { name: "access-probe", purpose: "probe", purposeKind: "report", scopes: ["read"], datasources: [] }, true).catch((e) => { const c = svcPlainError(e); if (c.code === "step_up_required" || c.code === "four_eyes_unavailable") createBlocked = c.text; });
      const live = s.identities.find((i) => i.state === "active");
      if (live) await call("POST", `/v1/service-identities/${live.id}/credentials`, {}, true).catch((e) => { if (svcPlainError(e).code === "credentials_disabled") credentials = false; });
      set({ svc: { createBlocked, credentials } });
    },
    async stopIdentity(id: string, action: "disable" | "revoke" | "enable"): Promise<void> {
      set({ busy: true });
      try {
        if (action === "enable") { await call("POST", `/v1/service-identities/${id}/state`, { action }, true); await call("POST", `/v1/service-identities/${id}/state`, { action }); }
        else await call("POST", `/v1/service-identities/${id}/${action}`);
      } catch (e) { set({ busy: false }); throw svcPlainError(e); }
      set({ busy: false }); await api.load();
    },
    /** Issue or rotate a credential. The secret is returned to the caller once and goes nowhere else. */
    async issueCredential(id: string): Promise<{ token: string; expiresAt: string }> {
      set({ busy: true });
      try { await call("POST", `/v1/service-identities/${id}/credentials`, {}, true); const r = await call<{ token: string; expiresAt: string }>("POST", `/v1/service-identities/${id}/credentials`, {}); set({ busy: false }); void api.load(); return r; }
      catch (e) { set({ busy: false }); throw svcPlainError(e); }
    },
    /** The workflows or jobs a person may bind an identity to, for a picker (P11-10); an empty list leaves the page with the free text box. */
    async bindableSubjects(kind: "workflow" | "job"): Promise<{ id: string; name: string }[]> {
      try { return (await items<{ id: string; name?: string }>(kind === "workflow" ? "/v1/workflows" : "/v1/jobs")).map((x) => ({ id: x.id, name: x.name || x.id })); } catch { return []; }
    },
    /** X25.p18-1: who may use a service identity (the `use` right, docs/SERVICE-IDENTITIES.md 4), through the same access calls as every shared object. Never for everyone. */
    async identityUse(id: string): Promise<IdentityUse> { try { return await call<IdentityUse>("GET", `/v1/resources/core.serviceidentity/${encodeURIComponent(id)}/access`); } catch (e) { throw svcPlainError(e); } },
    async grantUse(id: string, kind: "user" | "group", principal: string): Promise<IdentityUse> {
      const u = `/v1/resources/core.serviceidentity/${encodeURIComponent(id)}/grants`, b = { kind, principal, level: "use" };
      try { await call("PUT", u, b, true); return await call<IdentityUse>("PUT", u, b); } catch (e) { throw svcPlainError(e); }
    },
    async revokeUse(id: string, kind: "user" | "group", principal: string): Promise<IdentityUse> {
      try { return await call<IdentityUse>("DELETE", `/v1/resources/core.serviceidentity/${encodeURIComponent(id)}/grants?kind=${kind}&principal=${encodeURIComponent(principal)}`); } catch (e) { throw svcPlainError(e); }
    },
    async identityBinding(kind: "workflow" | "job", subject: string): Promise<SvcBinding | null> {
      try { return await call<SvcBinding>("GET", `/v1/service-identity-bindings/${kind}/${encodeURIComponent(subject)}`); } catch (e) { if ((e as { status?: number }).status === 404) return null; throw svcPlainError(e); }
    },
    /** Several binding changes of one preset. Every step is first checked as a dry run against the current state, so most refusals stop before anything
     *  changes. That is not a transaction: a step can still fail after earlier real ones (a change made by someone else in between, or the actor's own
     *  rights shrinking). The steps are ordered by planLevel so a stop leaves the safer state (new level given, old ones kept), and the error then says
     *  how many steps were applied. */
    async applySteps(steps: Step[]): Promise<void> {
      const one = (st: Step, dry: boolean) => st.op === "put" ? call("PUT", "/v1/access/bindings", { kind: st.kind, principal: st.principal, role: st.role }, dry)
        : call("DELETE", `/v1/access/bindings?kind=${st.kind}&principal=${encodeURIComponent(st.principal)}&role=${encodeURIComponent(st.role)}`, undefined, dry);
      set({ busy: true });
      let applied = 0;
      try {
        for (const st of steps) await one(st, true);
        for (const st of steps) { await one(st, false); applied++; }
      } catch (e) {
        set({ busy: false }); await api.load();
        const p = plainError(e);
        throw applied > 0 ? { ...p, text: `Only the first ${applied} of ${steps.length} steps were applied. ${p.text} Check the person's access below and try again.` } : p;
      }
      set({ busy: false });
      await api.load();
    },
  };
  return api;
}
export type Store = ReturnType<typeof createStore>;
