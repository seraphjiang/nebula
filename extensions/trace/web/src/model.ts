// Pure logic of the Trace extension: spans from frames, the span tree, critical path, summaries (RED), dependencies, formatting.
// No DOM, no network: unit tested in tests/ext/trace.test.mjs.
import { cellText, frameLength, type Frame } from "@nebula/sdk";

export interface SpanEvent { name: string; timeMs?: number; attributes?: Record<string, unknown> }
export interface Span {
  traceId: string; spanId: string; parentSpanId: string; service: string; operation: string;
  startMs: number; durationMs: number; endMs: number; status: string; isError: boolean; kind: string;
  attributes: Record<string, unknown>; events: SpanEvent[];
}
export const isErrorStatus = (s: string): boolean => /^(error|err|status_code_error|2)$/i.test(s.trim());
const num = (v: unknown): number => { const n = typeof v === "number" ? v : Number(v); return Number.isFinite(n) ? n : 0; };
const ms = (v: unknown): number => { if (typeof v === "number") return v; const t = Date.parse(String(v)); return Number.isFinite(t) ? t : 0; };
const obj = (v: unknown): Record<string, unknown> => {
  if (v && typeof v === "object" && !Array.isArray(v)) return v as Record<string, unknown>;
  if (typeof v === "string" && v.startsWith("{")) { try { const j = JSON.parse(v); if (j && typeof j === "object") return j as Record<string, unknown>; } catch { /* not json */ } }
  return {};
};

/** Spans of a trace-shaped frame (columns traceId, spanId, parentSpanId, serviceName, operation, startTime, durationMs, status, kind, attributes). Bounded by `limit`. */
export function spansFromFrame(f: Frame, limit = 5000): Span[] {
  const col = (n: string) => f.values[f.fields.findIndex((x) => x.name === n)];
  const [ti, si, pi, sv, op, st, du, ss, kd, at] = ["traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs", "status", "kind", "attributes"].map(col);
  const n = Math.min(frameLength(f), limit), out: Span[] = [];
  for (let r = 0; r < n; r++) {
    const attrs = { ...obj(at?.[r]) };
    const rawEvents = attrs["events"];
    delete attrs["events"]; // OTel exporters that flatten events into attributes use the key "events": an array of {name, time, attributes}
    const events: SpanEvent[] = Array.isArray(rawEvents) ? rawEvents.filter((e) => e && typeof e === "object").slice(0, 100).map((e) => { const o = e as Record<string, unknown>; return { name: String(o.name ?? ""), timeMs: o.time !== undefined ? ms(o.time) : undefined, attributes: obj(o.attributes) }; }) : [];
    const startMs = ms(st?.[r]), durationMs = Math.max(0, num(du?.[r])), status = String(ss?.[r] ?? "");
    out.push({ traceId: String(ti?.[r] ?? ""), spanId: String(si?.[r] ?? ""), parentSpanId: String(pi?.[r] ?? ""), service: String(sv?.[r] ?? ""), operation: String(op?.[r] ?? ""),
      startMs, durationMs, endMs: startMs + durationMs, status, isError: isErrorStatus(status), kind: String(kd?.[r] ?? ""), attributes: attrs, events });
  }
  return out;
}

export interface Node { span: Span; depth: number; children: Node[]; parent?: Node }
/** The span tree: parents from parentSpanId, a missing parent makes a root, cycles are cut, children and roots ordered by start. */
export function buildTree(spans: Span[]): Node[] {
  const nodes = new Map<string, Node>();
  for (const s of spans) if (s.spanId && !nodes.has(s.spanId)) nodes.set(s.spanId, { span: s, depth: 0, children: [] });
  const parentOf = new Map<Node, Node>();
  for (const n of nodes.values()) { const p = n.span.parentSpanId && n.span.parentSpanId !== n.span.spanId ? nodes.get(n.span.parentSpanId) : undefined; if (p) parentOf.set(n, p); }
  for (const n of nodes.values()) { // cut cycles: the first member found drops its parent link and becomes a root
    const seen = new Set<Node>([n]);
    let a = parentOf.get(n);
    while (a && !seen.has(a)) { seen.add(a); a = parentOf.get(a); }
    if (a === n) parentOf.delete(n);
  }
  const roots: Node[] = [];
  for (const n of nodes.values()) { const p = parentOf.get(n); if (p) { n.parent = p; p.children.push(n); } else roots.push(n); }
  const byStart = (a: Node, b: Node) => a.span.startMs - b.span.startMs || a.span.spanId.localeCompare(b.span.spanId);
  const walk = (n: Node, d: number) => { n.depth = d; n.children.sort(byStart); for (const c of n.children) walk(c, d + 1); };
  roots.sort(byStart);
  for (const r of roots) walk(r, 0);
  return roots;
}

