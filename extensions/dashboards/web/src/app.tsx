import { useCallback, useEffect, useMemo, useState } from "preact/hooks";
import type { ExtensionContext, QueryResult } from "@nebula/sdk";
import { Alert, Badge, Button, Checkbox, Dialog, EmptyState, Icon, Input, PageHeader, Select, Skeleton } from "@nebula/ui";
import { DataToolbar, ErrorState, RangePicker, RowMenu, ToolbarGroup } from "@nebula/ui/data";
import { Grid } from "./grid";
import { QueryEditor } from "../../../_shared/src/qeditor";
import { DEFAULT_RANGE, rangeError, rangeLabel, type Range } from "../../../_shared/src/timerange";
import { ResultView } from "../../../_shared/src/results";
import { errText, useDatasources, useType } from "../../../_shared/src/hooks";
import { ago } from "../../../_shared/src/ago";
import { humanError, plain } from "../../../_shared/src/plain";
import { ErrDetails, FriendlyError } from "../../../_shared/src/errdetails";
import { startingQuery } from "../../../_shared/src/schema";
import { COLS, DASH_PREFIX, addPanel, exportDashboard, importDashboard, layoutHeight, newId, type Dashboard, type Panel, type Viz } from "../../../_shared/src/models";

export function Dashboards({ ctx, id }: { ctx: ExtensionContext; id?: string }) {
  return id ? <DashboardView ctx={ctx} id={id} /> : <DashboardList ctx={ctx} />;
}

/** A tiny picture of the panel layout, so cards tell dashboards apart at a glance. */
function Thumb({ panels }: { panels: Panel[] }) {
  const rows = Math.max(layoutHeight(panels), 3), cw = 120 / COLS, rh = Math.min(10, 48 / rows);
  return (
    <svg class="db-thumb" viewBox="0 0 120 52" aria-hidden="true" preserveAspectRatio="xMidYMid meet">
      {panels.length === 0 && <rect x="1" y="1" width="118" height="50" rx="3" class="db-thumb-empty" />}
      {panels.slice(0, 24).map((q) => <rect key={q.id} x={q.x * cw + 1} y={q.y * rh + 2} width={Math.max(2, q.w * cw - 2)} height={Math.max(2, q.h * rh - 2)} rx="2" class="db-thumb-p" />)}
    </svg>
  );
}

