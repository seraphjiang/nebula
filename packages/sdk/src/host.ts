// Host side of @nebula/sdk: builds the ExtensionContext that the shell hands to an extension's activate().
// Extensions never import this file; the shell does. Zero dependencies, no DOM access beyond what is passed in.
import type {
  AgentToolDef, ContextProviderDef, RendererDef, SlashCommandDef, SidePanelViewDef,
  AgentActionDef, AgentApi, AgentComponentDef, ApiClient, CommandDef, FrontendActionDef, DataApi, Datasource, DatasourceType, Disposable, EventsApi, ExtensionContext, Logger, MountFn,
  NavItem, PanelDef, PageApi, DialogDef, DialogHandle, QueryResult, RouteDef, StorageApi, SettingsApi, StorageEntry, StorageScope, UiApi,
} from "./index";
import { kindOwner, OBJECT_ID, OBJECT_KIND_ID, type ObjectsApi, type ObjectEntry, type ObjectBundle, type ObjectImportReport, type ObjectKindInfo } from "./objects";
import type { NotifyApi, ChannelInfo, DeliveryStatus, NotifyRefusal } from "./notify";
import type { AlertsApi, AlertRule, RuleGroup, AlertInstance, Silence } from "./alerting";
import { resolveRange } from "./frames";
import { canonRoute, ownerOf, reservedNamespace, routesOverlap, routeUnder } from "./surface";
import type { HelpRegistry } from "./help";
import type { PointRegistry, DeclaredPoints, PointsApi } from "./points";
import type { VizRegistry } from "./viz-registry";
import type { VizApi } from "./viz";
import { newTimeService, type TimeService } from "./time";
import { traceHeaders, readTraceInfo, type TraceInfo } from "./trace";
export { newCorrelationId, isCorrelationId, runInAction, currentAction } from "./trace";
import { AGENT_API_VERSION } from "./versions";
import type { JourneyApi, JourneyService } from "./journey";

/** Thrown by ctx.data and ctx.storage when the API answers with an error (shape: apierr). */
export class NebulaApiError extends Error {
  constructor(public status: number, public code: string, message: string, public hint?: string, /** seconds to wait before asking again (Retry-After, at most 60), when the server said */ public retryAfter?: number) { super(message); this.name = "NebulaApiError"; }
}
/** X25.p16-9: the Retry-After header as whole seconds: absent or not a number (an HTTP date too) is ignored, a huge wait is capped at 60 s. */
export const parseRetryAfter = (v: string | null | undefined): number | undefined => (v != null && /^\s*\d+\s*$/.test(v) ? Math.min(60, parseInt(v, 10)) : undefined);

export interface AuditEntry { at: number; extension: string; kind: "tool" | "action" | "contextProvider" | "renderer" | "slashCommand" | "view" | "point"; name: string; event: "registered" | "denied" | "ran" | "failed"; detail?: string }
/** The agent part of a manifest's `contributes`: what an extension declared. */
export interface AgentContributes { safeActions?: string[]; tools?: { name: string; readOnly?: boolean }[]; contextProviders?: { id: string; sensitive?: boolean }[]; contexts?: { key: string; sensitive?: boolean }[]; renderers?: { id: string }[]; slashCommands?: { name: string }[]; views?: { id: string }[] }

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
  contexts: Map<string, { extensionId: string; key: string; snapshot: unknown; sensitive: boolean }>;
  /** Context providers of extensions, keyed "<extensionId>.<id>". Only the shell reads them (at send time); no extension API returns them. */
  providers: Map<string, ContextProviderDef & { extensionId: string; key: string }>;
  /** Slash commands, keyed "<extensionId>.<name>". */
  slash: Map<string, SlashCommandDef & { extensionId: string; key: string }>;
  /**
   * Extension points (ADR 0001): declared by one extension, fed with validated contributions of others. The shell attaches it
   * (attachPoints in ./points, loaded on demand so the first paint does not pay for it) only when an enabled extension declares
   * points, and calls points.setResolved with GET /v1/extension-points. Without it every ctx.points call is refused.
   */
  points?: PointRegistry;
  /** Visualization types (ADR 0002). The shell creates it (VizRegistry from ./viz-registry) and feeds it GET /v1/visualizations; without it ctx.viz refuses registration. */
  viz?: VizRegistry;
  /** Help topics and the help viewer (ctx.help, X30). The shell creates it from the manifests; a host that does not gets an empty one on first use. */
  help?: HelpRegistry;
  /** The shared time range (ctx.time). The shell sets it (with persistence); a host that does not gets an in-memory one on first use. */
  time?: TimeService;
  /** Journey telemetry (X33.2). The shell creates it (newJourneyService from ./journey, loaded on demand) only when boot.ui.journey.mode is not off; without it ctx.journey records nothing. */
  journey?: JourneyService;
  /** What extensions registered and ran through the agent extension points (newest last, at most 200). Never contains inputs or outputs. */
  audit: AuditEntry[];
  /** Called after any registry change so the shell can re-render. */
  onChange(): void;
  /** Extra subscribers (the agent panel); onChange notifies them too. */
  listen(fn: () => void): Disposable;
}

/** What an extension gets when the host has no journey service (mode off): nothing is recorded. */
const NO_STEP = Object.freeze({ index: -1, spanId: "", observe() {}, end() {} });
const NO_JOURNEY: JourneyApi = Object.freeze({ mode: "off" as const, fields() {}, step: () => NO_STEP, async trackCommand<T>(_id: string, fn: () => T | Promise<T>) { return fn(); } });

