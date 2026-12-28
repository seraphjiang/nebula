// State and API calls of the Access page. Reads come from the `/v1/access/*` list endpoints plus people and data sources; writes are
// session only, idempotent and are always sent as a dry run first (the server validates and refuses with its own plain codes) and only then
// for real. Nothing here keeps a credential; the page runs with the signed-in session.
import type { ExtensionContext } from "@nebula/sdk";
import { actorOf, emptyDirectory, plainError, type Actor, type AccType, type Binding, type Datasource, type Directory, type Group, type Person, type Plain, type Role, type Step, type Template } from "./model";

export interface Ui { mode: "person" | "resource"; pick: { kind: "user" | "group"; id: string } | null; group: string }
export interface State { ui: Ui; loading: boolean; error: Plain | null; dir: Directory; actor: Actor; busy: boolean; loaded: boolean; truncated: boolean }
type Json = Record<string, unknown>;

export function createStore(ctx: ExtensionContext) {
  const mine = (): readonly string[] => ctx.user.scopes ?? [];
  let s: State = { ui: { mode: "person", pick: null, group: "" }, loading: true, error: null, dir: emptyDirectory(), actor: actorOf(ctx.user.id, mine(), emptyDirectory()), busy: false, loaded: false, truncated: false };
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
      throw Object.assign(new Error(String(e.message ?? `Request failed (${r.status}).`)), { code: e.code as string | undefined, hint: e.hint as string | undefined, status: r.status });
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
        if (my !== seq) return;
        const dir: Directory = { people, groups: withMembers, roles, templates, bindings, types, datasources: ds.items ?? [] };
        set({ loading: false, loaded: true, dir, actor: actorOf(ctx.user.id, mine(), dir), truncated: !!ds.nextCursor });
      } catch (e) { if (my === seq) set({ loading: false, error: plainError(e) }); }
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
