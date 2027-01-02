// Sandbox bridge protocol, shell side (X32.2, ADR 0002 section 15.4). Everything the frame sends is untrusted input: this file is the only
// place that decides what is accepted. Closed schema per message type, depth/size/array caps, plain objects only, per sender sequence.
// Pure functions, no DOM: the fuzz test (tests/unit/sbx-bridge.test.mjs) drives them with random garbage.

import { SECRET_KEY } from "../../automation/mask";

export const V = 1;
export const LIMITS = {
  depth: 8, string: 64 * 1024, array: 100_000, eventBytes: 4096, stateBytes: 8192, storageValueBytes: 256 * 1024, exportBytes: 20 * 1024 * 1024,
  msgPerSec: 60, burst: 120, bytesPerSec: 1024 * 1024, eventsPerSec: 30, strikes: 3, readyMs: 5000, heartbeatMs: 1000, missedBeats: 3, renderedMs: 5000,
  linkIntervalMs: 10_000, linkChars: 2000, bundleBytes: 8 * 1024 * 1024, storageKey: 128,
  // page frames (G3.1): the call proxy
  apiBodyBytes: 256 * 1024, apiResponseBytes: 1024 * 1024, apiInFlight: 6, apiParams: 8, apiQuery: 16, apiParamChars: 128, apiDenied: 5, apiTimeoutMs: 20_000, apiCallsPerMin: 300, apiWritesPerMin: 60, apiWriteBytesPerMin: 1024 * 1024,
  // page frames, slice 2: a command the shell asks the page to run (one at a time, a short deadline, three silences end the frame)
  commandMs: 10_000, commandSilences: 3,
  // G3.1 slice 4: a panel asks the shell to run one of its own declared commands (few, small, plain; the person says yes in the shell's dialog)
  runArgsKeys: 8, runArgsChars: 256, runArgsBytes: 1024, runArgsShown: 600, runResultChars: 1000, runsPerMin: 6,
  // G3.1 slice 5: ctx.ui.notify and ctx.ui.navigate from a frame (a short plain notice, a route of the extension's own; both few a minute)
  noticeIn: 2000, noticeChars: 200, levelChars: 20, routeChars: 200, notifiesPerMin: 5, navsPerMin: 10,
} as const;

export type FromFrame =
  | { t: "hello"; runtime: string }
  | { t: "ready"; types: string[] }
  | { t: "heartbeat" }
  | { t: "rendered" }
  | { t: "event"; event: Record<string, unknown> }
  | { t: "state"; state: unknown }
  | { t: "report"; state: "loading" | "ready" | "empty" | "error"; message?: string }
  | { t: "error"; message: string }
  | { t: "exported"; id: number; kind: ExportKind; mime?: string; bytes?: ArrayBuffer; error?: string }
  | { t: "storage"; id: number; op: "get" | "put" | "delete" | "list"; key?: string; value?: unknown; prefix?: string; shared?: boolean }
  | { t: "link"; url: string }
  | { t: "command.done"; id: number; ok: boolean; error?: string; result?: string }
  | { t: "command.run"; id: number; cmd: string; args?: Record<string, string | number | boolean | null> }
  | { t: "ui.notify"; level: string; text: string }
  | { t: "ui.navigate"; id: number; route: string }
  | { t: "api"; id: number; op: string; params?: Record<string, string>; query?: Record<string, string | number | boolean>; body?: unknown };
export type ExportKind = "png" | "svg" | "csv" | "json";
export type Verdict = { ok: true; msg: FromFrame } | { ok: false; reason: string; fatal: boolean };

const bad = (reason: string, fatal = true): Verdict => ({ ok: false, reason, fatal });
const isInt = (v: unknown): v is number => typeof v === "number" && Number.isInteger(v) && v >= 0 && v < 2 ** 31;

