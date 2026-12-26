// Host side of @nebula/sdk: builds the ExtensionContext that the shell hands to an extension's activate().
// Extensions never import this file; the shell does. Zero dependencies, no DOM access beyond what is passed in.
import type {
  AgentActionDef, AgentApi, AgentComponentDef, ApiClient, CommandDef, FrontendActionDef, DataApi, Disposable, EventsApi, ExtensionContext, Logger, MountFn, NavItem,
  PanelDef, RouteDef, StorageApi, UiApi,
} from "./index";

export interface HostRegistry {
  routes: Map<string, RouteDef & { extensionId: string }>;
  nav: Map<string, NavItem & { extensionId: string }>;
  commands: Map<string, CommandDef & { extensionId: string }>;
  panels: Map<string, PanelDef & { extensionId: string; mount: MountFn }>;
  /** Frontend actions the agent may propose, keyed "<extensionId>.<id>". */
  actions: Map<string, FrontendActionDef & { extensionId: string; key: string }>;
  /** Generative UI components extensions contribute, keyed "<extensionId>.<name>". */
  components: Map<string, AgentComponentDef & { extensionId: string; key: string }>;
  /** View context snapshots, keyed "<extensionId>:<key>". */
  contexts: Map<string, { extensionId: string; key: string; snapshot: unknown }>;
  /** Called after any registry change so the shell can re-render. */
  onChange(): void;
  /** Extra subscribers (the agent panel); onChange notifies them too. */
  listen(fn: () => void): Disposable;
}

export const newRegistry = (onChange: () => void = () => {}): HostRegistry => {
  const subs = new Set<() => void>();
  return {
    routes: new Map(), nav: new Map(), commands: new Map(), panels: new Map(),
    actions: new Map(), components: new Map(), contexts: new Map(),
    onChange() {
      onChange();
      for (const f of [...subs]) { try { f(); } catch (e) { console.error("[nebula] registry listener failed", e); } }
    },
    listen(fn) { subs.add(fn); return { dispose: () => void subs.delete(fn) }; },
  };
};

export interface Bus {
  emit(topic: string, payload?: unknown): void;
  on(topic: string, fn: (payload: unknown) => void): Disposable;
}
export const newBus = (): Bus => {
  const subs = new Map<string, Set<(p: unknown) => void>>();
  return {
    emit(topic, payload) {
      for (const fn of [...(subs.get(topic) ?? [])]) {
        try { fn(payload); } catch (e) { console.error("[nebula] event handler failed", topic, e); }
      }
    },
    on(topic, fn) {
      let s = subs.get(topic);
      if (!s) subs.set(topic, (s = new Set()));
      s.add(fn);
      return { dispose: () => void s!.delete(fn) };
    },
  };
};

export interface HostDeps {
  extension: { id: string; version: string };
  grantedPermissions: readonly string[];
  tenant: { id: string };
  user: { id: string; roles: readonly string[] };
  /** URL prefix the app is served under, no trailing slash. */
  basePath: string;
  /** Extra headers (Authorization) for API calls. */
  headers(): Record<string, string>;
  registry: HostRegistry;
  bus: Bus;
  navigate(path: string, opts?: { replace?: boolean }): void;
  notify: UiApi["notify"];
  fetchImpl?: typeof fetch;
}

export interface HostContext {
  ctx: ExtensionContext;
  /** Disposes everything the extension registered and aborts ctx.signal. Idempotent. */
  dispose(): void;
}

/** Only same-origin API paths are allowed: /v1/... or this extension's /x/<id>/... */
export function resolveApiPath(basePath: string, extId: string, path: string): string {
  if (!path.startsWith("/") || path.startsWith("//") || path.includes("\\") || /(^|\/)\.\.?(\/|\?|$)/.test(path.split("?")[0]!)) {
    throw new Error(`ctx.api.fetch: invalid path ${JSON.stringify(path)}`);
  }
  if (!(path.startsWith("/v1/") || path.startsWith(`/x/${extId}/`))) {
    throw new Error(`ctx.api.fetch: ${path} is outside /v1/ and /x/${extId}/`);
  }
  return basePath + path;
}