// ---------------------------------------------------------------- list
function DashboardList({ ctx }: { ctx: ExtensionContext }) {
  const [items, setItems] = useState<Dashboard[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [err, setErr] = useState("");
  const [filter, setFilter] = useState("");
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [imp, setImp] = useState(false);
  const [text, setText] = useState("");
  const [impErrs, setImpErrs] = useState<string[]>([]);
  const [del, setDel] = useState<Dashboard | null>(null);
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
  const load = useCallback(() => {
    setLoadErr("");
    return ctx.storage.list<Dashboard>("user", DASH_PREFIX).then((l) => setItems(l.map((e) => e.value).sort((a, b) => a.name.localeCompare(b.name))), (e) => { setLoadErr(errText(e)); setItems([]); });
  }, [ctx]);
  useEffect(() => { void load(); }, [load]);
  const save = async (d: Dashboard, edit: boolean) => { await ctx.storage.set("user", DASH_PREFIX + d.id, d); ctx.ui.navigate("/dashboards/" + d.id + (edit ? "?edit=1" : "")); };
  const create = async () => {
    const nm = name.trim();
    if (!nm) return;
    setBusy(true);
    try { await save({ id: newId(nm), name: nm, timeRange: DEFAULT_RANGE, panels: [], updatedAt: new Date().toISOString() }, true); } catch (e) { setErr(errText(e)); setBusy(false); }
  };
  // A starter: one time series panel on the first data source, using that type's own example query. The person lands in edit mode and can change everything.
  const starter = async () => {
    const first = ds.list[0];
    if (!first) return;
    setBusy(true);
    try {
      const info = await ctx.data.datasourceType(first.type);
      const panel: Panel = { id: newId("p"), title: `${first.name} overview`, datasourceId: first.id, query: startingQuery(info.querySchema, info.examples), viz: "timeseries", x: 0, y: 0, w: 12, h: 4 };
      await save({ id: newId("first dashboard"), name: "My first dashboard", timeRange: DEFAULT_RANGE, panels: [panel], updatedAt: new Date().toISOString() }, true);
    } catch (e) { setErr(errText(e)); setBusy(false); }
  };
  const doImport = async () => {
    const r = importDashboard(text, { freshId: true });
    if (!r.ok) { setImpErrs(r.errors); return; }
    try { await save(r.dashboard, false); } catch (e) { setImpErrs([errText(e)]); }
  };
  const remove = async () => {
    if (!del) return;
    setBusy(true);
    try { await ctx.storage.delete("user", DASH_PREFIX + del.id); setDel(null); await load(); } catch (e) { setErr(errText(e)); } finally { setBusy(false); }
  };
  const shown = useMemo(() => (items ?? []).filter((d) => !filter.trim() || d.name.toLowerCase().includes(filter.trim().toLowerCase())), [items, filter]);
  const exportOne = (d: Dashboard) => download(d);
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
    <div class="db" data-testid="dashboards">
      <PageHeader title="Dashboards" description="Grids of query panels that share one time range. Build one from any data source." actions={items?.length ? <>{importBtn}{newBtn}</> : undefined} />
      {err && <Alert tone="danger">{humanError(err).summary}</Alert>}
      {loadErr ? <FriendlyError title="Could not load dashboards" error={loadErr} onRetry={() => void load()} />
        : items === null ? <div class="db-cards" role="status" aria-label="Loading dashboards">{[0, 1, 2].map((i) => <div key={i} class="db-card db-card-skel"><Skeleton height="52px" /><Skeleton lines={2} /></div>)}</div>
        : items.length === 0 ? (
          <EmptyState icon="grid" title="Build your first dashboard"
            description="A dashboard is a grid of panels. Each panel runs a query on a data source, and all of them follow one time range."
            actions={<>
              <Button data-testid="db-new" onClick={() => { setName(""); setCreating(true); }}><Icon name="plus" size={14} />New dashboard</Button>
              {ds.list.length > 0 && <Button variant="secondary" loading={busy} data-testid="db-starter" onClick={() => void starter()}>Start with a sample panel</Button>}
              {importBtn}
            </>} />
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
                    <button type="button" class="db-open" onClick={() => ctx.ui.navigate("/dashboards/" + d.id)} aria-label={`Open ${d.name}`} data-testid={`db-open-${d.id}`}>
                      <Thumb panels={d.panels} />
                      <span class="db-card-body">
                        <span class="db-card-name">{d.name}</span>
                        <span class="db-card-meta">{d.panels.length} {d.panels.length === 1 ? "panel" : "panels"} <i aria-hidden="true">·</i> {rangeLabel(d.timeRange)}{d.updatedAt ? <> <i aria-hidden="true">·</i> {ago(d.updatedAt)}</> : null}</span>
                        {d.panels.length > 0 && <span class="db-card-panels" data-testid={`db-panels-${d.id}`}>{d.panels.slice(0, 4).map((x) => x.title || "Untitled").join(", ")}{d.panels.length > 4 ? ` and ${d.panels.length - 4} more` : ""}</span>}
                      </span>
                    </button>
                    <RowMenu label={`Actions for ${d.name}`} testId={`db-menu-${d.id}`} items={[
                      { id: "open", label: "Open", icon: "external", onSelect: () => ctx.ui.navigate("/dashboards/" + d.id) },
                      { id: "edit", label: "Edit layout", icon: "settings", onSelect: () => ctx.ui.navigate("/dashboards/" + d.id + "?edit=1") },
                      { id: "export", label: "Export JSON", icon: "copy", onSelect: () => exportOne(d) },
                      "separator",
                      { id: "delete", label: "Delete", icon: "trash", danger: true, testId: `db-delete-${d.id}`, onSelect: () => setDel(d) },
                    ]} />
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      <Dialog open={creating} onClose={() => setCreating(false)} title="New dashboard" description="Give it a name. You add panels next."
        actions={<><Button variant="ghost" onClick={() => setCreating(false)}>Cancel</Button><Button loading={busy} onClick={() => void create()} disabled={!name.trim()}>Create</Button></>}>
        <form onSubmit={(e) => { e.preventDefault(); void create(); }}><Input label="Name" data-testid="db-name" placeholder="e.g. Checkout health" autofocus value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} /></form>
      </Dialog>
      <Dialog open={imp} onClose={() => setImp(false)} title="Import dashboard" description="Paste a file exported from Nebula. It is added as a new dashboard."
        actions={<><Button variant="ghost" onClick={() => setImp(false)}>Cancel</Button><Button onClick={() => void doImport()} disabled={!text.trim()}>Import</Button></>}>
        <textarea class="qe-json" rows={10} aria-label="Dashboard JSON" value={text} onInput={(e) => setText((e.currentTarget as HTMLTextAreaElement).value)} />
        <ul class="qe-errs" role={impErrs.length ? "alert" : undefined}>{impErrs.map((e, i) => <li class="nb-error" key={i}>{e}</li>)}</ul>
      </Dialog>
      <Dialog open={!!del} onClose={() => setDel(null)} title={`Delete ${del?.name ?? ""}?`} description="The dashboard and its panels are removed for you. Export it first if you may want it back."
        actions={<><Button variant="ghost" onClick={() => setDel(null)}>Cancel</Button><Button variant="danger" data-testid="db-delete-confirm" loading={busy} onClick={() => void remove()}>Delete dashboard</Button></>}>{null}</Dialog>
    </div>
  );
}

// ---------------------------------------------------------------- one dashboard
function DashboardView({ ctx, id }: { ctx: ExtensionContext; id: string }) {
  const [dash, setDash] = useState<Dashboard | null>(null);
  const [missing, setMissing] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [editing, setEditing] = useState(() => new URLSearchParams(location.search).has("edit"));
  const [tick, setTick] = useState(0);
  const [editPanel, setEditPanel] = useState<Panel | null>(null);
  const [exp, setExp] = useState(false);
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const [reload, setReload] = useState(0);
  // Panels that could not load, by id: one banner with a retry-all instead of a wall of cards.
  const [fails, setFails] = useState<Record<string, string>>({});
  const report = useCallback((pid: string, summary: string) => setFails((f) => (summary ? (f[pid] === summary ? f : { ...f, [pid]: summary }) : pid in f ? Object.fromEntries(Object.entries(f).filter(([k]) => k !== pid)) : f)), []);
  const ds = useDatasources(ctx);

  useEffect(() => {
    let live = true;
    ctx.storage.get<Dashboard>("user", DASH_PREFIX + id).then((d) => { if (!live) return; if (d) setDash(d); else setMissing(true); }, (e) => live && setErr(errText(e)));
    return () => { live = false; };
  }, [ctx, id, reload]);
  useEffect(() => {
    if (!dash) return;
    const d = ctx.agent?.publishContext?.("dashboard", { id: dash.id, name: dash.name, timeRange: dash.timeRange, panels: dash.panels.map((q) => ({ id: q.id, title: q.title, viz: q.viz, datasourceId: q.datasourceId })) });
    return () => d?.dispose();
  }, [ctx, dash]);
  useEffect(() => { // warn about unsaved edits
    if (!dirty) return;
    const f = (e: BeforeUnloadEvent) => { e.preventDefault(); };
    window.addEventListener("beforeunload", f);
    return () => window.removeEventListener("beforeunload", f);
  }, [dirty]);

  const change = (fn: (d: Dashboard) => Dashboard) => { setDash((d) => (d ? fn(d) : d)); setDirty(true); };
  const save = async () => {
    if (!dash) return;
    const d = { ...dash, updatedAt: new Date().toISOString() };
    try { await ctx.storage.set("user", DASH_PREFIX + d.id, d); setDash(d); setDirty(false); setMsg("Saved."); setErr(""); } catch (e) { setErr(errText(e)); }
  };

  if (err && !dash) return <div class="db"><FriendlyError title="Could not open this dashboard" error={err} onRetry={() => { setErr(""); setReload((n) => n + 1); }} actions={<Button variant="ghost" size="sm" onClick={() => ctx.ui.navigate("/dashboards")}>All dashboards</Button>} /></div>;
  if (missing) return <div class="db"><EmptyState icon="alert-circle" title="This dashboard does not exist" description="It may have been deleted, or the link is out of date." actions={<Button onClick={() => ctx.ui.navigate("/dashboards")}>Back to dashboards</Button>} /></div>;
  if (!dash) return <div class="db" role="status" aria-label="Loading dashboard"><Skeleton height="28px" width="40%" /><Skeleton lines={3} /></div>;
  const addNew = () => {
    const first = ds.list[0];
    setEditing(true);
    setEditPanel({ id: newId("p"), title: "New panel", datasourceId: first?.id ?? "", query: {}, viz: "timeseries", x: 0, y: 0, w: 6, h: 4 });
  };
  const n = dash.panels.length;
  const failed = dash.panels.filter((q) => fails[q.id]);
  const sameWhy = failed.length > 1 && failed.every((q) => fails[q.id] === fails[failed[0]!.id]) ? fails[failed[0]!.id] : "";
  return (
    <div class="db" data-testid="dashboard">
      <PageHeader title={dash.name} breadcrumbs={[{ label: "Dashboards", onClick: () => ctx.ui.navigate("/dashboards") }, { label: dash.name }]}
        description={<>{n} {n === 1 ? "panel" : "panels"}{dash.updatedAt ? <> <i class="db-dot" aria-hidden="true">·</i> saved {ago(dash.updatedAt)}</> : null}</>}
        actions={<>
          <Button variant="outline" onClick={() => setExp(true)}>Export</Button>
          <Button variant={editing ? "secondary" : "outline"} aria-pressed={editing} onClick={() => setEditing((e) => !e)}>{editing ? "Done editing" : "Edit"}</Button>
          <Button onClick={() => void save()} disabled={!dirty}>Save</Button>
        </>} />
      <DataToolbar label="Dashboard options" actions={<>
        {dirty && <Badge tone="warning" dot>Unsaved changes</Badge>}
        <Button variant="outline" size="sm" onClick={() => setTick((t) => t + 1)}><Icon name="refresh" size={14} />Refresh</Button>
      </>}>
        <ToolbarGroup label="Time range"><RangePicker value={dash.timeRange} validate={rangeError} label="Dashboard time range" onChange={(r) => change((d) => ({ ...d, timeRange: r }))} /></ToolbarGroup>
        {editing && <ToolbarGroup label="Name" grow><Input aria-label="Dashboard name" value={dash.name} onInput={(e) => change((d) => ({ ...d, name: (e.currentTarget as HTMLInputElement).value }))} /></ToolbarGroup>}
        {editing && <Button size="sm" data-testid="db-add-panel" onClick={addNew}><Icon name="plus" size={14} />Add panel</Button>}
      </DataToolbar>
      <div aria-live="polite" class="db-live">{err && <Alert tone="danger">{humanError(err).summary}</Alert>}{msg && !err && <span class="nb-hint db-saved"><Icon name="check" size={14} />{msg}</span>}</div>
      {failed.length > 1 && (
        <div class="db-banner" role="alert" data-testid="db-banner">
          <Icon name="alert-circle" size={16} />
          <span class="db-banner-text"><strong>{failed.length === n ? `None of the ${n} panels can load` : `${failed.length} of ${n} panels cannot load`}</strong>{sameWhy ? <span>{sameWhy}</span> : null}</span>
          <Button size="sm" variant="outline" data-testid="db-retry-all" onClick={() => setTick((t) => t + 1)}><Icon name="refresh" size={14} />Try all again</Button>
        </div>
      )}
      {editing && n > 0 && <p class="nb-hint">Drag the grip to move a panel and the corner to resize it. With the keyboard: focus a panel, arrow keys move it, Shift plus arrows resize it.</p>}
      {n === 0 && (
        <EmptyState icon="grid" title="No panels yet" description={editing ? "Add a panel to run a query and see it here." : "Add a panel to run a query on a data source and see the result here."}
          actions={ds.loading || editing ? undefined : ds.list.length ? <Button onClick={addNew}><Icon name="plus" size={14} />Add panel</Button> : <Button variant="outline" onClick={() => ctx.ui.navigate("/settings/datasources")}>Add a data source first</Button>} />
      )}
      <Grid panels={dash.panels} editing={editing} onChange={(next) => change((d) => ({ ...d, panels: next }))}
        render={(q, hh) => <PanelBody ctx={ctx} panel={q} range={q.timeRange ?? dash.timeRange} tick={tick} height={hh} report={report} onFix={() => { setEditing(true); setEditPanel(q); }} />}
        actions={(q) => editing ? (
          <>
            <button type="button" class="gp-btn" aria-label={`Edit ${q.title}`} onClick={() => setEditPanel(q)}>Edit</button>
            <button type="button" class="gp-btn" aria-label={`Remove ${q.title}`} onClick={() => change((d) => ({ ...d, panels: d.panels.filter((x) => x.id !== q.id) }))}>&times;</button>
          </>
        ) : null} />
      {editPanel && <PanelDialog ctx={ctx} panel={editPanel} dss={ds.list} onClose={() => setEditPanel(null)}
        onSave={(q) => { change((d) => ({ ...d, panels: d.panels.some((x) => x.id === q.id) ? d.panels.map((x) => (x.id === q.id ? { ...x, ...q, x: x.x, y: x.y, w: x.w, h: x.h } : x)) : addPanel(d.panels, q) })); setEditPanel(null); }} />}
      <Dialog open={exp} onClose={() => setExp(false)} title="Export dashboard" description="Versioned JSON. Import it on any Nebula to get a copy."
        actions={<><Button variant="ghost" onClick={() => setExp(false)}>Close</Button><Button onClick={() => download(dash)}>Download file</Button></>}>
        <textarea class="qe-json" rows={12} readOnly aria-label="Exported JSON" value={exportDashboard(dash)} />
      </Dialog>
    </div>
  );
}

function download(d: Dashboard) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([exportDashboard(d)], { type: "application/json" }));
  a.download = `${d.id}.dashboard.json`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}

