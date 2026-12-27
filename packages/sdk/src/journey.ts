// ctx.journey (X33.2c): journey telemetry, convention nebula.journey v1 (docs/REPLAY.md, docs/TRACE.md).
// A journey is one person's goal-bounded sequence; a step is one action with what the code expected and what happened. Everything an
// extension passes here is untrusted input to the recorder and is filtered twice: here (deny by default, registered fields only)
// and again on the server (which stamps source, tenant and person and ignores the rest). Off in production unless an operator
// turns it on; in `local` mode nothing leaves the browser tab. Zero dependencies, no DOM.
import type { Disposable } from "./index";

export type JourneyMode = "off" | "local" | "server";
export type ActionKind = "navigate" | "click" | "select" | "toggle" | "input" | "submit" | "key" | "command" | "dialog" | "scroll-to" | "load";
export type ExpectKind = "route" | "element" | "text-code" | "count" | "request" | "state";
export type StepOutcome = "ok" | "mismatch" | "error" | "timeout" | "cancelled" | "skipped";
export type ReplayClass = "read" | "write" | "destructive" | "unknown";

/** How a URL parameter (or other value) of a route may be recorded. Anything not registered is never read. */
export type FieldDef =
  | { class: "enum"; values: readonly string[] }
  | { class: "number"; min?: number; max?: number }
  /** Only a keyed hash made by the server is stored: you can see "the same trace opened twice", never the id. */
  | { class: "id-hash" }
  /** Public by construction (a name of a built-in view); 64 bytes at most. Never use it for text a person typed. */
  | { class: "public" };
export type JourneyFields = Record<string, Record<string, FieldDef>>;

export interface StepExpect { kind: ExpectKind; target?: string; value?: string | number | boolean; withinMs?: number }
export interface JourneyStepDef {
  action: {
    kind: ActionKind;
    /** A stable id: a data-testid, a command id, a registered label code. Never text a person typed. */
    target: string;
    /** `enum` and `number` record `value`; text and everything else records the length only. */
    valueClass?: "enum" | "number";
    value?: string | number;
    inputLength?: number;
    /** What the action does to the system. Unknown counts as destructive for replay. */
    classHint?: ReplayClass;
  };
  /** Route template ("/traces/:id"), never the concrete path. Defaults to the page the person is on. */
  route?: string;
  /** Raw values; only parameters registered with fields() are recorded, the rest are listed by name as dropped. */
  params?: Record<string, string | number>;
  /** Names of query parameters present (values are never read). */
  queryKeys?: string[];
  /** Declared before the effect: what the code says should happen. */
  expect?: StepExpect;
  /** Index of the step that caused this one (a redirect). */
  cause?: number;
}
export interface JourneyStepHandle {
  readonly index: number;
  readonly spanId: string;
  /** What was measured after the effect settled. */
  observe(o: StepExpect): void;
  /** Finish the step. The outcome defaults to ok, or mismatch when expected and observed differ. */
  end(outcome?: StepOutcome, errorCode?: string): void;
}
export interface JourneyApi {
  /** off, local (this tab only) or server, as the operator set it for this tenant. */
  readonly mode: JourneyMode;
  /** Register the parameters of your routes that may be recorded (data only). */
  fields(f: JourneyFields): void;
  /** Start a step. A no-op handle when recording is off, paused, or the extension lacks the "journey:emit" permission. */
  step(def: JourneyStepDef): JourneyStepHandle;
  /** Run fn as a command step: ok when it resolves, error with a code when it throws. */
  trackCommand<T>(id: string, fn: () => T | Promise<T>, o?: { expect?: StepExpect; classHint?: ReplayClass }): Promise<T>;
}