export function createHostContext(d: HostDeps): HostContext {
  const id = d.extension.id;
  const ac = new AbortController();
  const disposables: Disposable[] = [];
  let disposed = false;
  const track = (x: Disposable): Disposable => {
    let done = false;
    const d2 = { dispose() { if (done) return; done = true; x.dispose(); } };
    disposables.push(d2);
    return d2;
  };
  const reg = d.registry;
  const put = <T extends { extensionId: string }>(m: Map<string, T>, key: string, v: T): Disposable => {
    const prev = m.get(key);
    if (prev && prev.extensionId !== id) throw new Error(`${key} is already registered by ${prev.extensionId}`);
    m.set(key, v);
    reg.onChange();
    return track({ dispose() { if (m.get(key) === v) { m.delete(key); reg.onChange(); } } });
  };

  const ui: UiApi = {
    registerRoute: (def) => put(reg.routes, def.path, { ...def, extensionId: id }),
    registerNav: (item) => put(reg.nav, item.id, { ...item, extensionId: id }),
    registerCommand: (cmd) => put(reg.commands, cmd.id, { ...cmd, extensionId: id }),
    registerPanel: (def) => put(reg.panels, def.id, { ...def, extensionId: id }),
    navigate: (p, o) => d.navigate(p, o),
    notify: (m) => d.notify(m),
  };

  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  const api: ApiClient = {
    fetch(path, init) {
      const url = resolveApiPath(d.basePath, id, path);
      const headers = new Headers(init?.headers);
      for (const [k, v] of Object.entries(d.headers())) if (!headers.has(k)) headers.set(k, v);
      const signal = init?.signal ? AbortSignal.any([init.signal, ac.signal]) : ac.signal;
      return f(url, { ...init, headers, signal, credentials: "same-origin" });
    },
  };

  const canOn = (topic: string) =>
    topic.startsWith(id + ".") || topic.startsWith("core.") || d.grantedPermissions.includes("events:" + topic);
  const events: EventsApi = {
    emit: (topic, payload) => d.bus.emit(topic, payload),
    on(topic, fn) {
      if (!canOn(topic)) throw new Error(`events: ${id} needs the "events:${topic}" permission to listen to ${topic}`);
      return track(d.bus.on(topic, fn));
    },
  };

  const mk = (lvl: keyof Logger) => (msg: string, fields?: Record<string, unknown>) =>
    (console[lvl === "debug" ? "debug" : lvl] as (...a: unknown[]) => void)(`[${id}]`, msg, fields ?? "");
  const log: Logger = { debug: mk("debug"), info: mk("info"), warn: mk("warn"), error: mk("error") };

  const notYet = (what: string) => () => Promise.reject(new Error(`${what} is not available yet`));
  const data: DataApi = { listDatasources: notYet("ctx.data.listDatasources"), query: notYet("ctx.data.query") };
  const storage: StorageApi = { get: notYet("ctx.storage") as never, set: notYet("ctx.storage"), delete: notYet("ctx.storage") };
  const setContext: AgentApi["setContext"] = (key, snap) => {
    const k = id + ":" + key;
    const v = { extensionId: id, key, snapshot: snap };
    reg.contexts.set(k, v);
    reg.onChange();
    return track({ dispose() { if (reg.contexts.get(k) === v) { reg.contexts.delete(k); reg.onChange(); } } });
  };
  const agent: AgentApi = {
    publishContext: setContext,
    setContext,
    registerAction(def: FrontendActionDef | AgentActionDef) {
      // The older AgentActionDef shape maps onto the new one; it is never "safe" (always confirmed).
      const fa: FrontendActionDef = "id" in def ? def : {
        id: def.name, title: def.name, description: def.description, schema: def.inputSchema, run: (i, s) => def.handler(i, s),
      };
      if (!/^[A-Za-z0-9_-]{1,64}$/.test(fa.id)) throw new Error(`agent.registerAction: invalid id ${JSON.stringify(fa.id)}`);
      const key = id + "." + fa.id;
      return put(reg.actions, key, { ...fa, safe: "id" in def && def.safe === true, extensionId: id, key });
    },
    registerComponent(def) {
      const key = id + "." + def.name;
      return put(reg.components, key, { ...(def as AgentComponentDef), extensionId: id, key });
    },
    ask: (prompt, opts) => d.bus.emit("core.agent.ask", { from: id, prompt, ...opts }),
  };

  const ctx: ExtensionContext = {
    extension: Object.freeze({ ...d.extension }),
    tenant: Object.freeze({ ...d.tenant }),
    user: Object.freeze({ id: d.user.id, roles: Object.freeze([...d.user.roles]) }),
    signal: ac.signal, ui, data, agent, storage, api, events, log,
  };
  return {
    ctx,
    dispose() {
      if (disposed) return;
      disposed = true;
      ac.abort();
      for (const x of disposables.splice(0).reverse()) {
        try { x.dispose(); } catch (e) { console.error("[nebula] dispose failed", id, e); }
      }
    },
  };
}

/** Matches "/a/:id/b" against a path. Returns params or null. */
export function matchRoute(pattern: string, path: string): Record<string, string> | null {
  const a = pattern.split("/").filter(Boolean), b = path.split("/").filter(Boolean);
  if (a.length !== b.length) return null;
  const params: Record<string, string> = {};
  for (let i = 0; i < a.length; i++) {
    if (a[i]!.startsWith(":")) params[a[i]!.slice(1)] = decodeURIComponent(b[i]!);
    else if (a[i] !== b[i]) return null;
  }
  return params;
}