// ---------------------------------------------------------------- panel content and editor
function PanelBody({ ctx, panel, range, tick, height, report, onFix }: { ctx: ExtensionContext; panel: Panel; range: Range; tick: number; height: number; report: (id: string, summary: string) => void; onFix: () => void }) {
  const [res, setRes] = useState<QueryResult | null>(null);
  const [err, setErr] = useState<unknown>("");
  const [busy, setBusy] = useState(false);
  const [again, setAgain] = useState(0);
  const qkey = JSON.stringify([panel.datasourceId, panel.query, range, panel.maxRows]);
  useEffect(() => {
    if (!panel.datasourceId) { setErr(new Error("No data source is selected for this panel.")); return; }
    const ac = new AbortController();
    setBusy(true); setErr("");
    ctx.data.query(panel.datasourceId, { query: panel.query, timeRange: range, maxRows: panel.maxRows ?? 1000, signal: ac.signal })
      .then((r) => { if (!ac.signal.aborted) { setRes(r); setBusy(false); } }, (e) => { if (!ac.signal.aborted) { setErr(e); setRes(null); setBusy(false); } });
    return () => ac.abort();
  }, [ctx, qkey, tick, again]); // eslint-disable-line react-hooks/exhaustive-deps
  const why = err ? humanError(err) : null;
  useEffect(() => { report(panel.id, why?.summary ?? ""); return () => report(panel.id, ""); }, [report, panel.id, why?.summary]);
  if (why) {
    const fixable = !panel.datasourceId || /no longer exists/.test(why.summary);
    return (
      <div class="gp-err" role="alert">
        <span class="gp-err-ico"><Icon name="alert-circle" size={14} /></span>
        <div class="gp-err-text"><span class="gp-err-sum" title={plain(why.summary)}>{why.summary}</span><ErrDetails detail={why.detail} /></div>
        {fixable ? <Button size="sm" variant="outline" data-testid="gp-fix" onClick={onFix}>Choose source</Button>
          : <Button size="sm" variant="ghost" loading={busy} data-testid="retry" aria-label={`Try ${panel.title} again`} onClick={() => setAgain((n) => n + 1)}><Icon name="refresh" size={14} />Retry</Button>}
      </div>
    );
  }
  if (!res) return <div class="gp-state" role="status" aria-label="Loading panel">{busy ? <Skeleton lines={3} /> : null}</div>;
  return <div class="gp-scroll" style={{ height: height + "px" }} data-state="ready"><ResultView result={res} viz={panel.viz} label={panel.title} height={Math.max(100, height - 30)} /></div>;
}

