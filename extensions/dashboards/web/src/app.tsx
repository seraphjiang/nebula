import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ComponentChildren } from "preact";
import type { ExtensionContext, QueryResult } from "@nebula/sdk";
import { Alert, Badge, Button, Checkbox, Dialog, EmptyState, Icon, Input, PageHeader, Select, Skeleton } from "@nebula/ui";
import { packName, typeName } from "@nebula/ui/viz";
import { DataToolbar, ErrorState, RangePicker, RowMenu, ToolbarGroup } from "@nebula/ui/data";
import { Grid } from "./grid";
import { languageOf } from "../../../_shared/src/panel-query";
import { runPanelQuery, runVariableOptions } from "./run";
import { PanelDialog, VariablesDialog } from "./panel-editor";
import { PanelViz, resolveType } from "./viz-adapter";
import { Templates, Thumb, type Tpl } from "./templates";
import { ShareDialog, readAccess, type Access } from "./share";
import { DEFAULT_RANGE, rangeError, rangeLabel, type Range } from "../../../_shared/src/timerange";
import { errText, useDatasources } from "../../../_shared/src/hooks";
import { ago } from "../../../_shared/src/ago";
import { canRetry, humanError, plain } from "../../../_shared/src/plain";
import { ErrDetails, FriendlyError } from "../../../_shared/src/errdetails";
import { startingQuery } from "../../../_shared/src/schema";
import { COLS, DASH_PREFIX, addPanel, layoutHeight, newId } from "../../../_shared/src/models";
import {
  LEGACY_VIZ, TEMPLATE_POINT, bindDatasources, datasourceChoices, editOwn, expandRepeats, exportDashboardV2, fromTemplate, importDashboardV2, neededTypes, neededVersion, repeatNoteText, requiresOf, resolveVariables, upgradeDashboard, variablesUsed,
  parseV2, type DashboardV2, type PanelV2, type TemplateContribution, type TemplateImpl, type TemplateReadiness, type Variable,
} from "../../../_shared/src/panel-model";

/** Where a dashboard lives: `user` (personal) or `tenant` (shared template everyone in the workspace sees). Not part of the saved document. */
type Scope = "user" | "tenant";
type Saved = DashboardV2 & { scope: Scope; provisioned?: boolean };
const isAdmin = (ctx: ExtensionContext) => !!ctx.user?.scopes?.includes("admin") || !!ctx.user?.roles?.includes("admin");

export function Dashboards({ ctx, id }: { ctx: ExtensionContext; id?: string }) {
  return id ? <DashboardView ctx={ctx} id={id} /> : <DashboardList ctx={ctx} />;
}