/** Walks a value: plain JSON only, within the caps. Returns its approximate size in bytes, or -1 when it breaks a rule. */
export function measure(v: unknown, depth = 0, budget = { n: 0 }): number {
  if (depth > LIMITS.depth || budget.n++ > 500_000) return -1;
  switch (typeof v) {
    case "string": return v.length > LIMITS.string ? -1 : v.length + 2;
    case "number": return Number.isFinite(v) ? 8 : -1;
    case "boolean": return 5;
    case "undefined": return 0;
    case "object": {
      if (v === null) return 4;
      if (Array.isArray(v)) {
        if (v.length > LIMITS.array) return -1;
        let n = 2; for (const x of v) { const m = measure(x, depth + 1, budget); if (m < 0) return -1; n += m + 1; } return n;
      }
      const proto = Object.getPrototypeOf(v);
      if (proto !== Object.prototype && proto !== null) return -1;
      let n = 2;
      for (const k of Object.keys(v)) { if (k === "__proto__" || k.length > 256) return -1; const m = measure((v as Record<string, unknown>)[k], depth + 1, budget); if (m < 0) return -1; n += k.length + m + 2; }
      return n;
    }
    default: return -1; // functions, symbols, bigint
  }
}

const EVENT_TYPES = new Set(["brush", "click", "hover", "select", "action", "options"]);
const REPORT_STATES = new Set(["loading", "ready", "empty", "error"]);
const EXPORT_KINDS = new Set(["png", "svg", "csv", "json"]);
const STORAGE_OPS = new Set(["get", "put", "delete", "list"]);
const KEY = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
/** An operation id, a path parameter name or a query name: plain identifiers, so nothing in them can reach the URL's structure. */
export const OPID = /^[A-Za-z][A-Za-z0-9]{0,63}$/;
export const PARAM_NAME = /^[A-Za-z][A-Za-z0-9_]{0,31}$/;
/** A path parameter value: one segment of the characters the spec allows for ids and keys. No slash, no dot segment, no percent. */
export const CMD_ID = /^[a-z0-9][a-z0-9_.-]{0,63}$/;
export const PARAM_VALUE = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;

