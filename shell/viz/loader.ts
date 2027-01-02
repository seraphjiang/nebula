// Visualization loader (ADR 0002 section 6 and 10, backlog X28.2b and G2). It owns the ONE VizRegistry of the page (packages/sdk/src/viz-registry.ts), feeds it
// GET /v1/visualizations (setResolved), lazily activates the extension that owns a type when a panel first needs it, and builds the host side that
// VizHost (@nebula/ui/viz) reads. Extensions only ever get `registry.api(...)` facades through createHostContext (ctx.viz: register, list, get, resolve,
// onChange; no impl accessor, security finding R41-01). The implementation is reachable only through `host.impl`, which is handed to the kit's
// VizHost by the shell (see shell/app.ts bindVizHost) and never appears on a ctx. `load(id)` (activation) is likewise a host-only function.
import type { VizDeclaration, VizTypeInfo } from "@nebula/sdk";
import { VIZ_API_VERSION } from "../../packages/sdk/src/viz"; // relative, not "@nebula/sdk" (R202-02)
import type { VizRegistry } from "../../packages/sdk/src/viz-registry";
import type { VizHostApi, VizInfoLike, VizInstanceLike, VizTypeLike } from "../../packages/ui/src/viz/types";
import type { VizInstance, VizType } from "@nebula/sdk";

// Compile-time guard: the SDK contract must stay assignable to what the host component reads (fails typecheck on drift).
type Assert<T extends true> = T;
export type _TypeMatches = Assert<VizType extends VizTypeLike ? true : false>;
export type _InstMatches = Assert<VizInstance extends VizInstanceLike ? true : false>;
export type _InfoMatches = Assert<VizTypeInfo extends VizInfoLike ? true : false>;

export interface VizLoaderDeps {
  base: string;
  headers(): Record<string, string>;
  fetchImpl?: typeof fetch;
  /** Activate the extension that owns a type (the shell's loadExtension). Resolves once its activate() ran, so it has called ctx.viz.register. */
  activate(extensionId: string): Promise<void>;
  /** Fetch the list at creation (default true). The shell only creates a loader when an enabled extension declares a visualization, so a deployment without packs makes no request. */
  fetchNow?: boolean;
  /** Called for a problem a person should see once (a type that failed to load is already shown in its panel). */
  warn?(msg: string): void;
  /** Audit hook of the registry (registered, denied). The shell logs denials; the server audits install, enable and disable. */
  audit?(extension: string, id: string, event: "registered" | "denied", detail?: string): void;
  /** Ask the person before a link a sandboxed pack requested is opened (shows the full URL). Without it such links are refused (R43-04). */
  confirmLink?(url: string, pack: string): Promise<boolean>;
}
export interface VizLoader {
  /** The registry the shell attaches to the host registry (`registry.viz`), so createHostContext hands every extension its own `ctx.viz` facade. */
  readonly registry: VizRegistry;
  /** What the kit's VizHost reads. Shell-only: never put this on a ctx. */
  readonly host: VizHostApi;
  /** Re-fetch the list (install, enable, disable, remove); open panels update without a reload. */
  refresh(): Promise<void>;
  ready: Promise<void>;
}

