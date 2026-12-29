import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { useHelp } from "../../../_shared/src/help-link";
import { mountApp } from "../../../_shared/src/mount";
import { Migrate } from "./app";
import { createStore } from "./store";

const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const x = createStore(ctx);
    let inited: Promise<void> | undefined;
    const ensure = () => (inited ??= x.init());

    ctx.ui.registerRoute({ path: "/migrate", mount: (props) => { void ensure().then(() => x.applyQuery()); return mountApp(props, () => h(Migrate, { x })); } });
    ctx.ui.registerNav({ id: "migrate", title: "Migration", route: "/migrate", icon: "arrow-right-left", order: 85, section: "Admin" });
    ctx.ui.registerCommand({ id: "nebula.migrate.open", title: "Migration: open", keywords: ["splunk", "import", "move", "opentelemetry", "grafana", "dashboards", "convert"], run: () => ctx.ui.navigate("/migrate") });

    // What the agent sees: names, counts, states. Never credentials and never a pasted export.
    let ctxD: { dispose(): void } | undefined;
    const off = x.subscribe(() => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("migrate", x.summary()); });

    // The page as commands (ext.nebula.migrate.*, docs/AUTOMATION.md). Nothing here accepts a credential: a new connection that needs
    // one is typed into the page itself. Run and cancel are not safe: the shell asks the person, and the API demands confirm:true.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = true) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => { await ensure(); return run(i); } });
    const endpoint = (w: "source" | "sink", e: { type?: string; datasource?: string; config?: Record<string, string> }) => {
      if (e.type) x.setType(w, e.type);
      if (e.datasource) {
        const d = x.get().datasources.find((o) => o.id === e.datasource || o.name === e.datasource);
        if (!d) throw new Error(`unknown datasource ${e.datasource}`);
        if (!e.type) x.setType(w, d.type);
        x.setMode(w, "datasource"); x.setDatasource(w, d.id);
      } else if (e.config) { x.setMode(w, "new"); for (const [k, v] of Object.entries(e.config)) x.setConfig(w, k, String(v)); }
    };
    const ep = { type: "object", additionalProperties: false, properties: { type: str(63), datasource: str(200), config: { type: "object", additionalProperties: { type: "string", maxLength: 2048 } } } };
    const disp = [
      act("get-state", "Describe the Migration page: the migrations with their state, the open migration (plan, progress, verification), the form, the installed source and target types, importers and data sources.", {}, () => x.summary()),
      act<{ name: string; scope?: { data?: boolean; queries?: boolean; dashboards?: boolean }; source?: Record<string, unknown>; sink?: Record<string, unknown>; range?: string; from?: string; to?: string; names?: string[] }>("define",
        "Start a new migration and fill its form: a name, what to move (data, queries, dashboards), the source and the target (each a data source id or name, or a type with non secret config such as the base URL), a time range (24h, 7d, 30d, all, or from and to in UTC) and optional index names. Credentials cannot be given here: use a data source, or ask the person to type them into the page. Does not contact anything.",
        { required: ["name"], properties: { name: str(120), scope: { type: "object", additionalProperties: false, properties: { data: { type: "boolean" }, queries: { type: "boolean" }, dashboards: { type: "boolean" } } }, source: ep, sink: ep, range: { type: "string", enum: ["24h", "7d", "30d", "all"] }, from: str(64), to: str(64), names: { type: "array", maxItems: 100, items: str(256) } } },
        (i) => {
          x.newMigration(); x.setName(i.name);
          for (const k of ["data", "queries", "dashboards"] as const) if (i.scope && i.scope[k] !== undefined) x.setScope(k, i.scope[k]!);
          if (i.scope && !i.scope.data && i.scope.data !== undefined) x.setScope("data", false);
          if (i.source) endpoint("source", i.source as never);
          if (i.sink) endpoint("sink", i.sink as never);
          if (i.from || i.to) x.setTimes(i.from ?? "", i.to ?? ""); else if (i.range) x.setRange(i.range as never);
          if (i.names) x.setNames(i.names.join(","));
          x.setStep(2);
          return x.summary();
        }),
      act("create", "Save the migration form as a migration (nothing is contacted yet) and continue to the plan step. Writes a saved migration, so a person confirms.", {}, async () => { await x.create(); return x.summary(); }, false),
      act<{ migration: string }>("open", "Open an existing migration by id or name.", { required: ["migration"], properties: { migration: str(200) } }, (i) => { x.openJob(i.migration); return x.summary(); }),
      act("plan", "Dry run of the open migration: connect, discover streams, estimate volume and windows, check the target. Writes nothing.", {}, async () => { await x.plan(); return x.summary(); }),
      act("run", "Start the open migration, or resume it from its saved progress. Writes into the target; runs in the background (poll status). Needs a person to confirm.", {}, async () => { await x.run(); return x.summary(); }, false),
      act("pause", "Pause the running migration after saving its progress. Run resumes it.", {}, async () => { await x.pause(); return x.summary(); }, false),
      act("cancel", "Cancel the open migration for good and discard its progress. Data already written stays. Needs a person to confirm.", {}, async () => { await x.cancel(); return x.summary(); }, false),
      act<{ sample?: number }>("verify", "Verify the open migration: compare counts and a sample of records between source and target. Reads only.", { properties: { sample: { type: "integer", minimum: 1, maximum: 200 } } }, async (i) => { await x.verify(i.sample); return x.summary(); }),
      act("status", "Reload and return the open migration with its progress, verification and errors.", {}, async () => { await x.reload(); await x.refreshList(); return x.summary(); }),
      act("report", "Return the report of the open migration (what was asked, what moved, verification, conversions). It contains no credentials.", {}, async () => x.report()),
      act<{ from: string; to: string; text: string }>("translate-query", "Convert one query between languages (for example spl to ppl) and return the text with a fidelity report.", { required: ["from", "to", "text"], properties: { from: str(32), to: str(32), text: str(65536) } },
        async (i) => { x.openTool("queries"); x.tq({ from: i.from, to: i.to, text: i.text }); const r = await x.translate(); return { text: r.text, status: r.status, report: r.report.items ?? [] }; }),
    ];
    return { dispose() { off(); ctxD?.dispose(); disp.forEach((d) => d.dispose()); x.dispose(); } };
  },
});
