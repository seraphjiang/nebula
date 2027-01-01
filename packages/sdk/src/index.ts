// @nebula/sdk — public extension API. Stability: 0.x = unstable, 1.0+ follows semver strictly.
// Everything exported here is public contract. Anything not exported is private and may change.

import type { PointsApi } from "./points";
import type { TimeApi } from "./time";
import type { VizApi } from "./viz";
import type { HelpApi } from "./help";
import type { JourneyApi } from "./journey";
export type { HelpApi, HelpTopic, HelpSection, HelpVideo, HelpTarget } from "./help";
export * from "./viz";
export { newCorrelationId, isCorrelationId, runInAction, currentAction, type TraceInfo } from "./trace";
export { VizRegistry, vizEngineOk } from "./viz-registry";
export type { VizListDTO } from "./viz-registry";
export { applyDefaults, resolveOptions, checkEditorSchema } from "./viz-schema";
export type { VizWidget, VizEditorField, VizEditorSection, VizEditorSchema, OptionsResult } from "./viz-schema";
export type { TimeApi, TimeService, TimePersist, ResolvedRange } from "./time";
export { resolveTimeRange, DEFAULT_TIME_RANGE } from "./time";
export { parseWhen, evalWhen, when, WHEN_KEYS, WHEN_MAX_LENGTH, WHEN_MAX_TOKENS, WHEN_MAX_DEPTH, WHEN_MAX_LIST } from "./when";
export type { WhenNode, WhenParse, WhenContext, WhenKey } from "./when";

export const SDK_API_VERSION = "0.1.0";
/**
 * Version of the agent extension points (ctx.agent.registerTool, registerContextProvider, registerRenderer, registerSlashCommand,
 * registerSidePanelView). Additive: a bump of the integer means a breaking change, new optional fields do not bump it.
 * Check `ctx.agent.apiVersion` before using them on an older host.
 */
export { AGENT_API_VERSION } from "./versions";

export interface Disposable {
  dispose(): void;
}

/**
 * G5.1: one entry of the manifest's `activationEvents`. Absent or `"*"` loads the extension at boot; otherwise the shell loads it on the first event:
 * a page under the path opens, the command is chosen, or a data source of the type is selected.
 */
export type ActivationEvent = "*" | `onRoute:/${string}` | `onCommand:${string}` | `onDatasourceType:${string}`;

/** An extension's web entry (ESM default export). */
export interface ExtensionModule {
  /** Called once when the extension is enabled for the current user. Register everything here. */
  activate(ctx: ExtensionContext): void | Disposable | Promise<void | Disposable>;
  /** Optional. Disposables registered through ctx are cleaned up automatically. */
  deactivate?(): void | Promise<void>;
}

export const defineExtension = (m: ExtensionModule): ExtensionModule => m;

export interface ExtensionContext {
  readonly extension: { readonly id: string; readonly version: string };
  readonly tenant: { readonly id: string };
  readonly user: { readonly id: string; readonly roles: readonly string[]; /** Effective scopes of the signed-in user (read, write, admin, ...); absent on hosts that predate it. */ readonly scopes?: readonly string[] };
  /** The permissions this extension holds (its manifest permissions the administrator granted), read only. Use it to show or hide a control instead of trying a call and reading the refusal: a refused call is audited. Absent on hosts that predate it. */
  readonly permissions?: readonly string[];
  /** Aborted when the extension is disabled or unloaded. */
  readonly signal: AbortSignal;
  readonly ui: UiApi;
  readonly data: DataApi;
  readonly agent: AgentApi;
  readonly storage: StorageApi;
  /** The typed objects of the kinds this extension declares in contributes.objects (G10.1), with export and import as a bundle (G10.2). Needs the permission `kv`; absent on hosts that predate it. */
  readonly objects?: ObjectsApi;
  /** The settings this extension declares in contributes.settings (G9.1). Needs the permission `settings`; absent on hosts that predate it. */
  readonly settings?: SettingsApi;
  readonly api: ApiClient;
  readonly events: EventsApi;
  readonly log: Logger;
  /** Extension points: provide your own, receive contributions, attach implementations (ADR 0001). */
  readonly points: PointsApi;
  /** The shared time range (X24.0). Opt-in: use it on a page that has a time range; call time.unlink() to keep a range of the page's own. */
  readonly time: TimeApi;
  /** What the shell can say about the page the person is on: a picture and a description of it (X26). Each call needs its permission. */
  readonly page: PageApi;
  /** Visualization types (ADR 0002): attach the implementation of a type declared in contributes.visualizations. Absent on hosts that predate VIZ_API_VERSION. */
  readonly viz?: VizApi;
  /** Help topics (contributes.help) and ctx.help.open(topic, section) (X30). Absent on hosts that predate it. */
  readonly help?: HelpApi;
  /** Journey telemetry (X33.2): record the steps a person takes on your pages with what you expected and what happened. A no-op unless the operator turned it on and the manifest has "journey:emit". */
  readonly journey: JourneyApi;
  /** Send a notification through a channel you may use (X34.2b). Needs the notify:send permission; absent on hosts that predate it. */
  readonly notify?: NotifyApi;
  /** Alert rules, instances and silences as the signed-in person (X34.2d-3). Permissions alerts:read, alerts:write, alerts:silence; absent on hosts that predate it. */
  readonly alerts?: AlertsApi;
}