// ---------------------------------------------------------------- list
function DashboardList({ ctx }: { ctx: ExtensionContext }) {
  const [items, setItems] = useState<Saved[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [err, setErr] = useState("");
  const [filter, setFilter] = useState("");
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [imp, setImp] = useState(false);
  const [text, setText] = useState("");
  const [impErrs, setImpErrs] = useState<string[]>([]);
  const [del, setDel] = useState<Saved | null>(null);
  const [sharing, setSharing] = useState<Saved | null>(null);
  const [shared, setShared] = useState(false);
  const [templates, setTemplates] = useState<Tpl[]>([]);
  const [busy, setBusy] = useState(false);
  const ds = useDatasources(ctx);
  // Importers other extensions contribute to dashboards.importer (nebula.migrate: Grafana, OpenSearch Dashboards, Splunk): one button each.
  const [importers, setImporters] = useState<{ id: string; label: string; route: string }[]>([]);
  useEffect(() => {
    const seen = new Map<string, { id: string; label: string; route: string }>();
    let d: { dispose(): void } | undefined;
    try {
      d = ctx.points.provide<{ id: string; label: string; route: string }>("dashboards.importer", {
        onContribution(c) { seen.set(c.extension + "#" + c.key, c.data); setImporters([...seen.values()]); return { dispose: () => { seen.delete(c.extension + "#" + c.key); setImporters([...seen.values()]); } }; },
      });
    } catch { /* a host without extension points: only the JSON import is offered */ }
    return () => d?.dispose();
  }, [ctx]);
  // Templates other extensions contribute to dashboards.template (sample data ships RED, logs overview, host and process).
  useEffect(() => {
    const seen = new Map<string, { c: TemplateContribution; impl?: TemplateImpl; ext: string }>();
    const flush = () => setTemplates([...seen.values()]);
    let d: { dispose(): void } | undefined;
    try {
      d = ctx.points.provide<TemplateContribution>(TEMPLATE_POINT, {
        onContribution(c) {
          const k = c.extension + "#" + c.key;
          seen.set(k, { c: c.data as TemplateContribution, ext: c.extension }); flush();
          void c.whenImpl().then((impl) => { const e = seen.get(k); if (e) { seen.set(k, { ...e, impl: impl as TemplateImpl }); flush(); } }, () => {});
          return { dispose: () => { seen.delete(k); flush(); } };
        },
        onImplementation(c) { const k = c.extension + "#" + c.key, e = seen.get(k); if (e) { seen.set(k, { ...e, impl: c.impl as TemplateImpl }); flush(); } },
      });
    } catch { /* a host without extension points: no templates */ }
    return () => d?.dispose();
  }, [ctx]);
  const load = useCallback(() => {
    setLoadErr("");
    // Personal dashboards and the workspace's shared ones. A failing shared read must not hide the personal list.
    const read = (scope: Scope) => ctx.storage.list<DashboardV2>(scope, DASH_PREFIX).then((l) => l.map((e) => ({ ...upgradeDashboard(e.value), scope, ...(e.provisioned === true ? { provisioned: true } : {}) }) as Saved));
    return Promise.all([read("user"), read("tenant").catch(() => [] as Saved[])]).then(([a, b]) => setItems([...a, ...b.filter((x) => !a.some((y) => y.id === x.id))].sort((x, y) => x.name.localeCompare(y.name))), (e) => { setLoadErr(errText(e)); setItems([]); });
  }, [ctx]);
  useEffect(() => { void load(); }, [load]);
  // Operator option (docs/SAMPLE-DATA.md, "Dashboards for every workspace"): the tenant key `templates:provision` = {"templates": ["otel-red", ...] | ["*"]} makes an admin's
  // visit create the listed templates once as shared dashboards (`tpl-<id>`, tenant scope) when their data is there, and remove them again when it is gone. Nothing happens without the key.
  useEffect(() => {
    if (items === null || templates.length === 0 || !isAdmin(ctx)) return;
    let off = false;
    void (async () => {
      try {
        // a list by key prefix: a missing key answers an empty list, where a get answers 404 and the console logs it on every visit (P9-16)
        const cfg = (await ctx.storage.list<{ templates?: string[] }>("tenant", "templates:provision")).find((e) => e.key === "templates:provision")?.value;
        const want = cfg?.templates ?? [];
        if (!want.length) return;
        let changed = false;
        for (const t of templates) {
          if (!t.impl || !(want.includes("*") || want.includes(t.c.id))) continue;
          const did = "tpl-" + t.c.id, have = items.find((d) => d.id === did && d.scope === "tenant");
          const ready = t.impl.ready ? (await t.impl.ready().catch(() => ({ ready: false }))).ready : true;
          if (ready && !have) {
            const r = fromTemplate(await t.impl.load());
            if (!r.ok) continue;
            await ctx.storage.set("tenant", DASH_PREFIX + did, { ...r.dashboard, id: did, requires: requiresOf(r.dashboard.panels), provisionedBy: t.ext + "#" + t.c.id });
            changed = true;
          } else if (!ready && have && (have as unknown as { provisionedBy?: string }).provisionedBy === t.ext + "#" + t.c.id) {
            await ctx.storage.delete("tenant", DASH_PREFIX + did); changed = true;
          }
        }
        if (changed && !off) void load();
      } catch { /* the option is best effort: the page works without it */ }
    })();
    return () => { off = true; };
  }, [items === null, templates]); // eslint-disable-line react-hooks/exhaustive-deps
  const save = async (d: DashboardV2, edit: boolean, scope: Scope = "user") => { await ctx.storage.set(scope, DASH_PREFIX + d.id, { ...d, requires: requiresOf(d.panels) }); ctx.ui.navigate("/dashboards/" + d.id + (edit ? "?edit=1" : "")); };
  const create = async () => {
    const nm = name.trim();
    if (!nm) return;
    setBusy(true);
    try { await save({ id: newId(nm), name: nm, timeRange: DEFAULT_RANGE, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: new Date().toISOString() }, true, shared ? "tenant" : "user"); } catch (e) { setErr(errText(e)); setBusy(false); }
  };
  // A starter: one time series panel on the first data source, using that type's own example query. The person lands in edit mode and can change everything.
  const starter = async () => {
    const first = ds.list[0];
    if (!first) return;
    setBusy(true);
    try {
      const info = await ctx.data.datasourceType(first.type);
      const panel: PanelV2 = { id: newId("p"), title: `${first.name} overview`, viz: { type: LEGACY_VIZ.timeseries!, options: {} }, queries: [{ ref: "A", datasourceId: first.id, query: startingQuery(info.querySchema, info.examples) }], x: 0, y: 0, w: 12, h: 4 };
      await save({ id: newId("first dashboard"), name: "My first dashboard", timeRange: DEFAULT_RANGE, panels: [panel], variables: [], requires: requiresOf([panel]), schemaVersion: 2, updatedAt: new Date().toISOString() }, true);
    } catch (e) { setErr(errText(e)); setBusy(false); }
  };
  const doImport = async () => {
    const r = importDashboardV2(text, { freshId: true });
    if (!r.ok) { setImpErrs(r.errors); return; }
    try { await save(r.dashboard, false); } catch (e) { setImpErrs([errText(e)]); }
  };
  const remove = async () => {
    if (!del) return;
    setBusy(true);
    try { await ctx.storage.delete(del.scope, DASH_PREFIX + del.id); setDel(null); await load(); } catch (e) { setErr(errText(e)); } finally { setBusy(false); }
  };
  const shown = useMemo(() => (items ?? []).filter((d) => !filter.trim() || d.name.toLowerCase().includes(filter.trim().toLowerCase())), [items, filter]);
  const exportOne = (d: DashboardV2) => download(d);
  // "Start from a template": build a new personal dashboard from the template file its extension delivers. Types the template needs but the registry lacks are listed, with Install for admins.
  const fromTpl = async (t: { c: TemplateContribution; impl?: TemplateImpl }) => {
    if (!t.impl) return;
    setBusy(true);
    try {
      const r = fromTemplate(await t.impl.load());
      if (!r.ok) { setErr(r.errors.join(" ")); setBusy(false); return; }
      await save(r.dashboard, false);
    } catch (e) { setErr(errText(e)); setBusy(false); }
  };
  const newBtn = <Button data-testid="db-new" onClick={() => { setName(""); setCreating(true); }}><Icon name="plus" size={14} />New dashboard</Button>;
  // X25.9: one Import entry. With only the JSON import it is a plain button; when other extensions contribute importers (Grafana, OpenSearch Dashboards, Splunk) they join it in one menu.
  const openJson = () => { setImp(true); setImpErrs([]); setText(""); };
  const importBtn = importers.length === 0
    ? <Button variant="outline" data-testid="db-import" onClick={openJson}>Import JSON</Button>
    : <RowMenu label="Import a dashboard" text="Import" testId="db-import" items={[
      { id: "json", label: "Nebula JSON file", testId: "db-import-json", onSelect: openJson },
      ...importers.map((i) => ({ id: i.id, label: `From ${i.label}`, testId: `db-import-${i.id}`, onSelect: () => ctx.ui.navigate(i.route) })),
    ]} />;
  return (
    <div class="db db-list" data-testid="dashboards">
      <PageHeader title="Dashboards" description="Grids of query panels that share one time range. Build one from any data source." actions={items?.length ? <>{importBtn}{newBtn}</> : undefined} />
      {err && <Alert tone="danger">{humanError(err).summary}</Alert>}
      {loadErr ? <FriendlyError title="Could not load dashboards" error={loadErr} onRetry={() => void load()} />
        : items === null ? <div class="db-cards" role="status" aria-label="Loading dashboards">{[0, 1, 2].map((i) => <div key={i} class="db-card db-card-skel"><Skeleton height="52px" /><Skeleton lines={2} /></div>)}</div>
        : items.length === 0 ? (
          <><EmptyState icon="grid" title="Build your first dashboard"
            description="A dashboard is a grid of panels. Each panel runs a query on a data source, and all of them follow one time range."
            actions={<>
              <Button data-testid="db-new" onClick={() => { setName(""); setCreating(true); }}><Icon name="plus" size={14} />New dashboard</Button>
              {ds.list.length > 0 && <Button variant="secondary" loading={busy} data-testid="db-starter" onClick={() => void starter()}>Start with a sample panel</Button>}
              {importBtn}
            </>} />
            <Templates ctx={ctx} templates={templates} busy={busy} onUse={(t) => void fromTpl(t)} />
          </>
        ) : (
          <>
            <DataToolbar label="Dashboard options">
              <ToolbarGroup grow><Input aria-label="Filter dashboards" type="search" placeholder="Filter by name" value={filter} onInput={(e) => setFilter((e.currentTarget as HTMLInputElement).value)} /></ToolbarGroup>
              <span class="nb-hint" role="status">{shown.length === items.length ? `${items.length} dashboard${items.length === 1 ? "" : "s"}` : `${shown.length} of ${items.length}`}</span>
            </DataToolbar>
            {shown.length === 0 ? <EmptyState icon="search" title="No dashboard matches" description={`Nothing is named like "${filter}".`} actions={<Button variant="outline" onClick={() => setFilter("")}>Clear filter</Button>} /> : (
              <ul class="db-cards" aria-label="Dashboards">
                {shown.map((d) => (
                  <li key={d.id} class="db-card">
                    <button type="button" class="db-open" onClick={() => ctx.ui.navigate("/dashboards/" + d.id)} data-testid={`db-open-${d.id}`}>
                      <Thumb panels={d.panels} />
                      <span class="db-card-body">
                        <span class="db-card-name"><span class="db-card-title">{d.name}</span>{d.scope === "tenant" && <Badge tone="info">Shared</Badge>}{d.provisioned && <span title="Managed by provisioning: change it in the provisioning file" data-testid={`db-managed-${d.id}`}><Badge tone="neutral">Read only</Badge></span>}</span>
                        <span class="db-card-meta">{d.panels.length} {d.panels.length === 1 ? "panel" : "panels"} <i aria-hidden="true">·</i> {rangeLabel(d.timeRange)}{d.updatedAt ? <> <i aria-hidden="true">·</i> {ago(d.updatedAt)}</> : null}</span>
                        {d.panels.length > 0 && <span class="db-card-panels" data-testid={`db-panels-${d.id}`}>{d.panels.slice(0, 4).map((x) => x.title || "Untitled").join(", ")}{d.panels.length > 4 ? ` and ${d.panels.length - 4} more` : ""}</span>}
                      </span>
                    </button>
                    <RowMenu label={`Actions for ${d.name}`} testId={`db-menu-${d.id}`} items={[
                      { id: "open", label: "Open", icon: "external", onSelect: () => ctx.ui.navigate("/dashboards/" + d.id) },
                      ...(d.provisioned ? [] : [{ id: "edit", label: "Edit layout", icon: "settings", onSelect: () => ctx.ui.navigate("/dashboards/" + d.id + "?edit=1") }]),
                      { id: "export", label: "Export JSON", icon: "copy", onSelect: () => exportOne(d) },
                      ...(!d.provisioned && (d.scope === "user" || isAdmin(ctx)) ? [{ id: "share", label: "Share…", icon: "user", testId: `db-share-${d.id}`, onSelect: () => setSharing(d) }] : []),
                      "separator",
                      ...(!d.provisioned && (d.scope === "user" || isAdmin(ctx)) ? [{ id: "delete", label: "Delete", icon: "trash", danger: true, testId: `db-delete-${d.id}`, onSelect: () => setDel(d) }] : []),
                    ]} />
                  </li>
                ))}
              </ul>
            )}
            <Templates ctx={ctx} templates={templates} busy={busy} onUse={(t) => void fromTpl(t)} />
          </>
        )}
      <Dialog open={creating} onClose={() => setCreating(false)} title="New dashboard" description="Give it a name. You add panels next."
        actions={<><Button variant="ghost" onClick={() => setCreating(false)}>Cancel</Button><Button loading={busy} onClick={() => void create()} disabled={!name.trim()}>Create</Button></>}>
        <form onSubmit={(e) => { e.preventDefault(); void create(); }}><Input label="Name" data-testid="db-name" placeholder="e.g. Checkout health" autofocus value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
          {isAdmin(ctx) && <Checkbox class="db-new-share" label="Share with the workspace" description="Everyone in this workspace can view it. Otherwise it is yours only." checked={shared} onChange={(e) => setShared((e.currentTarget as HTMLInputElement).checked)} />}</form>
      </Dialog>
      <Dialog open={imp} onClose={() => setImp(false)} title="Import dashboard" description="Paste a file exported from Nebula. It is added as a new dashboard."
        actions={<><Button variant="ghost" onClick={() => setImp(false)}>Cancel</Button><Button onClick={() => void doImport()} disabled={!text.trim()}>Import</Button></>}>
        <textarea class="qe-json" rows={10} aria-label="Dashboard JSON" value={text} onInput={(e) => setText((e.currentTarget as HTMLTextAreaElement).value)} />
        <ul class="qe-errs" role={impErrs.length ? "alert" : undefined}>{impErrs.map((e, i) => <li class="nb-error" key={i}>{e}</li>)}</ul>
      </Dialog>
      {sharing && <ShareDialog ctx={ctx} id={sharing.id} name={sharing.name} onClose={() => setSharing(null)} />}
      <Dialog open={!!del} onClose={() => setDel(null)} title={`Delete ${del?.name ?? ""}?`} description="The dashboard and its panels are removed for you. Export it first if you may want it back."
        actions={<><Button variant="ghost" onClick={() => setDel(null)}>Cancel</Button><Button variant="danger" data-testid="db-delete-confirm" loading={busy} onClick={() => void remove()}>Delete dashboard</Button></>}>{null}</Dialog>
    </div>
  );
}

// ---------------------------------------------------------------- one dashboard
const varParam = (n: string) => "var-" + n;

function DashboardView({ ctx, id }: { ctx: ExtensionContext; id: string }) {
  const phone = usePhone();
  const [dash, setDash] = useState<DashboardV2 | null>(null);
  const [scope, setScope] = useState<Scope>("user");
  const [provisioned, setProvisioned] = useState(false); // X25.p33-7: `nebula provision` manages this document (read only here)
  const [missing, setMissing] = useState(false);
  const [access, setAccess] = useState<Access | null>(null); // what the server says this person may do with it (X36.5a); null = not known
  const [sharing, setSharing] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [editing, setEditing] = useState(() => new URLSearchParams(location.search).has("edit"));
  useEffect(() => { if (provisioned) setEditing(false); }, [provisioned]);
  const [tick, setTick] = useState(0);
  const [editPanel, setEditPanel] = useState<{ panel: PanelV2; isNew: boolean } | null>(null);
  const [exp, setExp] = useState(false);
  const [editVars, setEditVars] = useState(false);
  // What people picked for the variables, kept in the URL (`?var-env=prod`) so a link reproduces the view; not saved in the dashboard.
  const [picked, setPicked] = useState<Record<string, string>>(() => { const q = new URLSearchParams(location.search), o: Record<string, string> = {}; q.forEach((v, k) => { if (k.startsWith("var-")) o[k.slice(4)] = v; }); return o; });
  const [rev, setRev] = useState(0); // registry change: a pack installed or turned off updates the banner and panels in place
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const [reload, setReload] = useState(0);
  // Panels that could not load, by id: one banner with a retry-all instead of a wall of cards.
  const [fails, setFails] = useState<Record<string, string>>({});
  const report = useCallback((pid: string, summary: string) => setFails((f) => (summary ? (f[pid] === summary ? f : { ...f, [pid]: summary }) : pid in f ? Object.fromEntries(Object.entries(f).filter(([k]) => k !== pid)) : f)), []);
  const ds = useDatasources(ctx);
  useEffect(() => { const d = ctx.viz?.onChange(() => setRev((n) => n + 1)); return () => d?.dispose(); }, [ctx]);

  useEffect(() => {
    let live = true;
    // Personal copy first, then the workspace's shared one.
    (async () => {
      try {
        const mine = await ctx.storage.get<DashboardV2>("user", DASH_PREFIX + id);
        if (mine) { if (live) { setDash(upgradeDashboard(mine)); setScope("user"); setProvisioned(false); } return; }
        const shared = await ctx.storage.get<DashboardV2>("tenant", DASH_PREFIX + id).catch(() => undefined);
        if (!live) return;
        if (shared) {
          setDash(upgradeDashboard(shared)); setScope("tenant");
          // X25.p33-7: only the list says whether `nebula provision` manages a document; ask for this one (an exact key; the page holds up to 500 keys of one prefix, R178-08) and show it read only when it does
          const l = await ctx.storage.list("tenant", DASH_PREFIX + id, 500).catch(() => []);
          if (live) setProvisioned(l.some((e) => e.key === DASH_PREFIX + id && e.provisioned === true));
        } else setMissing(true);
      } catch (e) { if (live) setErr(errText(e)); }
    })();
    return () => { live = false; };
  }, [ctx, id, reload]);
  useEffect(() => { if (dash) void readAccess(ctx, id).then(setAccess, () => setAccess(null)); }, [ctx, id, dash?.id, scope]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!dash) return;
    const d = ctx.agent?.publishContext?.("dashboard", { id: dash.id, name: dash.name, timeRange: dash.timeRange, panels: dash.panels.map((q) => ({ id: q.id, title: q.title, viz: q.viz.type, datasourceId: q.queries[0]?.datasourceId })) });
    return () => d?.dispose();
  }, [ctx, dash]);
  useEffect(() => { // warn about unsaved edits
    if (!dirty) return;
    const f = (e: BeforeUnloadEvent) => { e.preventDefault(); };
    window.addEventListener("beforeunload", f);
    return () => window.removeEventListener("beforeunload", f);
  }, [dirty]);

  // Choices of query variables, read with the viewer's own rights; a failure is said next to the variable, the others keep working.
  const [choices, setChoices] = useState<Record<string, { list: string[]; error?: string }>>({});
  const srcKey = JSON.stringify((dash?.variables ?? []).filter((v) => v.kind === "query").map((v) => [v.name, v.source]));
  useEffect(() => {
    const qv = (dash?.variables ?? []).filter((v) => v.kind === "query" && v.source);
    if (!qv.length) { setChoices({}); return; }
    const ac = new AbortController();
    for (const v of qv) {
      runVariableOptions(ctx, v.source!, dash!.timeRange, ac.signal).then(
        (list) => { if (!ac.signal.aborted) setChoices((c) => ({ ...c, [v.name]: { list } })); },
        (e) => { if (!ac.signal.aborted) setChoices((c) => ({ ...c, [v.name]: { list: [], error: humanError(e).summary } })); });
    }
    return () => ac.abort();
  }, [ctx, srcKey, tick]); // eslint-disable-line react-hooks/exhaustive-deps
  const values = useMemo(() => {
    const r = resolveVariables(dash?.variables ?? [], picked);
    // a query variable with no saved default and no pick starts at its first choice
    for (const v of dash?.variables ?? []) if (v.kind === "query" && !Object.prototype.hasOwnProperty.call(picked, v.name) && !v.default) { const f = choices[v.name]?.list[0]; if (f !== undefined) r[v.name] = v.multi ? [f] : f; }
    // G11.3: a data source variable with no saved default and no pick starts at the first data source of its type
    for (const v of dash?.variables ?? []) if (v.kind === "datasource" && !Object.prototype.hasOwnProperty.call(picked, v.name) && !v.default) { const f = datasourceChoices(v, ds.list)[0]?.id; if (f !== undefined) r[v.name] = v.multi ? [f] : f; }
    return r;
  }, [dash?.variables, picked, choices, ds.list]);
  // G11.3: while viewing, a repeating panel is drawn once per selected value (bounded, with notes); while editing every panel is drawn once, so the layout stays the one that is saved
  const labels = useMemo(() => Object.fromEntries((dash?.variables ?? []).filter((v) => v.kind === "datasource").map((v) => [v.name, Object.fromEntries(ds.list.map((d) => [d.id, d.name]))])), [dash?.variables, ds.list]);
  const view = useMemo(() => (editing ? { panels: dash?.panels ?? [], own: editOwn(dash?.panels ?? [], values), notes: [] as ReturnType<typeof expandRepeats>["notes"] } : expandRepeats(dash?.panels ?? [], dash?.variables ?? [], values, labels)), [editing, dash?.panels, dash?.variables, values, labels]);
  const pick = (name: string, v: string) => {
    setPicked((o) => ({ ...o, [name]: v }));
    const u = new URL(location.href);
    u.searchParams.set(varParam(name), v);
    history.replaceState(history.state, "", u);
  };
  const change = (fn: (d: DashboardV2) => DashboardV2) => { setDash((d) => (d ? fn(d) : d)); setDirty(true); };
  const save = async () => {
    if (!dash) return;
    // a query saved without its language gets the one its text is written in (read from its shape), so the file says what each panel runs
    const panels = dash.panels.map((p) => ({ ...p, queries: p.queries.map((q) => { const l = q.language ?? languageOf(q); return l ? { ...q, language: l } : q; }) }));
    const d = { ...dash, panels, requires: requiresOf(panels), schemaVersion: neededVersion({ ...dash, panels }), updatedAt: new Date().toISOString() };
    // Journey step (X33.2e): a write, expected to end with the "Saved." notice. Neither the name nor the panels are recorded.
    const h = ctx.journey.step({ action: { kind: "click", target: "db-save", classHint: "write" }, expect: { kind: "state", target: "toast", value: "saved" } });
    try { await ctx.storage.set(scope, DASH_PREFIX + d.id, d); setDash(d); setDirty(false); setMsg("Saved."); setErr(""); h.observe({ kind: "state", target: "toast", value: "saved" }); h.end(); } catch (e) { setErr(errText(e)); h.end("error", "storage.failed"); }
  };

  if (err && !dash) return <div class="db"><FriendlyError title="Could not open this dashboard" error={err} onRetry={() => { setErr(""); setReload((n) => n + 1); }} actions={<Button variant="ghost" size="sm" onClick={() => ctx.ui.navigate("/dashboards")}>All dashboards</Button>} /></div>;
  if (missing) return <div class="db"><EmptyState icon="alert-circle" title="This dashboard does not exist" description="It may have been deleted, or the link is out of date." actions={<Button onClick={() => ctx.ui.navigate("/dashboards")}>Back to dashboards</Button>} /></div>;
  if (!dash) return <div class="db" role="status" aria-label="Loading dashboard"><Skeleton height="28px" width="40%" /><Skeleton lines={3} /></div>;
  void rev;
  const addNew = () => {
    const first = ds.list[0];
    setEditing(true);
    setEditPanel({ isNew: true, panel: { id: newId("p"), title: "New panel", viz: { type: LEGACY_VIZ.timeseries!, options: {} }, queries: [{ ref: "A", datasourceId: first?.id ?? "", query: {} }], x: 0, y: 0, w: 6, h: 4 } });
  };
  const n = dash.panels.length;
  const failed = dash.panels.filter((q) => fails[q.id]);
  // X25.62: panels that fail for the same reason (the text before the query is quoted) are told once in the banner; their cards stay short
  const reason = (id: string) => (fails[id] ?? "").split(": ").slice(0, 2).join(": ");
  const tally = failed.reduce<Record<string, number>>((m, q) => ({ ...m, [reason(q.id)]: (m[reason(q.id)] ?? 0) + 1 }), {});
  const topReason = Object.keys(tally).sort((a, b) => tally[b]! - tally[a]!)[0] ?? "";
  const foldedIds = new Set(failed.length > 1 && (tally[topReason] ?? 0) > 1 ? failed.filter((q) => reason(q.id) === topReason).map((q) => q.id) : []);
  const sameWhy = foldedIds.size ? topReason : "";
  const needs = neededTypes(dash.panels, (t, v) => resolveType(ctx, t, v).status);
  const admin = isAdmin(ctx);
  // The server decides (owner, grants, the admin's role on workspace dashboards); the old rule only stands in when it could not be asked.
  const readOnly = provisioned || (access ? !access.mine.includes("write") : scope === "tenant" && !admin);
  const canShare = !provisioned && !!access && /* X25.p34-5: a provisioned dashboard is managed by the file, so it is not shared from here */ (access.mine.includes("share") || access.mine.includes("admin"));
  return (
    <div class="db" data-testid="dashboard">
      <PageHeader title={dash.name} breadcrumbs={[{ label: "Dashboards", onClick: () => ctx.ui.navigate("/dashboards") }]}
        description={<>{n} {n === 1 ? "panel" : "panels"}{scope === "tenant" ? <> <i class="db-dot" aria-hidden="true">·</i> <span data-testid="db-access-state">{access?.ownedByMe === false && !access.workspace ? (readOnly ? "shared with you to view" : "shared with you to edit") : "shared"}</span></> : null}{dash.updatedAt ? <> <i class="db-dot" aria-hidden="true">·</i> saved {ago(dash.updatedAt)}</> : null}</>}
        actions={<>
          {/* X25.57 (P6-09): Export and Share belong to the saved dashboard; edit mode keeps one action row, Done editing and Save */}
          {/* X25.60: on a phone Export and Share collapse into one 40 px "More" menu next to Edit, so the actions sit on the title row instead of a row of their own */}
          {!editing && (phone
            ? <RowMenu label="More dashboard actions" testId="db-more" items={[
                { id: "export", label: "Export", icon: "copy", onSelect: () => setExp(true) },
                ...(canShare ? [{ id: "share", label: "Share…", icon: "user", testId: "db-share", onSelect: () => setSharing(true) }] : []),
              ]} />
            : <>
              <Button variant="outline" onClick={() => setExp(true)}>Export</Button>
              {canShare && <Button variant="outline" data-testid="db-share" onClick={() => setSharing(true)}><Icon name="user" size={14} />Share</Button>}
            </>)}
          {readOnly ? <Button variant="outline" data-testid="db-copy" onClick={() => void (async () => { const c = { ...dash, id: newId(dash.name), name: dash.name + " (copy)", updatedAt: new Date().toISOString() }; try { await ctx.storage.set("user", DASH_PREFIX + c.id, c); ctx.ui.navigate("/dashboards/" + c.id + "?edit=1"); } catch (e) { setErr(errText(e)); } })()}>Save a copy</Button> : <>
            <Button variant={editing ? "secondary" : "outline"} aria-pressed={editing} onClick={() => setEditing((e) => !e)}>{editing ? "Done editing" : "Edit"}</Button>
            {(editing || dirty) && <Button onClick={() => void save()} disabled={!dirty}>Save</Button>}</>}
        </>} />
      {provisioned && <div data-testid="db-provisioned"><Alert tone="info">This dashboard is managed by provisioning, so it is read only here. {admin ? <>Change it in the provisioning file and run <code>nebula provision</code>; a change made here would be undone by the next run. </> : <>Ask an administrator to change it; a change made here would be undone by the next provisioning run. </>}Copy it to make a version of your own.</Alert></div>}
      <DataToolbar label="Dashboard options" actions={<>
        {dirty && <Badge tone="warning" dot>Unsaved changes</Badge>}
        {/* X25.57: the edit buttons share the row of Refresh, so the card is two rows on a phone, not four */}
        {editing && <Button size="sm" variant="outline" data-testid="db-vars" onClick={() => setEditVars(true)}>Variables{dash.variables.length ? ` (${dash.variables.length})` : ""}</Button>}
        {editing && <Button size="sm" data-testid="db-add-panel" onClick={addNew}><Icon name="plus" size={14} />Add panel</Button>}
        <Button variant="outline" size="sm" onClick={() => setTick((t) => t + 1)}><Icon name="refresh" size={14} />Refresh</Button>
      </>}>
        <ToolbarGroup label="Time range"><RangePicker value={dash.timeRange} validate={rangeError} label="Dashboard time range" onChange={(r) => change((d) => ({ ...d, timeRange: r }))} /></ToolbarGroup>
        {dash.variables.map((v) => (
          <ToolbarGroup key={v.name} label={v.label ?? v.name} inline>
            {v.kind === "datasource"
              ? <DatasourcePick v={v} list={datasourceChoices(v, ds.list)} value={values[v.name]} loading={ds.loading} onPick={(x) => pick(v.name, x)} />
              : (v.kind === "custom" || v.kind === "query") && !v.multi
              ? <Select aria-label={v.label ?? v.name} data-testid={`var-${v.name}`} value={String(values[v.name] ?? "")} hint={choices[v.name]?.error} onChange={(e) => pick(v.name, (e.currentTarget as HTMLSelectElement).value)} options={(v.kind === "query" ? [...new Set([String(values[v.name] ?? ""), ...(choices[v.name]?.list ?? [])])].filter(Boolean) : v.options ?? []).map((o) => ({ value: o, label: o }))} />
              : (v.kind === "custom" || v.kind === "query") && v.multi && multiOptions(v, choices[v.name]?.list).length
              ? <OptionsPick v={v} options={multiOptions(v, choices[v.name]?.list)} value={values[v.name]} onPick={(x) => pick(v.name, x)} />
              : <Input aria-label={v.label ?? v.name} data-testid={`var-${v.name}`} value={Array.isArray(values[v.name]) ? (values[v.name] as string[]).join(",") : String(values[v.name] ?? "")} placeholder={v.multi ? "a,b,c" : ""} onChange={(e) => pick(v.name, (e.currentTarget as HTMLInputElement).value)} />}
          </ToolbarGroup>
        ))}
        {editing && <ToolbarGroup label="Name" grow><Input aria-label="Dashboard name" value={dash.name} onInput={(e) => change((d) => ({ ...d, name: (e.currentTarget as HTMLInputElement).value }))} /></ToolbarGroup>}
      </DataToolbar>
      <p class="db-print-summary" data-testid="db-print-summary">{[`Time range: ${rangeLabel(dash.timeRange)}`, ...dash.variables.map((v) => { const x = values[v.name]; const a = (Array.isArray(x) ? x : [x ?? ""]).map((i) => labels[v.name]?.[String(i)] ?? String(i)); return `${v.label ?? v.name}: ${a.join(", ") || "none"}`; })].join(". ")}.</p>
      <div aria-live="polite" class="db-live">{err && <Alert tone="danger">{humanError(err).summary}</Alert>}{msg && !err && <span class="nb-hint db-saved"><Icon name="check" size={14} />{msg}</span>}</div>
      {needs.length > 0 && (
        <div class="db-banner db-banner-viz" role="status" data-testid="db-needs">
          <Icon name="puzzle" size={16} />
          <span class="db-banner-text"><strong>{needs.reduce((a, x) => a + x.panels.length, 0)} of {n} {n === 1 ? "panel" : "panels"} cannot be drawn</strong>
            <span>{needs.map((x) => needLabel(ctx, x.type, x.status)).join(", ")}</span></span>
          {admin ? <Button size="sm" variant="outline" data-testid="db-needs-install" onClick={() => ctx.ui.navigate("/admin/extensions?q=" + encodeURIComponent(resolveType(ctx, needs[0]!.type).info?.extension ?? needs[0]!.type))}>Open extensions</Button> : <span class="nb-hint">Ask your admin.</span>}
        </div>
      )}
      {failed.length > 1 && (
        <div class="db-banner" role="alert" data-testid="db-banner">
          <Icon name="alert-circle" size={16} />
          <span class="db-banner-text"><strong>{failed.length === n ? `None of the ${n} panels can load` : `${failed.length} of ${n} panels cannot load`}</strong>{sameWhy ? <span>{sameWhy}</span> : null}</span>
          <Button size="sm" variant="outline" data-testid="db-retry-all" onClick={() => setTick((t) => t + 1)}><Icon name="refresh" size={14} />Try all again</Button>
        </div>
      )}
      {view.notes.length > 0 && <div class="db-repeat-notes" data-testid="db-repeat-notes" role="status">{view.notes.map((x) => <p key={x.panel} class="nb-hint">{repeatNoteText(x)}</p>)}</div>}
      {editing && dash.panels.some((q) => q.repeat) && <p class="nb-hint" data-testid="db-repeat-edit-hint">A panel that repeats is drawn once while you edit; it is drawn once per selected value when you are done.</p>}
      {editing && n > 0 && <p class="nb-hint db-edit-hint">Drag the grip to move a panel and the corner to resize it. With the keyboard: focus a panel, arrow keys move it, Shift plus arrows resize it.</p>}
      {n === 0 && (
        <EmptyState icon="grid" title="No panels yet" description={editing ? "Add a panel to run a query and see it here." : "Add a panel to run a query on a data source and see the result here."}
          actions={ds.loading || editing ? undefined : ds.list.length ? <Button onClick={addNew}><Icon name="plus" size={14} />Add panel</Button> : <Button variant="outline" onClick={() => ctx.ui.navigate("/settings/datasources")}>Add a data source first</Button>} />
      )}
      <Grid isTile={(q) => { const v = (q as { viz?: unknown }).viz; return (typeof v === "string" ? v : (v as { type?: string } | undefined)?.type ?? "").replace(/^.*[.:]/, "") === "stat"; }} panels={view.panels} editing={editing} onChange={(next) => change((d) => ({ ...d, panels: next }))}
        render={(q, hh) => <PanelBody folded={foldedIds.has(q.id)} ctx={ctx} panel={bindDatasources(q, view.own[q.id] ?? values)} range={q.timeRange ?? dash.timeRange} values={view.own[q.id] ?? values} tick={tick} height={hh} report={report} onFix={() => { setEditing(true); setEditPanel({ panel: q, isNew: false }); }}
          onBrush={(from, to) => change((d) => ({ ...d, timeRange: { from: new Date(from).toISOString(), to: new Date(to).toISOString() } }))} />}
        actions={(q) => editing ? (
          <>
            <button type="button" class="gp-btn" aria-label={`Edit ${q.title}`} onClick={() => setEditPanel({ panel: q, isNew: false })}>Edit</button>
            <button type="button" class="gp-btn" aria-label={`Remove ${q.title}`} onClick={() => change((d) => ({ ...d, panels: d.panels.filter((x) => x.id !== q.id) }))}>&times;</button>
          </>
        ) : null} />
      {editPanel && <PanelDialog ctx={ctx} panel={editPanel.panel} isNew={editPanel.isNew} dss={ds.list} variables={dash.variables} values={values} range={dash.timeRange} onClose={() => setEditPanel(null)}
        onSave={(q) => { change((d) => ({ ...d, panels: d.panels.some((x) => x.id === q.id) ? d.panels.map((x) => (x.id === q.id ? { ...x, ...q, repeat: q.repeat, x: x.x, y: x.y, w: x.w, h: x.h } : x)) : addPanel(d.panels, q) })); setEditPanel(null); }} />}
      {sharing && <ShareDialog ctx={ctx} id={dash.id} name={dash.name} onClose={() => setSharing(false)} onChanged={setAccess} />}
      {editVars && <VariablesDialog variables={dash.variables} dss={ds.list} onClose={() => setEditVars(false)} onSave={(v: Variable[]) => { change((d) => ({ ...d, variables: v })); setEditVars(false); }} />}
      <Dialog open={exp} onClose={() => setExp(false)} title="Export dashboard" description="Versioned JSON. Import it on any Nebula to get a copy; it lists the visualization types it needs."
        actions={<><Button variant="ghost" onClick={() => setExp(false)}>Close</Button><Button onClick={() => download(dash)}>Download file</Button></>}>
        <textarea class="qe-json" rows={12} readOnly aria-label="Exported JSON" value={exportDashboardV2(dash)} />
      </Dialog>
    </div>
  );
}