/** Closed per type check of the fields; `m` has already been measured (plain, capped). Unknown fields are refused. */
function shape(m: Record<string, unknown>): Verdict {
  const only = (...allowed: string[]): boolean => Object.keys(m).every((k) => k === "v" || k === "t" || k === "seq" || allowed.includes(k));
  switch (m.t) {
    case "hello": return only("runtime") && typeof m.runtime === "string" && m.runtime.length <= 40 ? { ok: true, msg: m as never } : bad("bad hello");
    case "heartbeat": case "rendered": return only() ? { ok: true, msg: m as never } : bad("bad " + String(m.t));
    case "ready": return only("types") && Array.isArray(m.types) && m.types.length <= 64 && m.types.every((x) => typeof x === "string" && x.length <= 100) ? { ok: true, msg: m as never } : bad("bad ready");
    case "event": {
      const e = m.event as Record<string, unknown> | null;
      if (!only("event") || !e || typeof e !== "object" || typeof e.type !== "string" || !EVENT_TYPES.has(e.type)) return bad("unknown event");
      if (measure(e) > LIMITS.eventBytes) return bad("event too large");
      return { ok: true, msg: m as never };
    }
    case "state": return only("state") && measure(m.state) >= 0 && measure(m.state) <= LIMITS.stateBytes ? { ok: true, msg: m as never } : bad("bad state");
    case "report": return only("state", "message") && typeof m.state === "string" && REPORT_STATES.has(m.state) && (m.message === undefined || (typeof m.message === "string" && m.message.length <= 500)) ? { ok: true, msg: m as never } : bad("bad report");
    case "error": return only("message") && typeof m.message === "string" && m.message.length <= 500 ? { ok: true, msg: m as never } : bad("bad error");
    case "exported": {
      if (!only("id", "kind", "mime", "bytes", "error") || !isInt(m.id) || typeof m.kind !== "string" || !EXPORT_KINDS.has(m.kind)) return bad("bad exported");
      if (m.error !== undefined) return typeof m.error === "string" && m.error.length <= 200 && m.bytes === undefined ? { ok: true, msg: m as never } : bad("bad exported error");
      if (!(m.bytes instanceof ArrayBuffer) || m.bytes.byteLength > LIMITS.exportBytes) return bad("export too large");
      if (m.mime !== undefined && (typeof m.mime !== "string" || m.mime.length > 100)) return bad("bad mime");
      return { ok: true, msg: m as never };
    }
    case "storage": {
      if (!only("id", "op", "key", "value", "prefix", "shared") || !isInt(m.id) || typeof m.op !== "string" || !STORAGE_OPS.has(m.op)) return bad("bad storage");
      if (m.op === "list") { if (m.key !== undefined || m.value !== undefined || (m.prefix !== undefined && (typeof m.prefix !== "string" || m.prefix.length > LIMITS.storageKey))) return bad("bad storage list"); }
      else if (typeof m.key !== "string" || !KEY.test(m.key)) return bad("bad storage key");
      if (m.op === "put") { const n = measure(m.value); if (n < 0 || n > LIMITS.storageValueBytes) return bad("storage value too large"); } else if (m.value !== undefined) return bad("bad storage");
      if (m.shared !== undefined && typeof m.shared !== "boolean") return bad("bad storage");
      return { ok: true, msg: m as never };
    }
    case "api": {
      if (!only("id", "op", "params", "query", "body") || !isInt(m.id) || typeof m.op !== "string" || !OPID.test(m.op)) return bad("bad api call");
      for (const [k, cap, valid] of [["params", LIMITS.apiParams, (v: unknown) => typeof v === "string" && PARAM_VALUE.test(v)], ["query", LIMITS.apiQuery, (v: unknown) => (typeof v === "string" && v.length <= 256) || typeof v === "boolean" || (typeof v === "number" && Number.isFinite(v))]] as const) {
        const o = m[k];
        if (o === undefined) continue;
        if (!o || typeof o !== "object" || Array.isArray(o)) return bad("bad api " + k);
        const ks = Object.keys(o);
        if (ks.length > cap || !ks.every((n) => PARAM_NAME.test(n) && valid((o as Record<string, unknown>)[n]))) return bad("bad api " + k);
      }
      if (m.body !== undefined) { const n = measure(m.body); if (n < 0 || n > LIMITS.apiBodyBytes) return bad("api body too large"); }
      return { ok: true, msg: m as never };
    }
    // G3.1 slice 2: the answer to a command the shell sent. Only the id the shell chose, a yes or no, and a short plain reason.
    case "command.done": return only("id", "ok", "error", "result") && isInt(m.id) && typeof m.ok === "boolean" && (m.error === undefined || (typeof m.error === "string" && m.error.length <= 200)) && (m.result === undefined || (typeof m.result === "string" && m.result.length <= LIMITS.runResultChars)) ? { ok: true, msg: m as never } : bad("bad command.done");
    // G3.1 slice 4: a panel asks to run one of its own extension's commands. A declared-command id shape, and a few small plain arguments; nothing names another extension.
    case "command.run": {
      if (!only("id", "cmd", "args") || !isInt(m.id) || typeof m.cmd !== "string" || !CMD_ID.test(m.cmd)) return bad("bad command.run");
      if (m.args !== undefined) {
        const a = m.args as Record<string, unknown> | null;
        if (!a || typeof a !== "object" || Array.isArray(a)) return bad("bad command.run args");
        const ks = Object.keys(a);
        if (ks.length > LIMITS.runArgsKeys || !ks.every((k) => { const v = a[k]; return PARAM_NAME.test(k) && (v === null || typeof v === "boolean" || (typeof v === "number" && Number.isFinite(v)) || (typeof v === "string" && v.length <= LIMITS.runArgsChars)); })) return bad("bad command.run args");
        const n = measure(a); if (n < 0 || n > LIMITS.runArgsBytes) return bad("command.run args too large");
        // R201-01: the approval dialog must show exactly what runs: no key the dialog would mask, and nothing the dialog would cut (it draws LIMITS.runArgsShown characters of the pretty text)
        if (ks.some((k) => SECRET_KEY.test(k))) return bad("command.run args name a secret");
        if (JSON.stringify(a, null, 2).length > LIMITS.runArgsShown) return bad("command.run args too long to show");
      }
      return { ok: true, msg: m as never };
    }
    // G3.1 slice 5: shape only. Which level, which route and how often is the host's decision (a refusal there is counted, five stop the frame).
    case "ui.notify": return only("level", "text") && typeof m.level === "string" && m.level.length <= LIMITS.levelChars && typeof m.text === "string" && m.text.length <= LIMITS.noticeIn ? { ok: true, msg: m as never } : bad("bad ui.notify");
    case "ui.navigate": return only("id", "route") && isInt(m.id) && typeof m.route === "string" && m.route.length <= LIMITS.routeChars ? { ok: true, msg: m as never } : bad("bad ui.navigate");
    case "link": return only("url") && typeof m.url === "string" && m.url.length <= LIMITS.linkChars ? { ok: true, msg: m as never } : bad("bad link");
    default: return bad("unknown message type");
  }
}

