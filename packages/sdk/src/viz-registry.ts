// Visualization registry (ADR 0002 section 6): the shell feeds it what GET /v1/visualizations returned; extensions see only
// the per-extension facade from `api()` (ctx.viz). A type registers an implementation for an id it declared in
// `contributes.visualizations`; nobody can attach an implementation for another extension's type.
import type { Disposable } from "./index";
import { parseVersion, satisfies } from "./semver";
import { VIZ_API_VERSION } from "./viz";
import type { VizApi, VizFrameShape, VizRef, VizResolution, VizType, VizTypeInfo } from "./viz";

/** What GET /v1/visualizations returns (api/openapi.yaml VisualizationList). */
export interface VizListDTO { apiVersion?: string; items: readonly VizTypeInfo[] }

export type VizAudit = (extension: string, id: string, event: "registered" | "denied", detail?: string) => void;

const safe = (fn: () => void) => { try { fn(); } catch (e) { console.error("[nebula] viz listener failed", e); } };

export class VizRegistry {
  private types = new Map<string, VizTypeInfo>();
  private impls = new Map<string, { ext: string; impl: VizType }>();
  private listeners = new Set<() => void>();
  constructor(private readonly audit: VizAudit = () => {}, private readonly onChange: () => void = () => {}) {}

  /** Replaces what the server resolved (install, enable, disable, remove). Implementations of types that are gone are dropped. */
  setResolved(dto: VizListDTO): void {
    this.types = new Map(dto.items.map((t) => [t.id, t]));
    for (const [id, e] of [...this.impls]) {
      const t = this.types.get(id);
      if (!t || t.extension !== e.ext) this.impls.delete(id);
    }
    this.changed();
  }

  private changed(): void {
    for (const l of [...this.listeners]) safe(l);
    safe(this.onChange);
  }

  /** Every type the server listed, whatever its state (the shell and the fallback need disabled ones too). */
  all(): readonly VizTypeInfo[] { return [...this.types.values()]; }

  private usable(t: VizTypeInfo | undefined): t is VizTypeInfo { return !!t && t.state === "enabled" && !t.incompatible; }

  list(opts?: { shape?: VizFrameShape; category?: string }): readonly VizTypeInfo[] {
    return [...this.types.values()].filter((t) =>
      this.usable(t) && (!opts?.category || t.category === opts.category) &&
      (!opts?.shape || !t.accepts?.length || t.accepts.some((a) => a.shape === opts.shape)));
  }

  get(id: string): VizTypeInfo | undefined { const t = this.types.get(id); return this.usable(t) ? t : undefined; }

  /** Looks a saved panel's type up: ok, upgrade (installed is newer), incompatible, disabled, blocked or missing. Aliases map legacy ids. */
  resolve(ref: VizRef): VizResolution {
    const t = this.types.get(ref.type) ?? [...this.types.values()].find((x) => x.aliases?.includes(ref.type));
    if (!t) return { status: "missing", type: ref.type };
    if (t.state === "blocked") return { status: "blocked", info: t };
    if (t.state === "disabled") return { status: "disabled", info: t };
    if (t.incompatible) return { status: "incompatible", info: t, message: t.incompatible };
    if (!ref.version) return { status: "ok", info: t };
    let saved, installed;
    try { saved = parseVersion(ref.version); installed = parseVersion(t.version); } catch { return { status: "ok", info: t }; }
    if (saved.major === installed.major && (saved.minor > installed.minor || (saved.minor === installed.minor && saved.patch > installed.patch))) {
      return { status: "incompatible", info: t, message: `saved with ${ref.version}, installed ${t.version}` };
    }
    if (saved.major > installed.major) return { status: "incompatible", info: t, message: `saved with ${ref.version}, installed ${t.version}` };
    if (saved.major < installed.major) {
      const impl = this.impls.get(t.id)?.impl;
      if (!impl?.migrate) return { status: "incompatible", info: t, message: `saved with ${ref.version}; ${t.version} cannot migrate it` };
      return { status: "upgrade", info: t, from: ref.version };
    }
    return saved.minor === installed.minor && saved.patch === installed.patch ? { status: "ok", info: t } : { status: "upgrade", info: t, from: ref.version };
  }

  impl(id: string): VizType | undefined { return this.impls.get(id)?.impl; }

  onChangeCb(cb: () => void): Disposable {
    this.listeners.add(cb);
    return { dispose: () => { this.listeners.delete(cb); } };
  }

  /** ctx.viz for one extension. `declared` are the type ids its manifest declares (contributes.visualizations[].id). */
  api(ext: string, declared: readonly string[] | undefined): VizApi {
    const mine = new Set(declared ?? []);
    return {
      apiVersion: VIZ_API_VERSION,
      register: (id, impl) => {
        if (!mine.has(id)) { this.audit(ext, id, "denied", "not declared in contributes.visualizations"); throw new Error(`ctx.viz.register: ${ext} does not declare visualization ${id} in contributes.visualizations`); }
        if (typeof impl?.mount !== "function") throw new Error(`ctx.viz.register: ${id} needs a mount function`);
        const entry = { ext, impl };
        this.impls.set(id, entry);
        this.audit(ext, id, "registered");
        this.changed();
        return { dispose: () => { if (this.impls.get(id) === entry) { this.impls.delete(id); this.changed(); } } };
      },
      list: (o) => this.list(o),
      get: (id) => this.get(id),
      resolve: (r) => this.resolve(r),
      impl: (id) => this.impl(id),
      onChange: (cb) => this.onChangeCb(cb),
    };
  }
}

/** Range check helper for hosts: does a type's engines.viz accept this contract version. */
export const vizEngineOk = (range: string | undefined, version: string = VIZ_API_VERSION): boolean => !range || satisfies(version, range);