/** G11.3: the control of a data source variable. One value is a Select of the data sources (by name, of the variable's type); several are checkboxes. The value is a data source id. */
/** X25.p38-1: the options a multi-value variable offers (declared, or read by its query), plus what is picked now. */
function multiOptions(v: Variable, read?: string[]): string[] {
  return (v.kind === "query" ? read ?? [] : v.options ?? []).filter(Boolean);
}

const PICK_SEARCH_FROM = 9; // a search box once there are this many options

/** X25.p38-1: a multi-value variable that declares its options is a checkbox group (a search box when there are many), with the chosen values shown; it was a comma text box. */
function OptionsPick({ v, options, value, onPick }: { v: Variable; options: string[]; value: string | string[] | undefined; onPick: (csv: string) => void }) {
  const label = v.label ?? v.name;
  const [find, setFind] = useState("");
  const picked = Array.isArray(value) ? value : value ? [value] : [];
  const all = [...new Set([...options, ...picked])];
  const shown = all.filter((o) => picked.includes(o) || o.toLowerCase().includes(find.trim().toLowerCase()));
  return (
    <div class="db-optpick" role="group" aria-label={label} data-testid={`var-${v.name}`}>
      {all.length >= PICK_SEARCH_FROM && <Input class="db-optfind" type="search" aria-label={`Find in ${label}`} placeholder="Find" value={find} onInput={(e) => setFind((e.currentTarget as HTMLInputElement).value)} />}
      <div class="db-dsmulti db-optlist">
        {shown.map((o) => <Checkbox key={o} label={o} checked={picked.includes(o)} onChange={(e) => { const on = (e.currentTarget as HTMLInputElement).checked; onPick((on ? [...picked.filter((x) => x !== o), o] : picked.filter((x) => x !== o)).join(",")); }} />)}
        {!shown.length && <span class="nb-hint">No option matches.</span>}
      </div>
      <span class="nb-hint" data-testid={`var-${v.name}-chosen`}>{picked.length ? `${picked.length} chosen: ${picked.join(", ")}` : "None chosen"}</span>
    </div>
  );
}