/** Validates one raw message from the port. `lastSeq` is the previous sequence number accepted (sequence must increase by exactly one). */
export function validateFromFrame(raw: unknown, lastSeq: number): Verdict {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return bad("not an object");
  const proto = Object.getPrototypeOf(raw);
  if (proto !== Object.prototype && proto !== null) return bad("not a plain object");
  const m = raw as Record<string, unknown>;
  if (m.v !== V || typeof m.t !== "string" || m.t.length > 20 || !isInt(m.seq)) return bad("bad envelope");
  if (m.seq !== lastSeq + 1) return bad("bad sequence");
  // ArrayBuffer is allowed in exported.bytes only; measure the rest with it removed.
  const { bytes, ...rest } = m;
  if (bytes !== undefined && m.t !== "exported") return bad("unexpected bytes");
  try { if (measure(rest) < 0) return bad("not plain data within limits"); return shape(m); } catch { return bad("not plain data within limits"); } // a getter or Proxy that throws is refused, never run through
}

/** Token bucket for messages and bytes plus a separate bucket for events. */
export class RateLimiter {
  private tokens: number = LIMITS.burst; private bytes: number = LIMITS.bytesPerSec; private ev: number = LIMITS.eventsPerSec; private last: number;
  constructor(private now: () => number) { this.last = now(); }
  /** false when the message is over a limit (drop it and count a strike). */
  take(size: number, isEvent: boolean): boolean {
    const t = this.now(), dt = Math.max(0, (t - this.last) / 1000); this.last = t;
    this.tokens = Math.min(LIMITS.burst, this.tokens + dt * LIMITS.msgPerSec);
    this.bytes = Math.min(LIMITS.bytesPerSec * 2, this.bytes + dt * LIMITS.bytesPerSec);
    this.ev = Math.min(LIMITS.eventsPerSec, this.ev + dt * LIMITS.eventsPerSec);
    if (this.tokens < 1 || this.bytes < size || (isEvent && this.ev < 1)) return false;
    this.tokens -= 1; this.bytes -= size; if (isEvent) this.ev -= 1;
    return true;
  }
}

/** Export bytes checks (R43-05): the result is only ever a Blob; it is never parsed into the DOM. Returns the Blob type to use, or an error. */
export function exportCheck(kind: ExportKind, bytes: Uint8Array): { type: string } | { error: string } {
  switch (kind) {
    case "png": {
      const sig = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
      return bytes.length > 8 && sig.every((b, i) => bytes[i] === b) ? { type: "image/png" } : { error: "not a PNG" };
    }
    case "svg": {
      const head = new TextDecoder("utf-8", { fatal: false }).decode(bytes.subarray(0, Math.min(bytes.length, LIMITS.exportBytes)));
      if (!/^\s*(<\?xml[^>]*>\s*)?<svg[\s>]/i.test(head)) return { error: "not an SVG" };
      if (/<\s*script|<\s*foreignObject|<!ENTITY|<!DOCTYPE|\son[a-z]+\s*=|javascript:|data:text\/html|<\s*iframe|<\s*(use|image)[^>]+(href|src)\s*=\s*["']?\s*(https?:|\/\/)/i.test(head)) return { error: "the SVG contains active content" };
      return { type: "image/svg+xml" };
    }
    case "csv": return { type: "text/csv;charset=utf-8" };
    case "json": return { type: "application/json" };
  }
}

/** A link a frame asks the shell to open: http(s) only, no credentials in the URL. Returns the normalized URL or "" . */
export function safeLink(raw: string): string {
  try {
    const u = new URL(raw);
    if ((u.protocol !== "https:" && u.protocol !== "http:") || u.username || u.password) return "";
    return u.href;
  } catch { return ""; }
}
