import { defineExtension, type Disposable, type ExtensionContext, type MountProps } from "@nebula/sdk";
import { h } from "preact";
import { useHelp } from "../../../_shared/src/help-link";
import { mountApp } from "../../../_shared/src/mount";
import { SearchPage, TracePage } from "./app";
import { Waterfall } from "./waterfall";
import { createTrace, type TraceStore } from "./store";
import { TRACE_ID_RE, fmtMs, selfTimeMs } from "./model";
import { useEffect, useState } from "preact/hooks";

const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });
const num = { type: "number", minimum: 0 };

/** What a model needs to know about an open trace, without the spans themselves. */
function describeTrace(x: TraceStore) {
  const t = x.get().trace;
  if (t.phase !== "ok" || !t.info) return { id: t.id, status: t.phase, error: t.error || undefined };
  const slow = [...t.spans].map((s) => ({ s, n: x.nodeOf(s.spanId)! })).sort((a, b) => selfTimeMs(b.n) - selfTimeMs(a.n)).slice(0, 5)
    .map(({ s, n }) => ({ spanId: s.spanId, service: s.service, operation: s.operation, durationMs: s.durationMs, selfMs: Math.round(selfTimeMs(n) * 100) / 100 }));
  const by = new Map(t.spans.map((s) => [s.spanId, s]));
  return { id: t.id, status: t.phase, root: `${t.info.rootService} ${t.info.rootOperation}`, durationMs: t.info.durationMs, spans: t.info.spans, services: t.info.services, errors: t.info.errors,
    errorSpans: t.spans.filter((s) => s.isError).slice(0, 10).map((s) => ({ spanId: s.spanId, service: s.service, operation: s.operation, status: s.status })),
    criticalPath: [...t.critical].map((id) => `${by.get(id)?.service} ${by.get(id)?.operation} (${fmtMs(by.get(id)?.durationMs ?? 0)})`), slowestBySelfTime: slow };
}

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const x = createTrace(ctx, { autoRun: true });
    let inited: Promise<void> | undefined;
    const ensure = (p?: URLSearchParams) => (inited ??= x.init(p));
    const nav = (p: string) => ctx.ui.navigate(p);

    // G8.2: `/traces?trace=<id>&ds=<datasource>` is what the "Open trace" correlation record makes; it opens that trace. Anything that is not a trace id is ignored.
    ctx.ui.registerRoute({ path: "/traces", mount: (props) => {
      const q = props.route.query, tid = q.get("trace")?.trim();
      if (tid && TRACE_ID_RE.test(tid)) { const ds = q.get("ds"); queueMicrotask(() => ctx.ui.navigate(`/traces/${encodeURIComponent(tid)}${ds && ds.length <= 128 ? "?ds=" + encodeURIComponent(ds) : ""}`, { replace: true })); }
      void ensure(q).then(() => x.applyLink(q)); return mountApp(props, () => h(SearchPage, { x }));
    } });
    // /traces/<id>?ds=<datasource>: the deep link the Explorer and the agent use
    ctx.ui.registerRoute({ path: "/traces/:id", mount: (props) => { void ensure(props.route.query); return mountApp(props, () => h(TracePage, { x, id: props.route.params.id ?? "", ds: props.route.query.get("ds") ?? undefined })); } });
    ctx.ui.registerNav({ id: "traces", title: "Traces", route: "/traces", icon: "activity", order: 16 });
    const cmds: Disposable[] = [
      ctx.ui.registerCommand({ id: "nebula.trace.open", title: "Traces: search", keywords: ["trace", "span", "latency", "opentelemetry", "otel"], run: () => nav("/traces") }),
      ctx.ui.registerCommand({ id: "nebula.trace.services", title: "Traces: service latency and errors", keywords: ["red", "services", "dependencies"], run: () => nav("/traces") }),
    ];

    // The same operations as agent actions: they appear as ext.nebula.trace.* commands (docs/AUTOMATION.md). All are read-only (`safe`).
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe: true, run: async (i: I) => { await ensure(); return run(i); } });
    const fill = (i: { service?: string; operation?: string; minDurationMs?: number; maxDurationMs?: number; status?: "any" | "error" | "ok"; tags?: string[]; limit?: number }) => {
      x.setForm({ service: i.service ?? "", operation: i.operation ?? "", minMs: i.minDurationMs === undefined ? "" : String(i.minDurationMs), maxMs: i.maxDurationMs === undefined ? "" : String(i.maxDurationMs),
        status: i.status ?? "any", tags: (i.tags ?? []).join("\n"), limit: String(i.limit ?? 25) });
    };
    const filterSchema = { service: str(256), operation: str(512), minDurationMs: num, maxDurationMs: num, status: { type: "string", enum: ["any", "error", "ok"] }, tags: { type: "array", maxItems: 8, items: str(300) }, limit: { type: "integer", minimum: 1, maximum: 200 } };
    const byIdOrName = (v: string) => x.get().datasources.find((d) => d.id === v || d.name === v);
    const disp = [
      act<{ datasource: string }>("set-datasource", "Choose the datasource (id or name; OpenSearch or ClickHouse).", { required: ["datasource"], properties: { datasource: str(200) } }, (i) => { const d = byIdOrName(i.datasource); if (!d) throw new Error(`unknown datasource ${i.datasource}`); x.setDatasource(d.id); return x.summary(); }),
      act<{ linked: boolean }>("set-range-link", "Follow the shared time range (true) or keep an own range (false).", { required: ["linked"], properties: { linked: { type: "boolean" } } }, (i) => { x.setLinked(i.linked); return x.summary(); }),
      act<{ from: string; to: string }>("set-range", "Set the time range, for example now-15m to now, or two RFC 3339 times.", { required: ["from", "to"], properties: { from: str(64), to: str(64) } }, (i) => { x.setRange(i); return x.summary(); }),
      act<Parameters<typeof fill>[0]>("search", "Search traces. Filters: service, operation, min/max duration in ms, status (any, error, ok), tags as key=value strings. Returns the list of traces, newest first.", { properties: filterSchema }, async (i) => { fill(i); await x.search(); return x.summary(); }),
      act<{ traceId: string; datasource?: string }>("open-trace", "Open a trace by id (navigates to /traces/<id>) and return its description: duration, error spans, critical path, slowest spans.", { required: ["traceId"], properties: { traceId: str(64), datasource: str(200) } }, async (i) => {
        if (!TRACE_ID_RE.test(i.traceId)) throw new Error("not a trace id");
        await x.loadTrace(i.traceId, i.datasource); nav(`/traces/${encodeURIComponent(i.traceId)}?ds=${encodeURIComponent(x.get().dsId)}`); return describeTrace(x);
      }),
      act<{ spanId: string }>("select-span", "Select a span of the open trace to see its detail (opens collapsed parents).", { required: ["spanId"], properties: { spanId: str(64) } }, (i) => { x.selectSpan(i.spanId); return x.summary(); }),
      act<{ spanId: string; open?: boolean }>("toggle-span", "Collapse or expand the subtree under a span of the open trace.", { required: ["spanId"], properties: { spanId: str(64), open: { type: "boolean" } } }, (i) => { x.toggle(i.spanId, i.open); return x.summary(); }),
      act("expand-all", "Expand every span of the open trace.", {}, () => { x.expandAll(); return x.summary(); }),
      act("collapse-all", "Collapse every span that has children.", {}, () => { x.collapseAll(); return x.summary(); }),
      act<{ spanOnly?: boolean }>("load-logs", "Load the log lines linked to the open trace (or only to the selected span).", { properties: { spanOnly: { type: "boolean" } } }, async (i) => { await x.loadLogs(i.spanOnly === true); const l = x.get().trace.logs; return { phase: l.phase, error: l.error || undefined, lines: l.rows.length, first: l.rows.slice(0, 5).map((r) => ({ service: r.service, severity: r.severity, body: r.body.slice(0, 200) })), explorerLink: l.link }; }),
      act("load-services", "Load rate, error rate and latency per service for the time range (server spans).", {}, async () => { await x.loadRed(); return x.summary(); }),
      act("load-dependencies", "Load the service dependency list (who calls whom) from the latest spans of the time range.", {}, async () => { await x.loadDeps(); return x.summary(); }),
      act("get-state", "Describe the Traces page: datasource, range, last search, open trace, services and dependencies.", {}, () => ({ ...x.summary(), datasources: x.get().datasources.map((d) => ({ id: d.id, name: d.name, type: d.type })) })),
    ];

    let ctxD: { dispose(): void } | undefined;
    const off = x.subscribe(() => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("trace", x.brief()); });

    // Agent extension points (M2g): a tool pair, a context provider, a renderer and a slash command. A host without them just skips this part.
    const a = ctx.agent, ad: Disposable[] = [];
    if (a.apiVersion && a.registerTool) {
      ad.push(a.registerTool({
        name: "find_traces", description: "Search traces by service, operation, duration range, status and time range.", readOnly: true,
        inputSchema: { type: "object", properties: { service: str(256), operation: str(512), minDurationMs: num, maxDurationMs: num, status: { type: "string", enum: ["any", "error", "ok"] }, from: str(64), to: str(64), limit: { type: "integer", minimum: 1, maximum: 50 } } },
        async handler(i: Parameters<typeof fill>[0] & { from?: string; to?: string }) { await ensure(); if (i.from && i.to) x.setRange({ from: i.from, to: i.to }); fill(i); await x.search(); const s = x.get().search; return { status: s.phase, error: s.error || undefined, traces: s.rows.slice(0, i.limit ?? 25).map((r) => ({ traceId: r.traceId, start: new Date(r.startMs).toISOString(), durationMs: r.durationMs, spans: r.spans, errors: r.errors, root: `${r.rootService} ${r.rootOperation}`.trim() })) }; },
      }));
      ad.push(a.registerTool!({
        name: "get_trace", description: "Load one trace by id and describe it.", readOnly: true,
        inputSchema: { type: "object", required: ["traceId"], properties: { traceId: str(64), datasource: str(200) } },
        async handler(i: { traceId: string; datasource?: string }) { await ensure(); await x.loadTrace(i.traceId, i.datasource); return describeTrace(x); },
      }));
      ad.push(a.registerContextProvider!({ id: "trace_state", description: "The trace search, the open trace and the selected span.", provide: () => x.brief() }));
      ad.push(a.registerRenderer!({
        id: "waterfall", description: "The span waterfall of one trace.",
        propsSchema: { type: "object", required: ["traceId"], properties: { traceId: str(64), datasource: str(200) } },
        mount: (p: MountProps & { props: { traceId: string; datasource?: string } }) => mountWaterfall(ctx, p),
      }));
      ad.push(a.registerSlashCommand!({ name: "trace", description: "Open a trace by id: /trace <trace id>.", run: (args) => { const id = args.trim().split(/\s+/)[0] ?? ""; if (!TRACE_ID_RE.test(id)) return "Usage: /trace <trace id> (hex, 8 to 64 characters)."; nav(`/traces/${encodeURIComponent(id)}`); return `Opening trace ${id}.`; } }));
    }
    return { dispose() { off(); ctxD?.dispose(); [...cmds, ...disp, ...ad].forEach((d) => d.dispose()); x.dispose(); } };
  },
});

// The waterfall as an agent message block: it has its own store, so it does not disturb the Traces page.
function mountWaterfall(ctx: ExtensionContext, p: MountProps & { props: { traceId: string; datasource?: string } }): Disposable {
  const x = createTrace(ctx);
  const m = mountApp(p, () => h(Block, { x, id: p.props.traceId, ds: p.props.datasource }));
  return { dispose() { m.dispose(); x.dispose(); } };
}
function Block({ x, id, ds }: { x: TraceStore; id: string; ds?: string }) {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); void x.init().then(() => x.loadTrace(id, ds)); return off; }, [x, id, ds]);
  const t = x.get().trace;
  if (t.phase === "error") return h("p", { class: "nb-error", role: "alert" }, t.error);
  if (t.phase !== "ok") return h("p", { class: "nb-hint", role: "status" }, "Loading trace...");
  return h(Waterfall, { x, rows: x.rows() });
}
