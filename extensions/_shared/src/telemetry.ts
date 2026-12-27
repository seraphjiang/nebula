// Journey telemetry for the first-party data pages (X33.2e, docs/TRACE.md): one small wrapper so each store records "the person did X, the page
// expected Y, Z happened" without changing what the action does. Everything goes through ctx.journey, which is a no-op unless the operator turned
// journey telemetry on and the manifest has "journey:emit"; in `off` mode the wrapped function just runs.
// What is recorded is decided here and by the server: stable targets (the same ids as the data-testid), enum values, count buckets. Never query text,
// filter text, names, ids (id-hash only) or results.
import type { ActionKind, ExtensionContext, JourneyFields, ReplayClass, StepExpect } from "@nebula/sdk";

export interface Spec<A extends unknown[]> {
  kind: ActionKind;
  /** A stable id, the same as the control's data-testid. */
  target: string;
  classHint?: ReplayClass;
  /** Declared before the effect. */
  expect?: StepExpect;
  /** An enum value of the action (for example the relative time range). */
  enumValue?: (...a: A) => string | undefined;
  /** The text length of an input, never the text. */
  inputLength?: (...a: A) => number | undefined;
}
export interface After { observed?: StepExpect; error?: string }

const codeOf = (e: unknown): string => String((e as { code?: unknown })?.code ?? "action.failed").toLowerCase().replace(/[^a-z0-9._-]/g, "-").slice(0, 48) || "action.failed";
/** "now-1h" -> "now-1h"; anything else (absolute times, odd values) -> undefined, so only the small set of relative ranges is recorded. */
export const relRange = (r: { from: string; to: string } | undefined): string | undefined => (r && r.to === "now" && /^now-\d{1,3}[smhdw]$/.test(r.from) ? r.from : undefined);
/** 0 -> "none", 1..9 -> "some", more -> "many": a count bucket, never the count. */
export const bucket = (n: number): "none" | "some" | "many" => (n <= 0 ? "none" : n < 10 ? "some" : "many");

/** The relative time range of a page's deep link (`?from=now-1h&to=now`): the one URL parameter every data page registers. Absolute times are not recorded. */
export const RANGE_FIELDS = { from: { class: "enum" as const, values: ["now-5m", "now-15m", "now-30m", "now-1h", "now-3h", "now-6h", "now-12h", "now-24h", "now-2d", "now-7d", "now-30d"] }, to: { class: "enum" as const, values: ["now"] } };
/** Register what may be recorded of this extension's URL parameters (data only). */
export const registerFields = (ctx: ExtensionContext, f: JourneyFields): void => { try { ctx.journey?.fields(f); } catch { /* telemetry never breaks the page */ } };

/** Returns fn wrapped so each call is one step; `after` reads the result from the page state and says what was observed. */
export function track<A extends unknown[], R>(ctx: ExtensionContext, spec: Spec<A>, fn: (...a: A) => R, after?: (...a: A) => After | undefined): (...a: A) => R {
  return (...a: A): R => {
    const j = ctx.journey;
    if (!j || j.mode === "off") return fn(...a);
    let h: ReturnType<typeof j.step>;
    try {
      const ev = spec.enumValue?.(...a), len = spec.inputLength?.(...a);
      h = j.step({ action: { kind: spec.kind, target: spec.target, classHint: spec.classHint ?? "read", ...(ev ? { valueClass: "enum" as const, value: ev } : {}), ...(len !== undefined ? { inputLength: len } : {}) }, ...(spec.expect ? { expect: spec.expect } : {}) });
    } catch { return fn(...a); }
    const done = () => { try { const o = after?.(...a); if (o?.observed) h.observe(o.observed); h.end(o?.error ? "error" : undefined, o?.error); } catch { h.end(); } };
    try {
      const r = fn(...a);
      if (r && typeof (r as { then?: unknown }).then === "function") return (r as unknown as Promise<unknown>).then((v) => { done(); return v; }, (e) => { h.end("error", codeOf(e)); throw e; }) as R;
      done();
      return r;
    } catch (e) { h.end("error", codeOf(e)); throw e; }
  };
}