function DatasourcePick({ v, list, value, loading, onPick }: { v: Variable; list: { id: string; name: string; type: string }[]; value: string | string[] | undefined; loading: boolean; onPick: (csv: string) => void }) {
  const label = v.label ?? v.name;
  const picked = Array.isArray(value) ? value : value ? [value] : [];
  if (!list.length) return <span class="nb-hint" data-testid={`var-${v.name}`}>{loading ? "Loading data sources..." : v.dsType ? `No ${v.dsType} data source` : "No data source"}</span>;
  if (!v.multi) return <Select aria-label={label} data-testid={`var-${v.name}`} value={picked[0] ?? ""} onChange={(e) => onPick((e.currentTarget as HTMLSelectElement).value)} options={[...(picked[0] && !list.some((d) => d.id === picked[0]) ? [{ value: picked[0], label: "(removed data source)" }] : []), ...list.map((d) => ({ value: d.id, label: d.name }))]} />;
  return (
    <div class="db-dsmulti" role="group" aria-label={label} data-testid={`var-${v.name}`}>
      {list.map((d) => <Checkbox key={d.id} label={d.name} checked={picked.includes(d.id)} onChange={(e) => { const on = (e.currentTarget as HTMLInputElement).checked; onPick((on ? [...picked.filter((x) => x !== d.id), d.id] : picked.filter((x) => x !== d.id)).join(",")); }} />)}
    </div>
  );
}