// ---------- UI (framework-agnostic micro-frontend contract) ----------

export interface MountProps {
  /** Shadow root the extension renders into. Styles from the manifest are already attached. */
  readonly root: ShadowRoot;
  readonly route: { readonly path: string; readonly params: Record<string, string>; readonly query: URLSearchParams };
  readonly theme: ThemeApi;
  readonly signal: AbortSignal;
}

/** Any framework works: mount into props.root, return a Disposable to unmount. */
export type MountFn = (props: MountProps) => Disposable | void | Promise<Disposable | void>;

export interface RouteDef {
  path: string; // e.g. "/search" or "/search/:id"
  mount: MountFn;
  /** The top bar title for a page that has no nav entry (a deep link only); a page with a nav entry takes that title. */
  title?: string;
}
export interface NavItem {
  id: string;
  title: string;
  route: string;
  icon?: string;
  section?: string;
  order?: number;
}
export interface CommandDef {
  id: string;
  title: string;
  keywords?: string[];
  run(): void | Promise<void>;
}
export type PanelSlot = "sidebar" | "bottom" | "inspector" | "dashboard-panel";
export interface PanelDef {
  id: string;
  slot: PanelSlot;
  title: string;
  mount: MountFn;
}
export interface ThemeApi {
  readonly mode: "light" | "dark";
  /** CSS custom properties (design tokens) are always available in the shadow root. */
  subscribe(fn: (mode: "light" | "dark") => void): Disposable;
}

export interface DialogDef {
  /** Shown in the header and used as the accessible name. */
  title: string;
  mount: MountFn;
  /** "wide" for dialogs with a preview. Default "default". */
  size?: "default" | "wide";
  /** Called once after the dialog is closed by any means (Escape, close button, handle.close(), dispose). */
  onClose?(): void;
}
export interface DialogHandle extends Disposable { close(): void }

export interface UiApi {
  registerRoute(def: RouteDef): Disposable;
  registerNav(item: NavItem): Disposable;
  registerCommand(cmd: CommandDef): Disposable;
  registerPanel(def: PanelDef): Disposable;
  /**
   * A modal dialog the shell draws (title, close button, Escape, focus trap, focus return) around your content. The content is
   * mounted into its own closed shadow root with your manifest styles; `mount` is a normal MountFn (props.route is the current page).
   * Works from anywhere, also when none of your routes is open. One dialog per extension: opening another closes the first.
   */
  openDialog(def: DialogDef): DialogHandle;
  navigate(path: string, opts?: { replace?: boolean }): void;
  notify(msg: { level: "info" | "success" | "warning" | "error"; title: string; body?: string }): void;
}

// ---------- Page (capture and context, X26) ----------

export interface PageCapture {
  /** PNG data URL of the visible page. Elements marked data-nebula-redact are blank, secret inputs are masked, shell dialogs are left out. */
  dataUrl: string;
  width: number;
  height: number;
  /** "dom": rendered in the page, no prompt. "display-media": the browser's own picker was used (it asks the person) because rendering was not possible. */
  method: "dom" | "display-media";
  /** How many elements were blanked because they are marked data-nebula-redact or hold a secret. */
  blanked: number;
}
/** One thing that would be sent, in the shape the agent panel uses for what the model receives. */
export interface PageContextEntry {
  id: string;
  label: string;
  /** True when the item only goes out after the person opted in to page data (extension snapshots, the query string). */
  sensitive: boolean;
  /** Included in `data` (non-sensitive, or the person opted in). */
  included: boolean;
  /** The real JSON of the item, truncated for display; empty when it is withheld. */
  json: string;
  bytes: number;
}
export interface PageContextReport {
  entries: PageContextEntry[];
  /** Exactly what would be sent: the included entries, keyed by id. Never contains secrets or tokens (masked at every depth). */
  data: Record<string, unknown>;
}
export interface PageApi {
  /**
   * Needs the "page:capture" permission. Takes a picture of the page, including what other extensions show. It must be called while the
   * person is interacting (a click or key press; the browser's transient user activation), otherwise it rejects. The shell tells the person
   * each time ("<extension> took a picture of this page"), limits the rate and logs the call. Rejects with a clear message when neither
   * rendering nor the browser picker is possible.
   */
  capture(opts?: { signal?: AbortSignal }): Promise<PageCapture>;
  /**
   * Needs the "page:context" permission. Same rules as capture (user activation, a notice, a rate limit, a log). includeSensitive false (the
   * default) keeps extension page data out; true makes the shell ask the person in a dialog of its own and resolves with the data only if
   * they agree (otherwise it rejects). Asynchronous since R36-01.
   */
  context(opts?: { includeSensitive?: boolean }): Promise<PageContextReport>;
}

