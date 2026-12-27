import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { useHelp } from "../../../_shared/src/help-link";
import { mountApp } from "../../../_shared/src/mount";
import { MetricsApp } from "./app";
import { ChartBlock, type ChartProps } from "./ChartBlock";
import { promqlTool, summaryText, type ToolInput } from "./agent";
import { createMetrics } from "./store";
import { isAgg, isFn, isOp, type Builder } from "./builder";

const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const x = createMetrics(ctx, { autoRun: true });
    let inited: Promise<void> | undefined;
    const ensure = () => (inited ??= x.init());

    ctx.ui.registerRoute({ path: "/metrics", mount: (props) => { const first = !inited; inited ??= x.init(props.route.query); if (!first && props.route.query.has("q")) void inited.then(() => x.init(props.route.query)); return mountApp(props, () => h(MetricsApp, { x, navigate: (p: string) => ctx.ui.navigate(p, { replace: true }), go: (p: string) => ctx.ui.navigate(p) })); } });
    ctx.ui.registerNav({ id: "metrics", title: "Metrics", route: "/metrics", icon: "chart-line", order: 16 });
    ctx.ui.registerCommand({ id: "nebula.metrics.open", title: "Metrics: open", keywords: ["prometheus", "promql", "chart", "query", "time series"], run: () => ctx.ui.navigate("/metrics") });

    // What the agent sees: where the user is and how the last run went (series are summarised, never sent whole).
    let ctxD: { dispose(): void } | undefined;
    const off = x.subscribe(() => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("metrics", x.summary()); });

    // The page's operations as agent actions, so they appear as ext.nebula.metrics.* commands (docs/AUTOMATION.md). Read-only ones are `safe`;
    // saving and deleting are confirmed by a person. No input carries a credential: datasource credentials stay in the vault.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = true) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => { await ensure(); return run(i); } });
    const qid = { type: "string", pattern: "^[A-F]$" };
    const disp = [
      act<{ text: string; id?: string }>("set-query", "Set the PromQL text of a query (A by default).", { required: ["text"], properties: { text: { type: "string", maxLength: 65536 }, id: qid } }, (i) => { x.setText(i.id ?? "A", i.text); return x.summary(); }),
      act<{ text?: string }>("add-query", "Add another query (B, C, ...) with optional PromQL text; its series share the chart.", { properties: { text: { type: "string", maxLength: 65536 } } }, (i) => { const id = x.addQuery(i.text ?? ""); return { id, ...x.summary() }; }),
      act<{ id: string }>("remove-query", "Remove a query; later queries are renamed so the ids stay A, B, C.", { required: ["id"], properties: { id: qid } }, (i) => { x.removeQuery(i.id); return x.summary(); }),
      act<{ datasource: string }>("set-datasource", "Select the Prometheus datasource by id or name.", { required: ["datasource"], properties: { datasource: str(200) } }, async (i) => {
        const d = x.get().datasources.find((v) => v.id === i.datasource || v.name === i.datasource); if (!d) throw new Error(`unknown datasource ${i.datasource}`); await x.setDatasource(d.id); return x.summary();
      }),
      act<{ queryMode?: "builder" | "promql"; template?: string; metric?: string; fn?: string; agg?: string; by?: string[]; filters?: { label: string; op?: string; value: string }[] }>("set-builder", "Build query A: template (request-rate, latency-p95, cpu, memory, targets-up) or metric, fn, agg, by, filters; queryMode builder or promql.",
        { properties: { queryMode: { enum: ["builder", "promql"] }, template: str(40), metric: str(200), fn: { enum: ["rate", "increase", "value", "p50", "p95", "p99"] }, agg: { enum: ["", "sum", "avg", "max", "min"] }, by: { type: "array", maxItems: 6, items: str(128) },
          filters: { type: "array", maxItems: 8, items: { type: "object", additionalProperties: false, required: ["label", "value"], properties: { label: str(128), op: { enum: ["=", "!=", "=~", "!~"] }, value: { type: "string", maxLength: 500 } } } } } }, (i) => {
          if (i.queryMode === "promql") { x.setQueryMode("promql"); return x.summary(); }
          if (i.template !== undefined) { const t = x.templates(), f = t.find((v) => v.id === i.template); if (!f) throw new Error(`no template ${i.template}; have ${t.map((v) => v.id).join(", ")}`); x.setBuilder(f.builder); return x.summary(); }
          if (i.queryMode === "builder") x.setQueryMode("builder");
          const p: Partial<Builder> = {};
          if (i.metric !== undefined) p.metric = i.metric;
          if (i.fn !== undefined) { if (!isFn(i.fn)) throw new Error("unknown fn " + i.fn); p.fn = i.fn; }
          if (i.agg !== undefined) { if (!isAgg(i.agg)) throw new Error("unknown agg " + i.agg); p.agg = i.agg; }
          if (i.by) p.by = i.by;
          if (i.filters) p.filters = i.filters.map((f) => { const op = f.op ?? "="; if (!isOp(op)) throw new Error("unknown comparison " + op); return { label: f.label, op, value: f.value }; });
          if (Object.keys(p).length) x.patchBuilder(p);
          return x.summary();
        }),
      act<{ mode: "range" | "instant" }>("set-mode", "Range (chart over time) or instant (latest value per series).", { required: ["mode"], properties: { mode: { enum: ["range", "instant"] } } }, (i) => { x.setMode(i.mode); return x.summary(); }),
      act<{ from: string; to: string; linked?: boolean }>("set-range", "Set the time range (now-6h to now, or RFC 3339). linked false keeps an own range, true follows the shared one.", { required: ["from", "to"], properties: { from: str(64), to: str(64), linked: { type: "boolean" } } }, (i) => { if (i.linked !== undefined) x.setLinked(i.linked); x.setRange({ from: i.from, to: i.to }); return x.summary(); }),
      act<{ step: string }>("set-step", "Set the resolution (30s, 1m, 5m) or an empty string for automatic.", { required: ["step"], properties: { step: { type: "string", maxLength: 16 } } }, (i) => { x.setStep(i.step); return x.summary(); }),
      act<{ unit: string }>("set-unit", "Unit for values: empty (auto), short, percent, percentunit, s, ms, bytes or reqps.", { required: ["unit"], properties: { unit: { type: "string", maxLength: 24 } } }, (i) => { x.setUnit(i.unit); return x.summary(); }),
      act("run", "Run all queries over the current range and return a summary: series with points, min, max, last and average.", {}, async () => { await x.run(); return x.summary(); }),
      act<{ from: string; to: string }>("zoom", "Zoom the chart to a sub range (RFC 3339 or epoch ms) and run again, as a drag on the chart does.", { required: ["from", "to"], properties: { from: str(64), to: str(64) } }, async (i) => {
        const t = (v: string) => (/^\d+$/.test(v) ? Number(v) : Date.parse(v)); const a = t(i.from), b = t(i.to);
        if (!Number.isFinite(a) || !Number.isFinite(b)) throw new Error("from and to must be RFC 3339 times or epoch milliseconds");
        await x.zoom({ from: a, to: b }); return x.summary();
      }),
      act("reset-zoom", "Go back one zoom level and run again.", {}, async () => { await x.resetZoom(); return x.summary(); }),
      act("get-state", "Describe the page: datasource, queries with diagnostics, mode, range, step, unit and the last result summary.", {}, () => ({ ...x.summary(), datasources: x.get().datasources.map((d) => ({ id: d.id, name: d.name })), metricCount: x.get().metrics.length, saved: x.get().saved.map((s) => ({ id: s.id, name: s.name, owner: s.owner, scope: s.scope })) })),
      act<{ id?: string }>("copy-promql", "The PromQL text of a query (A by default), to use in other tools.", { properties: { id: qid } }, (i) => ({ promql: x.promql(i.id) })),
      act("share-link", "A link that reopens these exact queries (datasource, queries, mode, range, step, unit).", {}, () => ({ link: x.shareLink() })),
      act<{ id: string }>("open-saved", "Load a saved query by id or name.", { required: ["id"], properties: { id: str(200) } }, async (i) => { await x.openSaved(i.id); return x.summary(); }),
      act<{ name: string; shared?: boolean }>("save-query", "Save the current queries under a name. shared saves it for the whole workspace (admins only). The owner is recorded.", { required: ["name"], properties: { name: str(100), shared: { type: "boolean" } } },
        async (i) => ({ saved: (await x.save(i.name, i.shared ? "tenant" : "user")).id }), false),
      act<{ id: string }>("delete-saved", "Delete a saved query by id or name.", { required: ["id"], properties: { id: str(200) } }, async (i) => { await x.deleteSaved(i.id); return { deleted: i.id }; }, false),
    ];

    // Agent extension points (declared in nebula.json under contributes.agent; an older host without them just skips this).
    const a = ctx.agent;
    if (a.apiVersion && a.registerTool) {
      disp.push(
        a.registerTool<ToolInput, unknown>({
          name: "promql_query", readOnly: true,
          description: "Run a read-only PromQL query on a Prometheus datasource and return a summary per series (points, min, max, last, average). Range by default; mode instant gives the latest value of each series.",
          inputSchema: { type: "object", required: ["expr"], additionalProperties: false, properties: { expr: str(8192), datasource: str(200), mode: { enum: ["range", "instant"] }, from: str(64), to: str(64), step: { type: "string", maxLength: 16 } } },
          handler: (input, signal) => promqlTool(ctx, input, signal),
        }),
        a.registerRenderer!<ChartProps>({
          id: "chart", description: "A time series chart. Give `expr` (the chart queries Prometheus itself) or ready `series` with [epoch ms, value] points.",
          propsSchema: { type: "object", additionalProperties: false, properties: { title: { type: "string", maxLength: 120 }, expr: { type: "string", maxLength: 8192 }, datasource: { type: "string", maxLength: 200 }, from: { type: "string", maxLength: 64 }, to: { type: "string", maxLength: 64 }, step: { type: "string", maxLength: 16 }, unit: { type: "string", maxLength: 24 }, kind: { enum: ["line", "area", "bars"] }, series: { type: "array", maxItems: 24 } } },
          mount: (p) => mountApp(p, () => h(ChartBlock, { ctx, p: p.props })),
        }),
        a.registerSlashCommand!({
          name: "promql", description: "Run a PromQL expression and show a summary of the series.",
          run: async (args) => { if (!args.trim()) return "Usage: /promql <expression>"; try { return summaryText(await promqlTool(ctx, { expr: args })); } catch (e) { return "PromQL failed: " + (e instanceof Error ? e.message : String(e)); } },
        }),
      );
    }
    return { dispose() { off(); ctxD?.dispose(); disp.forEach((d) => d.dispose()); x.dispose(); } };
  },
});
