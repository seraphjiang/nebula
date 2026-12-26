// Extension points (ADR 0001): an extension declares `provides.points` in its manifest and receives, through
// ctx.points.provide, the contributions other extensions declare in `contributes.points`. Core validates the
// contributions against the owner's JSON Schema when installing and again when it answers GET /v1/extension-points;
// this registry only delivers what that endpoint returned, re-checks it against the schema (defence in depth),
// and keeps every extension on its own side: an owner sees contributions to its own points, a contributor can
// attach implementations only to its own declared contributions, nobody can enumerate anyone else's state.
import type { Disposable } from "./index";
import type { HostRegistry } from "./host";
import { validateJsonSchema } from "./jsonschema";

/** One contribution, as delivered to the owner of the point. */
export interface PointContribution<T = unknown> {
  /** Extension that declared it. */
  readonly extension: string;
  readonly extensionVersion: string;
  /** Version of the point's contract the installed owner offers. */
  readonly pointVersion: string;
  readonly index: number;
  /** `data.id` when it is a string, else the index as a string. Contributors attach implementations by this key. */
  readonly key: string;
  /** The declared JSON, deeply frozen and private to this delivery. */
  readonly data: Readonly<T>;
  /** What the contributor attached with ctx.points.contribute (functions, class instances), if it did already. */
  readonly impl: unknown;
  /** Resolves once the contributor attached an implementation (immediately when it already did). */
  whenImpl(): Promise<unknown>;
}

export interface PointHandler<T = unknown> {
  /** Called for every contribution now and for each one that appears later. Return a Disposable to clean up when it goes away. */
  onContribution(c: PointContribution<T>): void | Disposable;
  /** Called when the implementation of an already delivered contribution is attached or replaced. */
  onImplementation?(c: PointContribution<T>): void;
}

export interface PointsApi {
  /** Owner: receive the validated contributions to a point declared in this extension's provides.points. Throws for any other point. */
  provide<T = unknown>(pointId: string, handler: PointHandler<T>): Disposable;
  /**
   * Contributor: attach a runtime implementation (anything the JSON in contributes.points cannot carry) to the contribution
   * declared under `key` (its `id` field, or its index). Throws when this extension declared no such contribution.
   */
  contribute(pointId: string, key: string, impl: unknown): Disposable;
  /** Version of a point this extension provides, or undefined. */
  version(pointId: string): string | undefined;
}

/** What GET /v1/extension-points returns per point (api/openapi.yaml ExtensionPoint). */
export interface ResolvedPointDTO {
  id: string; version: string; owner: string; ownerVersion: string; schema: Record<string, unknown>;
  contributions: { extension: string; version: string; index: number; data: unknown }[];
}

/** What a manifest declares about points, passed to the host per extension. */
export interface DeclaredPoints { provides?: readonly string[]; contributes?: readonly string[] }

export type PointAudit = (extension: string, pointId: string, event: "registered" | "denied" | "ran" | "failed", detail?: string) => void;

interface Entry { c: PointContribution; dispose?: Disposable | void; waiters: ((v: unknown) => void)[] }
interface Want { ext: string; ver: string; index: number; data: unknown }

const deepFreeze = <T,>(v: T): T => {
  if (v && typeof v === "object") { for (const x of Object.values(v as object)) deepFreeze(x); Object.freeze(v); }
  return v;
};
const safeDispose = (d: Disposable | void) => { try { d && d.dispose(); } catch (err) { console.error("[nebula] point dispose failed", err); } };
const keyOf = (data: unknown, index: number): string => {
  const id = (data as { id?: unknown } | null)?.id;
  return typeof id === "string" && id !== "" ? id : String(index);
};

/** Central registry owned by the shell. Extensions only ever see the per-extension facade from `api()`. */
export class PointRegistry {
  private points = new Map<string, ResolvedPointDTO>();
  private handlers = new Map<string, { owner: string; h: PointHandler }>();
  private delivered = new Map<string, Map<string, Entry>>(); // pointId -> "ext|index" -> entry
  private impls = new Map<string, unknown>(); // "pointId|ext|key" -> implementation
  constructor(private readonly audit: PointAudit = () => {}, private readonly onChange: () => void = () => {}) {}

  /** Replaces what the server resolved. Contributions that no longer exist are disposed, new ones delivered. */
  setResolved(items: readonly ResolvedPointDTO[]): void {
    this.points = new Map(items.map((p) => [p.id, p]));
    for (const id of new Set([...this.delivered.keys(), ...this.points.keys()])) this.sync(id);
    this.onChange();
  }

