// Host-side structural view of the visualization contract (packages/sdk/src/viz.ts, ADR 0002). The kit does not import @nebula/sdk (it is
// shipped on its own), so the members VizHost needs are mirrored here. shell/viz/loader.ts asserts at compile time that the SDK's VizApi,
// VizType and VizInstance are assignable to these, so a drift in the contract fails typecheck, not a user's dashboard.
export interface VizFieldLike { name: string; type: string; unit?: string; labels?: Record<string, string> }
export interface VizFrameLike { name?: string; fields: VizFieldLike[]; values: unknown[][]; meta?: { shape?: string; truncated?: boolean; [k: string]: unknown } }
export type VizShape = "table" | "timeseries" | "trace";
export type VizMode = "view" | "edit" | "preview" | "print";
export interface VizInputLike {
  frames: readonly VizFrameLike[];
  timeRange?: { from: number; to: number };
  stats?: { rows: number; truncated: boolean; tookMs: number };
  variables?: Readonly<Record<string, string | string[]>>;
}
export interface VizThemeLike {
  mode: "light" | "dark"; density: "comfortable" | "compact"; series: string[]; text: string; grid: string;
  status: { ok: string; warn: string; error: string; info: string }; reducedMotion: boolean;
}
export interface VizSelectionLike { frame: number; row?: number; fields: Record<string, unknown>; timeRange?: { from: number; to: number } }
export type VizEventLike =
  | { type: "brush"; axis: "time"; from: number; to: number }
  | { type: "brush"; axis: "value"; field: string; min: number; max: number }
  | { type: "click"; selection: VizSelectionLike }
  | { type: "hover"; selection: VizSelectionLike | null }
  | { type: "select"; selections: VizSelectionLike[] }
  | { type: "action"; id: string; payload?: unknown }
  | { type: "options"; patch: unknown };
export interface VizPropsLike {
  input: VizInputLike; options: unknown; size: { width: number; height: number }; theme: VizThemeLike; locale: string; mode: VizMode;
  state?: unknown; onState?(s: unknown): void; emit(e: VizEventLike): void; report?(s: { state: "loading" | "ready" | "empty" | "error"; message?: string }): void;
}
export type VizExportKind = "png" | "svg" | "csv" | "json";
export interface VizInstanceLike {
  update(props: Partial<VizPropsLike>): void;
  resize(size: { width: number; height: number }): void;
  export(kind: VizExportKind): Promise<Blob>;
  focus(): void;
  highlight?(sel: VizSelectionLike | null): void;
  destroy(): void;
}
export interface VizTypeLike {
  mount(root: ShadowRoot, props: VizPropsLike): VizInstanceLike;
  suggest?(input: VizInputLike): unknown;
  score?(input: VizInputLike): number;
  migrate?(from: string, options: unknown): unknown;
}
export interface VizInfoLike {
  id: string; version: string; title: string; description?: string; icon?: string;
  capabilities?: string[]; interactions?: string[]; optionsSchema?: Record<string, unknown>;
  accepts?: { shape: VizShape }[];
  extension?: string; extensionVersion?: string; state?: "enabled" | "disabled" | "blocked";
}
export type VizResolutionLike =
  | { status: "ok"; info: VizInfoLike }
  | { status: "upgrade"; info: VizInfoLike; from: string }
  | { status: "incompatible"; info: VizInfoLike; message: string }
  | { status: "disabled"; info: VizInfoLike }
  | { status: "blocked"; info: VizInfoLike }
  | { status: "missing"; type: string };
/** What VizHost needs from ctx.viz. `load` is optional: the shell loader's api has it (lazy import of a type bundle), a plain registry or a test fake may not. */
export interface VizHostApi {
  list(opts?: { shape?: VizShape; category?: string }): readonly VizInfoLike[];
  get(id: string): VizInfoLike | undefined;
  resolve(ref: { type: string; version?: string }): VizResolutionLike;
  impl(id: string): VizTypeLike | undefined;
  onChange(cb: () => void): { dispose(): void };
  load?(id: string): Promise<void>;
}