// ---- wire format (docs/REPLAY.md 2.3) ----
export interface WireStep {
  index: number; spanId: string; at: string; durationMs?: number; cause?: number; route: string;
  params?: Record<string, string | number>; paramsDropped?: string[]; queryKeys?: string[]; ext?: { id: string; version: string };
  action: { kind: ActionKind; target: string; valueClass?: string; value?: string | number; inputLength?: number; classHint?: ReplayClass };
  expected?: StepExpect; observed?: StepExpect; outcome: StepOutcome; errorCode?: string;
}
export interface WireLog { at: string; step?: number; severity?: "debug" | "info" | "warn" | "error"; code: string }
export interface WireHeader { id: string; name?: string; startedAt: string; endedAt?: string; session: string; app?: string; actor?: "user" | "automation" | "agent"; viewport?: string; locale?: string; theme?: string; traceId?: string }
export interface WireBatch { schema: "1"; journey: WireHeader; steps: WireStep[]; logs?: WireLog[] }
/** A journey as the local list (developer tools) shows it. */
export interface LocalJourney { header: WireHeader; steps: WireStep[]; logs: WireLog[] }

export interface JourneyServiceOpts {
  mode: JourneyMode;
  /** server mode: deliver a batch; resolve false or throw on failure (the batch is dropped, never retried forever). */
  send?(b: WireBatch): Promise<unknown> | void;
  now?(): number;
  /** Page facts for the journey header and the default route. */
  meta?(): { route?: string; app?: string; locale?: string; theme?: string; viewport?: string; actor?: "user" | "automation" | "agent" };
  idleMs?: number;
  flushMs?: number;
  maxLocalJourneys?: number;
  maxLocalSteps?: number;
  /** A step that is never ended is closed as "timeout" after this long. */
  stepTimeoutMs?: number;
}
export interface JourneyService {
  mode(): JourneyMode;
  setMode(m: JourneyMode): void;
  paused(): boolean;
  setPaused(p: boolean): void;
  /** The API of one extension (permitted false: every call is a no-op) or of the shell itself (ext undefined). */
  handle(ext?: { id: string; version: string }, permitted?: boolean): JourneyApi;
  /** A fact that is not a step ("ext.load_failed"). Codes only. */
  log(code: string, severity?: WireLog["severity"], step?: number): void;
  /** Attach an error to the open step, or log it. */
  error(code: string): void;
  /** The step API calls are made under right now, for the traceparent header. */
  current(): { traceId: string; spanId: string } | null;
  /** Send what is queued (server mode). */
  flush(): Promise<void>;
  /** Close the journey (sign out, tab close). */
  end(): void;
  /** local mode: journeys in this tab, newest last. */
  local(): LocalJourney[];
  clear(): void;
  subscribe(fn: () => void): Disposable;
  /** Drop timers. */
  dispose(): void;
}