// ---------- Data ----------

export interface Datasource {
  id: string;
  name: string;
  type: string; // "opensearch" | "prometheus" | "s3" | "cloudwatch" | "clickhouse" | "datadog" | extension-defined
  /** Credentials are never exposed. */
  capabilities: string[];
}

export interface TimeRange {
  from: string; // RFC 3339 or relative like "now-15m"
  to: string;
}

export interface QueryRequest {
  /** Datasource-specific query. Shape is described by the connector's JSON Schema. */
  query: unknown;
  timeRange?: TimeRange;
  maxRows?: number;
  signal?: AbortSignal;
}

export type FieldType = "string" | "number" | "boolean" | "time" | "json";
export interface Field {
  name: string;
  type: FieldType;
  unit?: string;
  labels?: Record<string, string>;
}
/** Columnar frame: values[i] is the column for fields[i]. */
export interface Frame {
  name?: string;
  fields: Field[];
  values: unknown[][];
  meta?: { /** How to read the columns: table, timeseries (time first, one series per number field) or trace (one row per span). */ shape?: "table" | "timeseries" | "trace"; truncated?: boolean; executedQuery?: string; stats?: Record<string, number> };
}
export interface QueryResult {
  frames: Frame[];
  warnings?: string[];
}

/** What a connector type publishes: JSON Schemas for its config and queries, plus ready-made example queries. */
export interface DatasourceType {
  type: string;
  configSchema: JsonSchema;
  secretsSchema?: JsonSchema;
  /** JSON Schema of the `query` a datasource of this type accepts. Drives query forms and validation. */
  querySchema: JsonSchema;
  examples?: { name: string; query: unknown }[];
}

export interface DataApi {
  /** Needs the manifest permission `datasource:*` or `datasource:<type>` (results are filtered to the granted types). */
  listDatasources(opts?: { type?: string }): Promise<Datasource[]>;
  /**
   * Run a read-only query. `timeRange` may use relative times ("now-15m", "now"); they are resolved to RFC 3339
   * before the call because the server only accepts absolute times. Rejects with an Error carrying `.status` and
   * `.code` when the API answers with an error. `req.signal` aborts the call.
   */
  query(datasourceId: string, req: QueryRequest): Promise<QueryResult>;
  /** Connector description (query schema, examples) for a datasource type. */
  datasourceType(type: string): Promise<DatasourceType>;
}

// ---------- Agent (AI-native) ----------

export interface JsonSchema {
  [k: string]: unknown;
}

export interface AgentActionDef<I = unknown, O = unknown> {
  name: string;
  description: string;
  inputSchema: JsonSchema;
  outputSchema?: JsonSchema;
  requiresApproval?: boolean;
  handler(input: I, signal: AbortSignal): O | Promise<O>;
}
export interface AgentComponentDef<P = unknown> {
  name: string;
  description: string;
  propsSchema: JsonSchema;
  /** Renders a block the agent emitted. Props are validated against propsSchema first. */
  mount(props: MountProps & { props: P }): Disposable | void;
}
/**
 * A browser-side action the agent may propose. It runs in the user's browser with the user's session, only after the
 * user confirms (unless `safe` is true: read-only, no side effect beyond the UI). Input is validated against `schema`.
 */
