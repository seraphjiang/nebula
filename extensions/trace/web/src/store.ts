// State and behaviour of the Trace extension, separate from its view: the pages, the commands (agent actions), the agent tool and the tests all drive this.
// It lives as long as the extension is active, so leaving a page and coming back keeps the last search and trace.
import type { ExtensionContext, Frame } from "@nebula/sdk";
import { frameLength } from "@nebula/sdk";
import { markPivot, metricsLink, takePivot, validService } from "../../../_shared/src/links";
import {
  buildTree, criticalPath, dependencyEdges, logRows, redRows, spansFromFrame, traceInfo, traceRows, visibleRows, selfTimeMs, TRACE_ID_RE,
  type Edge, type LogRow, type Node, type RedRow, type Span, type TraceInfo, type TraceRow,
} from "./model";
import { BACKENDS, DEFAULT_SOURCES, EMPTY_FILTERS, checkFilters, explorerLink, logsReq, parseTags, redReq, rootsReq, searchReq, spansReq, traceReq, validSource,
  type Backend, type Filters, type Req, type Sources } from "./queries";

export interface Ds { id: string; name: string; type: string; default?: boolean }
export interface Range { from: string; to: string }
type Phase = "idle" | "loading" | "ok" | "error";
export interface TraceView {
  id: string; phase: Phase; error: string; spans: Span[]; roots: Node[]; info: TraceInfo | null; critical: ReadonlySet<string>; collapsed: ReadonlySet<string>;
  selected: string; logs: { phase: Phase; error: string; rows: LogRow[]; spanOnly: boolean; link: string };
}
export interface State {
  loading: boolean; ready: boolean; setupError: string; datasources: Ds[]; dsId: string; logDsId: string;
  sources: Record<Backend, Sources>; range: Range; form: { service: string; operation: string; minMs: string; maxMs: string; status: Filters["status"]; tags: string; limit: string };
  search: { phase: Phase; error: string; rows: TraceRow[]; ms: number; text: string };
  red: { phase: Phase; error: string; rows: RedRow[] };
  deps: { phase: Phase; error: string; edges: Edge[]; sampled: number };
  trace: TraceView; notice: string;
}
type Json = Record<string, unknown>;
const CFG_KEY = "trace.sources";
const emptyTrace = (): TraceView => ({ id: "", phase: "idle", error: "", spans: [], roots: [], info: null, critical: new Set(), collapsed: new Set(), selected: "", logs: { phase: "idle", error: "", rows: [], spanOnly: false, link: "" } });
const rangeSeconds = (r: Range): number => {
  const t = (s: string): number => { const m = /^now(?:([+-])(\d+)([smhdw]))?$/.exec(s.trim()); if (!m) return Date.parse(s); const u = { s: 1e3, m: 6e4, h: 36e5, d: 864e5, w: 6048e5 }[m[3] ?? "s"]!; return Date.now() + (m[1] === "-" ? -1 : 1) * Number(m[2] ?? 0) * u; };
  return Math.max(0, (t(r.to) - t(r.from)) / 1000) || 0;
};
const validRange = (r: Range) => { const f = /^now(-\d+[smhdw])?$/.test(r.from) || /^\d{4}-\d\d-\d\d/.test(r.from), t = /^now(-\d+[smhdw])?$/.test(r.to) || /^\d{4}-\d\d-\d\d/.test(r.to); return f && t && rangeSeconds(r) > 0; };
export const errMessage = (e: unknown): string => (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e));

