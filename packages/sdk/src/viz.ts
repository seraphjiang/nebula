// Visualization contract (ADR 0002, backlog X28.2a). Core owns this interface; every visualization type is an
// extension contribution (`contributes.visualizations`) that attaches an implementation with `ctx.viz.register`.
// Types only here: the registry is in viz-registry.ts, option validation in viz-schema.ts.
import type { Disposable, Frame } from "./index";

/** Version of the visualization contract. A type's `engines.viz` is a semver range over this. Additive within a major. */
export const VIZ_API_VERSION = "1.0.0";

export type VizFrameShape = "table" | "timeseries" | "trace";
export type VizCategory = "basic" | "time" | "geo" | "text" | "builder" | "experimental";
export type VizCapability = "export-png" | "export-svg" | "export-csv" | "brush" | "click" | "legend" | "thresholds";
export type VizInteraction = "filter" | "timeRange" | "hover" | "select" | "action" | "options";

/** One data shape a type accepts; the host ranks and filters the type chooser by it. */
export interface VizAccept {
  shape: VizFrameShape;
  /** Minimum columns of each kind the type needs. */
  min?: { string?: number; number?: number; time?: number };
  max?: { frames?: number };
}

/** The `contributes.visualizations[]` entry, as declared in the manifest (JSON, no code). */
export interface VizDeclaration {
  id: string;
  version: string;
  title: string;
  description?: string;
  icon?: string;
  category?: VizCategory;
  aliases?: string[];
  engines?: { viz?: string };
  accepts?: VizAccept[];
  optionsSchema?: Record<string, unknown>;
  editorSchema?: Record<string, unknown>;
  capabilities?: VizCapability[];
  interactions?: VizInteraction[];
  preview?: string;
  sizeHint?: { minW?: number; minH?: number; defaultW?: number; defaultH?: number };
}

/** Tenant state of a type: `enabled`, turned off by an admin (pack or single type), or blocked by policy. */
export type VizState = "enabled" | "disabled" | "blocked";

/** What GET /v1/visualizations returns per type (api/openapi.yaml VisualizationType). */
export interface VizTypeInfo extends VizDeclaration {
  /** Extension (pack) that declares the type. */
  extension: string;
  extensionVersion: string;
  state: VizState;
  /** Why it is not enabled: "pack" (the extension is off) or "type" (the type is in viz.disabled). */
  disabledBy?: "pack" | "type";
  /** Bundle entry of the owning extension, relative to its web root (lazily imported by the shell). */
  bundle?: string;
  /** Why the type cannot be mounted (other contract major, id clash); the type is then listed but unusable. */
  incompatible?: string;
  /** Where the code runs: "realm" (first-party, in the shell page) or "frame" (sandboxed iframe behind a message bridge, X32.2). */
  runtime?: "realm" | "frame";
  /** Saved content that uses the type, when the server knows. */
  usage?: { panels: number; dashboards: number };
}

/** Reference a saved panel keeps: type id, the type version it was saved with. */
export interface VizRef { type: string; version?: string }

export type VizResolution =
  | { status: "ok"; info: VizTypeInfo }
  /** Installed minor/patch newer than saved: migrate() runs in memory. */
  | { status: "upgrade"; info: VizTypeInfo; from: string }
  /** Type major differs and the type cannot migrate, or saved version is newer than installed. */
  | { status: "incompatible"; info: VizTypeInfo; message: string }
  | { status: "disabled"; info: VizTypeInfo }
  | { status: "blocked"; info: VizTypeInfo }
  | { status: "missing"; type: string };

export interface VizInput {
  frames: readonly Frame[];
  /** Epoch ms, the effective range of the panel. */
  timeRange?: { from: number; to: number };
  stats?: { rows: number; truncated: boolean; tookMs: number };
  /** Dashboard variables, read only. */
  variables?: Readonly<Record<string, string | string[]>>;
}

export interface VizTheme {
  mode: "light" | "dark";
  density: "comfortable" | "compact";
  /** Resolved series colours (for canvas or WebGL code that cannot read CSS variables). */
  series: string[];
  text: string;
  grid: string;
  status: { ok: string; warn: string; error: string; info: string };
  reducedMotion: boolean;
}

export interface VizSelection {
  frame: number;
  row?: number;
  /** Field name to value: the identity of the datum. */
  fields: Record<string, unknown>;
  timeRange?: { from: number; to: number };
}

export type VizEvent =
  | { type: "brush"; axis: "time"; from: number; to: number }
  | { type: "brush"; axis: "value"; field: string; min: number; max: number }
  | { type: "click"; selection: VizSelection }
  | { type: "hover"; selection: VizSelection | null }
  | { type: "select"; selections: VizSelection[] }
  | { type: "action"; id: string; payload?: unknown }
  | { type: "options"; patch: unknown };

export type VizReport = { state: "loading" | "ready" | "empty" | "error"; message?: string };

export interface VizProps {
  input: VizInput;
  /** Validated against optionsSchema before mount, defaults filled in. */
  options: unknown;
  size: { width: number; height: number };
  theme: VizTheme;
  locale: string;
  mode: "view" | "edit" | "preview" | "print";
  /** Ephemeral view state the host keeps (legend hidden, zoom); not saved options. */
  state?: unknown;
  onState?(s: unknown): void;
  emit(e: VizEvent): void;
  report?(s: VizReport): void;
}

export type VizExportKind = "png" | "svg" | "csv" | "json";

export interface VizInstance {
  /** Cheap; called on every data, options, size or theme change. */
  update(props: Partial<VizProps>): void;
  resize(size: { width: number; height: number }): void;
  export(kind: VizExportKind): Promise<Blob>;
  focus(): void;
  highlight?(sel: VizSelection | null): void;
  /** Release timers, observers, workers; idempotent. */
  destroy(): void;
}

export interface VizType {
  /** Mount into a shadow root the host created. The host never reaches into the type's DOM. */
  mount(root: ShadowRoot, props: VizProps): VizInstance;
  /** One default options object for the frames. */
  suggest?(input: VizInput): Partial<unknown> | undefined;
  /** How well the type fits the data, 0..1, for the "recommended" ranking. */
  score?(input: VizInput): number;
  /** Migrate saved options from an older type version. Pure, no I/O. */
  migrate?(from: string, options: unknown): unknown;
}

export interface VizApi {
  /** Contract version the host implements (VIZ_API_VERSION). */
  readonly apiVersion: string;
  /**
   * Attach the implementation for a type this extension declared, owns (the server's list says so) and has enabled; it
   * needs the "viz:render" permission. Throws otherwise, and when this extension already registered the id and has not
   * disposed it. The host keeps a frozen copy, so changing `impl` afterwards has no effect. There is no way to read
   * another extension's implementation: the host mounts types, extensions do not (R41-01).
   */
  register(id: string, impl: VizType): Disposable;
  /** Enabled types for this tenant, for pickers and the host component. */
  list(opts?: { shape?: VizFrameShape; category?: string }): readonly VizTypeInfo[];
  /** Undefined when missing, disabled or blocked. */
  get(id: string): VizTypeInfo | undefined;
  resolve(ref: VizRef): VizResolution;
  /** Install, enable, disable, remove. */
  onChange(cb: () => void): Disposable;
}
