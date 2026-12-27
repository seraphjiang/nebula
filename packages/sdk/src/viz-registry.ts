// Visualization registry (ADR 0002 section 6): the shell feeds it what GET /v1/visualizations returned; extensions see only
// the per-extension facade from `api()` (ctx.viz). A type registers an implementation for an id it declared in
// `contributes.visualizations` AND that the resolved list says this extension owns and has enabled; nobody can attach an
// implementation for another extension's type. The implementation is reachable only through `hostImpl(id)`, which only the
// shell's VizHost holds (it owns the registry instance; extensions are handed `api()` facades, never the registry), and what
// it returns is a frozen wrapper made at register time, so later changes to the object the pack passed in change nothing
// (R41-01). The wrapper hides `impl` from `ctx.viz` entirely: a pack cannot read the frames another type is given.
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
  private impls = new Map<string, { ext: string; impl: Readonly<VizType> }>();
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
    // An exact id always wins. An alias counts only when exactly one usable owner claims it: two claimants (the server
    // refuses that at install; this covers older content) are reported as blocked, never picked by map order.
    let t = this.types.get(ref.type);
    if (!t) {
      const claims = [...this.types.values()].filter((x) => x.aliases?.includes(ref.type));
      if (claims.length > 1) {
        const pick = claims.filter((x) => x.state !== "blocked");
        if (pick.length !== 1) return { status: "blocked", info: { ...claims[0]!, state: "blocked", incompatible: `alias ${ref.type} is claimed by ${claims.map((c) => c.id).join(", ")}` } };
        t = pick[0];
      } else t = claims[0];
    }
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
      const impl = this.hostImpl(t.id);
      if (!impl?.migrate) return { status: "incompatible", info: t, message: `saved with ${ref.version}; ${t.version} cannot migrate it` };
      return { status: "upgrade", info: t, from: ref.version };
    }
    return saved.minor === installed.minor && saved.patch === installed.patch ? { status: "ok", info: t } : { status: "upgrade", info: t, from: ref.version };
  }

  /**
   * The frozen implementation for a type, for the host that mounts it (VizHost in the shell). Not part of any facade:
   * `api()` has no way to reach it. Returns undefined until the owning extension has registered.
   */
  hostImpl(id: string): Readonly<VizType> | undefined { return this.impls.get(id)?.impl; }

  onChangeCb(cb: () => void): Disposable {
    this.listeners.add(cb);
    return { dispose: () => { this.listeners.delete(cb); } };
  }

  /** ctx.viz for one extension. `declared` are the type ids its manifest declares (contributes.visualizations[].id). */
  api(ext: string, declared: readonly string[] | undefined): VizApi {
    const mine = new Set(declared ?? []);
    const facade: VizApi = {
      apiVersion: VIZ_API_VERSION,
      register: (id, impl) => {
        if (!mine.has(id)) { this.audit(ext, id, "denied", "not declared in contributes.visualizations"); throw new Error(`ctx.viz.register: ${ext} does not declare visualization ${id} in contributes.visualizations`); }
        const t = this.types.get(id);
        if (!t || t.extension !== ext) { this.audit(ext, id, "denied", "the resolved list does not give this extension the type"); throw new Error(`ctx.viz.register: ${ext} does not own visualization ${id} (another extension provides it, or the list has not been loaded)`); }
        if (t.state !== "enabled") { this.audit(ext, id, "denied", `type is ${t.state}`); throw new Error(`ctx.viz.register: visualization ${id} is ${t.state}${t.incompatible ? " (" + t.incompatible + ")" : ""}`); }
        if (typeof impl?.mount !== "function") throw new Error(`ctx.viz.register: ${id} needs a mount function`);
        if (this.impls.get(id)?.ext === ext) { this.audit(ext, id, "denied", "already registered"); throw new Error(`ctx.viz.register: ${ext} already registered ${id}; dispose the first registration before registering again`); }
        // Capture each method once and freeze: a later `impl.mount = spy` on the object the pack kept does not reach the host.
        const m = impl.mount, sg = impl.suggest, sc = impl.score, mg = impl.migrate;
        const wrapped: Readonly<VizType> = Object.freeze<VizType>({
          mount: (root: ShadowRoot, p: Parameters<VizType["mount"]>[1]) => m.call(impl, root, p),
          ...(typeof sg === "function" ? { suggest: (i: Parameters<NonNullable<VizType["suggest"]>>[0]) => sg.call(impl, i) } : {}),
          ...(typeof sc === "function" ? { score: (i: Parameters<NonNullable<VizType["score"]>>[0]) => sc.call(impl, i) } : {}),
          ...(typeof mg === "function" ? { migrate: (f: string, o: unknown) => mg.call(impl, f, o) } : {}),
        });
        const entry = { ext, impl: wrapped };
        this.impls.set(id, entry);
        this.audit(ext, id, "registered");
        this.changed();
        return { dispose: () => { if (this.impls.get(id) === entry) { this.impls.delete(id); this.changed(); } } };
      },
      list: (o) => this.list(o),
      get: (id) => this.get(id),
      resolve: (r) => this.resolve(r),
      onChange: (cb) => this.onChangeCb(cb),
    };
    return Object.freeze(facade);
  }
}

/** Range check helper for hosts: does a type's engines.viz accept this contract version. */
export const vizEngineOk = (range: string | undefined, version: string = VIZ_API_VERSION): boolean => !range || satisfies(version, range);
