import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { useHelp } from "../../../_shared/src/help-link";
import { mountApp } from "../../../_shared/src/mount";
import { Explorer } from "./app";
import { createExplorer } from "./store";

const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const x = createExplorer(ctx, { autoRun: true });
    let inited: Promise<void> | undefined;
    const ensure = () => (inited ??= x.init());
    const open = () => ctx.ui.navigate("/explorer");

    ctx.ui.registerRoute({ path: "/explorer", mount: (props) => { inited ??= x.init(props.route.query); if (props.route.query.has("q")) void inited.then(() => x.init(props.route.query)); return mountApp(props, () => h(Explorer, { ctx, x, navigate: (p: string) => ctx.ui.navigate(p, { replace: true }), go: (p: string) => ctx.ui.navigate(p) })); } });
    // X21.6: Explorer is the one Explore experience. Old links (/explore, /explore?q=...) land here, query kept.
    ctx.ui.registerRoute({ path: "/explore", mount: (props) => { const qs = props.route.query.toString(); ctx.ui.navigate("/explorer" + (qs ? "?" + qs : ""), { replace: true }); return { dispose() { /* nothing mounted */ } }; } });
    ctx.ui.registerNav({ id: "explorer", title: "Explorer", route: "/explorer", icon: "compass", order: 15 });
    ctx.ui.registerCommand({ id: "nebula.explorer.open", title: "Explorer: open", keywords: ["logs", "search", "ppl", "sql", "query"], run: open });

    // What the agent sees: where the user is and how the last run went (rows are summarised, never sent whole).
    let ctxD: { dispose(): void } | undefined;
    const off = x.subscribe(() => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("explorer", x.summary()); });

    // The same operations as agent actions, so they appear as ext.nebula.explorer.* commands (docs/AUTOMATION.md): scripts, tests and the agent drive the page
    // through them. Read-only ones are `safe`; saving and deleting are confirmed.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = true) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => { await ensure(); return run(i); } });
    const byIdOrName = (v: string) => x.get().datasources.find((d) => d.id === v || d.name === v);
    const disp = [
      act<{ datasource?: string; language?: string; text: string }>("set-query", "Set the query text, and optionally the datasource (id or name) and language (ppl or sql).",
        { required: ["text"], properties: { text: str(65536), datasource: str(200), language: { type: "string", enum: ["ppl", "sql"] } } }, async (i) => {
          if (i.datasource) { const d = byIdOrName(i.datasource); if (!d) throw new Error(`unknown datasource ${i.datasource}`); if (d.id !== x.get().dsId) await x.setDatasource(d.id); }
          if (i.language) x.setLanguage(i.language);
          x.setText(i.text); return x.summary();
        }),
      act<{ mode: string }>("set-mode", "Choose how the text is read: search (plain field:value), ppl, sql, or auto to detect it from the text.", { required: ["mode"], properties: { mode: { type: "string", enum: ["auto", "search", "ppl", "sql"] } } }, (i) => { x.setMode(i.mode === "auto" ? null : (i.mode as "search" | "ppl" | "sql")); return x.summary(); }),
      act<{ view: string }>("set-view", "Show results as an events list or a table.", { required: ["view"], properties: { view: { type: "string", enum: ["events", "table"] } } }, (i) => { x.setView(i.view as "events" | "table"); return x.summary(); }),
      act<{ linked: boolean }>("set-range-link", "Follow the shared time range (true) or keep a range of this page's own (false).", { required: ["linked"], properties: { linked: { type: "boolean" } } }, (i) => { x.setLinked(i.linked); return x.summary(); }),
      act<{ field: string }>("add-column", "Add a field as a column of the Table view (remembered per data source).", { required: ["field"], properties: { field: str(128) } }, (i) => { x.addColumn(i.field); return { columns: x.tableCols() }; }),
      act<{ from: string; to: string }>("set-range", "Set the time range (shared with other pages while linked), for example now-15m to now, or two RFC 3339 times.", { required: ["from", "to"], properties: { from: str(64), to: str(64) } }, (i) => { x.setRange(i); return x.summary(); }),
      act<{ field: string }>("set-time-field", "Set the time field a PPL query is filtered on.", { required: ["field"], properties: { field: str(128) } }, (i) => { x.setTimeField(i.field); return x.summary(); }),
      act("run", "Run the current query over the current time range and return a summary of the result (row counts, fields, histogram, first row).", {}, async () => { await x.run(); return x.summary(); }),
      act("get-state", "Describe the Explorer: datasource, language, query, range, last result summary and diagnostics.", {}, () => ({ ...x.summary(), datasources: x.get().datasources.map((d) => ({ id: d.id, name: d.name, type: d.type })), languages: x.langsOf(x.ds()) })),
      act<{ index: number }>("toggle-row", "Expand or collapse a result row (0-based) to see its JSON document.", { required: ["index"], properties: { index: { type: "integer", minimum: 0, maximum: 100000 } } }, (i) => { x.toggleRow(i.index); return x.summary(); }),
      act<{ field: string; value: string; exclude?: boolean }>("add-filter", "Add field = value (or != with exclude) to a PPL search, as the field sidebar does.",
        { required: ["field", "value"], properties: { field: str(128), value: { type: "string", maxLength: 1000 }, exclude: { type: "boolean" } } }, (i) => { x.addFilter(i.field, i.value, i.exclude === true); return x.summary(); }),
      act("share-link", "A link that reopens this exact query (datasource, language, text, range).", {}, () => ({ link: x.shareLink() })),
      act<{ id: string }>("open-saved", "Load a saved query by id or name.", { required: ["id"], properties: { id: str(200) } }, async (i) => {
        const q = x.get().saved.find((s) => s.id === i.id || s.name === i.id); if (!q) throw new Error(`no saved query ${i.id}`); await x.openSaved(q.id); return x.summary();
      }),
      act<{ name: string; shared?: boolean }>("save-query", "Save the current query under a name. shared saves it for the whole workspace (admins only).", { required: ["name"], properties: { name: str(100), shared: { type: "boolean" } } },
        async (i) => ({ saved: (await x.save(i.name, i.shared ? "tenant" : "user")).id }), false),
      act<{ id: string }>("delete-saved", "Delete a saved query by id.", { required: ["id"], properties: { id: str(200) } }, async (i) => { await x.deleteSaved(i.id); return { deleted: i.id }; }, false),
    ];
    return { dispose() { off(); ctxD?.dispose(); disp.forEach((d) => d.dispose()); x.dispose(); } };
  },
});