export interface Row { node: Node; hasChildren: boolean; expanded: boolean; hidden: number }
/** Visible rows in tree order; the spans below a collapsed node are left out (hidden counts them). */
export function visibleRows(roots: Node[], collapsed: ReadonlySet<string>): Row[] {
  const out: Row[] = [];
  const count = (n: Node): number => n.children.reduce((a, c) => a + 1 + count(c), 0);
  const walk = (n: Node) => {
    const closed = collapsed.has(n.span.spanId) && n.children.length > 0;
    out.push({ node: n, hasChildren: n.children.length > 0, expanded: !closed, hidden: closed ? count(n) : 0 });
    if (!closed) for (const c of n.children) walk(c);
  };
  for (const r of roots) walk(r);
  return out;
}

/** The critical path: from the root that ends last, repeatedly the child that ends last (the chain that decides when the trace ends). Returns span ids. */
export function criticalPath(roots: Node[]): Set<string> {
  const ids = new Set<string>();
  const lastEnding = (ns: Node[]) => ns.reduce<Node | undefined>((b, n) => (!b || n.span.endMs > b.span.endMs || (n.span.endMs === b.span.endMs && n.span.durationMs > b.span.durationMs) ? n : b), undefined);
  for (let n = lastEnding(roots); n; n = lastEnding(n.children)) ids.add(n.span.spanId);
  return ids;
}

export interface Bounds { startMs: number; endMs: number; durationMs: number }
export function bounds(spans: Span[]): Bounds {
  if (!spans.length) return { startMs: 0, endMs: 0, durationMs: 0 };
  const startMs = Math.min(...spans.map((s) => s.startMs)), endMs = Math.max(...spans.map((s) => s.endMs));
  return { startMs, endMs, durationMs: endMs - startMs };
}
export interface TraceInfo { traceId: string; spans: number; errors: number; services: string[]; rootService: string; rootOperation: string; durationMs: number; startMs: number }
export function traceInfo(spans: Span[], roots: Node[]): TraceInfo {
  const b = bounds(spans), r = roots[0]?.span;
  return { traceId: spans[0]?.traceId ?? "", spans: spans.length, errors: spans.filter((s) => s.isError).length, services: [...new Set(spans.map((s) => s.service))].sort(),
    rootService: r?.service ?? "", rootOperation: r?.operation ?? "", durationMs: b.durationMs, startMs: b.startMs };
}

/** Self time: the span's duration minus the union of its children's intervals (clipped to the span). */
export function selfTimeMs(n: Node): number {
  const iv = n.children.map((c) => [Math.max(c.span.startMs, n.span.startMs), Math.min(c.span.endMs, n.span.endMs)] as const).filter(([a, b]) => b > a).sort((a, b) => a[0] - b[0]);
  let covered = 0, start = 0, end = 0, open = false;
  for (const [a, b] of iv) { if (!open || a > end) { if (open) covered += end - start; start = a; end = b; open = true; } else end = Math.max(end, b); }
  if (open) covered += end - start;
  return Math.max(0, n.span.durationMs - covered);
}

// ---------- summaries read from table frames ----------
export interface TraceRow { traceId: string; startMs: number; durationMs: number; spans: number; errors: number; services: number; rootService: string; rootOperation: string }
const colOf = (f: Frame, ...names: string[]) => { for (const n of names) { const i = f.fields.findIndex((x) => x.name.toLowerCase() === n.toLowerCase()); if (i >= 0) return f.values[i]; } return undefined; };
/** Trace list rows from the search result. `roots` (optional, one row per trace: traceId, service, operation, durationMs) fills in the root span and the full trace duration. */
export function traceRows(f: Frame, roots?: Frame): TraceRow[] {
  const id = colOf(f, "traceId", "trace_id"), n = id ? frameLength(f) : 0;
  const get = (name: string[], r: number) => colOf(f, ...name)?.[r];
  const rootBy = new Map<string, { service: string; operation: string; durationMs: number }>();
  if (roots) {
    const ri = colOf(roots, "traceId", "trace_id"), rs = colOf(roots, "service", "serviceName"), ro = colOf(roots, "name", "operation"), rd = colOf(roots, "duration_ms", "durationMs");
    for (let r = 0; ri && r < frameLength(roots); r++) rootBy.set(String(ri[r]), { service: String(rs?.[r] ?? ""), operation: String(ro?.[r] ?? ""), durationMs: num(rd?.[r]) });
  }
  const out: TraceRow[] = [];
  for (let r = 0; r < n; r++) {
    const tid = String(id![r]), root = rootBy.get(tid);
    out.push({ traceId: tid, startMs: ms(get(["startTime"], r)), durationMs: root?.durationMs ?? num(get(["durationMs"], r)), spans: num(get(["spans"], r)), errors: num(get(["errors"], r)), services: num(get(["services"], r)),
      rootService: root?.service ?? String(get(["rootService"], r) ?? ""), rootOperation: root?.operation ?? String(get(["rootOperation"], r) ?? "") });
  }
  return out;
}

