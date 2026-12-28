import { defineExtension, type ExtensionContext } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { SampleData } from "./app";
import { createStore } from "./store";
import { TEMPLATES, TEMPLATE_POINT, bindTemplate, bindsFrom, needsOf, validateTemplate } from "./templates";
import { useHelp } from "../../../_shared/src/help-link";

const logs0 = (t: { datasetKinds: readonly string[] }) => t.datasetKinds.includes("otel-logs");
/** Asks the data source for the first metric query of the template (a short window). Returns "" when it answers, else a sentence naming the metric. */
async function probeMetric(ctx: ExtensionContext, t: { id: string; file: unknown }, b: ReturnType<typeof bindsFrom>): Promise<string> {
  try {
    const bound = bindTemplate(t.file, b).dashboard as { panels?: { queries?: { datasourceId?: string; query?: { expr?: string } }[] }[] };
    for (const p of bound.panels ?? []) for (const q of p.queries ?? []) {
      if (!q.datasourceId || typeof q.query?.expr !== "string") continue;
      const metric = /[A-Za-z_:][A-Za-z0-9_:]*/.exec(q.query.expr.replace(/\{[^}]*\}|\[[^\]]*\]|"[^"]*"/g, " ").replace(/\b(avg|sum|min|max|count|rate|irate|increase|histogram_quantile|by|without|on|ignoring|and|or|unless|group_left|group_right|label_replace|clamp_min|clamp_max|abs|sort_desc|topk|bottomk|time|vector|scalar|predict_linear|deriv|delta|round|ceil|floor)\b|[0-9.]+/g, " "))?.[0] ?? "the first metric";
      try { await ctx.data.query(q.datasourceId, { query: q.query, timeRange: { from: "now-5m", to: "now" }, maxRows: 1 }); return ""; }
      catch (e) { return `Not found: ${metric}. The data source did not accept the first query of this template (${String((e as Error)?.message ?? e).slice(0, 120)}). Install or refresh the sample data.`; }
    }
  } catch { /* a probe that cannot run says nothing: the panels show their own errors */ }
  return "";
}