function PanelDialog(p: { ctx: ExtensionContext; panel: Panel; dss: { id: string; name: string; type: string }[]; onClose: () => void; onSave: (q: Panel) => void }) {
  const [title, setTitle] = useState(p.panel.title);
  const [dsId, setDsId] = useState(p.panel.datasourceId);
  const [viz, setViz] = useState<Viz>(p.panel.viz);
  const [query, setQuery] = useState<unknown>(p.panel.query);
  const [valid, setValid] = useState(true);
  const [own, setOwn] = useState<Range | null>(p.panel.timeRange ?? null);
  const type = p.dss.find((d) => d.id === dsId)?.type;
  const info = useType(p.ctx, type);
  // The editor appears only once the starting query is in place (see Explore).
  const [seededFor, setSeededFor] = useState(JSON.stringify(p.panel.query) !== "{}" ? p.panel.datasourceId : "");
  useEffect(() => { if (info && seededFor !== dsId) { setQuery(startingQuery(info.querySchema, info.examples)); setSeededFor(dsId); } }, [info, dsId, seededFor]);
  const ok = valid && title.trim() && dsId;
  return (
    <Dialog open onClose={p.onClose} title={p.panel.datasourceId ? "Edit panel" : "Add panel"}
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button disabled={!ok} onClick={() => p.onSave({ ...p.panel, title: title.trim(), datasourceId: dsId, viz, query, timeRange: own ?? undefined })}>Apply</Button></>}>
      <div class="pd">
        <Input label="Title" value={title} onInput={(e) => setTitle((e.currentTarget as HTMLInputElement).value)} />
        <Select label="Datasource" value={dsId} onChange={(e) => { setSeededFor(""); setQuery({}); setDsId((e.currentTarget as HTMLSelectElement).value); }} options={[{ value: "", label: "Select..." }, ...p.dss.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))]} />
        <Select label="Visualization" value={viz} onChange={(e) => setViz((e.currentTarget as HTMLSelectElement).value as Viz)} options={[{ value: "timeseries", label: "Time series" }, { value: "table", label: "Table" }, { value: "stat", label: "Single value" }]} />
        {info && seededFor === dsId && <QueryEditor schema={info.querySchema} value={query} onChange={(v, e) => { setValid(e.length === 0); if (v !== undefined) setQuery(v); }} idPrefix="pd" />}
        <Checkbox label="Use its own time range" description="Otherwise the panel follows the dashboard's range." checked={own !== null} onChange={(e) => setOwn((e.currentTarget as HTMLInputElement).checked ? { from: "now-1h", to: "now" } : null)} />
        {own && <RangePicker value={own} validate={rangeError} onChange={setOwn} label="Panel time range" />}
      </div>
    </Dialog>
  );
}