export interface FrontendActionDef<I = unknown, O = unknown> {
  /** Unique within the extension; the agent sees it as "<extensionId>.<id>". */
  id: string;
  title?: string;
  description?: string;
  /** JSON Schema (subset: type, properties, required, enum, minimum, maximum, minLength, maxLength, items). */
  schema: JsonSchema;
  /** Declare true only for actions with no side effects. Everything else is confirmed by the user every time. Takes effect only when the manifest lists the id in contributes.agent.safeActions and the extension holds agent:contribute; otherwise registerAction throws (R115-02). */
  safe?: boolean;
  run(input: I, signal: AbortSignal): O | Promise<O>;
}
/** A tool the agent can call, run in the user's browser by the extension. Declared in the manifest at contributes.agent.tools[].name. */
export interface AgentToolDef<I = unknown, O = unknown> {
  /** Unique within the extension; the agent sees "<extensionId>.<name>". */
  name: string;
  description: string;
  inputSchema: JsonSchema;
  outputSchema?: JsonSchema;
  /** true: no side effect, runs without asking. Anything else is confirmed by the user every time. */
  readOnly?: boolean;
  handler(input: I, signal: AbortSignal): O | Promise<O>;
}
/** `sensitive` (default true): the snapshot may hold query text or rows of data, so the shell sends it only after the person turns on "Send page data" for the conversation (secret-like fields are masked either way). `sensitive: false` is honoured only when the manifest declares the key in contributes.agent.contexts with sensitive false (reviewed at install); otherwise it is ignored. Use it only for ids, counts and flags. */
export interface ContextOpts { sensitive?: boolean }
/** Adds a snapshot of what the extension knows to the context sent with each message. Declared at contributes.agent.contextProviders[].id. */
export interface ContextProviderDef {
  id: string;
  description: string;
  /** Called synchronously when a message is sent. Keep it small (output over 1 KB is cut) and free of secrets; it is untrusted data for the model. */
  provide(): unknown;
  /** Default true: the output may hold query text or data rows, so it is withheld from the model until the person turns on "Send page data" for the conversation. Set false only for output that is never user data; honoured only when contributes.agent.contextProviders declares the id with sensitive false. */
  sensitive?: boolean;
}
/** Renders a block the agent emits (a chart, a trace, a frame). The model names it as component "ext:<extensionId>.<id>". Declared at contributes.agent.renderers[].id. */
export interface RendererDef<P = unknown> {
  id: string;
  description: string;
  /** Props are validated against this schema before mount() runs. */
  propsSchema: JsonSchema;
  mount(props: MountProps & { props: P }): Disposable | void;
}
/** A "/name args" command typed in the agent input. Declared at contributes.agent.slashCommands[].name. */
export interface SlashCommandDef {
  name: string;
  description: string;
  /** Receives the text after the command. Return a string to show it to the user; use ask() to send a prompt to the agent. */
  run(args: string, helpers: { ask(prompt: string): void }): string | void | Promise<string | void>;
}
/** A view shown inside the agent sidebar (below the conversation). Declared at contributes.agent.views[].id. */
export interface SidePanelViewDef {
  id: string;
  title: string;
  mount: MountFn;
}
export interface AgentApi {
  /** Version of the agent extension points (AGENT_API_VERSION); undefined on hosts that predate them. */
  readonly apiVersion?: number;
  /** Needs the permission "agent:contribute" and a matching entry in contributes.agent.tools. */
  registerTool?<I, O>(def: AgentToolDef<I, O>): Disposable;
  /** Needs "agent:contribute" and contributes.agent.contextProviders. */
  registerContextProvider?(def: ContextProviderDef): Disposable;
  /** Needs "agent:contribute" and contributes.agent.renderers. */
  registerRenderer?<P>(def: RendererDef<P>): Disposable;
  /** Needs "agent:contribute" and contributes.agent.slashCommands. */
  registerSlashCommand?(def: SlashCommandDef): Disposable;
  /** Needs "agent:contribute" and contributes.agent.views. */
  registerSidePanelView?(def: SidePanelViewDef): Disposable;
  /** Publish a semantic snapshot of what the user is looking at. Replaces the previous value for the key. */
  publishContext(key: string, snapshot: unknown, opts?: ContextOpts): Disposable;
  /** Same as publishContext; the snapshot is sent to the agent with the next message (kept small, treated as untrusted data). */
  setContext(key: string, snapshot: unknown, opts?: ContextOpts): Disposable;
  registerAction<I, O>(def: FrontendActionDef<I, O> | AgentActionDef<I, O>): Disposable;
  registerComponent<P>(def: AgentComponentDef<P>): Disposable;
  /** Open the agent panel with the prompt as an editable draft, shown as "Suggested by <your extension>". It is never sent for the person: only they send it (R106-01). */
  ask(prompt: string, opts?: { contextKeys?: string[] }): void;
}

// ---------- Storage, API, events, logging ----------

export type StorageScope = "user" | "tenant";
export interface StorageEntry<T = unknown> { key: string; value: T; updatedAt: string; /** Read only: `nebula provision` manages this document (G7.2); an ordinary change or delete is refused with 409 dashboard_provisioned. */ provisioned?: boolean }