export function createTrace(ctx: ExtensionContext) {
  let s: State = {
    loading: true, ready: false, setupError: "", datasources: [], dsId: "", logDsId: "", sources: structuredClone(DEFAULT_SOURCES), range: { from: "now-1h", to: "now" },
    form: { service: "", operation: "", minMs: "", maxMs: "", status: "any", tags: "", limit: "25" },
    search: { phase: "idle", error: "", rows: [], ms: 0, text: "" }, red: { phase: "idle", error: "", rows: [] }, deps: { phase: "idle", error: "", edges: [], sampled: 0 }, trace: emptyTrace(), notice: "",
  };
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) f(); };
  const seq = { search: 0, red: 0, deps: 0, trace: 0, logs: 0 };
  const call = async <T,>(path: string, body: unknown): Promise<T> => {
    const r = await ctx.api.fetch(path, { method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: JSON.stringify(body) });
    let j: Json | undefined;
    try { j = (await r.json()) as Json; } catch { /* not json */ }
    if (!r.ok) throw Object.assign(new Error(String(j?.message ?? `request failed (${r.status})`)), { code: String(j?.code ?? "http_" + r.status), hint: j?.hint as string | undefined });
    return j as T;
  };
  const dsOf = (id: string) => s.datasources.find((d) => d.id === id);
  const backendOf = (id: string): Backend => dsOf(id)!.type as Backend;
  /** Run a built request on a datasource: attaches the datasource, and the time range only when the request is ranged. */
  async function query(dsId: string, r: Req): Promise<Frame[]> {
    const res = await call<{ frames: Frame[] }>("/v1/query", {
      datasource: dsId, language: r.language, text: r.text, maxRows: r.maxRows, ...(r.params ? { params: r.params } : {}), ...(r.shape ? { shape: r.shape } : {}),
      ...(r.traceColumns ? { traceColumns: r.traceColumns } : {}), ...(r.ranged ? { timeRange: s.range, ...(r.timeField ? { timeField: r.timeField } : {}) } : {}) });
    return res.frames ?? [];
  }

  function filters(): Filters {
    const f = s.form, n = (v: string, name: string) => { if (!v.trim()) return undefined; const x = Number(v); if (!Number.isFinite(x)) throw new Error(`${name} must be a number of milliseconds`); return x; };
    const tags = parseTags(f.tags);
    for (const t of tags) if (!t.value) throw new Error(`Tag "${t.key}" needs a value: write key=value`);
    return checkFilters({ ...EMPTY_FILTERS, service: f.service.trim(), operation: f.operation.trim(), minMs: n(f.minMs, "Min duration"), maxMs: n(f.maxMs, "Max duration"), status: f.status, tags, limit: Number(f.limit) || 25 });
  }

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    backend: () => (s.dsId ? backendOf(s.dsId) : undefined),

    async init(params?: URLSearchParams) {
      try {
        const list = (await ctx.data.listDatasources()) as Ds[];
        const usable = list.filter((d) => BACKENDS.includes(d.type as Backend));
        let saved: Partial<Record<Backend, Sources>> | undefined;
        try { saved = await ctx.storage.get<Partial<Record<Backend, Sources>>>("user", CFG_KEY); } catch { /* storage is a convenience */ }
        const sources = structuredClone(DEFAULT_SOURCES);
        for (const b of BACKENDS) { const x = saved?.[b]; if (x && validSource(b, x.traces) && validSource(b, x.logs)) sources[b] = { traces: x.traces, logs: x.logs }; }
        const want = params?.get("ds");
        const first = usable.find((d) => d.id === (want || s.dsId)) ?? usable.find((d) => d.default) ?? usable[0];
        set({ datasources: usable, sources, ready: true, loading: false, setupError: "", dsId: first?.id ?? "", logDsId: s.logDsId && usable.some((d) => d.id === s.logDsId) ? s.logDsId : first?.id ?? "" });
      } catch (e) { set({ loading: false, ready: false, setupError: errMessage(e) }); }
    },

    /** Open the search from a link (`/traces?service=checkout&from=now-6h&to=now`): fill the service and the range, then search. Anything invalid is ignored. */
    async applyLink(params: URLSearchParams) {
      const pivot = takePivot("traces", params); // every arrival consumes the mark
      const service = params.get("service")?.trim(), from = params.get("from"), to = params.get("to");
      if (!service && !from) return;
      if (from && to && validRange({ from, to })) set({ range: { from, to } });
      if (service && validService(service)) set({ form: { ...s.form, service } });
      if (service && s.dsId && pivot) await api.search(); // a pasted link only fills the form
    },

    setDatasource(id: string) {
      if (!dsOf(id)) throw new Error(`unknown or unsupported datasource ${id}`);
      set({ dsId: id, logDsId: id, search: { phase: "idle", error: "", rows: [], ms: 0, text: "" }, red: { phase: "idle", error: "", rows: [] }, deps: { phase: "idle", error: "", edges: [], sampled: 0 }, trace: emptyTrace() });
    },
    setLogDatasource(id: string) { if (!dsOf(id)) throw new Error(`unknown datasource ${id}`); set({ logDsId: id }); },
    setRange(r: Range) { if (!validRange(r)) throw new Error("invalid time range: use now-15m style times or RFC 3339, from before to"); set({ range: r }); },
    setForm(p: Partial<State["form"]>) { set({ form: { ...s.form, ...p } }); },
    async setSources(b: Backend, src: Sources) {
      if (!validSource(b, src.traces) || !validSource(b, src.logs)) throw new Error("not a valid index or table name");
      const sources = { ...s.sources, [b]: src };
      set({ sources });
      try { await ctx.storage.set("user", CFG_KEY, sources); } catch { /* not persisted: still applies to this session */ }
    },
    resetForm() { set({ form: { service: "", operation: "", minMs: "", maxMs: "", status: "any", tags: "", limit: "25" } }); },

    async search() {
      const ds = dsOf(s.dsId);
      if (!ds) { set({ search: { ...s.search, phase: "error", error: "Pick a datasource first." } }); return; }
      const my = ++seq.search;
      let req: Req;
      try { req = searchReq(backendOf(ds.id), s.sources[backendOf(ds.id)], filters()); } catch (e) { set({ search: { ...s.search, phase: "error", error: errMessage(e) } }); return; }
      const t0 = performance.now();
      set({ search: { phase: "loading", error: "", rows: s.search.rows, ms: 0, text: req.text } });
      try {
        const b = backendOf(ds.id);
        const frames = await query(ds.id, req);
        if (my !== seq.search) return;
        const first = frames[0];
        let rows: TraceRow[] = first ? traceRows(first) : [];
        const rr = rootsReq(b, s.sources[b], rows.map((r) => r.traceId));
        if (rr && rows.length) {
          try { const rf = (await query(ds.id, rr))[0]; if (my !== seq.search) return; if (rf) rows = traceRows(first!, rf); } catch { /* the summary still stands without the root span */ }
        }
        set({ search: { phase: "ok", error: "", rows, ms: Math.round(performance.now() - t0), text: req.text } });
      } catch (e) { if (my === seq.search) set({ search: { phase: "error", error: errMessage(e), rows: [], ms: 0, text: req.text } }); }
    },

    async loadRed() {
      const ds = dsOf(s.dsId); if (!ds) return;
      const my = ++seq.red;
      set({ red: { phase: "loading", error: "", rows: s.red.rows } });
      try {
        const f = (await query(ds.id, redReq(backendOf(ds.id), s.sources[backendOf(ds.id)])))[0];
        if (my !== seq.red) return;
        set({ red: { phase: "ok", error: "", rows: f ? redRows(f, rangeSeconds(s.range)) : [] } });
      } catch (e) { if (my === seq.red) set({ red: { phase: "error", error: errMessage(e), rows: [] } }); }
    },
    async loadDeps() {
      const ds = dsOf(s.dsId); if (!ds) return;
      const my = ++seq.deps;
      set({ deps: { phase: "loading", error: "", edges: s.deps.edges, sampled: s.deps.sampled } });
      try {
        const f = (await query(ds.id, spansReq(backendOf(ds.id), s.sources[backendOf(ds.id)])))[0];
        if (my !== seq.deps) return;
        const spans = f ? spansFromFrame(f, 10000) : [];
        set({ deps: { phase: "ok", error: "", edges: dependencyEdges(spans), sampled: spans.length } });
      } catch (e) { if (my === seq.deps) set({ deps: { phase: "error", error: errMessage(e), edges: [], sampled: 0 } }); }
    },

    /** Load one trace (the waterfall). `ds` is a datasource id or name; without it the current one is used. */
    async loadTrace(id: string, ds?: string) {
      if (!TRACE_ID_RE.test(id)) { set({ trace: { ...emptyTrace(), id, phase: "error", error: `"${id.slice(0, 80)}" is not a trace id` } }); return; }
      const want = ds ? s.datasources.find((d) => d.id === ds || d.name === ds) : undefined;
      if (ds && !want) { set({ trace: { ...emptyTrace(), id, phase: "error", error: `Datasource "${ds.slice(0, 80)}" is not available for traces here.` } }); return; }
      if (want && want.id !== s.dsId) set({ dsId: want.id, logDsId: want.id });
      const d = dsOf(s.dsId);
      if (!d) { set({ trace: { ...emptyTrace(), id, phase: "error", error: "No datasource with traces (OpenSearch or ClickHouse) is available." } }); return; }
      const my = ++seq.trace;
      set({ trace: { ...emptyTrace(), id, phase: "loading" } });
      try {
        const b = backendOf(d.id);
        const f = (await query(d.id, traceReq(b, s.sources[b], id)))[0];
        if (my !== seq.trace) return;
        const spans = f && frameLength(f) ? spansFromFrame(f) : [];
        if (!spans.length) { set({ trace: { ...emptyTrace(), id, phase: "error", error: `No spans found for trace ${id} in ${d.name}.` } }); return; }
        const roots = buildTree(spans);
        set({ trace: { ...emptyTrace(), id, phase: "ok", spans, roots, info: traceInfo(spans, roots), critical: criticalPath(roots), selected: roots[0]?.span.spanId ?? "" } });
        void api.loadLogs(false);
      } catch (e) { if (my === seq.trace) set({ trace: { ...emptyTrace(), id, phase: "error", error: errMessage(e) } }); }
    },

    // ---- the waterfall ----
    rows() { return visibleRows(s.trace.roots, s.trace.collapsed); },
    toggle(spanId: string, open?: boolean) {
      const c = new Set(s.trace.collapsed), isClosed = c.has(spanId);
      if (open === undefined ? isClosed : open) c.delete(spanId); else c.add(spanId);
      set({ trace: { ...s.trace, collapsed: c } });
    },
    expandAll() { set({ trace: { ...s.trace, collapsed: new Set() } }); },
    collapseAll() { const ids = new Set<string>(); const walk = (n: Node) => { if (n.children.length) ids.add(n.span.spanId); n.children.forEach(walk); }; s.trace.roots.forEach(walk); set({ trace: { ...s.trace, collapsed: ids } }); },
    nodeOf(id: string): Node | undefined { const find = (ns: Node[]): Node | undefined => { for (const n of ns) { if (n.span.spanId === id) return n; const r = find(n.children); if (r) return r; } return undefined; }; return find(s.trace.roots); },
    selectSpan(id: string) {
      if (!api.nodeOf(id)) throw new Error(`no span ${id} in this trace`);
      // a selected span inside a collapsed subtree opens the way to it
      const c = new Set(s.trace.collapsed);
      for (let p = api.nodeOf(id)!.parent; p; p = p.parent) c.delete(p.span.spanId);
      set({ trace: { ...s.trace, selected: id, collapsed: c } });
      if (s.trace.logs.spanOnly) void api.loadLogs(true);
    },
    selectedNode(): Node | undefined { return api.nodeOf(s.trace.selected); },
    selfTime: (n: Node) => selfTimeMs(n),

    /** Log lines of the trace, or of the selected span only, from the log datasource (default: the trace's own). */
    async loadLogs(spanOnly: boolean) {
      const t = s.trace; if (t.phase !== "ok") return;
      const ld = dsOf(s.logDsId || s.dsId); if (!ld) return;
      const b = backendOf(ld.id), span = spanOnly ? t.selected : undefined, my = ++seq.logs;
      let link = "";
      try { link = explorerLink(ld.id, b, s.sources[b], t.id, span || undefined); } catch { /* no link when ids are odd */ }
      set({ trace: { ...s.trace, logs: { phase: "loading", error: "", rows: s.trace.logs.rows, spanOnly, link } } });
      try {
        const f = (await query(ld.id, logsReq(b, s.sources[b], t.id, span || undefined)))[0];
        if (my !== seq.logs || s.trace.id !== t.id) return;
        set({ trace: { ...s.trace, logs: { phase: "ok", error: "", rows: f ? logRows(f) : [], spanOnly, link } } });
      } catch (e) { if (my === seq.logs) set({ trace: { ...s.trace, logs: { phase: "error", error: errMessage(e), rows: [], spanOnly, link } } }); }
    },
    openTrace(id: string) { ctx.ui.navigate(`/traces/${encodeURIComponent(id)}?ds=${encodeURIComponent(s.dsId)}`); },
    navigate(path: string) { ctx.ui.navigate(path); },
    /** Open a link built by this extension (it only ever builds /explorer links). */
    /** The Metrics page with the request rate of a service over the search range. */
    openMetrics(service: string) { const link = metricsLink(service, s.range); markPivot(link); ctx.ui.navigate(link); },
    openExternal(path: string) { if (path.startsWith("/explorer?")) ctx.ui.navigate(path); },
    setNotice(n: string) { set({ notice: n }); },

    /** What the agent and tests see: small; no raw attribute values beyond the selected span. */
    summary() {
      const t = s.trace, sel = api.selectedNode();
      return {
        datasourceId: s.dsId, datasourceName: dsOf(s.dsId)?.name, range: s.range,
        search: { status: s.search.phase, error: s.search.error || undefined, traces: s.search.rows.length, top: s.search.rows.slice(0, 5).map((r) => ({ traceId: r.traceId, durationMs: Math.round(r.durationMs * 100) / 100, spans: r.spans, errors: r.errors, root: r.rootOperation })) },
        trace: t.phase === "idle" ? null : { id: t.id, status: t.phase, error: t.error || undefined, info: t.info ?? undefined, selected: sel ? { spanId: sel.span.spanId, service: sel.span.service, operation: sel.span.operation, durationMs: sel.span.durationMs, status: sel.span.status } : undefined,
          criticalPath: [...t.critical], errorSpans: t.spans.filter((x) => x.isError).map((x) => x.spanId), collapsed: [...t.collapsed], logs: t.logs.phase === "ok" ? t.logs.rows.length : undefined },
        red: s.red.rows.slice(0, 10).map((r) => ({ service: r.service, requests: r.requests, errorRate: Math.round(r.errorRate * 1000) / 1000, p95: Math.round(r.p95 * 100) / 100 })),
        dependencies: s.deps.edges.slice(0, 20).map((e) => `${e.caller} -> ${e.callee} (${e.calls})`),
      };
    },
    /** The page snapshot for the agent context: well under 1 KB (the host cuts larger snapshots), no attribute values or log bodies. */
    brief() {
      const t = s.trace, r = s.search;
      return {
        datasource: dsOf(s.dsId)?.name, range: s.range,
        search: { status: r.phase, traces: r.rows.length, newest: r.rows.slice(0, 3).map((x) => x.traceId), error: r.error ? r.error.slice(0, 120) : undefined },
        trace: t.phase === "idle" ? null : { id: t.id, status: t.phase, spans: t.info?.spans, errors: t.info?.errors, durationMs: t.info ? Math.round(t.info.durationMs * 100) / 100 : undefined, selected: t.selected || undefined, error: t.error ? t.error.slice(0, 120) : undefined },
        services: s.red.rows.length || undefined,
      };
    },
    dispose() { for (const k of Object.keys(seq) as (keyof typeof seq)[]) seq[k]++; subs.clear(); },
  };
  return api;
}
export type TraceStore = ReturnType<typeof createTrace>;