// async: the registry (and the semver code behind it) is its own lazy chunk, so a deployment without packs never loads it and the initial app stays small.
export async function createVizLoader(d: VizLoaderDeps): Promise<VizLoader> {
  const { VizRegistry: Registry, vizEngineOk } = await import("../../packages/sdk/src/viz-registry");
  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  const registry: VizRegistry = new Registry(d.audit);
  const loads = new Map<string, Promise<void>>();
  // Packs that are not first-party run in the sandbox frame (X32.2): the server says so per type (runtime: "frame") and where the frame document is.
  // The frame host is a lazy chunk; the type is offered to VizHost only once that chunk is loaded, so `impl` stays undefined until `load` resolved.
  let sandboxFrame: string | undefined;
  let sandboxMod: typeof import("./sandbox/host") | undefined;
  const frameTypes = new Map<string, VizTypeLike>();
  const isFrame = (i: VizTypeInfo | undefined): i is VizTypeInfo => !!i && i.runtime === "frame" && !!sandboxFrame && i.state === "enabled";
  const sandboxType = (i: VizTypeInfo): VizTypeLike | undefined => {
    if (!sandboxMod || !sandboxFrame) return undefined;
    let t = frameTypes.get(i.id + "@" + i.extensionVersion);
    if (!t) {
      const mod = sandboxMod, frameUrl = sandboxFrame;
      const siblings = registry.all().filter((x) => x.extension === i.extension && x.runtime === "frame").map((x) => x.id);
      const deps = { base: d.base, headers: d.headers, fetchImpl: f, frameUrl, audit: d.audit, confirmLink: d.confirmLink };
      t = { mount: (root, props) => mod.mountFrame(deps, { id: i.id, extension: i.extension, extensionVersion: i.extensionVersion, title: i.title, bundle: i.bundle, siblings }, root, props) };
      frameTypes.set(i.id + "@" + i.extensionVersion, t);
    }
    return t;
  };

  const info = (id: string): VizTypeInfo | undefined => registry.all().find((t) => t.id === id) ?? registry.all().find((t) => t.aliases?.includes(id));
  const host: VizHostApi = Object.freeze<VizHostApi>({
    list: (o) => registry.list(o),
    get: (id) => registry.get(id),
    resolve: (r) => registry.resolve(r),
    // A type the server runs in the frame NEVER resolves to an in-realm implementation, even if an extension registered one (it would be code in the shell realm).
    impl: (id) => { const i = info(id); return i?.runtime === "frame" ? (isFrame(i) ? sandboxType(i) : undefined) : registry.hostImpl(id); },
    onChange: (cb) => registry.onChangeCb(cb),
    /** Lazily activate the owning extension and wait for it to register the type. One in-flight load per id. */
    async load(id: string): Promise<void> {
      await ready;
      const i = info(id);
      if (!i) throw new Error(`Visualization ${id} is not installed.`);
      if (i.runtime !== "frame" && registry.hostImpl(i.id)) return;
      if (i.state !== "enabled") throw new Error(`Visualization ${i.id} is ${i.state}.`);
      if (i.incompatible) throw new Error(`Visualization ${i.id} cannot run here: ${i.incompatible}`);
      if (i.runtime === "frame") { // never activate the extension in the shell realm: its code runs in the frame
        if (!sandboxFrame) throw new Error(`Visualization ${i.id} needs the sandbox runtime, which this server does not offer.`);
        sandboxMod ??= await import("./sandbox/host");
        return;
      }
      let p = loads.get(i.id);
      if (!p) {
        p = d.activate(i.extension).then(() => { if (!registry.hostImpl(i.id)) throw new Error(`Extension ${i.extension} did not register ${i.id}.`); }).finally(() => loads.delete(i.id));
        loads.set(i.id, p);
      }
      return p;
    },
  });

  let inflight: Promise<void> | undefined;
  async function refresh(): Promise<void> {
    if (inflight) return inflight;
    inflight = (async () => {
      let items: VizTypeInfo[] = [];
      try {
        const r = await f(d.base + "/v1/visualizations", { headers: d.headers(), credentials: "same-origin" });
        if (r.ok) {
          const j = (await r.json()) as { items?: VizTypeInfo[]; sandbox?: { frameUrl?: string } } | VizTypeInfo[];
          items = (Array.isArray(j) ? j : j.items ?? []).filter((x) => x && typeof x.id === "string" && typeof x.extension === "string" && typeof x.version === "string");
          const fu = Array.isArray(j) ? undefined : j.sandbox?.frameUrl;
          sandboxFrame = typeof fu === "string" && fu.length < 2000 ? fu : undefined;
        }
        else if (r.status !== 404 && r.status !== 403) d.warn?.(`Could not load the visualization list (${r.status}).`);
      } catch (e) { d.warn?.(`Could not load the visualization list: ${String((e as Error)?.message ?? e)}`); }
      // the contract range a pack was built for is checked here too (the server does it as well): out of range means listed but not usable
      items = items.map((i) => {
        if (i.incompatible || !i.engines?.viz) return i;
        try { return vizEngineOk(i.engines.viz) ? i : { ...i, incompatible: `Built for visualization contract ${i.engines.viz}; this Nebula serves ${VIZ_API_VERSION}.` }; }
        catch { return { ...i, incompatible: "Its visualization contract range is not valid." }; }
      });
      const sig = (xs: readonly VizTypeInfo[]) => JSON.stringify(xs.map((i) => [i.id, i.version, i.state, i.incompatible ?? "", i.runtime ?? "", i.bundle ?? ""]));
      if (sig(items) !== sig(registry.all())) registry.setResolved({ items });
    })().finally(() => { inflight = undefined; });
    return inflight;
  }
  const ready: Promise<void> = d.fetchNow === false ? Promise.resolve() : refresh();
  return { registry, host, refresh, ready };
}

/** Manifest declaration ids of an extension (only data from its reviewed manifest). */
export const declaredViz = (manifest: { contributes?: { visualizations?: Pick<VizDeclaration, "id">[] } } | undefined): string[] => (manifest?.contributes?.visualizations ?? []).map((v) => v.id).filter((x) => typeof x === "string");