/** "Markdown (Text visualizations, turned off)", "Sankey (not installed)": names a person knows, never type ids. */
function needLabel(ctx: ExtensionContext, type: string, status: string): string {
  const info = resolveType(ctx, type).info;
  const name = typeName(type, info?.title);
  if (status === "missing") return `${name} (not installed)`;
  const state = status === "disabled" ? "turned off" : status === "blocked" ? "blocked" : status === "incompatible" ? "version not supported" : status;
  return `${name} (${info ? packName(info.extension) + ", " : ""}${state})`;
}

function download(d: DashboardV2) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([exportDashboardV2(d)], { type: "application/json" }));
  a.download = `${d.id}.dashboard.json`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}

// ---------------------------------------------------------------- panel content
function PanelBody({ ctx, panel, range, values, tick, height, report, onFix, onBrush, folded }: { folded?: boolean; ctx: ExtensionContext; panel: PanelV2; range: Range; values: ReturnType<typeof resolveVariables>; tick: number; height: number; report: (id: string, summary: string) => void; onFix: () => void; onBrush: (from: number, to: number) => void }) {
  const [res, setRes] = useState<QueryResult | null>(null);
  const [err, setErr] = useState<unknown>("");
  const [busy, setBusy] = useState(false);
  const [again, setAgain] = useState(0);
  const [errAt, setErrAt] = useState(0);
  // Variables are filled in before the query runs; the key holds the filled-in query, so only panels that read a changed variable reload.
  // Values are not put into the text: they travel beside it and the server binds them (M8.10). The key holds the panel's queries and only the values it reads.
  const queries = panel.queries;
  const qkey = JSON.stringify([queries, range, Object.fromEntries(Object.entries(values).filter(([k]) => variablesUsed(queries, [k]).length))]);
  useEffect(() => {
    const first = queries[0];
    // a panel without queries (a text panel) gets one empty row, so the host does not show its "No data" state
    if (!first) { setErr(""); setRes({ frames: [{ name: "text", meta: { shape: "table" }, fields: [{ name: "text", type: "string" }], values: [[""]] }] } as unknown as QueryResult); return; }
    if (!first.datasourceId) { setErr(new Error("No data source is selected for this panel.")); return; }
    const ac = new AbortController();
    setBusy(true); setErr("");
    // One result with the frames of every query, in order (frame names carry the query ref when the connector left them empty).
    Promise.all(queries.map((q) => runPanelQuery(ctx, q, values, range, ac.signal)))
      .then((rs) => { if (!ac.signal.aborted) { setRes({ ...rs[0]!, frames: rs.flatMap((r, i) => (rs.length > 1 ? r.frames.map((f) => ({ ...f, name: f.name || queries[i]!.ref })) : r.frames)) }); setBusy(false); } },
        (e) => { if (!ac.signal.aborted) { setErrAt(Date.now()); setErr(e); setRes(null); setBusy(false); } });
    return () => ac.abort();
  }, [ctx, qkey, tick, again]); // eslint-disable-line react-hooks/exhaustive-deps
  const why = err ? humanError(err) : null;
  // a query-rate refusal (429 with Retry-After): the button is off and counts down (X25.p16-9, p21a). The wait is computed from the error and the time it arrived,
  // so the very first render after the error already has it (R126-01: no one-render enabled flash).
  const [now, setNow] = useState(() => Date.now());
  const wait = why?.retryAfter ? Math.max(0, Math.ceil(why.retryAfter - Math.max(0, now - errAt) / 1000)) : 0;
  useEffect(() => { if (wait <= 0) return; const t = setTimeout(() => setNow(Date.now()), 1000); return () => clearTimeout(t); }, [wait, now]);
  useEffect(() => { report(panel.id, why?.summary ?? ""); return () => report(panel.id, ""); }, [report, panel.id, why?.summary]);
  if (why) {
    const fixable = !queries[0]?.datasourceId || /no longer exists/.test(why.summary);
    // a rejected query or a wrong setting is fixed by editing the panel; only a network, timeout or server failure is worth asking again
    const editable = !fixable && !canRetry(err);
    return (
      <div class="gp-err" role="alert">
        <span class="gp-err-ico"><Icon name="alert-circle" size={14} /></span>
        {folded
          ? <div class="gp-err-text" data-testid="gp-err-folded"><span class="gp-err-sum">Not loaded. Same reason as the summary above.</span></div>
          : <div class="gp-err-text"><span class="gp-err-sum" title={plain(why.summary)}>{why.summary}</span><ErrDetails detail={why.detail} /></div>}
        {fixable ? <Button size="sm" variant="outline" data-testid="gp-fix" onClick={onFix}>Choose source</Button>
          : editable ? <Button size="sm" variant="outline" data-testid="gp-fix" onClick={onFix}>Edit panel</Button>
          : <><Button size="sm" variant="ghost" loading={busy} disabled={wait > 0} data-testid="retry" aria-label={wait > 0 ? `Retry, ${panel.title}, available in about ${why.retryAfter} seconds` : `Retry, ${panel.title}`} onClick={() => setAgain((n) => n + 1)}><Icon name="refresh" size={14} />Retry</Button>{wait > 0 && <span class="gp-err-wait" aria-hidden="true" data-testid="retry-wait">Available in {wait}s</span>}</>}
      </div>
    );
  }
  if (!res) return <div class="gp-state" role="status" aria-label="Loading panel">{busy ? <Skeleton lines={3} /> : null}</div>;
  if (panel.queries.length === 0) return <TextBody><PanelViz ctx={ctx} panel={panel} result={res} height={Math.max(60, height)} fill onSwitch={onFix} onBrush={onBrush} /></TextBody>;
  return <div class="gp-scroll" style={{ height: "100%" }} data-state="ready"><PanelViz ctx={ctx} panel={panel} result={res} height={Math.max(60, height)} fill onSwitch={onFix} onBrush={onBrush} /></div>;
}