const BANNED = ["token", "access_token", "id_token", "code", "state", "secret", "password", "pass", "key", "apikey", "auth", "session", "cookie", "sig", "signature", "jwt", "bearer", "authorization"];
const BANNED_PART = ["token", "secret", "passw", "apikey", "cookie", "bearer", "authoriz", "jwt", "session"];
/** Mirror of the server's list (core/server/journey/redact.go). The server is the authority; this only saves the trip. */
export const isBannedName = (n: string): boolean => {
  const l = n.toLowerCase();
  return BANNED.includes(l) || l.split(/[_.-]/).some((p) => BANNED.includes(p)) || BANNED_PART.some((s) => l.includes(s));
};
const IDENT = /^[A-Za-z0-9_.-]{1,40}$/;
const CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
const rnd = (n: number): Uint8Array => globalThis.crypto.getRandomValues(new Uint8Array(n));
function ulid(t: number): string {
  let ts = "", x = t;
  for (let i = 0; i < 10; i++) { ts = CROCKFORD[x % 32]! + ts; x = Math.floor(x / 32); }
  return ts + Array.from(rnd(16), (b) => CROCKFORD[b % 32]!).join("");
}
const b64url = (b: Uint8Array) => btoa(String.fromCharCode(...b)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

const NOOP_STEP: JourneyStepHandle = Object.freeze({ index: -1, spanId: "", observe() {}, end() {} });
/** What a host without a journey service gives every extension: nothing is recorded. */
export const noJourney: JourneyApi = Object.freeze({
  mode: "off" as const, fields() {}, step: () => NOOP_STEP,
  async trackCommand<T>(_id: string, fn: () => T | Promise<T>) { return fn(); },
});

const sameExpect = (a: StepExpect, b: StepExpect) => a.kind === b.kind && (a.target ?? "") === (b.target ?? "") && (a.value === undefined || a.value === b.value);

interface Open { w: WireStep; t0: number; timer?: ReturnType<typeof setTimeout>; ended: boolean; expected?: StepExpect }
interface Cur { header: WireHeader; steps: WireStep[]; logs: WireLog[]; next: number; last: number; queued: WireStep[]; queuedLogs: WireLog[]; open: Set<Open>; traceId: string }

export function newJourneyService(o: JourneyServiceOpts): JourneyService {
  const now = () => (o.now ?? Date.now)();
  const idleMs = o.idleMs ?? 5 * 60_000, flushMs = o.flushMs ?? 2000, maxJ = o.maxLocalJourneys ?? 20, maxS = o.maxLocalSteps ?? 2000, stepTimeout = o.stepTimeoutMs ?? 10_000;
  let mode = o.mode, paused = false, cur: Cur | null = null, flushTimer: ReturnType<typeof setTimeout> | undefined, disposed = false;
  const ring: LocalJourney[] = [];
  const session = b64url(rnd(16));
  const registry = new Map<string, Map<string, FieldDef>>();
  const subs = new Set<() => void>();
  const tell = () => { for (const f of [...subs]) { try { f(); } catch (e) { console.error("[nebula] journey listener failed", e); } } };
  const iso = (t = now()) => new Date(t).toISOString();

  const journey = (): Cur => {
    const t = now();
    if (cur && t - cur.last > idleMs) endJourney();
    if (cur) { cur.last = t; return cur; }
    const m = o.meta?.() ?? {};
    const header: WireHeader = { id: ulid(t), startedAt: iso(t), session, traceId: hex(rnd(16)), actor: m.actor ?? "user" };
    if (m.app) header.app = m.app.slice(0, 40);
    if (m.locale) header.locale = m.locale.slice(0, 16);
    if (m.theme) header.theme = m.theme.slice(0, 24);
    if (m.viewport && /^\d{3,4}x\d{3,4}$/.test(m.viewport)) header.viewport = m.viewport;
    cur = { header, steps: [], logs: [], next: 0, last: t, queued: [], queuedLogs: [], open: new Set(), traceId: header.traceId! };
    if (mode === "local") { ring.push({ header, steps: cur.steps, logs: cur.logs }); while (ring.length > maxJ) ring.shift(); }
    return cur;
  };
  const trimLocal = () => {
    let n = ring.reduce((a, j) => a + j.steps.length, 0);
    while (n > maxS && ring.length) { const j = ring[0]!; if (ring.length === 1) { j.steps.splice(0, n - maxS); break; } n -= j.steps.length; ring.shift(); }
  };
  function endJourney() {
    if (!cur) return;
    cur.header.endedAt = iso();
    for (const op of [...cur.open]) finish(cur, op, "cancelled");
    if (mode === "server") void flush();
    cur = null; tell();
  }
  function scheduleFlush() {
    if (flushTimer || mode !== "server" || disposed) return;
    flushTimer = setTimeout(() => { flushTimer = undefined; void flush(); }, flushMs);
    (flushTimer as { unref?: () => void }).unref?.();
  }
  async function flush(): Promise<void> {
    if (mode !== "server" || !o.send || !cur) return;
    const j = cur;
    if (!j.queued.length && !j.queuedLogs.length) return;
    const steps = j.queued.splice(0, 50), logs = j.queuedLogs.splice(0, 50);
    const batch: WireBatch = { schema: "1", journey: { ...j.header }, steps, ...(logs.length ? { logs } : {}) };
    try { await o.send(batch); } catch { /* dropped: telemetry never disturbs the page */ }
    if (j.queued.length) scheduleFlush();
  }

  function finish(j: Cur, op: Open, outcome?: StepOutcome, errorCode?: string) {
    if (op.ended) return;
    op.ended = true;
    if (op.timer) clearTimeout(op.timer);
    j.open.delete(op);
    const w = op.w;
    w.durationMs = Math.max(0, Math.round(now() - op.t0));
    const exp = op.expected, obs = w.observed;
    w.outcome = outcome ?? (exp && obs && !sameExpect(exp, obs) ? "mismatch" : "ok");
    if (errorCode && IDENT.test(errorCode)) w.errorCode = errorCode.toLowerCase().slice(0, 48);
    if (mode === "server") { j.queued.push(w); scheduleFlush(); if (j.queued.length >= 20) void flush(); }
    tell();
  }

  function clientParams(route: string, raw: Record<string, string | number> | undefined, w: WireStep) {
    if (!raw) return;
    const dropped: string[] = [], out: Record<string, string | number> = {};
    for (const [name, v] of Object.entries(raw)) {
      const f = registry.get(route)?.get(name);
      if (!IDENT.test(name)) continue;
      if (!f || isBannedName(name)) { dropped.push(name); continue; }
      if (f.class === "enum") out[name] = typeof v === "string" && f.values.includes(v) ? v : "redacted";
      else if (f.class === "number") out[name] = typeof v === "number" && v >= (f.min ?? -1e9) && v <= (f.max ?? 1e9) ? v : "redacted";
      // The id leaves the page only to the server, which stores a keyed hash. In local mode nothing identifying is kept at all.
      else if (f.class === "id-hash") out[name] = mode === "server" ? "id:" + String(v).slice(0, 190) : "id-hash";
      else out[name] = String(v).slice(0, 64);
    }
    if (Object.keys(out).length) w.params = out;
    if (dropped.length) w.paramsDropped = dropped.slice(0, 16);
  }

  function begin(ext: { id: string; version: string } | undefined, def: JourneyStepDef): JourneyStepHandle {
    if (mode === "off" || paused || disposed) return NOOP_STEP;
    const j = journey();
    const t = now();
    const route = (def.route ?? o.meta?.().route ?? "/").slice(0, 128);
    const w: WireStep = { index: j.next++, spanId: hex(rnd(8)), at: iso(t), route, action: { kind: def.action.kind, target: String(def.action.target).slice(0, 128) }, outcome: "ok" };
    if (def.action.classHint) w.action.classHint = def.action.classHint;
    if (def.action.valueClass === "enum" && typeof def.action.value === "string") { w.action.valueClass = "enum"; w.action.value = def.action.value.slice(0, 40); }
    else if (def.action.valueClass === "number" && typeof def.action.value === "number") { w.action.valueClass = "number"; w.action.value = def.action.value; }
    else if (def.action.kind === "input" || def.action.kind === "key") w.action.valueClass = "redacted";
    if (typeof def.action.inputLength === "number") w.action.inputLength = Math.max(0, Math.min(100000, Math.round(def.action.inputLength)));
    if (def.cause !== undefined && def.cause >= 0) w.cause = def.cause;
    if (ext) w.ext = { id: ext.id, version: ext.version };
    clientParams(route, def.params, w);
    if (def.queryKeys) w.queryKeys = def.queryKeys.filter((k) => IDENT.test(k)).slice(0, 16);
    if (def.expect) w.expected = { ...def.expect };
    const op: Open = { w, t0: t, ended: false, expected: def.expect };
    j.open.add(op);
    j.steps.push(w);
    if (mode === "local") trimLocal();
    op.timer = setTimeout(() => finish(j, op, "timeout"), def.expect?.withinMs ? Math.max(stepTimeout, def.expect.withinMs + 1000) : stepTimeout);
    (op.timer as { unref?: () => void }).unref?.();
    tell();
    return Object.freeze({
      index: w.index, spanId: w.spanId,
      observe(x: StepExpect) { if (!op.ended) { w.observed = { ...x }; } },
      end(outcome?: StepOutcome, errorCode?: string) { finish(j, op, outcome, errorCode); },
    });
  }

  function api(ext: { id: string; version: string } | undefined, permitted: boolean): JourneyApi {
    let warned = false;
    const allowed = () => { if (permitted) return true; if (!warned && ext) { warned = true; console.warn(`[nebula] ${ext.id}: ctx.journey needs the "journey:emit" permission; nothing is recorded`); } return false; };
    return Object.freeze({
      get mode() { return permitted ? mode : ("off" as const); },
      fields(f: JourneyFields) {
        if (!allowed()) return;
        for (const [route, names] of Object.entries(f)) {
          if (!/^\/[A-Za-z0-9/:_.-]{0,127}$/.test(route)) continue;
          const m = registry.get(route) ?? new Map<string, FieldDef>();
          for (const [n, d] of Object.entries(names)) if (IDENT.test(n) && !isBannedName(n)) m.set(n, d);
          registry.set(route, m);
        }
      },
      step: (def: JourneyStepDef) => (allowed() ? begin(ext, def) : NOOP_STEP),
      async trackCommand<T>(id: string, fn: () => T | Promise<T>, x?: { expect?: StepExpect; classHint?: ReplayClass }): Promise<T> {
        const h = allowed() ? begin(ext, { action: { kind: "command", target: id, classHint: x?.classHint ?? "unknown" }, expect: x?.expect }) : NOOP_STEP;
        try { const r = await fn(); h.end(); return r; }
        catch (e) { h.end("error", String((e as { code?: unknown })?.code ?? "command.failed").toLowerCase().replace(/[^a-z0-9._-]/g, "-").slice(0, 48) || "command.failed"); throw e; }
      },
    });
  }

  return {
    mode: () => mode,
    setMode(m) { if (m === mode) return; if (m !== "server") { void flush(); } mode = m; if (m === "off") { endJourney(); ring.length = 0; } tell(); },
    paused: () => paused,
    setPaused(p) { paused = p; if (p) endJourney(); tell(); },
    handle: (ext, permitted = ext === undefined) => api(ext, permitted),
    log(code, severity = "info", step) {
      if (mode === "off" || paused || !/^[a-z0-9._-]{1,64}$/.test(code)) return;
      const j = journey();
      const l: WireLog = { at: iso(), severity, code, ...(step !== undefined && step >= 0 ? { step } : {}) };
      if (j.logs.length < 100) j.logs.push(l);
      if (mode === "server" && j.queuedLogs.length < 100) { j.queuedLogs.push(l); scheduleFlush(); }
      tell();
    },
    error(code) {
      if (mode === "off" || paused) return;
      const open = cur ? [...cur.open].pop() : undefined;
      if (open && cur) { finish(cur, open, "error", code); return; }
      this.log(code, "error");
    },
    current() { const j = cur; const op = j ? [...j.open].pop() : undefined; return j && op ? { traceId: j.traceId, spanId: op.w.spanId } : null; },
    flush,
    end: endJourney,
    local: () => ring.map((j) => ({ header: { ...j.header }, steps: j.steps.map((s) => ({ ...s })), logs: j.logs.map((l) => ({ ...l })) })),
    clear() { ring.length = 0; cur = null; tell(); },
    subscribe(fn) { subs.add(fn); return { dispose: () => void subs.delete(fn) }; },
    dispose() { disposed = true; if (flushTimer) clearTimeout(flushTimer); for (const op of [...(cur?.open ?? [])]) if (op.timer) clearTimeout(op.timer); subs.clear(); },
  };
}
