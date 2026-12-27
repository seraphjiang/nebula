// Visualization loader (ADR 0002 section 6, backlog X28.2b). Fetches the tenant's type list, keeps the registry state the host reads, lazily
// activates the extension that owns a type when a panel first needs it, and hands each extension its ctx.viz. The server side (GET /v1/visualizations,
// lane 1) and the SDK's VizRegistry (lane 1) are not merged yet: until then this module keeps the same VizApi shape in a small local registry, and a
// 404 from the list endpoint means "no packs" (the host shows the table fallback). When lane 1 lands, replace `Store` by VizRegistry; the loader API stays.
import type { Disposable, VizApi, VizDeclaration, VizInstance, VizType, VizTypeInfo } from "@nebula/sdk";
import { VIZ_API_VERSION } from "@nebula/sdk";
import type { VizHostApi, VizInfoLike, VizInstanceLike, VizTypeLike } from "../../packages/ui/src/viz/types";

// Compile-time guard: the SDK contract must stay assignable to what the host component reads (fails typecheck on drift).
type Assert<T extends true> = T;
export type _ApiMatches = Assert<VizApi extends Pick<VizHostApi, "list" | "get" | "resolve" | "impl" | "onChange"> ? true : false>;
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
}
export type LoaderApi = VizApi & { load(id: string): Promise<void> };
export interface VizLoader {
  /** The api for one extension: `register` only accepts ids that extension declared in its manifest; its registrations end when `signal` aborts (ctx.signal). */
  forExtension(extensionId: string, declared: readonly string[], signal?: AbortSignal): LoaderApi;
  /** The api pages use (no register). */
  readonly host: LoaderApi;
  /** Re-fetch the list (install, enable, disable, remove); open panels update without a reload. */
  refresh(): Promise<void>;
  ready: Promise<void>;
}

const parse = (v: string): [number, number, number] | undefined => { const m = /^v?(\d+)\.(\d+)\.(\d+)/.exec(v); return m ? [+m[1]!, +m[2]!, +m[3]!] : undefined; };
/** Negative: a older than b. Unparseable versions compare equal (the host then runs the installed type as is). */
const cmp = (a: string, b: string): number => { const x = parse(a), y = parse(b); if (!x || !y) return 0; for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i]! - y[i]!; return 0; };

