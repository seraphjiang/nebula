// Commands behind the built-in screens. The buttons in admin.tsx and mine.tsx call these (through `bindViewCommands`), and so does
// the automation API: one code path, one set of permission checks (the client checks the scope early, the server always decides).
import type { Commands, Source } from "../automation/commands";
import type { Api } from "./api";
import { stashPrefill } from "./prefill";
import { getCommands } from "../automation/instance";
import { ops, type Ops } from "./ops";
import type { Ext, Policy } from "./types";

const obj = (properties: Record<string, unknown> = {}, required: string[] = []) => ({ type: "object", additionalProperties: false, properties, ...(required.length ? { required } : {}) });
const id = { type: "string", minLength: 1, maxLength: 200 };
const POLICIES = ["opt-in", "default-on", "required"];
const brief = (e: Ext) => ({ id: e.id, name: e.name ?? e.id, version: e.version, state: e.state, policy: e.policy, signed: !!e.verified,
  requestedPermissions: e.requestedPermissions ?? [], pendingPermissions: e.pendingPermissions ?? [], grantedPermissions: e.grantedPermissions ?? [] });

interface Ds { id: string; name: string; type: string; default?: boolean; config?: Record<string, unknown>; queryLanguages?: string[] }
interface DsType { id: string; label: string; source?: string; configSchema: unknown; credentialSchema: unknown; capabilities?: string[]; queryLanguages?: string[]; testConnection?: boolean; datasourceCount?: number; defaultDatasourceId?: string }
const dsBrief = (x: Ds) => ({ id: x.id, name: x.name, type: x.type, default: x.default === true, config: x.config ?? {}, queryLanguages: x.queryLanguages ?? [] });
const typeBrief = (t: DsType) => ({ id: t.id, label: t.label, source: t.source ?? "builtin", configSchema: t.configSchema, credentialSchema: t.credentialSchema, queryLanguages: t.queryLanguages ?? [], testConnection: t.testConnection === true, datasourceCount: t.datasourceCount ?? 0, defaultDatasourceId: t.defaultDatasourceId });

/** Credentials must never travel through a scripted command: its input lands in an agent transcript, tool-call logs and approval diffs. */
function refuseLiteralSecrets(secrets: unknown): void {
  if (secrets && typeof secrets === "object" && Object.values(secrets as Record<string, unknown>).some((v) => v !== null)) {
    throw new Error("secrets_not_allowed: credentials cannot be passed by a script or agent (they would end up in the transcript). Use secretsFromUser:true so a person types them into the redacted form, or remove one with {field: null}.");
  }
}

export interface ViewCommandDeps {
  navigate(path: string): void;
  hasSession(): boolean;
  signOut(): Promise<void>;
  selectDatasource(id: string): void;
  selectedDatasource(): string | null;
}

/** An api whose requests say they come from a scripted command (X-Nebula-Source), so the server's audit events can tell them from clicks. */
function labelled(api: Api, source: Source): Api {
  if (source !== "automation") return api;
  const request: Api["request"] = (method, path, o) => api.request(method, path, { ...o, headers: { ...o?.headers, "X-Nebula-Source": "automation" } });
  return { request, get: (path, query, signal) => request("GET", path, { query, signal }) };
}

const bound = new WeakMap<Commands, { api: Api; off: { dispose(): void }[] }>();