/** X25.64: the text of a text panel scrolls inside its panel (the text type owns the scroller, in its own shadow root); a fade at the bottom edge says there is more, and goes away at the end. */
const findScroller = (root: ParentNode): HTMLElement | null => {
  const own = root.querySelector<HTMLElement>("[data-testid=viz-markdown]");
  if (own) return own;
  for (const e of Array.from(root.querySelectorAll("*"))) { const r = (e as Element).shadowRoot && findScroller((e as Element).shadowRoot!); if (r) return r; }
  return null;
};
function TextBody({ children }: { children: ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const [more, setMore] = useState(false);
  useEffect(() => {
    let sc: HTMLElement | null = null;
    const upd = () => setMore(!!sc && sc.scrollHeight - sc.scrollTop - sc.clientHeight > 4);
    const scan = () => {
      const f = ref.current ? findScroller(ref.current) : null;
      if (f !== sc) { sc?.removeEventListener("scroll", upd); sc = f; sc?.addEventListener("scroll", upd, { passive: true }); }
      upd();
    };
    scan();
    const t = setInterval(scan, 400); // the text type mounts and resizes on its own schedule; a slow scan is enough for a hint
    return () => { clearInterval(t); sc?.removeEventListener("scroll", upd); };
  }, []);
  return <div class="gp-scroll gp-text" ref={ref} style={{ height: "100%" }} data-state="ready" data-more={more ? "true" : "false"} data-testid="gp-text">{children}</div>;
}

/** X25.60: true on a phone width (480 px or less); follows rotation and resize. */
function usePhone(): boolean {
  const q = () => typeof matchMedia === "function" && matchMedia("(max-width: 480px)").matches;
  const [v, setV] = useState(q);
  useEffect(() => { const m = matchMedia("(max-width: 480px)"), f = () => setV(m.matches); m.addEventListener("change", f); return () => m.removeEventListener("change", f); }, []);
  return v;
}