const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const x = createStore(ctx);
    let inited: Promise<void> | undefined;
    const ensure = () => (inited ??= x.init());

    ctx.ui.registerRoute({ path: "/sample-data", mount: (props) => { void ensure(); return mountApp(props, () => h(SampleData, { x })); } });
    ctx.ui.registerNav({ id: "sample-data", title: "Sample data", route: "/sample-data", icon: "flask", order: 80, section: "Admin" });
    ctx.ui.registerCommand({ id: "nebula.sample-data.open", title: "Sample data: open", keywords: ["demo", "example", "opentelemetry", "install", "otel"], run: () => ctx.ui.navigate("/sample-data") });

    // X28.7: the ready-made dashboards. The Dashboards page receives them through the dashboards.template point (declared in nebula.json);
    // here only the functions JSON cannot carry are attached. load() returns the file with the names of the installed sample data filled in
    // (symbolic until then, which is what the preview shows), ready() says whether there is data for it.
    const tplDisp: { dispose(): void }[] = [];
    for (const t of TEMPLATES) {
      try {
        tplDisp.push(ctx.points.contribute(TEMPLATE_POINT, t.id, {
          async load() {
            if (x.get().isAdmin) { await ensure(); await x.refreshStatus(); }
            const bad = validateTemplate(t.file);
            if (bad.length) throw new Error(`The template ${t.id} is not valid: ${bad[0]}`);
            return bindTemplate(t.file, bindsFrom(x.get().installs, x.get().catalog)).dashboard;
          },
          async ready() {
            if (!x.get().isAdmin) return { ready: false, reason: "An administrator installs the sample data first; the dashboards then appear here for everyone." };
            await ensure(); await x.refreshStatus();
            const s = x.get();
            const b = bindsFrom(s.installs, s.catalog), ok = t.datasetKinds.includes("otel-logs") ? !!b.logs : !!b.metrics;
            if (ok) {
              // X25.62: the install state says the data was written, not that this template's metrics are there (another prefix, a different Prometheus). One query of the first panel is asked before the card says "ready".
              const bad = logs0(t) ? "" : await probeMetric(ctx, t, b);
              return bad ? { ready: false, reason: bad } : { ready: true };
            }
            // X25.47: the source the template needs is preselected (Prometheus for metrics, OpenSearch for logs) and the install runs in a dialog on the Dashboards page.
            const logs = t.datasetKinds.includes("otel-logs"), type = logs ? "opensearch" : "prometheus";
            const sources = s.datasources.filter((d) => d.type === type).map((d) => ({ id: d.id, name: d.name }));
            if (!sources.length) return { ready: false, reason: `Needs ${needsOf(t)}, and there is no ${logs ? "OpenSearch" : "Prometheus"} data source yet.`, action: { label: `Add a ${logs ? "OpenSearch" : "Prometheus"} data source`, route: "/settings/datasources" } };
            return { ready: false, reason: `Needs ${needsOf(t)}. Install it first.`, action: { label: "Install sample data", route: "/sample-data", install: { what: needsOf(t), sources, run: (id: string) => x.installInto(id, [logs ? "logs" : "metrics"]) } } };
          },
        }));
      } catch (e) { ctx.log.warn("sample-data: could not attach a template", { template: t.id, error: String((e as Error)?.message ?? e) }); }
    }

    // What the agent sees: names, counts, states. Never credentials.
    let ctxD: { dispose(): void } | undefined;
    const off = x.subscribe(() => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("sample-data", x.summary()); });

    // The page as commands (ext.nebula.sample-data.*, docs/AUTOMATION.md). Read-only ones are safe. Install, refresh, remove and
    // stop-tracking are not: the shell asks the person, and the API additionally demands confirm:true and the admin scope.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = true) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => { await ensure(); return run(i); } });
    const disp = [
      act("get-state", "Describe the Sample data page: selected datasource, datasets, size, mode, seed, options, the last preview, and the installs with their state, seed, window and targets.", {}, () => ({ ...x.summary(), datasources: x.get().datasources.map((d) => ({ id: d.id, name: d.name, type: d.type })) })),
      act<{ datasource: string }>("select-datasource", "Choose the datasource that receives the sample data (id or name). Only OpenSearch, ClickHouse and Prometheus datasources are offered.", { required: ["datasource"], properties: { datasource: str(200) } }, (i) => { x.select(i.datasource); return x.summary(); }),
      act<{ datasets?: string[]; preset?: string; mode?: string; seed?: string; options?: Record<string, string>; writeDatasource?: string }>("configure",
        "Set what to install: datasets (logs, traces, metrics), preset (small or medium), mode (deterministic: fixed seed, identical data every run; random: new seed every run), an optional seed (empty clears it; in random mode it replays a run), per type options (namespace for OpenSearch, database for ClickHouse, prefix for Prometheus) and an optional write datasource.",
        { properties: { datasets: { type: "array", items: { type: "string", enum: ["logs", "traces", "metrics"] }, maxItems: 3 }, preset: { type: "string", enum: ["small", "medium"] }, mode: { type: "string", enum: ["deterministic", "random"] }, seed: { type: "string", maxLength: 18 }, options: { type: "object" }, writeDatasource: { type: "string", maxLength: 200 } } },
        (i) => {
          if (i.datasets) x.setDatasets(i.datasets);
          if (i.preset) x.setPreset(i.preset);
          if (i.mode) x.setMode(i.mode);
          if (i.seed !== undefined) x.setSeed(i.seed);
          for (const [k, v] of Object.entries(i.options ?? {})) x.setOption(k, String(v));
          if (i.writeDatasource !== undefined) x.setWrite(i.writeDatasource ? x.get().datasources.find((d) => d.id === i.writeDatasource || d.name === i.writeDatasource)?.id ?? i.writeDatasource : "");
          return x.summary();
        }),
      act("preview", "Show what an install would create in the selected datasource (target names, row counts, whether anything collides with existing data). Writes nothing.", {}, async () => { await x.preview(); return x.summary(); }),
      act("install", "Install the configured sample data into the selected datasource, or refresh it when already installed (new time window; a new seed in random mode). Runs as a background job: poll get-state or status. Needs a person to confirm.", {}, async () => { await x.install(); return x.summary(); }, false),
      act("status", "Reload and return the installs with state, progress, seed, window and the exact targets created.", {}, async () => { await x.refreshStatus(); return x.summary(); }),
      act<{ datasource: string; forget?: boolean }>("remove", "Delete exactly the sample objects an install created in this datasource (forget: only stop tracking, for stores that cannot delete). Needs a person to confirm.", { required: ["datasource"], properties: { datasource: str(200), forget: { type: "boolean" } } },
        async (i) => { const d = x.get().datasources.find((o) => o.id === i.datasource || o.name === i.datasource); await x.remove(d?.id ?? i.datasource, i.forget === true); return x.summary(); }, false),
    ];
    return { dispose() { tplDisp.forEach((d) => d.dispose()); off(); ctxD?.dispose(); disp.forEach((d) => d.dispose()); x.dispose(); } };
  },
});