/** Registers the commands of the built-in screens for `api` (replacing an earlier registration made for another api). */
export function registerViewCommands(c: Commands, api: Api, d: Partial<ViewCommandDeps> = {}): void {
  const prev = bound.get(c);
  if (prev?.api === api) return;
  prev?.off.forEach((x) => x.dispose());
  const A = (cx: { source: Source }) => labelled(api, cx.source);
  const r = (spec: Parameters<Commands["register"]>[0]) => c.register({ source: "shell", ...spec });
  const off = [
    r({ id: "extension.list", description: "List the extensions installed in this workspace with their state, policy and permissions.", input: obj(), run: async (_i, cx) => ({ items: (await ops(A(cx)).extensions()).map(brief) }) }),
    r({ id: "extension.store", description: "Search the extension store for extensions that can be installed.", scope: "admin",
      input: obj({ q: { type: "string", maxLength: 200 }, category: { type: "string", maxLength: 100 } }),
      run: async (i, cx) => ({ items: (await ops(A(cx)).store((i.q as string) ?? "", (i.category as string) ?? "")).map((s) => ({ id: s.id, name: s.name ?? s.id, version: s.latestVersion, publisher: s.publisher, signed: !!s.verified, requestedPermissions: s.requestedPermissions ?? [], installed: !!s.installed })) }) }),
    r({ id: "extension.install", description: "Install an extension from the store. It starts blocked: it needs extension.approve before anyone can use it. Unsigned extensions need allowUnsigned: true.", scope: "admin",
      input: obj({ id, allowUnsigned: { type: "boolean" }, withDependencies: { type: "boolean" }, confirm: { type: "string", maxLength: 200 } }, ["id"]),
      run: async (i, cx) => ops(A(cx)).install(i.id as string, i.allowUnsigned === true, i.withDependencies === true ? { withDependencies: true, confirm: i.confirm as string | undefined } : {}) }),
    r({ id: "extension.approve", description: "Approve an installed extension: choose who can use it and grant the listed permissions (use the pendingPermissions from extension.list).", scope: "admin",
      input: obj({ id, policy: { type: "string", enum: POLICIES }, grantPermissions: { type: "array", maxItems: 50, items: { type: "string", maxLength: 200 } } }, ["id", "policy", "grantPermissions"]),
      run: async (i, cx) => ops(A(cx)).approve(i.id as string, i.policy as Policy, i.grantPermissions as string[]) }),
    r({ id: "extension.policy", description: "Change who can use an installed extension (blocked, opt-in, default-on or required).", scope: "admin",
      input: obj({ id, policy: { type: "string", enum: ["blocked", ...POLICIES] } }, ["id", "policy"]), run: async (i, cx) => ops(A(cx)).setPolicy(i.id as string, i.policy as Policy) }),
    r({ id: "extension.uninstall", description: "Uninstall an extension for every user of this workspace. Destructive.", scope: "admin", destructive: true,
      input: obj({ id, cascade: { type: "boolean" }, confirm: { type: "string", maxLength: 200 } }, ["id"]),
      run: async (i, cx) => { await ops(A(cx)).uninstall(i.id as string, i.cascade === true ? { cascade: true, confirm: i.confirm as string | undefined } : {}); return { uninstalled: i.id }; } }),
    r({ id: "extension.enable", description: "Turn an approved extension on or off for the current user.",
      input: obj({ id, enabled: { type: "boolean" } }, ["id", "enabled"]), run: async (i, cx) => ops(A(cx)).setMine(i.id as string, i.enabled as boolean) }),
    r({ id: "extension.upload", description: "Upload a .nebulaext package (base64) for review and later install. With dryRun the package is only validated. Returns the review: permissions, dependencies, signature, what it would replace. Install it afterwards with extension.install and registry \"upload\".", scope: "admin",
      input: obj({ packageBase64: { type: "string", minLength: 1 }, signature: { type: "string", maxLength: 8192 }, dryRun: { type: "boolean" } }, ["packageBase64"]),
      run: async (i, cx) => {
        const bin = atob(i.packageBase64 as string);
        const bytes = new Uint8Array(bin.length);
        for (let k = 0; k < bin.length; k++) bytes[k] = bin.charCodeAt(k);
        const form = new FormData();
        form.append("package", new Blob([bytes], { type: "application/gzip" }), "upload.nebulaext");
        if (i.signature) form.append("signature", i.signature as string);
        return A(cx).request("POST", "/v1/extensions/upload", { form, query: i.dryRun ? { dryRun: "true" } : undefined });
      } }),
    r({ id: "registry.list", description: "List the registries extensions can be installed from (upload, operator registries, tenant registries) and the registry types with their settings schemas.", scope: "admin", input: obj(),
      run: async (_i, cx) => { const a = A(cx); const [regs, types] = await Promise.all([a.get<{ items: unknown[] }>("/v1/store/registries"), a.get<{ items: unknown[] }>("/v1/store/registry-types")]); return { registries: regs.items, types: types.items }; } }),
    r({ id: "registry.add", description: "Add a tenant extension registry (type from registry.list, settings follow its schema, for example an S3 bucket). Credentials are never accepted from scripts or agents: settings only carry a credentialsRef; a person sets the credentials in Settings.", scope: "admin",
      input: obj({ name: { type: "string", minLength: 1, maxLength: 63 }, type: { type: "string", minLength: 1, maxLength: 64 }, settings: { type: "object" }, dryRun: { type: "boolean" } }, ["name", "type"]),
      run: async (i, cx) => A(cx).request("POST", "/v1/store/registries", { body: { name: i.name, type: i.type, settings: i.settings ?? {} }, query: i.dryRun ? { dryRun: "true" } : undefined }) }),
    r({ id: "registry.remove", description: "Remove a tenant extension registry. Installed extensions keep running. Destructive.", scope: "admin", destructive: true, input: obj({ name: { type: "string", minLength: 1, maxLength: 63 } }, ["name"]),
      run: async (i, cx) => { await A(cx).request("DELETE", `/v1/store/registries/${encodeURIComponent(i.name as string)}`); return null; } }),
    r({ id: "datasource.list", description: "List the data sources of this workspace.", input: obj(), run: async (_i, cx) => {
      const p = await A(cx).get<{ items: Ds[] }>("/v1/datasources", { limit: 200 });
      return { items: p.items.map((x) => ({ id: x.id, name: x.name, type: x.type, default: x.default === true })), selected: d.selectedDatasource?.() ?? null };
    } }),
    r({ id: "datasource.select", description: "Select the data source the agent and the extensions work with.",
      input: obj({ id }, ["id"]), run: async (i, cx) => { const x = await A(cx).get<{ id: string; name: string }>(`/v1/datasources/${encodeURIComponent(i.id as string)}`); d.selectDatasource?.(x.id); return { selected: x.id, name: x.name }; } }),
    r({ id: "datasource.types", description: "List the datasource types (opensearch, prometheus, clickhouse, ...) with their config and credential schemas, query languages, and how many datasources of each exist.", input: obj(),
      run: async (_i, cx) => ({ items: (await A(cx).get<{ items: DsType[] }>("/v1/datasource-types")).items.map(typeBrief) }) }),
    r({ id: "datasource.get", description: "Read one data source (name, type, config, default flag). Secrets are never returned.", input: obj({ id }, ["id"]),
      run: async (i, cx) => dsBrief(await A(cx).get<Ds>(`/v1/datasources/${encodeURIComponent(i.id as string)}`)) }),
    r({ id: "datasource.create", description: "Create a data source of a type from datasource.types. config follows the type's configSchema. Credentials are never accepted from scripts or agents (they would enter the transcript): pass secretsFromUser:true and a person types them into the redacted form that opens. A workspace can have many per type; the first one is the default.", scope: "admin",
      input: obj({ name: { type: "string", minLength: 1, maxLength: 200 }, type: { type: "string", minLength: 1, maxLength: 100 }, config: { type: "object" },
        secrets: { type: "object", description: "Write-only credentials. Accepted only from the on-screen form (a click), never from automation." }, secretsFromUser: { type: "boolean", description: "Automation: open the add form prefilled so a person enters the credentials." }, default: { type: "boolean" } }, ["name", "type"]),
      run: async (i, cx) => {
        if (cx.source === "automation") {
          refuseLiteralSecrets(i.secrets);
          if (i.secretsFromUser === true) {
            stashPrefill({ type: i.type as string, name: i.name as string, config: (i.config as Record<string, unknown>) ?? {}, default: i.default === true });
            d.navigate?.("/admin/datasources?add=1"); // the form reads the hand-off once; nothing about it is in the URL
            return { status: "awaiting_user", message: "The add form is open with the name and settings filled in. The person must check the address, type the credentials and press the button." };
          }
        }
        return dsBrief(await A(cx).request<Ds>("POST", "/v1/datasources", { body: { name: i.name, type: i.type, config: i.config ?? {}, ...(i.secrets ? { secrets: i.secrets } : {}), ...(i.default ? { default: true } : {}) } }));
      } }),
    r({ id: "datasource.update", description: "Change a data source: name, config (replaces the whole config) or default. A script or agent may remove a stored secret (secrets: {field: null}) but cannot set one: credentials are typed into the redacted edit form by a person.", scope: "admin",
      input: obj({ id, name: { type: "string", minLength: 1, maxLength: 200 }, config: { type: "object" }, secrets: { type: "object", description: "Write-only. From automation only {field: null} (remove) is accepted." }, default: { type: "boolean" } }, ["id"]),
      run: async (i, cx) => {
        if (cx.source === "automation") refuseLiteralSecrets(i.secrets);
        const { id: ident, ...body } = i;
        return dsBrief(await A(cx).request<Ds>("PATCH", `/v1/datasources/${encodeURIComponent(ident as string)}`, { body }));
      } }),
    r({ id: "datasource.setDefault", description: "Make a data source the default of its type (used when a query names no data source).", scope: "admin", input: obj({ id }, ["id"]),
      run: async (i, cx) => dsBrief(await A(cx).request<Ds>("PATCH", `/v1/datasources/${encodeURIComponent(i.id as string)}`, { body: { default: true } })) }),
    r({ id: "datasource.test", description: "Test the connection of a saved data source.", scope: "query", input: obj({ id }, ["id"]),
      run: (i, cx) => A(cx).request<{ ok: boolean; message?: string }>("POST", `/v1/datasources/${encodeURIComponent(i.id as string)}/test`) }),
    r({ id: "datasource.delete", description: "Delete a data source. Destructive.", scope: "admin", destructive: true,
      input: obj({ id }, ["id"]), run: async (i, cx) => { await A(cx).request("DELETE", `/v1/datasources/${encodeURIComponent(i.id as string)}`); return { deleted: i.id }; } }),
    r({ id: "datasource.query", description: "Run a read-only query against a data source and get the first rows back.", scope: "query",
      input: obj({ id, query: {}, maxRows: { type: "integer", minimum: 1, maximum: 1000 } }, ["id", "query"]),
      run: async (i, cx) => {
        const res = await A(cx).request<{ frames?: { name?: string; fields: { name: string }[]; values: unknown[][] }[] }>("POST", `/v1/datasources/${encodeURIComponent(i.id as string)}/query`, { body: { query: i.query, maxRows: i.maxRows ?? 100 } });
        return { frames: (res.frames ?? []).map((f) => ({ name: f.name, fields: f.fields.map((x) => x.name), values: f.values.slice(0, 100).map((col) => (Array.isArray(col) ? col.slice(0, 100) : col)) })) };
      } }),
    r({ id: "session.signOut", description: "Sign out of Nebula. Destructive: the page reloads at the sign-in screen.", destructive: true, input: obj(),
      available: () => (d.hasSession?.() ?? false) || "this session was not opened with the sign-in form", run: async () => { await d.signOut?.(); return null; } }),
  ];
  bound.set(c, { api, off });
}

/** The operations of ops(api) with every mutation routed through the command registry: the screens' buttons and the automation API share one code path. */
export function uiOps(api: Api): Ops {
  const c = getCommands();
  registerViewCommands(c, api);
  const run = <T>(id: string, input: Record<string, unknown>) => c.ui(id, input) as Promise<T>;
  return {
    ...ops(api),
    install: (id, allowUnsigned, deps = {}) => run("extension.install", { id, allowUnsigned, ...deps }),
    approve: (id, policy, grantPermissions) => run("extension.approve", { id, policy, grantPermissions }),
    setPolicy: (id, policy) => run("extension.policy", { id, policy }),
    uninstall: (id, o = {}) => run("extension.uninstall", { id, ...o }),
    setMine: (id, enabled) => run("extension.enable", { id, enabled }),
  };
}