export function createVizLoader(d: VizLoaderDeps): VizLoader {
  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  let infos = new Map<string, VizTypeInfo>();
  let incompatible = new Map<string, string>();
  const impls = new Map<string, VizType>();
  const subs = new Set<() => void>();
  const loads = new Map<string, Promise<void>>();
  const emit = () => { for (const s of [...subs]) { try { s(); } catch (e) { console.error("[nebula] viz listener threw", e); } } };

  const accepts = (i: VizTypeInfo, shape?: string) => !shape || !i.accepts?.length || i.accepts.some((a) => a.shape === shape);
  const shared = {
    apiVersion: VIZ_API_VERSION,
    list(opts?: { shape?: "table" | "timeseries" | "trace"; category?: string }) {
      return [...infos.values()].filter((i) => i.state === "enabled" && !incompatible.has(i.id) && accepts(i, opts?.shape) && (!opts?.category || i.category === opts.category));
    },
    get(id: string) { const i = infos.get(id); return i && i.state === "enabled" && !incompatible.has(id) ? i : undefined; },
    resolve(ref: { type: string; version?: string }) {
      // an exact id always wins; an alias (importers, legacy panels) is the fallback
      const i = infos.get(ref.type) ?? [...infos.values()].find((x) => x.aliases?.includes(ref.type));
      if (!i) return { status: "missing" as const, type: ref.type };
      if (i.state === "blocked") return { status: "blocked" as const, info: i };
      if (i.state === "disabled") return { status: "disabled" as const, info: i };
      const bad = incompatible.get(i.id);
      if (bad) return { status: "incompatible" as const, info: i, message: bad };
      const c = ref.version ? cmp(ref.version, i.version) : 0;
      if (c > 0) return { status: "incompatible" as const, info: i, message: `Saved with version ${ref.version}, but ${i.version} is installed.` };
      if (c < 0) {
        const major = (parse(ref.version!)?.[0] ?? 0) !== (parse(i.version)?.[0] ?? 0);
        const impl = impls.get(i.id);
        if (major && impl && !impl.migrate) return { status: "incompatible" as const, info: i, message: `Saved with version ${ref.version}; this version (${i.version}) cannot read it.` };
        return { status: "upgrade" as const, info: i, from: ref.version! };
      }
      return { status: "ok" as const, info: i };
    },
    impl(id: string) { return impls.get(id); },
    onChange(cb: () => void): Disposable { subs.add(cb); return { dispose: () => void subs.delete(cb) }; },
    /** Lazily activate the owning extension and wait for it to register the type. One in-flight load per id. */
    load(id: string): Promise<void> {
      if (impls.has(id)) return Promise.resolve();
      const info = infos.get(id) ?? [...infos.values()].find((x) => x.aliases?.includes(id));
      if (!info) return Promise.reject(new Error(`Visualization ${id} is not installed.`));
      let p = loads.get(info.id);
      if (!p) {
        p = d.activate(info.extension).then(() => { if (!impls.has(info.id)) throw new Error(`Extension ${info.extension} did not register ${info.id}.`); })
          .finally(() => loads.delete(info.id));
        loads.set(info.id, p);
      }
      return p;
    },
  };
  const host = Object.freeze({ ...shared, register(): Disposable { throw new Error("ctx.viz.register is only available to extensions that declare the type"); } }) as LoaderApi;

  let ready: Promise<void>;
  let inflight: Promise<void> | undefined;
  async function refresh(): Promise<void> {
    if (inflight) return inflight;
    inflight = (async () => {
      let items: VizTypeInfo[] = [];
      try {
        const r = await f(d.base + "/v1/visualizations", { headers: d.headers(), credentials: "same-origin" });
        if (r.ok) { const j = (await r.json()) as { items?: VizTypeInfo[] } | VizTypeInfo[]; items = (Array.isArray(j) ? j : j.items ?? []).filter((x) => x && typeof x.id === "string" && typeof x.extension === "string" && typeof x.version === "string"); }
        else if (r.status !== 404 && r.status !== 403) d.warn?.(`Could not load the visualization list (${r.status}).`);
      } catch (e) { d.warn?.(`Could not load the visualization list: ${String((e as Error)?.message ?? e)}`); }
      const bad = new Map<string, string>();
      if (items.some((i) => i.engines?.viz)) {
        const { satisfies } = await import("../../packages/sdk/src/semver"); // only when a pack declares a range
        for (const i of items) { try { if (i.engines?.viz && !satisfies(VIZ_API_VERSION, i.engines.viz)) bad.set(i.id, `Built for visualization contract ${i.engines.viz}; this Nebula serves ${VIZ_API_VERSION}.`); } catch { bad.set(i.id, "Its visualization contract range is not valid."); } }
      }
      const before = JSON.stringify([...infos.values()].map((i) => [i.id, i.version, i.state])) + [...incompatible.keys()].join();
      infos = new Map(items.map((i) => [i.id, Object.freeze({ ...i })]));
      incompatible = bad;
      if (before !== JSON.stringify(items.map((i) => [i.id, i.version, i.state])) + [...bad.keys()].join()) emit();
    })().finally(() => { inflight = undefined; });
    return inflight;
  }
  ready = d.fetchNow === false ? Promise.resolve() : refresh();

  const forExtension = (extensionId: string, declared: readonly string[], signal?: AbortSignal): LoaderApi => Object.freeze({
    ...shared,
    register(id: string, impl: VizType): Disposable {
      if (!declared.includes(id)) throw new Error(`ctx.viz.register: ${id} is not declared in this extension's manifest (contributes.visualizations).`);
      if (!impl || typeof impl.mount !== "function") throw new Error(`ctx.viz.register: ${id} needs an implementation with mount().`);
      const own = infos.get(id);
      if (own && own.extension !== extensionId) throw new Error(`ctx.viz.register: ${id} belongs to another extension.`);
      const frozen = Object.freeze({ ...impl });
      impls.set(id, frozen);
      emit();
      const dispose = () => { if (impls.get(id) === frozen) { impls.delete(id); emit(); } };
      signal?.addEventListener("abort", dispose, { once: true }); // the extension is disposed: its types go with it
      return { dispose };
    },
  }) as LoaderApi;

  return { forExtension, host, refresh, ready };
}

/** Manifest declaration ids of an extension (only data from its reviewed manifest). */
export const declaredViz = (manifest: { contributes?: { visualizations?: Pick<VizDeclaration, "id">[] } } | undefined): string[] => (manifest?.contributes?.visualizations ?? []).map((v) => v.id).filter((x) => typeof x === "string");