export const newRegistry = (onChange: () => void = () => {}): HostRegistry => {
  const subs = new Set<() => void>();
  return {
    routes: new Map(), nav: new Map(), commands: new Map(), panels: new Map(),
    actions: new Map(), components: new Map(), contexts: new Map(), providers: new Map(), slash: new Map(), audit: [],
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
/** The core.* topics an extension may listen to: what the shell shows anyway and nothing a person typed. */
export const CORE_LISTEN: readonly string[] = ["core.agent.state", "core.datasource.selected", "core.extensions.changed"];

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
  user: { id: string; roles: readonly string[]; scopes?: readonly string[] };
  /** URL prefix the app is served under, no trailing slash. */
  basePath: string;
  /** Extra headers (Authorization) for API calls. */
  headers(): Record<string, string>;
  registry: HostRegistry;
  bus: Bus;
  navigate(path: string, opts?: { replace?: boolean }): void;
  notify: UiApi["notify"];
  /** R107-01: where ctx.agent.ask goes: a direct call into the shell, which prefills a draft. The prompt is never put on the bus, so nobody can listen to it. Absent: ask does nothing. */
  askAgent?(extensionId: string, prompt: string, contextKeys?: string[]): void;
  /** Draws the modal dialog of ctx.ui.openDialog. Absent on a host without one: the call is then refused. */
  openDialog?(extensionId: string, def: DialogDef): DialogHandle;
  /** The shell's page services (capture and context). Absent: ctx.page refuses. */
  page?: { capture(extensionId: string, opts?: { signal?: AbortSignal }): ReturnType<PageApi["capture"]>; context(extensionId: string, opts?: { includeSensitive?: boolean }): ReturnType<PageApi["context"]> };
  /** The manifest's contributes.agent: the agent extension points refuse anything not declared there. */
  declared?: AgentContributes;
  /** The point ids the manifest declares: provides.points[].id and the keys of contributes.points. */
  declaredPoints?: DeclaredPoints;
  /** R185-02d: a first-party extension (provenance decided by the server) may register any command id; everyone else only its own namespace or an id its manifest declares. */
  firstParty?: boolean;
  /** The server's verdict that the extension's id is reserved (nebula. or core.) and came in by an operator or first-party route (boot payload `reserved`); the shell tests no id prefix itself. */
  reserved?: boolean;
  /** The command and navigation ids the manifest declares (contributes.commands[].id, contributes.nav[].id). */
  declaredIds?: readonly string[];
  /** Every enabled extension's id: the longest one that is a dot prefix of an id owns it. */
  extensionIds?: readonly string[];
  /** This extension's own declared pages (contributes.nav[].route): a third party's code registers a page at or under one of them. */
  ownRoutes?: readonly string[];
  /** The page routes other enabled extensions declare (contributes.nav[].route): this extension's code may not register one of them. */
  takenRoutes?: readonly string[];
  /** The visualization type ids the manifest declares (contributes.visualizations[].id). */
  declaredViz?: readonly string[];
  fetchImpl?: typeof fetch;
  /** Called with the ids the server returned for each API call (the journey recorder stores them). Optional; a throw is ignored. */
  onTrace?(info: TraceInfo & { extensionId: string }): void;
}

export interface HostContext {
  ctx: ExtensionContext;
  /** Disposes everything the extension registered and aborts ctx.signal. Idempotent. */
  dispose(): void;
}

/** Only same-origin API paths are allowed: /v1/... or this extension's /x/<id>/... */
const MAX_PANELS_PER_EXT = 8;
/** R196-02: one third-party extension lists at most this many navigation entries through ctx.ui.registerNav (first-party and manifest `contributes.nav` are not counted), so it cannot fill the sidebar. Documented in docs/EXTENSION-GUIDE.md. */
export const MAX_NAV_PER_EXT = 24;
const ROUTE_MAX = 200, ID_MAX = 200;
/** R199-01: a navigation id is held to the manifest's 64 (the shell hides longer ones); commands and panels keep ID_MAX. */
const NAV_ID_MAX = 64;
const SLOTS: readonly string[] = ["sidebar", "bottom", "inspector", "dashboard-panel"];
const LEVELS: readonly string[] = ["info", "success", "warning", "error"];
/** R196-02: the non-text fields an extension hands to a register function. Like needText they are read once into locals by the caller, checked here, and refused (thrown) when wrong, so the registry only ever holds a string id, a string route that starts with a slash, a finite order, a function and a known slot or level. */
const needId = (what: string, v: unknown, max = ID_MAX): void => { if (typeof v !== "string" || !v || v.length > max) throw new Error(`${what}: id must be a non-empty string of at most ${max} characters`); };
const needFn = (what: string, field: string, v: unknown): void => { if (typeof v !== "function") throw new Error(`${what}: ${field} must be a function`); };
const needOneOf = (what: string, field: string, v: unknown, allowed: readonly string[]): void => { if (typeof v !== "string" || !allowed.includes(v)) throw new Error(`${what}: ${field} must be one of ${allowed.join(", ")}`); };
/** R194-01: the text an extension hands to the shell (titles, sections, descriptions, keywords) must be a string of bounded length. An object there (a hand-made Preact vnode) would be drawn by the shell
 * as a child of its closed roots, and its ref callback would hand the extension an element inside one. Refused at registration; the shell also draws such values as plain text. */
const TEXT_MAX = 120;
/** R195-02: a definition an extension passes in may be a getter or a Proxy that answers differently the second time it is read. Each field is read ONCE into a local, the local is
 * checked, and the stored object is built from the locals, so what was checked is what is stored. */
function needText(what: string, field: string, v: unknown, max = TEXT_MAX, optional = false): void {
  if (v === undefined && optional) return;
  if (typeof v !== "string" || v.length > max) throw new Error(`${what}: ${field} must be a string of at most ${max} characters`);
}
const needKeywords = (what: string, v: unknown): void => { if (v === undefined) return; if (!Array.isArray(v) || v.length > 20) throw new Error(`${what}: keywords must be a list of at most 20 strings`); for (const k of v) needText(what, "keywords", k, 60); };
export function resolveApiPath(basePath: string, extId: string, path: string): string {
  if (!path.startsWith("/") || path.startsWith("//") || path.includes("\\") || /(^|\/)\.\.?(\/|\?|$)/.test(path.split("?")[0]!)) {
    throw new Error(`ctx.api.fetch: invalid path ${JSON.stringify(path)}`);
  }
  if (!(path.startsWith("/v1/") || path.startsWith(`/x/${extId}/`))) {
    throw new Error(`ctx.api.fetch: ${path} is outside /v1/ and /x/${extId}/`);
  }
  // Extension storage is per extension: ctx.api may only reach this extension's own namespace.
  // (Cross-extension reads go through ctx.storage.listFrom, which checks the kv:read:<id> permission.)
  if (/^\/v1\/ext-(storage|settings)\//.test(path) && path.split("?")[0]!.split("/")[3] !== extId) {
    throw new Error(`ctx.api.fetch: ${path} is another extension's storage or settings; use ctx.storage.listFrom with the kv:read:<id> permission`);
  }
  return basePath + path;
}

/** Session-only operations (R50-04, R51-06): changing who may reach a document is a decision of the signed-in person, so it is refused through
 *  ctx.api unless the extension holds `access:share` (the Share dialog of the dashboards extension today, the shell's own dialog after
 *  X36.3c). Reading the grants is free. This is a guard rail in the SDK: code in the shell realm can still call `fetch` itself with the
 *  person's cookie until extensions run behind their own tokens (X32.2); the server answers it as the person. */
export function isSharingWrite(path: string, method: string | undefined): boolean {
  const m = (method ?? "GET").toUpperCase();
  if (m === "GET" || m === "HEAD" || m === "OPTIONS") return false;
  // R52-03: judge what fetch will send, not the text the extension wrote. `new URL` resolves dot segments (also %2e), backslashes and a
  // fragment the way the browser does; the pathname is then decoded and double slashes are folded before the test.
  let p: string;
  try {
    p = decodeURIComponent(new URL(path, "http://h").pathname); // the origin does not matter, only how the browser would resolve the path
  } catch { return true; } // a path that does not parse or decode is not worth the doubt
  const q = p.replace(/\/{2,}/g, "/");
  // a creator delegation (X41.2a) lends the person's rights to a workflow's runs: the same kind of decision as sharing
  return /^\/v1\/resources\/[^/]+\/[^/]+\/grants(\/|$)/i.test(q) || /^\/v1\/workflows\/[^/]+\/delegations(\/|$)/i.test(q);
}

/** R92-04: every call to the extension center (`/v1/center/*`: invites, publisher standing, approvals, publishing, keys), reads included (the answers
 *  hold contact addresses and drafts), is refused through ctx.api unless the extension holds `center:admin`. It is its own permission: `access:admin`
 *  (roles) must not let an extension approve and publish packages signed with the index key. The server still decides each call by the signed-in person. */
export function isCenterCall(path: string): boolean {
  let p: string;
  try { p = decodeURIComponent(new URL(path, "http://h").pathname); } catch { return true; }
  return /^\/v1\/center(\/|$)/i.test(p.replace(/\/{2,}/g, "/"));
}

/** X34.2d-3: the permission `ctx.api.fetch` needs for a path under `/v1/alerting`: reads `alerts:read`, silences `alerts:silence`, every other
 *  write `alerts:write` (approving a group, the policy and the system silence also need `access:admin`, see isAccessAdminWrite). null: not an
 *  alerting path. The typed `ctx.alerts` and this guard use the same rule, so the permission means the same on both. */
/** `alerts:write` carries `alerts:read`; nothing else carries anything (the server's rule: alerts:silence does not read). */
export function holdsAlerts(granted: readonly string[], perm: string): boolean {
  return granted.includes(perm) || (perm === "alerts:read" && granted.includes("alerts:write"));
}

export function alertingPermission(path: string, method: string | undefined): "alerts:read" | "alerts:write" | "alerts:silence" | null {
  const m = (method ?? "GET").toUpperCase();
  const read = m === "GET" || m === "HEAD" || m === "OPTIONS";
  let p: string;
  try { p = decodeURIComponent(new URL(path, "http://h").pathname); } catch { return "alerts:write"; }
  const q = p.replace(/\/{2,}/g, "/");
  if (!/^\/v1\/alerting(\/|$)/i.test(q)) return null;
  // X34.3a, X25.p12-03: approving a group and saving the routing policy are decided in Access: the guard for them is access:admin alone (isAccessAdminWrite), not also the right to write rules
  // R94-03: reading the policy (channel ids, recipients, versions) is the same decision as saving it: access:admin alone
  if (/^\/v1\/alerting\/policy(\/|$)/i.test(q)) return null;
  if (!read && /^\/v1\/alerting\/groups\/[^/]+\/approve(\/|$)/i.test(q)) return null;
  if (read) return "alerts:read";
  return /^\/v1\/alerting\/silences(\/|$)/i.test(q) ? "alerts:silence" : "alerts:write";
}

/** R96-04: the segments of a request path as the server will route them: dot segments resolved, `;params` dropped, each segment decoded on its own (so `%2F` stays inside its
 *  segment and cannot be read as a separator), empty segments dropped. Null when a segment cannot be decoded: guards then treat the path as the guarded kind. */
export function pathSegments(path: string): string[] | null {
  let raw: string;
  try { raw = new URL(path, "http://h").pathname; } catch { return null; }
  const out: string[] = [];
  for (const part of raw.split("/")) {
    const bare = part.split(";")[0] ?? "";
    if (!bare) continue;
    try { out.push(decodeURIComponent(bare)); } catch { return null; }
  }
  return out;
}

/** R95-01: a query through ctx.api.fetch (`/v1/query`, `/v1/datasources/<id>/query`) is the same act as ctx.data.query, which needs `datasource:<type>`.
 *  The type is not known from the path, so any datasource grant (`datasource:*` or `datasource:<type>`) opens it; the server still checks the data source. */
export function isDatasourceQuery(path: string): boolean {
  const s = pathSegments(path);
  if (!s) return /query/i.test(path);
  const l = s.map((x) => x.toLowerCase());
  return (l.length === 2 && l[0] === "v1" && l[1] === "query") || (l.length === 4 && l[0] === "v1" && l[1] === "datasources" && l[3] === "query");
}

/** R94-02: sending (`/v1/notify/send`) and reading a delivery (`/v1/notify/deliveries/<id>`) through ctx.api.fetch is the same act as ctx.notify, which needs `notify:send`.
 *  The Access extension reads the delivery of its own channel test with `access:admin` instead: that is the one other holder, and only for reads. */
export function notifyPermission(path: string, method: string | undefined): "notify:send" | "notify:send|access:admin" | null {
  const s = pathSegments(path);
  const m = (method ?? "GET").toUpperCase();
  if (!s) return /\/v1\/notify\/(?:send|deliveries)/i.test(path) ? "notify:send" : null;
  const l = s.map((x) => x.toLowerCase());
  if (l[0] !== "v1" || l[1] !== "notify") return null;
  if (l[2] === "send") return "notify:send";
  if (l[2] === "channels") return m === "GET" || m === "HEAD" ? "notify:send|access:admin" : null; // R98-01: the list and one channel read like ctx.notify.channels; writes are guarded as access:admin writes
  if (l[2] === "deliveries") return m === "GET" || m === "HEAD" ? "notify:send|access:admin" : "notify:send";
  return null;
}

/** X36.4, R60-01: changing groups, roles, bindings and people is refused through ctx.api unless the extension holds `access:admin` (the Access
 *  extension). That is `/v1/access/*`, `/v1/service-identities/*` (all writes, issuing a credential returns a secret, and the credential list) and the legacy routes that do the same (`/v1/auth/users`, `/v1/auth/roles`, `/v1/auth/group-mappings`);
 *  reads are free. tests/../host.test.mjs derives the guarded set from the session-only operations of api/openapi.yaml, so a new one cannot be
 *  forgotten. Same guard rail and same limits as isSharingWrite; the server still requires an administrator session. */
export function isAccessAdminWrite(path: string, method: string | undefined): boolean {
  const m = (method ?? "GET").toUpperCase();
  const read = m === "GET" || m === "HEAD" || m === "OPTIONS";
  let p: string;
  try { p = decodeURIComponent(new URL(path, "http://h").pathname); } catch { return !read; }
  const q = p.replace(/\/{2,}/g, "/");
  // R75-01: service identities (X35.3): every write, and also the credential list of an identity (kids, use, dates of a secret holder)
  if (/^\/v1\/service-identities(\/|$)/i.test(q)) return !read || /\/credentials\/?$/i.test(q);
  // X35.3d: binding an identity to a workflow or job lends its authority to unattended code: every write is the same kind of act
  if (/^\/v1\/service-identity-bindings(\/|$)/i.test(q)) return !read;
  // the scheduler's trigger keys (X35.2b) are secrets that start jobs: rotating one is an authority change of the same kind
  if (/^\/v1\/scheduler\/trigger-keys(\/|$)/i.test(q)) return !read;
  // X34.2b: channels are egress sinks with their own allowlists and secrets: every channel write is an authority change
  if (/^\/v1\/notify\/channels(\/|$)/i.test(q)) return !read;
  // M6.3: outbound OAuth integrations (client secrets, tokens, who may use them) and webhooks (where data is sent): every write, authorize and test is an authority change
  if (/^\/v1\/(integrations|webhooks)(\/|$)/i.test(q)) return !read;
  // X35.6b: approving an external recipient of a report lets data links leave the workspace: an authority change of the same kind
  if (/^\/v1\/reports\/[^/]+\/recipients(\/|$)/i.test(q)) return !read;
  // X34.2d: approving an alert group binds an identity and a data source to unattended evaluation, the routing policy decides where alerts go and
  // the system silence mutes the notices an operator relies on: authority changes, not rule edits (the server still needs an administrator session)
  if (/^\/v1\/alerting\/policy(\/|$)/i.test(q)) return true; // R94-03: the routing policy holds channel ids and recipient addresses: reads too
  if (/^\/v1\/alerting\/(groups\/[^/]+\/approve|system-silence)(\/|$)/i.test(q)) return !read;
  if (read) return false;
  return /^\/v1\/(access|auth\/(users|roles|group-mappings))(\/|$)/i.test(q);
}

/** R77-01: where the agent sends data and which key it uses is an authority change: refused through ctx.api unless the extension holds
 *  `agent:admin`. That is every write under `/v1/agent/provider` (the key route) and `/v1/agent/mcp-servers`, and every write to `/v1/config`
 *  (R78-01: the body is not inspected, a duplicate JSON key bypassed that). The shell's own settings
 *  page uses the shell client, not ctx.api, and is not affected. The server still requires an administrator session. */
export function isAgentAdminWrite(path: string, method: string | undefined, _body?: unknown): boolean {
  const m = (method ?? "GET").toUpperCase();
  if (m === "GET" || m === "HEAD" || m === "OPTIONS") return false;
  let p: string;
  try { p = decodeURIComponent(new URL(path, "http://h").pathname); } catch { return true; }
  const q = p.replace(/\/{2,}/g, "/");
  if (mcpProxyServer(path) !== null) return false; // M6.2: using a configured server is guarded by mcp:<name>, not by agent:admin
  if (/^\/v1\/agent\/(provider|mcp-servers)(\/|$)/i.test(q)) return true;
  // R78-01: every config write is guarded. The body is never inspected: JSON.parse keeps the last of two equal keys while the server merges
  // them, so a body check can be bypassed with {"set":{"agent.x":1},"set":{"y":1}}.
  return /^\/v1\/config(\/|$)/i.test(q);
}

/** M6.2: the MCP proxy routes (`GET /v1/agent/mcp-servers/<name>/tools`, `POST /v1/agent/mcp-servers/<name>/call`) through ctx.api.fetch need the manifest
 *  permission `mcp:<name>` for that server (the existing "use this MCP server" permission, scanner rule MAN-PERM-MCP). It returns the server name, or null for any
 *  other path. A path that cannot be read returns "" (no permission can match it, so the call is refused). The server still needs the person to hold the
 *  `mcp:call` scope and the tool to be on the server's proxyTools list; these routes are not open to extension tokens, and are not part of isAgentAdminWrite. */
export function mcpProxyServer(path: string): string | null {
  const s = pathSegments(path);
  if (!s) return /\/v1\/agent\/mcp-servers\/[^/]*\/(tools|call)/i.test(path) ? "" : null;
  const l = s.map((x) => x.toLowerCase());
  if (l.length === 5 && l[0] === "v1" && l[1] === "agent" && l[2] === "mcp-servers" && (l[4] === "tools" || l[4] === "call")) return s[3] ?? "";
  return null;
}

/** ctx.viz on a host that has no visualization registry: lookups are empty, registration is refused. */
const noViz = (id: string): VizApi => {
  const none = { dispose() {} };
  const facade: VizApi = {
    apiVersion: "1.0.0",
    register: () => { throw new Error(`ctx.viz.register: ${id} cannot register a visualization (this host has no visualization registry)`); },
    list: () => [], get: () => undefined, resolve: (r) => ({ status: "missing", type: r.type }), onChange: () => none,
  };
  return Object.freeze(facade);
};

/** Registration needs the viz:render permission (the type's code is handed the frames of every panel it renders). */
const gateViz = (api: VizApi, id: string, granted: readonly string[]): VizApi => {
  const gated: VizApi = {
    ...api,
    register: (tid, impl) => {
      if (!granted.includes("viz:render")) throw new Error(`ctx.viz.register: ${id} needs the "viz:render" permission`);
      return api.register(tid, impl);
    },
  };
  return Object.freeze(gated);
};

/** ctx.points on a host that has no extension points loaded: nothing is declared anywhere, so every call is refused. */
const noPoints = (id: string): PointsApi => {
  const no = (): never => { throw new Error(`ctx.points: ${id} does not declare any extension point (no enabled extension provides one)`); };
  return { provide: no, contribute: no, version: () => undefined };
};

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
  const owns = (key: string) => ownerOf(key, [...(d.extensionIds ?? []), id]) === id;
  const put = <T extends { extensionId: string }>(m: Map<string, T>, key: string, v: T): Disposable => {
    const prev = m.get(key);
    // R184-01: a placeholder the shell listed for a deferred extension (stub: true, no code behind it) gives way to the real registration of the extension whose
    // namespace the key is in; it never makes that extension's load fail. Any other clash is still first come, first served.
    if (prev && prev.extensionId !== id && !((prev as { stub?: boolean }).stub === true && owns(key))) throw new Error(`${key} is already registered by ${prev.extensionId}`);
    m.set(key, v);
    reg.onChange();
    return track({ dispose() { if (m.get(key) === v) { m.delete(key); reg.onChange(); } } });
  };

  // R185-02d, R186-01/03: a third party registers a command, navigation entry or panel id in a namespace it owns (the longest extension id that is a dot prefix
  // of the id owns it) or one its manifest declares (an extension installed before the rules keeps loading), and a page no other extension declares.
  // Anything else is not registered, with a warning; first-party extensions are exempt.
  // An extension the server did not mark reserved never registers an id in a namespace the platform keeps (R188-01), declared or not.
  const mine = (key: string) => d.firstParty === true || (!d.reserved && reservedNamespace(key) ? false : (d.declaredIds ?? []).includes(key) || owns(key));
  // G3.1 slice 3: "<extension>/<id>" is the key space of framed commands and panels (the shell registers them from the manifest); a third party in this realm never
  // takes one, even one its manifest declares as a nav id, so it cannot pre-empt a framed extension's command or panel by registering first.
  const framedKey = (key: string) => d.firstParty !== true && typeof key === "string" && key.includes("/");
  const refuse = (what: string, key: string, bad: boolean): Disposable | undefined => bad ? (console.warn(`[nebula] ${id} did not register the ${what} "${key}": another extension owns it.`), track({ dispose() { /* nothing registered */ } })) : undefined;
  // R193-03: one extension lists at most MAX_PANELS_PER_EXT panels, so it cannot push other extensions' entries out of the dock's Panels menu (a key it already holds may be replaced)
  const tooManyPanels = (key: string): Disposable | undefined => { if (d.firstParty === true || reg.panels.has(key)) return undefined; let n = 0; for (const v of reg.panels.values()) if (v.extensionId === id) n++; return n >= MAX_PANELS_PER_EXT ? (console.warn(`[nebula] ${id} did not register the panel "${key}": at most ${MAX_PANELS_PER_EXT} panels per extension.`), track({ dispose() { /* nothing registered */ } })) : undefined; };
  const tooManyNav = (key: string): Disposable | undefined => { if (d.firstParty === true || reg.nav.has(key)) return undefined; let n = 0; for (const v of reg.nav.values()) if (v.extensionId === id) n++; return n >= MAX_NAV_PER_EXT ? (console.warn(`[nebula] ${id} did not register the navigation entry "${key}": at most ${MAX_NAV_PER_EXT} entries per extension.`), track({ dispose() { /* nothing registered */ } })) : undefined; };
  const ui: UiApi = {
    registerRoute: (def) => {
      const rawPath = def.path, title = def.title; // R200-01: each field is read once; the stored object is built from these locals
      needText("ctx.ui.registerRoute", "title", title, 80, true);
      const path = String(rawPath).replace(/\/{2,}/g, "/").replace(/(.)\/+$/, "$1"), c = canonRoute(path), own = (d.ownRoutes ?? []).map(canonRoute); // R169-04: the router drops empty segments, so `//pages/x` is the key `/pages/x`
      // R187-02: a third party's code registers a page at or under one of its own declared pages (the install rule held those against every other extension), and
      // below one of its own pages only where no other extension's page can answer the same address.
      const bad = d.firstParty !== true && (!own.some((r) => routeUnder(c, r)) || (!own.includes(c) && (d.takenRoutes ?? []).some((r) => routesOverlap(canonRoute(r), c))));
      const mount = def.mount;
      return refuse("page", path, bad) ?? put(reg.routes, path, { path, mount, extensionId: id, ...(typeof title === "string" && title ? { title } : {}) });
    },
    registerNav: (item) => {
      const nid = item.id, title = item.title, route = item.route, icon = item.icon, section = item.section, order = item.order;
      needId("ctx.ui.registerNav", nid, NAV_ID_MAX);
      needText("ctx.ui.registerNav", "title", title); needText("ctx.ui.registerNav", "section", section, 60, true); needText("ctx.ui.registerNav", "icon", icon, 60, true);
      if (typeof route !== "string" || !route.startsWith("/") || route.length > ROUTE_MAX) throw new Error(`ctx.ui.registerNav: route must be a string that starts with / and has at most ${ROUTE_MAX} characters`);
      if (order !== undefined && (typeof order !== "number" || !Number.isFinite(order))) throw new Error("ctx.ui.registerNav: order must be a finite number");
      return refuse("navigation entry", nid, !mine(nid)) ?? tooManyNav(nid) ?? put(reg.nav, nid, { id: nid, title, route, icon, section, order, extensionId: id });
    },
    registerCommand: (cmd) => {
      const cid = cmd.id, title = cmd.title, kw = cmd.keywords, run = cmd.run;
      needId("ctx.ui.registerCommand", cid); needFn("ctx.ui.registerCommand", "run", run);
      needText("ctx.ui.registerCommand", "title", title); needKeywords("ctx.ui.registerCommand", kw);
      return refuse("command", cid, !mine(cid) || framedKey(cid)) ?? put(reg.commands, cid, { id: cid, title, keywords: Array.isArray(kw) ? [...kw] : undefined, run, extensionId: id });
    },
    registerPanel: (def) => {
      const pid = def.id, slot = def.slot, title = def.title, mountFn = def.mount;
      needId("ctx.ui.registerPanel", pid); needOneOf("ctx.ui.registerPanel", "slot", slot, SLOTS); needFn("ctx.ui.registerPanel", "mount", mountFn);
      needText("ctx.ui.registerPanel", "title", title);
      return refuse("panel", pid, !mine(pid) || framedKey(pid)) ?? tooManyPanels(pid) ?? put(reg.panels, pid, { id: pid, slot, title, mount: mountFn, extensionId: id });
    },
    openDialog(def) {
      const title = def?.title, mountFn = def?.mount, size = def?.size, onClose = def?.onClose;
      if (typeof title !== "string" || !title || typeof mountFn !== "function") throw new Error("ctx.ui.openDialog: title and mount are required");
      needText("ctx.ui.openDialog", "title", title);
      if (!d.openDialog) throw new Error("ctx.ui.openDialog: this host cannot show dialogs");
      const h = d.openDialog(id, { title, mount: mountFn, ...(size !== undefined ? { size } : {}), ...(onClose !== undefined ? { onClose } : {}) });
      const handle: DialogHandle = { close: () => h.close(), dispose: () => h.close() };
      track(handle);
      return handle;
    },
    navigate: (p, o) => d.navigate(p, o),
    notify: (m) => {
      const level = m.level, title = m.title, body = m.body;
      needOneOf("ctx.ui.notify", "level", level, LEVELS);
      needText("ctx.ui.notify", "title", title, 200); needText("ctx.ui.notify", "body", body, 1000, true);
      return d.notify({ level, title, ...(body !== undefined ? { body } : {}) });
    },
  };

  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  const send = (url: string, init?: RequestInit) => {
    const headers = new Headers(init?.headers);
    for (const [k, v] of Object.entries(d.headers())) if (!headers.has(k)) headers.set(k, v);
    headers.set("X-Nebula-Ext", id); // names the caller for the server's storage check (S-003); forced, not extension-chosen
    // X43.2: the host assigns the correlation id and the trace context; an extension cannot choose or forge another action's ids
    const t = traceHeaders();
    headers.set("X-Nebula-Correlation", t.correlation);
    headers.set("traceparent", t.traceparent);
    headers.delete("tracestate");
    const signal = init?.signal ? AbortSignal.any([init.signal, ac.signal]) : ac.signal;
    const p = f(url, { ...init, headers, signal, credentials: "same-origin" });
    if (d.onTrace) {
      void Promise.resolve(p).then((r) => {
        try { if (r?.headers) d.onTrace?.({ ...readTraceInfo(r.headers, r.status), extensionId: id }); } catch { /* observers never break calls */ }
      }, () => undefined);
    }
    return p;
  };
  const api: ApiClient = {
    fetch: (path, init) => {
      const url = resolveApiPath(d.basePath, id, path);
      if (isSharingWrite(path, init?.method) && !d.grantedPermissions.includes("access:share")) {
        throw new Error(`ctx.api.fetch: ${id} needs the "access:share" permission to change who can reach a document`);
      }
      if (isAccessAdminWrite(path, init?.method) && !d.grantedPermissions.includes("access:admin")) {
        throw new Error(`ctx.api.fetch: ${id} needs the "access:admin" permission to change groups, roles or role assignments`);
      }
      if (isDatasourceQuery(path) && !d.grantedPermissions.some((g) => g === "datasource:*" || g.startsWith("datasource:"))) {
        throw new Error(`ctx.api.fetch: ${id} needs a "datasource:<type>" permission to query a data source`);
      }
      const np = notifyPermission(path, init?.method);
      if (np && !np.split("|").some((g) => d.grantedPermissions.includes(g))) {
        throw new Error(`ctx.api.fetch: ${id} needs the "notify:send" permission to send or read deliveries`);
      }
      if (isCenterCall(path) && !d.grantedPermissions.includes("center:admin")) {
        throw new Error(`ctx.api.fetch: ${id} needs the "center:admin" permission to use the extension center`);
      }
      const ap = alertingPermission(path, init?.method);
      if (ap && !holdsAlerts(d.grantedPermissions, ap)) {
        throw new Error(`ctx.api.fetch: ${id} needs the "${ap}" permission to use the alerting routes`);
      }
      const mcpServer = mcpProxyServer(path);
      if (mcpServer !== null && !d.grantedPermissions.includes("mcp:" + mcpServer)) {
        throw new Error(`ctx.api.fetch: ${id} needs the "mcp:<server>" permission for that MCP server to list or call its tools`);
      }
      if (isAgentAdminWrite(path, init?.method, init?.body) && !d.grantedPermissions.includes("agent:admin")) {
        throw new Error(`ctx.api.fetch: ${id} needs the "agent:admin" permission to change the agent provider, key, endpoint or MCP servers`);
      }
      return send(url, init);
    },
  };
  // Internal JSON calls for ctx.data and ctx.storage: fixed paths built here, never extension-chosen URLs.
  const json = async <T,>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T | undefined> => {
    const r = await send(d.basePath + path, {
      method, signal, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (r.status === 204) return undefined;
    let j: any = undefined; // eslint-disable-line @typescript-eslint/no-explicit-any
    try { j = await r.json(); } catch { /* not JSON */ }
    if (!r.ok) throw new NebulaApiError(r.status, j?.code ?? "http_" + r.status, j?.message ?? `request failed (${r.status})`, j?.hint, parseRetryAfter(r.headers?.get("Retry-After")));
    return j as T;
  };
  const enc = encodeURIComponent;
  const may = (type: string) => d.grantedPermissions.includes("datasource:*") || d.grantedPermissions.includes("datasource:" + type);
  const need = (perm: string, what: string) => {
    const ok = perm.startsWith("alerts:") ? holdsAlerts(d.grantedPermissions, perm) : d.grantedPermissions.includes(perm);
    if (!ok) throw new Error(`${what}: ${id} needs the "${perm}" permission`);
  };

  const typeOf = new Map<string, string>();
  const data: DataApi = {
    async listDatasources(opts) {
      if (!d.grantedPermissions.some((p) => p.startsWith("datasource:"))) throw new Error(`ctx.data.listDatasources: ${id} needs a "datasource:*" or "datasource:<type>" permission`);
      const out: Datasource[] = [];
      let cursor = "";
      for (let page = 0; page < 50; page++) {
        const q = new URLSearchParams({ limit: "200" });
        if (opts?.type) q.set("type", opts.type);
        if (cursor) q.set("cursor", cursor);
        const r = (await json<{ items: Datasource[]; nextCursor?: string }>("GET", "/v1/datasources?" + q))!;
        for (const x of r.items ?? []) { typeOf.set(x.id, x.type); if (may(x.type)) out.push({ ...x, capabilities: x.capabilities ?? [] }); }
        if (!r.nextCursor) break;
        cursor = r.nextCursor;
      }
      return out;
    },
    async query(datasourceId, req) {
      let type = typeOf.get(datasourceId);
      if (!type) { type = (await json<Datasource>("GET", "/v1/datasources/" + enc(datasourceId), undefined, req.signal))!.type; typeOf.set(datasourceId, type); }
      if (!may(type)) throw new Error(`ctx.data.query: ${id} needs the "datasource:${type}" (or "datasource:*") permission`);
      const body: Record<string, unknown> = { query: req.query };
      if (req.timeRange) body.timeRange = resolveRange(req.timeRange);
      if (req.maxRows) body.maxRows = req.maxRows;
      const r = (await json<QueryResult>("POST", `/v1/datasources/${enc(datasourceId)}/query`, body, req.signal))!;
      return { frames: r.frames ?? [], warnings: r.warnings };
    },
    async datasourceType(type) {
      if (!may(type)) throw new Error(`ctx.data.datasourceType: ${id} needs the "datasource:${type}" (or "datasource:*") permission`);
      return (await json<DatasourceType>("GET", "/v1/datasource-types/" + enc(type)))!;
    },
  };

  const listStore = async <T,>(ext: string, scope: StorageScope, prefix = "", limit = 200): Promise<StorageEntry<T>[]> => {
    const q = new URLSearchParams({ limit: String(limit) });
    if (prefix) q.set("prefix", prefix);
    return (await json<{ items: StorageEntry<T>[] }>("GET", `/v1/ext-storage/${enc(ext)}/${scope}?${q}`))!.items;
  };
  const storage: StorageApi = {
    async get<T>(scope: StorageScope, key: string) {
      need("kv", "ctx.storage");
      try { return (await json<StorageEntry<T>>("GET", `/v1/ext-storage/${enc(id)}/${scope}/${enc(key)}`))!.value; }
      catch (e) { if (e instanceof NebulaApiError && e.status === 404) return undefined; throw e; }
    },
    async set(scope, key, value, opts) { need("kv", "ctx.storage"); await json("PUT", `/v1/ext-storage/${enc(id)}/${scope}/${enc(key)}`, opts?.shared === undefined ? { value } : { value, shared: !!opts.shared }); },
    async delete(scope, key) { need("kv", "ctx.storage"); await json("DELETE", `/v1/ext-storage/${enc(id)}/${scope}/${enc(key)}`); },
    async list(scope, prefix, limit) { need("kv", "ctx.storage"); return listStore(id, scope, prefix, limit); },
    async listFrom(ext, scope, prefix, limit) {
      if (ext !== id) need("kv:read:" + ext, "ctx.storage.listFrom");
      else need("kv", "ctx.storage");
      return listStore(ext, scope, prefix, limit);
    },
  };

  // G10.1 and G10.2: typed objects. A kind id names its extension; reading a foreign kind needs kv:read:<owner> (as listFrom), everything else is this extension's own.
  const okind = (kind: string, what: string, own: boolean): string => {
    if (!OBJECT_KIND_ID.test(kind) || kind.length > 64) throw new Error(`${what}: "${kind}" is not a kind id`);
    const owner = kindOwner(kind);
    if (owner !== id) {
      if (own) throw new Error(`${what}: ${kind} is a kind of ${owner}; an extension writes only its own kinds`);
      need("kv:read:" + owner, what);
    } else need("kv", what);
    return kind;
  };
  const oid = (oidv: string, what: string, kind: string): string => {
    if (!OBJECT_ID.test(oidv)) throw new Error(`${what}: "${oidv}" is not an object id (1 to 80 letters, digits, . _ ~ -, starting with a letter or digit)`);
    if (kind.length + 1 + oidv.length > 128) throw new Error(`${what}: this id makes the key longer than 128 characters (the kind id, a colon and the id)`); // R180-02
    return oidv;
  };
  const objects: ObjectsApi = {
    async kinds() { need("kv", "ctx.objects"); return (await json<{ items: ObjectKindInfo[] }>("GET", `/v1/ext-objects/kinds?ext=${enc(id)}`))!.items; },
    async list<T>(kind: string, o?: { scope?: StorageScope; limit?: number }) {
      okind(kind, "ctx.objects.list", false);
      const q = new URLSearchParams(); if (o?.scope) q.set("scope", o.scope); if (o?.limit) q.set("limit", String(o.limit));
      return (await json<{ items: ObjectEntry<T>[] }>("GET", `/v1/ext-objects/${enc(kind)}${q.size ? "?" + q : ""}`))!.items;
    },
    async get<T>(kind: string, oidv: string, scope: StorageScope) {
      okind(kind, "ctx.objects.get", true); oid(oidv, "ctx.objects.get", kind);
      try { return (await json<StorageEntry<T>>("GET", `/v1/ext-storage/${enc(id)}/${scope}/${enc(kind + ":" + oidv)}`))!.value; }
      catch (e) { if (e instanceof NebulaApiError && e.status === 404) return undefined; throw e; }
    },
    async set(kind, oidv, scope, value, o) {
      okind(kind, "ctx.objects.set", true); oid(oidv, "ctx.objects.set", kind);
      await json("PUT", `/v1/ext-storage/${enc(id)}/${scope}/${enc(kind + ":" + oidv)}`, o?.shared === undefined ? { value } : { value, shared: !!o.shared });
    },
    async delete(kind, oidv, scope) {
      okind(kind, "ctx.objects.delete", true); oid(oidv, "ctx.objects.delete", kind);
      await json("DELETE", `/v1/ext-storage/${enc(id)}/${scope}/${enc(kind + ":" + oidv)}`);
    },
    async export<T>(kind: string, o?: { scope?: StorageScope; after?: string; limit?: number }) {
      okind(kind, "ctx.objects.export", false);
      const q = new URLSearchParams(); if (o?.scope) q.set("scope", o.scope); if (o?.after) q.set("after", o.after); if (o?.limit) q.set("limit", String(o.limit));
      return (await json<ObjectBundle<T>>("GET", `/v1/ext-objects/${enc(kind)}/export${q.size ? "?" + q : ""}`))!;
    },
    async import(kind, bundle, o) {
      okind(kind, "ctx.objects.import", true);
      if (!bundle || typeof bundle !== "object" || !Array.isArray(bundle.items)) throw new Error("ctx.objects.import: the bundle is not an export bundle");
      const body: Record<string, unknown> = { bundle };
      if (o?.scope) body.scope = o.scope;
      if (o?.carry) body.carry = o.carry;
      if (o?.replace !== undefined) body.replace = !!o.replace;
      return (await json<ObjectImportReport>("POST", `/v1/ext-objects/${enc(kind)}/import${o?.dryRun ? "?dryRun=true" : ""}`, body))!;
    },
  };

  // G9.1: the values of the settings this extension declares (contributes.settings). The server checks every value against the declaration and
  // decides who may write which scope; set() only sends. onChange hears this extension's own topic, which set() and the settings form emit.
  const settingsTopic = id + ".settings.changed";
  const settingsVals = (r?: { values?: Record<string, unknown> }): Readonly<Record<string, unknown>> => Object.freeze(Object.assign(Object.create(null), r?.values));
  const settings: SettingsApi = {
    async get(o) { need("settings", "ctx.settings"); return settingsVals(await json("GET", `/v1/ext-settings/${enc(id)}` + (o?.datasource ? "?datasource=" + enc(o.datasource) : ""))); },
    async set(values, o) {
      need("settings", "ctx.settings");
      const v = settingsVals(await json("PUT", `/v1/ext-settings/${enc(id)}`, o?.datasource ? { values, datasource: o.datasource } : { values }));
      d.bus.emit(settingsTopic, v);
      return v;
    },
    // R177-04: the topic only says "something changed"; the payload on a shared bus is whatever the sender put there, so it is never handed on. The values are read again from the server.
    onChange(fn) {
      need("settings", "ctx.settings");
      return track(d.bus.on(settingsTopic, () => { void settings.get().then((v) => fn(v), () => undefined); }));
    },
  };

  // R107-01: an extension may listen to its own topics, to the few content-free core topics below, and to what it holds an `events:<topic>` permission for.
  // Every other core.* topic is the shell's own (the agent panel's layout and toggles, the audit stream, a draft being prefilled) and is closed to extensions.
  // R177-04: a `<id>.settings.changed` topic is never matched by a prefix: `acme.x` does not hear `acme.x.y.settings.changed` (that carries the values of acme.x.y); only the exact own topic.
  const isSettingsTopic = (topic: string) => /\.settings\.changed$/i.test(topic);
  const canOn = (topic: string) =>
    (!/^core\./i.test(topic) && (isSettingsTopic(topic) ? topic === settingsTopic : topic.startsWith(id + "."))) || CORE_LISTEN.includes(topic) || d.grantedPermissions.includes("events:" + topic);
  const events: EventsApi = {
    emit: (topic, payload) => {
      // R106-01: core.* topics belong to the shell: an extension that could emit core.agent.ask itself would skip ctx.agent.ask and could forge who asked
      if (/^core\./i.test(topic)) throw new Error(`events: ${id} cannot emit ${topic}: core.* topics are the shell's`);
      // R177-04: a settings.changed topic is the shell's and ctx.settings.set's own signal; an extension that could emit another's would make its onChange run on a forged signal
      if (isSettingsTopic(topic)) throw new Error(`events: ${id} cannot emit ${topic}: settings.changed topics belong to the settings form and ctx.settings.set`);
      d.bus.emit(topic, payload);
    },
    on(topic, fn) {
      if (!canOn(topic)) throw new Error(`events: ${id} needs the "events:${topic}" permission to listen to ${topic}`);
      return track(d.bus.on(topic, fn));
    },
  };

  const mk = (lvl: keyof Logger) => (msg: string, fields?: Record<string, unknown>) =>
    (console[lvl === "debug" ? "debug" : lvl] as (...a: unknown[]) => void)(`[${id}]`, msg, fields ?? "");
  const log: Logger = { debug: mk("debug"), info: mk("info"), warn: mk("warn"), error: mk("error") };

  const setContext: AgentApi["setContext"] = (key, snap, opts) => {
    const k = id + ":" + key;
    // A runtime claim never lowers the reviewed default: only a key the manifest declares in contributes.agent.contexts with sensitive false may be sent without the opt-in.
    const reviewedSafe = d.declared?.contexts?.some((c) => c.key === key && c.sensitive === false) === true;
    const v = { extensionId: id, key, snapshot: snap, sensitive: !(opts?.sensitive === false && reviewedSafe) };
    reg.contexts.set(k, v);
    reg.onChange();
    return track({ dispose() { if (reg.contexts.get(k) === v) { reg.contexts.delete(k); reg.onChange(); } } });
  };
  const agent: { -readonly [K in keyof AgentApi]: AgentApi[K] } = {
    publishContext: setContext,
    setContext,
    registerAction(def: FrontendActionDef | AgentActionDef) {
      // The older AgentActionDef shape maps onto the new one; it is never "safe" (always confirmed).
      const modern = "id" in def; // read once, like every field below (R195-02)
      const fa: FrontendActionDef = modern ? { id: def.id, title: def.title, description: def.description, schema: def.schema, safe: def.safe, run: def.run } : (() => { const nm = def.name, desc = def.description, sch = def.inputSchema, handler = def.handler; return { id: nm, title: nm, description: desc, schema: sch, run: (i: unknown, s: AbortSignal) => handler(i, s) } as FrontendActionDef; })();
      if (!/^[A-Za-z0-9_-]{1,64}$/.test(fa.id)) throw new Error(`agent.registerAction: invalid id ${JSON.stringify(fa.id)}`);
      needText("ctx.agent.registerAction", "title", fa.title, 1000, true); needText("ctx.agent.registerAction", "description", fa.description, 1000, true);
      const key = id + "." + fa.id;
      // R115-02: whether an action runs without the person's click is decided by the manifest the admin reviewed (contributes.agent.safeActions)
      // and the agent:contribute permission, never by what the code claims at runtime (the rule registerTool has). A claim that the review does
      // not back is refused and recorded; an action that does not claim it is always confirmed.
      let safe = false;
      if (modern && fa.safe === true) {
        const deny = (why: string): never => { record("action", fa.id, "denied", why); throw new Error(`ctx.agent: ${id} action "${fa.id}" claims safe but ${why}`); };
        if (!d.grantedPermissions.includes("agent:contribute")) deny('the extension does not hold the "agent:contribute" permission');
        if (!d.declared?.safeActions?.includes(fa.id)) deny("contributes.agent.safeActions does not list it; add the id there (read only actions only)");
        safe = true;
      }
      const dd = put(reg.actions, key, { id: fa.id, title: fa.title, description: fa.description, schema: fa.schema, run: fa.run, safe, extensionId: id, key });
      record("action", fa.id, "registered", safe ? "safe" : "confirmed");
      return dd;
    },
    registerComponent(def) {
      const key = id + "." + def.name;
      return put(reg.components, key, { ...(def as AgentComponentDef), extensionId: id, key });
    },
    // R106-01: an extension only ever prefills a draft. Nothing from `opts` but the context keys is passed on, so `autoSend` (or a forged `from`) cannot get through.
    ask: (prompt, opts) => d.askAgent?.(id, String(prompt), Array.isArray(opts?.contextKeys) ? opts.contextKeys : undefined),
    apiVersion: AGENT_API_VERSION,
  };
  // ---- agent extension points: each needs the permission agent:contribute AND a declaration in the manifest ----
  const record = (kind: AuditEntry["kind"], name: string, event: AuditEntry["event"], detail?: string) => {
    reg.audit.push({ at: Date.now(), extension: id, kind, name, event, ...(detail ? { detail: detail.slice(0, 200) } : {}) });
    if (reg.audit.length > 200) reg.audit.splice(0, reg.audit.length - 200);
    d.bus.emit("core.agent.audit", { extension: id, kind, name, event });
  };
  type AgentKind = Exclude<AuditEntry["kind"], "point" | "action">;
  const DECL: Record<AgentKind, keyof AgentContributes> = { tool: "tools", contextProvider: "contextProviders", renderer: "renderers", slashCommand: "slashCommands", view: "views" };
  const gate = (kind: AgentKind, name: string) => {
    const deny = (why: string): never => { record(kind, name, "denied", why); throw new Error(`ctx.agent: ${id} ${why}`); };
    if (!/^[A-Za-z0-9_-]{1,64}$/.test(name)) deny(`cannot register ${kind} ${JSON.stringify(name)}: ids are 1-64 of A-Za-z0-9_-`);
    if (!d.grantedPermissions.includes("agent:contribute")) deny(`needs the "agent:contribute" permission to register a ${kind}`);
    const list = (d.declared?.[DECL[kind]] ?? []) as { name?: string; id?: string }[];
    const hit = list.find((x) => (x.name ?? x.id) === name);
    if (!hit) deny(`has not declared ${kind} "${name}" in contributes.agent.${DECL[kind]}`);
    return hit as { readOnly?: boolean };
  };
  const tracked = <T,>(kind: AuditEntry["kind"], name: string, fn: (...a: never[]) => T) => ((...a: never[]) => {
    try { const r = fn(...a); if (r instanceof Promise) return r.then((v) => (record(kind, name, "ran"), v), (e) => { record(kind, name, "failed", String(e?.message ?? e)); throw e; }) as T; record(kind, name, "ran"); return r; }
    catch (e) { record(kind, name, "failed", String((e as Error)?.message ?? e)); throw e; }
  });
  agent.registerTool = <I, O>(def: AgentToolDef<I, O>) => {
    const name = def.name, description = def.description, inputSchema = def.inputSchema, readOnly = def.readOnly, handler = def.handler; // read once (R195-02)
    const decl = gate("tool", name);
    needText("ctx.agent.registerTool", "description", description, 1000);
    // Whether a tool may run without the person's click comes from the manifest entry the admin reviewed, never from what the code claims at runtime.
    const safe = decl.readOnly === true;
    if (readOnly === true && !safe) {
      record("tool", name, "denied", "claims readOnly at runtime, the manifest says it is not");
      throw new Error(`ctx.agent: ${id} tool "${name}" claims readOnly but its manifest entry does not; set readOnly in contributes.agent.tools`);
    }
    const key = id + "." + name;
    const dd = put(reg.actions, key, { id: name, title: name, description, schema: inputSchema, safe,
      run: tracked("tool", name, (i: I, s: AbortSignal) => handler(i, s)) as never, extensionId: id, key });
    record("tool", name, "registered");
    return dd;
  };
  agent.registerContextProvider = (def) => {
    const pid = def.id, description = def.description, provide = def.provide, sens = def.sensitive; // each field read once (R195-02)
    gate("contextProvider", pid);
    needText("ctx.agent.registerContextProvider", "description", description, 1000);
    const key = id + "." + pid;
    const reviewedSafe = d.declared?.contextProviders?.some((c) => c.id === pid && c.sensitive === false) === true; // same rule as publishContext
    const dd = put(reg.providers, key, { id: pid, description, provide, sensitive: !(sens === false && reviewedSafe), extensionId: id, key });
    record("contextProvider", pid, "registered");
    return dd;
  };
  agent.registerRenderer = <P,>(def: RendererDef<P>) => {
    const rid = def.id, description = def.description, propsSchema = def.propsSchema, mountFn = def.mount;
    gate("renderer", rid);
    needText("ctx.agent.registerRenderer", "description", description, 1000);
    const key = id + "." + rid;
    const dd = put(reg.components, key, { name: rid, description, propsSchema, mount: mountFn as never, extensionId: id, key });
    record("renderer", rid, "registered");
    return dd;
  };
  agent.registerSlashCommand = (def) => {
    const name = def.name, description = def.description, run = def.run;
    gate("slashCommand", name);
    needText("ctx.agent.registerSlashCommand", "description", description, 300);
    const key = id + "." + name;
    const dd = put(reg.slash, key, { name, description, run: tracked("slashCommand", name, run as never) as never, extensionId: id, key });
    record("slashCommand", name, "registered");
    return dd;
  };
  agent.registerSidePanelView = (def) => {
    const vid = def.id, title = def.title, mountFn = def.mount;
    gate("view", vid);
    needText("ctx.agent.registerSidePanelView", "title", title);
    const vk = id + "." + vid, over = tooManyPanels(vk);
    if (over) return over;
    const dd = put(reg.panels, vk, { id: vid, slot: "sidebar", title, mount: mountFn, extensionId: id });
    record("view", vid, "registered");
    return dd;
  };

  const page: PageApi = {
    async capture(o) { need("page:capture", "ctx.page.capture"); if (!d.page) throw new Error("ctx.page.capture: this host cannot capture the page"); return d.page.capture(id, o); },
    async context(o) { need("page:context", "ctx.page.context"); if (!d.page) throw new Error("ctx.page.context: this host cannot describe the page"); return d.page.context(id, o); },
  };
  const journey: JourneyApi = reg.journey ? reg.journey.handle({ id, version: d.extension.version }, d.grantedPermissions.includes("journey:emit")) : NO_JOURNEY;
  const timeH = (reg.time ??= newTimeService()).handle();
  disposables.push({ dispose: timeH.dispose });
  // X34.2b: ctx.notify. The sender names a template, typed variables and a channel; the core renders, redacts, escapes and sends.
  const notifyApi: NotifyApi = {
    async channels() { need("notify:send", "ctx.notify.channels"); return (await json<{ items: ChannelInfo[] }>("GET", "/v1/notify/channels"))?.items ?? []; },
    async send(req) {
      need("notify:send", "ctx.notify.send");
      const r = await json<{ id: string; status: "queued" | "refused"; reason?: NotifyRefusal }>("POST", "/v1/notify/send", req);
      if (!r) throw new Error("ctx.notify.send: empty answer");
      return r;
    },
    async status(sid) { need("notify:send", "ctx.notify.status"); const r = await json<DeliveryStatus>("GET", `/v1/notify/deliveries/${enc(sid)}`); if (!r) throw new Error("ctx.notify.status: empty answer"); return r; },
  };
  // X34.2d-3: ctx.alerts. Calls run as the signed-in person; the permission only says the extension may ask.
  const alertsApi: AlertsApi = {
    async rules(o) {
      need("alerts:read", "ctx.alerts.rules");
      return (await json<{ items: AlertRule[] }>("GET", "/v1/alerting/rules" + (o?.group ? "?group=" + enc(o.group) : "")))?.items ?? [];
    },
    async groups() { need("alerts:read", "ctx.alerts.groups"); return (await json<{ items: RuleGroup[] }>("GET", "/v1/alerting/groups"))?.items ?? []; },
    async instances(o) {
      need("alerts:read", "ctx.alerts.instances");
      const ids = o?.rule ? [o.rule] : ((await json<{ items: AlertRule[] }>("GET", "/v1/alerting/rules"))?.items ?? []).slice(0, 100).map((r) => r.id);
      const out: AlertInstance[] = [];
      for (const rid of ids) {
        for (const x of (await json<{ items: AlertInstance[] }>("GET", `/v1/alerting/rules/${enc(rid)}/instances`))?.items ?? []) {
          if (!o?.state || x.state === o.state) out.push({ ...x, rule: x.rule ?? rid });
        }
      }
      return out;
    },
    async silences() { need("alerts:read", "ctx.alerts.silences"); return (await json<{ items: Silence[] }>("GET", "/v1/alerting/silences"))?.items ?? []; },
    async createRule(rule, o) {
      need("alerts:write", "ctx.alerts.createRule");
      const r = await json<AlertRule>("POST", "/v1/alerting/rules" + (o?.dryRun ? "?dryRun=true" : ""), rule);
      if (!r) throw new Error("ctx.alerts.createRule: empty answer");
      return r;
    },
    async ack(rule, fingerprint, note) {
      need("alerts:write", "ctx.alerts.ack");
      await json<undefined>("POST", `/v1/alerting/rules/${enc(rule)}/instances/${enc(fingerprint)}/ack`, note ? { note } : {});
    },
    async createSilence(s, o) {
      need("alerts:silence", "ctx.alerts.createSilence");
      const r = await json<Silence>("POST", "/v1/alerting/silences" + (o?.dryRun ? "?dryRun=true" : ""), s);
      if (!r) throw new Error("ctx.alerts.createSilence: empty answer");
      return r;
    },
    async expireSilence(sid) { need("alerts:silence", "ctx.alerts.expireSilence"); await json<undefined>("DELETE", `/v1/alerting/silences/${enc(sid)}`, undefined); },
  };
  const ctx: ExtensionContext = {
    extension: Object.freeze({ ...d.extension }),
    tenant: Object.freeze({ ...d.tenant }),
    permissions: Object.freeze([...d.grantedPermissions]),
    user: Object.freeze({ id: d.user.id, roles: Object.freeze([...d.user.roles]), scopes: Object.freeze([...(d.user.scopes ?? [])]) }),
    signal: ac.signal, ui, data, agent, storage, objects, settings, api, events, log,
    time: timeH.api, page, journey,
    notify: notifyApi,
    alerts: alertsApi,
    help: reg.help?.api(id, d.grantedPermissions), // absent when no installed extension contributes or shows help (ctx.help is optional in the SDK)
    points: reg.points ? reg.points.api(id, d.declaredPoints, track) : noPoints(id),
    viz: reg.viz ? gateViz(reg.viz.api(id, d.declaredViz), id, d.grantedPermissions) : noViz(id),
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

/**
 * The route that answers a path: of all the patterns that match it, the one with the fewest `:param` segments (a literal route beats a parameter route,
 * whoever registered first; R170-04: `/:a/x.y` cannot shadow `/pages/x.y`). A tie is decided by the pattern itself, not by registration order (R171-06): the
 * one with a literal segment further left wins (`/x/:b` beats `/:a/b` for `/x/b`), then the one that sorts first. The answer is the same in any order.
 */
export function bestRoute<T extends { path: string }>(routes: Iterable<T>, path: string): { def: T; params: Record<string, string> } | null {
  let hit: { def: T; params: Record<string, string> } | null = null;
  for (const def of routes) {
    const params = matchRoute(def.path, path);
    if (params && (!hit || routeBefore(def.path, params, hit.def.path, hit.params))) hit = { def, params };
  }
  return hit;
}
function routeBefore(a: string, ap: Record<string, string>, b: string, bp: Record<string, string>): boolean {
  const na = Object.keys(ap).length, nb = Object.keys(bp).length;
  if (na !== nb) return na < nb;
  const sa = a.split("/").filter(Boolean), sb = b.split("/").filter(Boolean);
  for (let i = 0; i < sa.length; i++) {
    const pa = sa[i]!.startsWith(":"), pb = sb[i]!.startsWith(":");
    if (pa !== pb) return !pa; // the literal on the left is the more specific route
  }
  return a < b;
}

/** Matches "/a/:id/b" against a path. Returns params or null. */
export function matchRoute(pattern: string, path: string): Record<string, string> | null {
  const a = pattern.split("/").filter(Boolean), b = path.split("/").filter(Boolean);
  if (a.length !== b.length) return null;
  const params: Record<string, string> = {};
  for (let i = 0; i < a.length; i++) {
    if (a[i]!.startsWith(":")) { try { params[a[i]!.slice(1)] = decodeURIComponent(b[i]!); } catch { return null; } } // a malformed % escape matches nothing (R171-06)
    else if (a[i] !== b[i]) return null;
  }
  return params;
}