export interface StorageApi {
  /** Scoped to this extension. "user" = current user, "tenant" = shared (needs admin role to write). Needs permission `kv`. */
  get<T = unknown>(scope: "user" | "tenant", key: string): Promise<T | undefined>;
  /** `shared: true` lets extensions that hold `kv:read:<this id>` read the key; the default is private to this extension. */
  set(scope: "user" | "tenant", key: string, value: unknown, opts?: { shared?: boolean }): Promise<void>;
  delete(scope: "user" | "tenant", key: string): Promise<void>;
  /** Keys are 1-128 chars of A-Za-z0-9._:- starting with a letter or digit. Entries are sorted by key. */
  list<T = unknown>(scope: StorageScope, prefix?: string, limit?: number): Promise<StorageEntry<T>[]>;
  /** Read (never write) another extension's storage. Needs the manifest permission `kv:read:<extension id>`. */
  listFrom<T = unknown>(extensionId: string, scope: StorageScope, prefix?: string, limit?: number): Promise<StorageEntry<T>[]>;
}

/** Values of the settings an extension declares (contributes.settings, G9.1). The server validates every value and decides who may write a scope: a person
 * changes their own `user` settings, an administrator the `tenant` and `datasource` ones. Values are a null-prototype object; a setting without a stored value shows its declared default. */
export interface SettingsApi {
  /** Effective values: the stored value or the declared default. `datasource` adds the settings of scope datasource for that datasource. */
  get(opts?: { datasource?: string }): Promise<Readonly<Record<string, unknown>>>;
  /** Change settings all or none; `null` puts one back to its default. Rejects with the server's reason (unknown key, bad value, not allowed) and changes nothing. Resolves to the new effective values. */
  set(values: Record<string, unknown>, opts?: { datasource?: string }): Promise<Readonly<Record<string, unknown>>>;
  /** Called with the new effective values after this extension's settings change in this window (by set() or the settings form). */
  onChange(fn: (values: Readonly<Record<string, unknown>>) => void): Disposable;
}

export interface ApiClient {
  /** Authenticated fetch to the Nebula API (/v1/...) or this extension's server routes (/x/<id>/...). */
  fetch(path: string, init?: RequestInit): Promise<Response>;
}

export interface EventsApi {
  emit(topic: string, payload?: unknown): void;
  /** Topics from other extensions require a matching "events:<topic>" manifest permission. */
  on(topic: string, fn: (payload: unknown) => void): Disposable;
}

export interface Logger {
  debug(msg: string, fields?: Record<string, unknown>): void;
  info(msg: string, fields?: Record<string, unknown>): void;
  warn(msg: string, fields?: Record<string, unknown>): void;
  error(msg: string, fields?: Record<string, unknown>): void;
}

export * from "./frames";
export type { Schedule, ScheduleType, Entry as SchedulerEntry, EntryResult as SchedulerEntryResult, Capabilities as SchedulerCapabilities, Health as SchedulerHealth, SchedulerProvider, TriggerEnvelope, TriggerResult, JobState, RunState, RunClass } from "./scheduler";
export type { JourneyApi, JourneyStepDef, JourneyStepHandle, JourneyFields, FieldDef, JourneyMode, StepExpect, StepOutcome, ActionKind, ExpectKind, ReplayClass } from "./journey";
export type { PointsApi, PointContribution, PointHandler, ResolvedPointDTO, DeclaredPoints } from "./points";

import type { NotifyApi } from "./notify";
import type { ObjectsApi } from "./objects";
export type { ObjectScope, ObjectKindInfo, ObjectEntry, ObjectBundle, ObjectImportReport, ObjectsApi } from "./objects";
export { OBJECT_BUNDLE_FORMAT, OBJECT_BUNDLE_MAX_ITEMS, OBJECT_BUNDLE_MAX_BYTES } from "./objects";
import type { AlertsApi } from "./alerting";
export type { NotifyClass, ChannelState, NotifyRefusal, NotifyProtocol, NotifyFormat, TemplateVarType, TemplateVar, NotifyTemplate, NotifyMessage, NotifyRequest, DeliveryStatus, ChannelInfo, NotifyApi, NotificationContribution } from "./notify";
export type { Duration as AlertDuration, Severity, RuleState, Expr as AlertExpr, Condition as AlertCondition, AlertRule, RuleGroup, LabelDef, AlertState, AlertInstance, MatcherOp, Matcher, Silence, Receiver, Route, RoutingPolicy, AlertsApi, AlertRuleInput, SilenceInput, ScoreResult, DetectorParams, FitResult, Detector, DetectorContribution } from "./alerting";
