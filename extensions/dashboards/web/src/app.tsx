import { useCallback, useEffect, useState } from "preact/hooks";
import type { ExtensionContext, QueryResult } from "@nebula/sdk";
import { Badge, Button, Dialog, Input, Select } from "@nebula/ui";
import { Grid } from "./grid";
import { QueryEditor } from "../../../_shared/src/qeditor";
import { DEFAULT_RANGE, TimeRangePicker, rangeLabel, type Range } from "../../../_shared/src/timerange";
import { ResultView } from "../../../_shared/src/results";
import { errText, useDatasources, useType } from "../../../_shared/src/hooks";
import { startingQuery } from "../../../_shared/src/schema";
import { DASH_PREFIX, addPanel, exportDashboard, importDashboard, newId, type Dashboard, type Panel, type Viz } from "../../../_shared/src/models";



export function Dashboards({ ctx, id }: { ctx: ExtensionContext; id?: string }) {
  return id ? <DashboardView ctx={ctx} id={id} /> : <DashboardList ctx={ctx} />;
}

// ---------------------------------------------------------------- list
function DashboardList({ ctx }: { ctx: ExtensionContext }) {
  const [items, setItems] = useState<Dashboard[] | null>(null);
  const [name, setName] = useState("");
  const [err, setErr] = useState("");
  const [imp, setImp] = useState(false);
  const [text, setText] = useState("");
  const [impErrs, setImpErrs] = useState<string[]>([]);
  const load = useCallback(() => ctx.storage.list<Dashboard>("user", DASH_PREFIX).then((l) => setItems(l.map((e) => e.value).sort((a, b) => a.name.localeCompare(b.name))), (e) => { setErr(errText(e)); setItems([]); }), [ctx]);
  useEffect(() => { void load(); }, [load]);
  const create = async () => {
    const nm = name.trim();
    if (!nm) return;
    const d: Dashboard = { id: newId(nm), name: nm, timeRange: DEFAULT_RANGE, panels: [], updatedAt: new Date().toISOString() };
    try { await ctx.storage.set("user", DASH_PREFIX + d.id, d); ctx.ui.navigate("/dashboards/" + d.id + "?edit=1"); } catch (e) { setErr(errText(e)); }
  };
  const doImport = async () => {
    const r = importDashboard(text, { freshId: true });
    if (!r.ok) { setImpErrs(r.errors); return; }
    try { await ctx.storage.set("user", DASH_PREFIX + r.dashboard.id, r.dashboard); ctx.ui.navigate("/dashboards/" + r.dashboard.id); } catch (e) { setImpErrs([errText(e)]); }
  };
  const del = async (d: Dashboard) => { try { await ctx.storage.delete("user", DASH_PREFIX + d.id); await load(); } catch (e) { setErr(errText(e)); } };
  return (
    <div class="db">
      <h1 class="db-h">Dashboards</h1>
      <div class="db-create">
        <Input label="New dashboard" placeholder="Name" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && void create()} />
        <Button onClick={() => void create()} disabled={!name.trim()}>Create</Button>
        <Button variant="outline" onClick={() => { setImp(true); setImpErrs([]); }}>Import JSON</Button>
      </div>
      {err && <p class="nb-error" role="alert">{err}</p>}
      {items === null ? <p class="nb-hint">Loading...</p> : !items.length ? <p class="nb-hint">No dashboards yet. Create one or import an exported file.</p> : (
        <ul class="db-list" aria-label="Dashboards">
          {items.map((d) => (
            <li key={d.id}>
              <button type="button" class="db-link" onClick={() => ctx.ui.navigate("/dashboards/" + d.id)}><strong>{d.name}</strong><span class="nb-hint">{d.panels.length} panel(s), {rangeLabel(d.timeRange)}</span></button>
              <Button variant="ghost" size="sm" aria-label={`Delete ${d.name}`} onClick={() => void del(d)}>Delete</Button>
            </li>
          ))}
        </ul>
      )}
      <Dialog open={imp} onClose={() => setImp(false)} title="Import dashboard" description="Paste a file exported from Nebula. It is added as a new dashboard."
        actions={<><Button variant="ghost" onClick={() => setImp(false)}>Cancel</Button><Button onClick={() => void doImport()} disabled={!text.trim()}>Import</Button></>}>
        <textarea class="qe-json" rows={10} aria-label="Dashboard JSON" value={text} onInput={(e) => setText((e.currentTarget as HTMLTextAreaElement).value)} />
        <ul class="qe-errs" role={impErrs.length ? "alert" : undefined}>{impErrs.map((e, i) => <li class="nb-error" key={i}>{e}</li>)}</ul>
      </Dialog>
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
  const ds = useDatasources(ctx);

  useEffect(() => {
    let live = true;
    ctx.storage.get<Dashboard>("user", DASH_PREFIX + id).then((d) => { if (!live) return; if (d) setDash(d); else setMissing(true); }, (e) => live && setErr(errText(e)));
    return () => { live = false; };
  }, [ctx, id]);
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

  if (err && !dash) return <p class="nb-error" role="alert">{err}</p>;
  if (missing) return <div class="db"><p class="nb-error" role="alert">No dashboard with id {id}.</p><Button variant="outline" onClick={() => ctx.ui.navigate("/dashboards")}>Back to dashboards</Button></div>;
  if (!dash) return <p class="nb-hint">Loading...</p>;
  return (
    <div class="db">
      <div class="db-bar">
        <Button variant="ghost" size="sm" onClick={() => ctx.ui.navigate("/dashboards")}>All dashboards</Button>
        {editing ? <Input aria-label="Dashboard name" value={dash.name} onInput={(e) => change((d) => ({ ...d, name: (e.currentTarget as HTMLInputElement).value }))} />
          : <h1 class="db-h">{dash.name}</h1>}
        {dirty && <Badge tone="warning">unsaved</Badge>}
        <span class="db-spacer" />
        <Button variant="outline" size="sm" onClick={() => setTick((t) => t + 1)}>Refresh</Button>
        <Button variant="outline" size="sm" onClick={() => setExp(true)}>Export</Button>
        <Button variant={editing ? "secondary" : "outline"} size="sm" aria-pressed={editing} onClick={() => setEditing((e) => !e)}>{editing ? "Done editing" : "Edit"}</Button>
        <Button size="sm" onClick={() => void save()} disabled={!dirty}>Save</Button>
      </div>
      <TimeRangePicker value={dash.timeRange} onChange={(r) => change((d) => ({ ...d, timeRange: r }))} label="Dashboard time range" />
      <div aria-live="polite">{err && <p class="nb-error" role="alert">{err}</p>}{msg && !err && <p class="nb-hint">{msg}</p>}</div>
      {editing && (
        <div class="db-edit"><Button size="sm" onClick={() => {
          const first = ds.list[0];
          const p: Panel = { id: newId("p"), title: "New panel", datasourceId: first?.id ?? "", query: {}, viz: "timeseries", x: 0, y: 0, w: 6, h: 4 };
          setEditPanel(p);
        }}>Add panel</Button><span class="nb-hint">Drag the grip to move, the corner to resize. Keyboard: focus a panel, arrow keys move, Shift plus arrows resize.</span></div>
      )}
      {!dash.panels.length && <p class="nb-hint">This dashboard has no panels. {editing ? "Use Add panel." : "Press Edit to add some."}</p>}
      <Grid panels={dash.panels} editing={editing} onChange={(next) => change((d) => ({ ...d, panels: next }))}
        render={(q, hh) => <PanelBody ctx={ctx} panel={q} range={q.timeRange ?? dash.timeRange} tick={tick} height={hh} />}
        actions={(q) => editing ? (
          <>
            <button type="button" class="gp-btn" aria-label={`Edit ${q.title}`} onClick={() => setEditPanel(q)}>Edit</button>
            <button type="button" class="gp-btn" aria-label={`Remove ${q.title}`} onClick={() => change((d) => ({ ...d, panels: d.panels.filter((x) => x.id !== q.id) }))}>×</button>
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
function PanelBody({ ctx, panel, range, tick, height }: { ctx: ExtensionContext; panel: Panel; range: Range; tick: number; height: number }) {
  const [res, setRes] = useState<QueryResult | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const qkey = JSON.stringify([panel.datasourceId, panel.query, range, panel.maxRows]);
  useEffect(() => {
    if (!panel.datasourceId) { setErr("No datasource selected."); return; }
    const ac = new AbortController();
    setBusy(true); setErr("");
    ctx.data.query(panel.datasourceId, { query: panel.query, timeRange: range, maxRows: panel.maxRows ?? 1000, signal: ac.signal })
      .then((r) => { if (!ac.signal.aborted) { setRes(r); setBusy(false); } }, (e) => { if (!ac.signal.aborted) { setErr(errText(e)); setRes(null); setBusy(false); } });
    return () => ac.abort();
  }, [ctx, qkey, tick]); // eslint-disable-line react-hooks/exhaustive-deps
  if (err) return <div class="gp-state nb-error" role="alert">{err}</div>;
  if (!res) return <div class="gp-state" role="status">{busy ? "Loading..." : ""}</div>;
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
        <label class="pd-own"><input type="checkbox" checked={own !== null} onChange={(e) => setOwn((e.currentTarget as HTMLInputElement).checked ? { from: "now-1h", to: "now" } : null)} /> Use its own time range (not linked to the dashboard)</label>
        {own && <TimeRangePicker value={own} onChange={setOwn} label="Panel time range" />}
      </div>
    </Dialog>
  );
}