  private sync(pointId: string): void {
    const pt = this.points.get(pointId);
    const have = this.delivered.get(pointId) ?? new Map<string, Entry>();
    const want = new Map<string, Want>();
    if (pt) {
      for (const c of pt.contributions) {
        const bad = validateJsonSchema(pt.schema, c.data);
        if (bad) { this.audit(c.extension, pointId, "denied", `contribution ${c.index} dropped: ${bad}`); continue; }
        want.set(c.extension + "|" + c.index, { ext: c.extension, ver: c.version, index: c.index, data: c.data });
      }
    }
    for (const [k, e] of [...have]) {
      const w = want.get(k);
      if (!w || JSON.stringify(w.data) !== JSON.stringify(e.c.data) || w.ver !== e.c.extensionVersion || pt?.version !== e.c.pointVersion) {
        safeDispose(e.dispose);
        have.delete(k);
      }
    }
    const h = this.handlers.get(pointId);
    if (h && pt && pt.owner === h.owner) for (const [k, w] of want) if (!have.has(k)) this.deliver(pointId, pt, w, k, have, h.h);
    if (have.size) this.delivered.set(pointId, have); else this.delivered.delete(pointId);
  }

  private deliver(pointId: string, pt: ResolvedPointDTO, w: Want, k: string, have: Map<string, Entry>, h: PointHandler): void {
    const key = keyOf(w.data, w.index);
    const waiters: ((v: unknown) => void)[] = [];
    const implKey = pointId + "|" + w.ext + "|" + key;
    const impls = this.impls;
    const c: PointContribution = {
      extension: w.ext, extensionVersion: w.ver, pointVersion: pt.version, index: w.index, key,
      data: deepFreeze(structuredClone(w.data)) as never,
      get impl() { return impls.get(implKey); },
      whenImpl() { const v = impls.get(implKey); return v !== undefined ? Promise.resolve(v) : new Promise((r) => waiters.push(r)); },
    };
    const entry: Entry = { c, waiters };
    have.set(k, entry);
    try { entry.dispose = h.onContribution(c); this.audit(pt.owner, pointId, "ran", `received ${w.ext}#${key}`); }
    catch (err) { this.audit(pt.owner, pointId, "failed", String((err as Error)?.message ?? err)); console.error("[nebula] point handler failed", pointId, err); }
  }

  /** The facade one extension gets as ctx.points. `declared` comes from its manifest. */
  api(extension: string, declared: DeclaredPoints | undefined, track: (d: Disposable) => Disposable): PointsApi {
    const reg = this;
    const deny = (pointId: string, why: string): never => { reg.audit(extension, pointId, "denied", why); throw new Error(`ctx.points: ${extension} ${why}`); };
    return {
      provide<T>(pointId: string, handler: PointHandler<T>): Disposable {
        if (!declared?.provides?.includes(pointId)) deny(pointId, `does not declare the point "${pointId}" in provides.points`);
        const cur = reg.handlers.get(pointId);
        if (cur && cur.owner !== extension) deny(pointId, `cannot provide "${pointId}": ${cur.owner} already does`);
        const mine = { owner: extension, h: handler as PointHandler };
        reg.handlers.set(pointId, mine);
        reg.audit(extension, pointId, "registered");
        reg.sync(pointId);
        return track({ dispose() {
          if (reg.handlers.get(pointId) !== mine) return;
          reg.handlers.delete(pointId);
          for (const e of reg.delivered.get(pointId)?.values() ?? []) safeDispose(e.dispose);
          reg.delivered.delete(pointId);
        } });
      },
      contribute(pointId: string, key: string, impl: unknown): Disposable {
        if (!declared?.contributes?.includes(pointId)) deny(pointId, `has not declared contributes.points.${pointId}`);
        if (impl === null || (typeof impl !== "object" && typeof impl !== "function")) deny(pointId, "must attach an object or a function");
        const mineDeclared = reg.points.get(pointId)?.contributions.some((c) => c.extension === extension && keyOf(c.data, c.index) === key);
        if (!mineDeclared) deny(pointId, `has no active contribution "${key}" to ${pointId}`);
        const k = pointId + "|" + extension + "|" + key;
        reg.impls.set(k, impl);
        const e = [...(reg.delivered.get(pointId)?.values() ?? [])].find((x) => x.c.extension === extension && x.c.key === key);
        if (e) {
          for (const w of e.waiters.splice(0)) w(impl);
          try { reg.handlers.get(pointId)?.h.onImplementation?.(e.c); } catch (err) { console.error("[nebula] onImplementation failed", err); }
        }
        return track({ dispose() { if (reg.impls.get(k) === impl) reg.impls.delete(k); } });
      },
      version: (pointId) => (declared?.provides?.includes(pointId) ? reg.points.get(pointId)?.version : undefined),
    };
  }
}

/** Creates the point registry of a host registry and routes its audit trail into it. The shell calls it on demand. */
export function attachPoints(reg: HostRegistry): PointRegistry {
  reg.points = new PointRegistry((extension, name, event, detail) => {
    reg.audit.push({ at: Date.now(), extension, kind: "point", name, event, ...(detail ? { detail: detail.slice(0, 200) } : {}) });
    if (reg.audit.length > 200) reg.audit.splice(0, reg.audit.length - 200);
  }, () => reg.onChange());
  return reg.points;
}