export interface RedRow { service: string; requests: number; errors: number; errorRate: number; ratePerSec: number; avgMs: number; p50: number; p95: number; p99: number }
/** Per-service rate, errors and duration from an aggregate result (columns service, requests, errors, avgMs, p50, p95, p99). `rangeSec` turns requests into a rate. */
export function redRows(f: Frame, rangeSec: number): RedRow[] {
  const sv = colOf(f, "service"), n = sv ? frameLength(f) : 0, out: RedRow[] = [];
  for (let r = 0; r < n; r++) {
    const g = (k: string) => num(colOf(f, k)?.[r]);
    const requests = g("requests"), errors = g("errors");
    out.push({ service: String(sv![r]), requests, errors, errorRate: requests ? errors / requests : 0, ratePerSec: rangeSec > 0 ? requests / rangeSec : 0, avgMs: g("avgMs"), p50: g("p50"), p95: g("p95"), p99: g("p99") });
  }
  return out.sort((a, b) => b.requests - a.requests || a.service.localeCompare(b.service));
}

export interface Edge { caller: string; callee: string; calls: number; errors: number; avgMs: number }
/** Service dependencies from a sample of spans: a span whose parent belongs to another service is a call from that service. Needs both ends in the sample. */
export function dependencyEdges(spans: Span[]): Edge[] {
  const by = new Map<string, Span>();
  for (const s of spans) by.set(s.traceId + "/" + s.spanId, s);
  const acc = new Map<string, { caller: string; callee: string; calls: number; errors: number; total: number }>();
  for (const s of spans) {
    const p = s.parentSpanId ? by.get(s.traceId + "/" + s.parentSpanId) : undefined;
    if (!p || !p.service || !s.service || p.service === s.service) continue;
    const k = p.service + "\u0000" + s.service, e = acc.get(k) ?? { caller: p.service, callee: s.service, calls: 0, errors: 0, total: 0 };
    e.calls++; e.total += s.durationMs; if (s.isError) e.errors++;
    acc.set(k, e);
  }
  return [...acc.values()].map((e) => ({ caller: e.caller, callee: e.callee, calls: e.calls, errors: e.errors, avgMs: e.calls ? e.total / e.calls : 0 })).sort((a, b) => b.calls - a.calls || a.caller.localeCompare(b.caller) || a.callee.localeCompare(b.callee));
}

export interface LogRow { timeMs: number; service: string; severity: string; body: string; spanId: string }
export function logRows(f: Frame, limit = 200): LogRow[] {
  const t = colOf(f, "@timestamp", "Timestamp", "time"), sv = colOf(f, "service", "ServiceName"), se = colOf(f, "severity_text", "severity", "SeverityText"), b = colOf(f, "body", "Body"), sp = colOf(f, "span_id", "spanId", "SpanId");
  const n = Math.min(frameLength(f), limit), out: LogRow[] = [];
  for (let r = 0; r < n; r++) out.push({ timeMs: ms(t?.[r]), service: String(sv?.[r] ?? ""), severity: String(se?.[r] ?? ""), body: cellText(b?.[r] ?? ""), spanId: String(sp?.[r] ?? "") });
  return out;
}

// ---------- formatting ----------
export function fmtMs(v: number): string {
  if (!Number.isFinite(v)) return "";
  if (v === 0) return "0 ms";
  if (v < 1) return `${Math.round(v * 1000)} \u00b5s`;
  if (v < 1000) return `${v < 10 ? v.toFixed(2) : v < 100 ? v.toFixed(1) : Math.round(v)} ms`;
  return `${(v / 1000).toFixed(v < 10000 ? 2 : 1)} s`;
}
export const TRACE_ID_RE = /^[0-9a-fA-F-]{8,64}$/;
export const pct = (r: number) => `${(r * 100).toFixed(r > 0 && r < 0.001 ? 2 : 1)}%`;
