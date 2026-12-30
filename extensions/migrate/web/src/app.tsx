import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Checkbox, Dialog, EmptyState, Icon, Input, PageHeader, Radio, Select, Skeleton } from "@nebula/ui";
import { ErrorState, RowMenu, StatusDot } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { BUSY, type Desc, type Job, type ReportItem, type Side, type State, type Store } from "./store";

function useStore(x: Store): State {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}
type Tone = "success" | "danger" | "warning" | "neutral";
const stateTone = (s: string): Tone => (s === "completed" ? "success" : s === "failed" ? "danger" : s === "running" || s === "pausing" || s === "cancelling" ? "warning" : "neutral");
const stateText = (s: string) => ({ draft: "Not planned", planned: "Planned", running: "Running", pausing: "Pausing", paused: "Paused", cancelling: "Cancelling", cancelled: "Cancelled", completed: "Completed", failed: "Failed" } as Record<string, string>)[s] ?? s;
const when = (t?: string) => (t ? new Date(t).toLocaleString() : "");
const num = (n: number) => n.toLocaleString();
const SIGNALS = (d?: Desc) => (d ? d.signals.join(", ") : "");

function Step(p: { n: number; title: string; hint: string; state: "done" | "current" | "todo"; children?: preact.ComponentChildren; testId?: string }) {
  return (
    <section class="mg-step" data-state={p.state} aria-labelledby={`mg-s${p.n}`} data-testid={p.testId}>
      <header class="mg-step-head">
        <span class="mg-num" aria-hidden="true">{p.state === "done" ? <Icon name="check" size={14} /> : p.n}</span>
        <div><h2 id={`mg-s${p.n}`} class="mg-h2">{p.title}</h2><p class="mg-hint">{p.hint}</p></div>
      </header>
      <div class="mg-step-body">{p.children}</div>
    </section>
  );
}

function Problem({ st }: { st: State }) {
  return (
    <div aria-live="polite" class="mg-live">
      {st.error && <Alert tone="danger" title="Problem"><span data-testid="error">{st.error}</span>{st.hint && <p class="nb-hint">{st.hint}</p>}</Alert>}
      {st.notice && <Alert tone="success"><span data-testid="notice">{st.notice}</span></Alert>}
    </div>
  );
}

function ReportList({ items, testId }: { items?: ReportItem[]; testId: string }) {
  const rows = (items ?? []).filter((i) => i.status !== "exact");
  if (!rows.length) return <p class="mg-hint" data-testid={testId}>Everything was converted without loss.</p>;
  return (
    <ul class="mg-report" data-testid={testId}>
      {rows.map((i, n) => <li key={n}><StatusDot tone={i.status === "unsupported" ? "danger" : "warning"}>{i.status}</StatusDot> <span>{i.path ? <strong>{i.path}: </strong> : null}{i.message}</span></li>)}
    </ul>
  );
}

// ------------------------------------------------------------------ connection form of one side
function Connection({ x, st, w }: { x: Store; st: State; w: "source" | "sink" }) {
  const e: Side = st.form[w];
  const label = w === "source" ? "source" : "target";
  const types = (w === "source" ? st.types?.sources : st.types?.sinks) ?? [];
  const d = x.desc(w);
  const dss = e.type ? x.dsFor(e.type) : [];
  const props = Object.entries(d?.configSchema?.properties ?? {});
  const creds = Object.keys(d?.credentialSchema?.properties ?? {});
  return (
    <div class="mg-conn" data-testid={`conn-${w}`}>
      <fieldset class="mg-fs"><legend class="mg-legend">{w === "source" ? "Where does the data come from?" : "Where should it go?"}</legend>
        <div class="mg-types">{types.map((t) => (
          <Radio key={t.id} name={`mg-type-${w}`} label={t.label} description={`${SIGNALS(t)}${t.owner && t.owner !== "builtin" ? ` · from ${t.owner}` : ""}`} data-testid={`${w}-type-${t.id}`} checked={e.type === t.id} onChange={() => x.setType(w, t.id)} />
        ))}</div>
      </fieldset>
      {e.type && (
        <>
          <fieldset class="mg-fs"><legend class="mg-legend">Connection</legend>
            <div class="mg-types">
              <Radio name={`mg-mode-${w}`} label="Use a data source" description={dss.length ? "Reuses the address and credential already saved in this workspace." : `No ${d?.label ?? e.type} data source yet.`} disabled={!dss.length} data-testid={`${w}-mode-datasource`} checked={e.mode === "datasource"} onChange={() => x.setMode(w, "datasource")} />
              <Radio name={`mg-mode-${w}`} label="New connection" description="Enter the address here; credentials go to the encrypted vault and are never shown again." data-testid={`${w}-mode-new`} checked={e.mode === "new"} onChange={() => x.setMode(w, "new")} />
            </div>
          </fieldset>
          {e.mode === "datasource" ? (
            <Select label={`${w === "source" ? "Source" : "Target"} data source`} data-testid={`${w}-ds`} value={e.datasourceId} onChange={(ev) => x.setDatasource(w, (ev.currentTarget as HTMLSelectElement).value)}
              options={[{ value: "", label: "Choose a data source" }, ...dss.map((o) => ({ value: o.id, label: o.name }))]} />
          ) : (
            <div class="mg-grid">
              {props.map(([k, p]) => <Input key={k} label={k} data-testid={`${w}-cfg-${k}`} value={e.config[k] ?? ""} placeholder={p.default !== undefined ? String(p.default) : undefined} hint={p.description} required={d?.configSchema?.required?.includes(k)} onInput={(ev) => x.setConfig(w, k, (ev.currentTarget as HTMLInputElement).value)} />)}
              {creds.map((k) => <Input key={k} type="password" label={`Credential: ${k}`} data-testid={`${w}-cred-${k}`} autocomplete="new-password" value={e.creds[k] ?? ""} hint="Optional. Stored encrypted; the page cannot read it back." onInput={(ev) => x.setCred(w, k, (ev.currentTarget as HTMLInputElement).value)} />)}
            </div>
          )}
          <p class="mg-note">The {label} is reached through the operator's network policy: private and metadata addresses are refused unless the operator allows them.</p>
        </>
      )}
    </div>
  );
}

function endpointText(e: { datasourceName?: string; datasourceId?: string; type?: string }) { return e.datasourceName ?? (e.datasourceId ? `data source ${e.datasourceId}` : e.type ?? ""); }

// ------------------------------------------------------------------ tools: queries and dashboards
function QueryTool({ x, st }: { x: Store; st: State }) {
  const t = st.types;
  const pairs = t?.translators ?? [];
  const froms = [...new Set(pairs.map((p) => p.from))], tos = [...new Set(pairs.filter((p) => p.from === st.tq.from).map((p) => p.to))];
  return (
    <section class="mg-tool" data-testid="tool-queries" aria-label="Convert queries">
      <div class="mg-grid">
        <Select label="From" data-testid="tq-from" value={st.tq.from} onChange={(e) => x.tq({ from: (e.currentTarget as HTMLSelectElement).value, to: pairs.find((p) => p.from === (e.currentTarget as HTMLSelectElement).value)?.to ?? "" })} options={froms.map((f) => ({ value: f, label: f.toUpperCase() }))} />
        <Select label="To" data-testid="tq-to" value={st.tq.to} onChange={(e) => x.tq({ to: (e.currentTarget as HTMLSelectElement).value })} options={tos.map((f) => ({ value: f, label: f.toUpperCase() }))} />
      </div>
      <div class="nb-field"><label class="nb-label" for="mg-q">Query</label>
        <textarea id="mg-q" class="mg-text" rows={4} data-testid="tq-text" value={st.tq.text} spellcheck={false} onInput={(e) => x.tq({ text: (e.currentTarget as HTMLTextAreaElement).value })} placeholder={'index=web status>=500 | stats count by host'} /></div>
      <div><Button data-testid="tq-run" loading={st.busy === "translate"} onClick={() => void x.translate().catch(() => undefined)}>Convert query</Button></div>
      {st.tq.result && (
        <div data-testid="tq-result" class="mg-out">
          <div class="mg-row"><strong>Result</strong><StatusDot tone={st.tq.result.status === "exact" ? "success" : st.tq.result.status === "approximate" ? "warning" : "danger"}>{st.tq.result.status}</StatusDot></div>
          {st.tq.result.text ? <pre class="mg-pre" data-testid="tq-text-out">{st.tq.result.text}</pre> : <p class="mg-hint">This query cannot be converted.</p>}
          <ReportList items={st.tq.result.report.items} testId="tq-report" />
        </div>
      )}
    </section>
  );
}

function DashboardTool({ x, st }: { x: Store; st: State }) {
  const imps = st.types?.importers ?? [];
  const cur = imps.find((i) => i.id === st.di.importer);
  const r = st.di.result;
  const onFile = (ev: Event) => {
    const f = (ev.currentTarget as HTMLInputElement).files?.[0];
    if (!f) return;
    void f.text().then((content) => x.di({ content, fileName: f.name }));
  };
  const placeholders = r?.dashboards.flatMap((d) => d.placeholders ?? []) ?? [];
  const names = [...new Set([...(r?.unbound ?? []), ...placeholders.map((p) => p.name)])];
  const allBound = names.every((n) => st.di.bindings[n]);
  const saved = r?.dashboards.filter((d) => d.saved) ?? [];
  return (
    <section class="mg-tool" data-testid="tool-dashboards" aria-label="Import dashboards">
      <div class="mg-grid">
        <Select label="Export format" data-testid="di-importer" value={st.di.importer} onChange={(e) => x.di({ importer: (e.currentTarget as HTMLSelectElement).value })} options={imps.map((i) => ({ value: i.id, label: i.label ?? i.id }))} />
        <div class="nb-field"><label class="nb-label" for="mg-file">Export file</label><input id="mg-file" type="file" class="mg-file" data-testid="di-file" onChange={onFile} /><span class="nb-hint">{st.di.fileName || `Or paste the ${cur?.label ?? "export"} below.`}</span></div>
      </div>
      <div class="nb-field"><label class="nb-label" for="mg-c">Export content</label>
        <textarea id="mg-c" class="mg-text" rows={5} data-testid="di-content" spellcheck={false} value={st.di.content} onInput={(e) => x.di({ content: (e.currentTarget as HTMLTextAreaElement).value, fileName: "" })} /></div>
      <div><Button variant="outline" data-testid="di-preview" loading={st.busy === "import"} onClick={() => void x.importDashboards(false).catch(() => undefined)}>Preview conversion</Button></div>
      {r && (
        <div class="mg-out" data-testid="di-result">
          <div class="mg-row"><strong>{r.dashboards.length} {r.dashboards.length === 1 ? "dashboard" : "dashboards"}</strong><StatusDot tone={r.status === "exact" ? "success" : r.status === "approximate" ? "warning" : "danger"}>{r.status}</StatusDot></div>
          <ul class="mg-list">{r.dashboards.map((d) => (
            <li key={d.id} data-testid={`di-dash-${d.id}`}><strong>{d.name}</strong> <span class="nb-hint">{d.panels} panels{d.skipped?.length ? `, ${d.skipped.length} skipped` : ""}</span>
              {d.saved && d.open && <Button size="sm" variant="outline" data-testid={`di-open-${d.id}`} onClick={() => x.go(d.open!)}>Open in Dashboards</Button>}</li>))}</ul>
          <ReportList items={r.report.items} testId="di-report" />
          {!saved.length && names.length > 0 && (
            <fieldset class="mg-fs"><legend class="mg-legend">Which data source replaces each name in the export?</legend>
              <div class="mg-grid">{names.map((n) => <Select key={n} label={n} data-testid={`di-bind-${n}`} value={st.di.bindings[n] ?? ""} onChange={(e) => x.bind(n, (e.currentTarget as HTMLSelectElement).value)}
                options={[{ value: "", label: "Choose a data source" }, ...st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))]} />)}</div>
            </fieldset>
          )}
          {!saved.length && r.dashboards.length > 0 && <div><Button data-testid="di-save" loading={st.busy === "save"} disabled={!allBound} onClick={() => void x.importDashboards(true).catch(() => undefined)}>Import into Dashboards</Button>{!allBound && <span class="nb-hint"> Choose a data source for every name first.</span>}</div>}
        </div>
      )}
    </section>
  );
}

function Tools({ x, st }: { x: Store; st: State }) {
  return (
    <>
      <Problem st={st} />
      {st.tool === "queries" && <QueryTool x={x} st={st} />}
      {st.tool === "dashboards" && <DashboardTool x={x} st={st} />}
    </>
  );
}

// ------------------------------------------------------------------ list
/** What can come in: sources, dashboard importers and query converters that are installed (read only, from /v1/migrate/types). */
function Supported({ x, st }: { x: Store; st: State }) {
  const t = st.types;
  if (!t) return null;
  const importers = t.importers ?? [], translators = t.translators ?? [];
  // X25.21: every source and every dashboard format is a button that starts the wizard (or the import) with that choice made.
  return (
    <aside class="mg-side" aria-label="What can be migrated" data-testid="mg-supported">
      <h2 class="mg-sh">Start from a source</h2>
      <ul class="mg-sl mg-tiles">{t.sources.map((d) => (
        <li key={d.id}><button type="button" class="mg-tile" data-testid={`start-source-${d.id}`} onClick={() => x.startFrom(d.id)}>
          <strong>{d.label}</strong><span class="mg-hint">{d.signals.join(", ")}{d.queryLanguage ? ` · ${d.queryLanguage}` : ""}</span></button></li>))}</ul>
      {importers.length > 0 && <><h2 class="mg-sh">Import dashboards from</h2><ul class="mg-sl mg-tiles">{importers.map((i) => (
        <li key={i.id}><button type="button" class="mg-tile" data-testid={`start-importer-${i.id}`} onClick={() => x.startImporter(i.id)}>
          <strong>{i.label ?? i.id}</strong><span class="mg-hint">{i.format}</span></button></li>))}</ul></>}
      {translators.length > 0 && <><h2 class="mg-sh">Query converters</h2><ul class="mg-sl">{translators.map((i) => <li key={i.id}><strong>{i.label ?? i.id}</strong><span class="mg-hint">{i.from} to {i.to}</span></li>)}</ul></>}
      <p class="mg-hint">Each step can be previewed. Nothing is written until you confirm.</p>
    </aside>
  );
}

function List({ x, st }: { x: Store; st: State }) {
  // X25.9: "New migration" exists once on the page: in the empty state while there is no job, in the header once there is one.
  const tools = (
    <>
      <Button variant="outline" data-testid="open-queries" onClick={() => x.openTool("queries")}>Convert a query</Button>
      <Button variant="outline" data-testid="open-dashboards" onClick={() => x.openTool("dashboards")}>Import dashboards</Button>
    </>
  );
  const actions = <>{tools}<Button data-testid="new-migration" onClick={() => x.startBlank()}><Icon name="plus" size={14} />New migration</Button></>;
  return (
    <div class="mg-page" data-testid="migrate">
      <PageHeader title="Migration" description="Move logs, traces and metrics from another system into OpenTelemetry storage, and convert queries and dashboards. Every step can be previewed first." actions={<>{<HelpLink topic="migrate" section="start" />}{st.jobs.length > 0 ? actions : null}</>} />
      <Problem st={st} />
      <div class="mg-cols">
      <div class="mg-main">
      {st.jobs.length === 0 ? (
        <EmptyState icon="arrow-right-left" title="No migrations yet" description="Choose a source on the right (Grafana dashboards included) and the wizard starts with it. You pick what to move, preview the plan, and nothing is written until you confirm."
          actions={<><Button data-testid="new-migration" onClick={() => x.startBlank()}><Icon name="plus" size={14} />New migration</Button>{tools}</>} />
      ) : (
        <ul class="mg-jobs" data-testid="jobs">
          {st.jobs.map((j) => (
            <li key={j.id} class="mg-job" data-testid={`job-${j.id}`} data-state={j.state}>
              <button type="button" class="mg-job-main" onClick={() => x.openJob(j.id)}>
                <span class="mg-job-name">{j.name}</span>
                <span class="mg-hint">{j.spec.scope.data ? `${endpointText(j.spec.source)} to ${endpointText(j.spec.sink)}` : [j.spec.scope.queries && "queries", j.spec.scope.dashboards && "dashboards"].filter(Boolean).join(" and ")}</span>
              </button>
              <StatusDot tone={stateTone(j.state)}>{stateText(j.state)}</StatusDot>
              <span class="nb-hint mg-when">{when(j.updatedAt)}</span>
              <RowMenu label={`Actions for ${j.name}`} testId={`menu-${j.id}`} items={[{ id: "open", label: "Open", onSelect: () => x.openJob(j.id) }]} />
            </li>
          ))}
        </ul>
      )}
      </div>
      <Supported x={x} st={st} />
      </div>
    </div>
  );
}

// ------------------------------------------------------------------ job steps
function PlanStep({ x, st, j }: { x: Store; st: State; j: Job }) {
  const p = j.plan;
  return (
    <>
      {!p ? <p class="mg-hint">The plan connects to the source, lists what would move and how long it takes, and checks the target. It writes nothing and creates nothing.</p> : (
        <div data-testid="plan">
          <p class="mg-hint" data-testid="plan-summary">{p.streams.length} {p.streams.length === 1 ? "stream" : "streams"}, {num(p.estimatedRecords)} estimated records, {p.tasks} {p.tasks === 1 ? "task" : "tasks"}.</p>
          {(p.warnings ?? []).map((w) => <Alert key={w} tone="warning">{w}</Alert>)}
          <div class="mg-tablewrap"><table class="nb-table"><caption class="nb-sr">Streams to migrate</caption>
            <thead><tr><th scope="col">Stream</th><th scope="col">Signal</th><th scope="col" class="mg-r">Estimated</th><th scope="col" class="mg-r">Windows</th></tr></thead>
            <tbody>{p.streams.map((s) => <tr key={s.stream.name} data-testid={`plan-${s.stream.name}`}><td><code>{s.stream.name}</code></td><td>{s.stream.signal}</td><td class="mg-r nb-num">{num(s.stream.est)}</td><td class="mg-r nb-num">{s.windows}</td></tr>)}</tbody>
          </table></div>
        </div>
      )}
      <div><Button variant={p ? "outline" : "primary"} data-testid="plan-run" loading={st.busy === "plan"} disabled={BUSY.includes(j.state)} onClick={() => void x.plan().catch(() => undefined)}>{p ? "Plan again" : "Plan (dry run)"}</Button></div>
    </>
  );
}

function RunStep({ x, st, j }: { x: Store; st: State; j: Job }) {
  const pr = j.progress;
  const total = pr?.tasks ?? j.plan?.tasks ?? 0, done = (pr?.done ?? 0) + (pr?.skipped ?? 0);
  const pct = total ? Math.min(100, Math.round((done / total) * 100)) : 0;
  const busy = BUSY.includes(j.state);
  const recs = Object.entries(pr?.records ?? {}).filter(([, v]) => v > 0);
  return (
    <>
      <div class="mg-row"><StatusDot tone={stateTone(j.state)}><span data-testid="job-state">{stateText(j.state)}</span></StatusDot>{j.state === "paused" && <span class="mg-hint">Progress is saved. Resume continues where it stopped.</span>}</div>
      {(pr || busy) && (
        <div class="mg-progress" data-testid="progress">
          <div class="mg-bar" role="progressbar" aria-label={`Migrating ${j.name}`} aria-valuemin={0} aria-valuemax={Math.max(total, 1)} aria-valuenow={done}><i style={{ width: `${total ? pct : 8}%` }} data-indeterminate={total ? undefined : "true"} /></div>
          <span class="mg-hint" data-testid="progress-text">{done} of {total} tasks{pr?.failed ? `, ${pr.failed} failed` : ""}{recs.length ? `. Records: ${recs.map(([k, v]) => `${k} ${num(v)}`).join(", ")}` : ""}</span>
        </div>
      )}
      {j.error && <Alert tone="danger" title={j.state === "failed" ? "The run failed" : "Note"}><span data-testid="job-error">{j.error}</span></Alert>}
      {(j.result?.errors ?? []).slice(0, 5).map((e, i) => <Alert key={i} tone="danger"><code>{e}</code></Alert>)}
      <div class="mg-row">
        {!busy && j.state !== "completed" && j.state !== "cancelled" && <Button data-testid="run" loading={st.busy === "run"} disabled={!j.plan} onClick={() => x.askConfirm("run")}>{j.state === "paused" || j.state === "failed" ? "Resume" : "Start migration"}</Button>}
        {j.state === "running" && <Button variant="outline" data-testid="pause" loading={st.busy === "pause"} onClick={() => void x.pause().catch(() => undefined)}>Pause</Button>}
        {(busy || j.state === "paused" || j.state === "failed") && <Button variant="ghost" class="nb-btn-quiet-danger" data-testid="cancel" disabled={j.state === "cancelling"} onClick={() => x.askConfirm("cancel")}>Cancel migration</Button>}
        {j.state === "completed" && <Button variant="outline" data-testid="run-again" onClick={() => x.askConfirm("run")}>Run again</Button>}
      </div>
      {!j.plan && <p class="mg-hint">Plan the migration first; running needs the plan.</p>}
    </>
  );
}

function VerifyStep({ x, st, j }: { x: Store; st: State; j: Job }) {
  const v = j.verify;
  const rep = v?.report;
  return (
    <>
      <p class="mg-hint">Verification reads both sides (it writes nothing): it compares record counts for the migrated range and re-reads a sample of records from the source to diff them field by field against the target.</p>
      <div class="mg-row">
        <Button variant="outline" data-testid="verify" loading={st.busy === "verify" || v?.state === "running"} disabled={BUSY.includes(j.state) || !j.spec.scope.data} onClick={() => void x.verify().catch(() => undefined)}>{v ? "Verify again" : "Verify"}</Button>
        <Button data-testid="download-report" onClick={() => void x.downloadReport().catch(() => undefined)}><Icon name="download" size={14} />Download report (JSON)</Button>
      </div>
      {v?.state === "failed" && <Alert tone="danger" title="Verification could not run"><span data-testid="verify-error">{v.error}</span></Alert>}
      {rep && (
        <div data-testid="verify-result" data-ok={rep.ok}>
          <Alert tone={rep.ok ? "success" : "danger"} title={rep.ok ? "Source and target match" : "Source and target differ"}>{rep.ok ? "Counts are equal and the sampled records are identical." : "See the differences below. Running the migration again repairs missing records."}</Alert>
          <div class="mg-tablewrap"><table class="nb-table"><caption class="nb-sr">Record counts</caption>
            <thead><tr><th scope="col">Signal</th><th scope="col" class="mg-r">Source</th><th scope="col" class="mg-r">Target</th><th scope="col">Result</th></tr></thead>
            <tbody>{rep.counts.map((c, i) => <tr key={i} data-testid={`count-${c.signal}`}><td>{c.signal}{c.name ? ` ${c.name}` : ""}</td><td class="mg-r nb-num">{num(c.source)}</td><td class="mg-r nb-num">{num(c.sink)}</td><td><StatusDot tone={c.ok ? "success" : "danger"}>{c.ok ? "equal" : "differs"}</StatusDot></td></tr>)}</tbody>
          </table></div>
          {rep.samples.map((s) => <p key={s.stream} class="mg-hint" data-testid={`sample-${s.stream}`}><code>{s.stream}</code>: {s.checked} sampled, {s.missing} missing, {s.nDiffs} with differences{s.skipped ? ` (${s.skipped})` : ""}</p>)}
        </div>
      )}
      {(j.artifacts.queries.length > 0 || j.artifacts.dashboards.length > 0) && (
        <p class="mg-hint" data-testid="artifacts">{j.artifacts.queries.length} {j.artifacts.queries.length === 1 ? "query" : "queries"} and {j.artifacts.dashboards.length} {j.artifacts.dashboards.length === 1 ? "dashboard" : "dashboards"} converted; they are listed in the report.</p>
      )}
    </>
  );
}

function Wizard({ x, st }: { x: Store; st: State }) {
  const j = st.job;
  const f = st.form;
  const srcMissing = f.scope.data && f.source.mode === "datasource" && !f.source.datasourceId; // X25.25: the source is chosen on step 1, so step 1 says so (it used to fail at the last step, far from the field)
  const stateOf = (n: number): "done" | "current" | "todo" => (n < st.step ? "done" : n === st.step ? "current" : "todo");
  const crumbs = [{ label: "Migration", onClick: () => x.backToList() }, { label: j?.name ?? "New migration" }];
  const showStep = (n: number) => st.step === n;
  return (
    <div class="mg-page" data-testid="migrate" data-view="wizard">
      <PageHeader title={j?.name ?? "New migration"} breadcrumbs={crumbs} description={j ? `${stateText(j.state)}. ${j.spec.scope.data ? `${endpointText(j.spec.source)} to ${endpointText(j.spec.sink)}.` : "Queries and dashboards only."}` : "Five steps. Nothing is contacted until you plan, and nothing is written until you confirm."}
        actions={<><HelpLink topic="migrate" section={st.step === 3 ? "preview" : "start"} />{j ? <RowMenu label="Migration actions" testId="job-menu" items={[{ id: "delete", label: "Delete migration", danger: true, disabled: BUSY.includes(j.state), onSelect: () => x.askConfirm("delete") }]} /> : null}</>} />
      <nav class="mg-steps" aria-label="Steps">
        {["Source", "What to move", "Plan", "Run", "Verify and report"].map((t, i) => {
          const n = i + 1, locked = n > 2 && !j;
          return <button key={t} type="button" class="mg-stepbtn" data-testid={`step-${n}`} aria-current={st.step === n ? "step" : undefined} disabled={locked} onClick={() => x.setStep(n)}><span>{n}</span>{t}</button>;
        })}
      </nav>
      <Problem st={st} />
      {st.tool ? <Tools x={x} st={st} /> : (
        <>
          {showStep(1) && (
            <Step n={1} title="Source" hint="Choose the system the data comes from and how to reach it." state={stateOf(1)} testId="step-source">
              {j ? <p class="mg-hint">{endpointText(j.spec.source)} ({j.spec.source.type ?? "data source"}). A migration cannot change its source after it is created.</p> : (
                <>
                  <Input label="Name" data-testid="name" value={f.name} placeholder="Splunk web logs to OpenSearch" onInput={(e) => x.setName((e.currentTarget as HTMLInputElement).value)} />
                  <Connection x={x} st={st} w="source" />
                  <div><Button data-testid="next-1" onClick={() => x.setStep(2)} disabled={!f.name.trim() || srcMissing}>Continue</Button>{srcMissing && !!f.name.trim() && <span class="nb-hint" data-testid="source-hint" role="status"> {f.source.type ? "Choose the source data source (more than one matches), or enter a new connection." : "Choose where the data comes from."}</span>}</div>
                </>
              )}
            </Step>
          )}
          {showStep(2) && (
            <Step n={2} title="What to move" hint="Pick the content, the time range and the target." state={stateOf(2)} testId="step-scope">
              {j ? (
                <p class="mg-hint" data-testid="scope-summary">{[j.spec.scope.data && "data", j.spec.scope.queries && "queries", j.spec.scope.dashboards && "dashboards"].filter(Boolean).join(", ")}{j.spec.selection.from ? `, from ${j.spec.selection.from} to ${j.spec.selection.to || "the end"}` : ""}. Target: {endpointText(j.spec.sink)}.</p>
              ) : (
                <>
                  <fieldset class="mg-fs"><legend class="mg-legend">Content</legend>
                    <div class="mg-types">
                      <Checkbox label="Data" description="Logs, traces and metrics, converted to the OpenTelemetry model." data-testid="scope-data" checked={f.scope.data} onChange={() => x.setScope("data", !f.scope.data)} />
                      <Checkbox label="Queries" description="Convert saved searches and alert queries; unsupported parts are reported." data-testid="scope-queries" checked={f.scope.queries} onChange={() => x.setScope("queries", !f.scope.queries)} />
                      <Checkbox label="Dashboards" description="Convert Grafana, OpenSearch Dashboards or Splunk dashboards so they open in Dashboards." data-testid="scope-dashboards" checked={f.scope.dashboards} onChange={() => x.setScope("dashboards", !f.scope.dashboards)} />
                    </div>
                  </fieldset>
                  {f.scope.data && (
                    <>
                      <fieldset class="mg-fs"><legend class="mg-legend">Time range</legend>
                        <div class="mg-types mg-types-row">{([["24h", "Last 24 hours"], ["7d", "Last 7 days"], ["30d", "Last 30 days"], ["all", "Everything"], ["custom", "Custom"]] as const).map(([id, l]) => <Radio key={id} name="mg-range" label={l} data-testid={`range-${id}`} checked={f.range === id} onChange={() => x.setRange(id)} />)}</div>
                      </fieldset>
                      {f.range === "custom" && <div class="mg-grid"><Input label="From (UTC)" data-testid="range-from" value={f.from} placeholder="2026-12-01T00:00:00Z" onInput={(e) => x.setTimes((e.currentTarget as HTMLInputElement).value, f.to)} /><Input label="To (UTC)" data-testid="range-to" value={f.to} placeholder="2026-12-02T00:00:00Z" onInput={(e) => x.setTimes(f.from, (e.currentTarget as HTMLInputElement).value)} /></div>}
                      <Input label="Only these indices, tables or metrics (optional)" hint="Comma separated, * matches anything. Empty moves everything the source offers." data-testid="names" value={f.names} onInput={(e) => x.setNames((e.currentTarget as HTMLInputElement).value)} />
                      <Connection x={x} st={st} w="sink" />
                    </>
                  )}
                  <div><Button data-testid="create" loading={st.busy === "create"} onClick={() => void x.create().catch(() => undefined)}>Save and continue to plan</Button></div>
                </>
              )}
            </Step>
          )}
          {showStep(3) && j && (
            <Step n={3} title="Plan" hint="A dry run: see what would move, before anything does." state={stateOf(3)} testId="step-plan">
              {j.spec.scope.data ? <PlanStep x={x} st={st} j={j} /> : <p class="mg-hint">This migration has no data to plan.</p>}
              {(j.spec.scope.queries || j.spec.scope.dashboards) && (
                <div class="mg-row" data-testid="content-tools">
                  {j.spec.scope.queries && <Button variant="outline" data-testid="open-queries" onClick={() => x.openTool("queries")}>Convert queries ({j.artifacts.queries.length})</Button>}
                  {j.spec.scope.dashboards && <Button variant="outline" data-testid="open-dashboards" onClick={() => x.openTool("dashboards")}>Import dashboards ({j.artifacts.dashboards.length})</Button>}
                </div>
              )}
              {j.spec.scope.data && <div><Button variant="ghost" data-testid="next-3" onClick={() => x.setStep(4)}>Continue to run</Button></div>}
            </Step>
          )}
          {showStep(4) && j && <Step n={4} title="Run" hint="Moves the data in the background. You can leave this page, pause and resume." state={stateOf(4)} testId="step-run"><RunStep x={x} st={st} j={j} /></Step>}
          {showStep(5) && j && <Step n={5} title="Verify and report" hint="Check the target against the source, then keep the report." state={stateOf(5)} testId="step-verify"><VerifyStep x={x} st={st} j={j} /></Step>}
        </>
      )}
      {st.tool && <div><Button variant="ghost" data-testid="close-tool" onClick={() => x.closeTool()}>Back</Button></div>}
      <Dialog open={st.confirm === "run"} onClose={() => x.askConfirm("")} title={j?.state === "paused" || j?.state === "failed" ? "Resume the migration?" : "Start the migration?"}
        description={j ? `This writes about ${num(j.plan?.estimatedRecords ?? 0)} records into ${endpointText(j.spec.sink)}. Writes are idempotent, so running again never duplicates data.` : ""}
        actions={<><Button variant="ghost" data-testid="run-cancel" onClick={() => x.askConfirm("")}>Not yet</Button><Button data-testid="run-confirm" onClick={() => void x.run(j?.state === "completed").catch(() => undefined)}>{j?.state === "paused" || j?.state === "failed" ? "Resume" : "Start"}</Button></>} />
      <Dialog open={st.confirm === "cancel"} onClose={() => x.askConfirm("")} title="Cancel this migration?" description="It stops for good and its progress is discarded. Data already written stays in the target."
        actions={<><Button variant="ghost" onClick={() => x.askConfirm("")}>Keep it</Button><Button variant="danger" data-testid="cancel-confirm" onClick={() => void x.cancel().catch(() => undefined)}>Cancel migration</Button></>} />
      <Dialog open={st.confirm === "delete"} onClose={() => x.askConfirm("")} title="Delete this migration?" description="The record, its saved credentials and its progress are removed. Data already in the target stays."
        actions={<><Button variant="ghost" onClick={() => x.askConfirm("")}>Keep it</Button><Button variant="danger" data-testid="delete-confirm" onClick={() => void x.remove().catch(() => undefined)}>Delete</Button></>} />
    </div>
  );
}

const HEAD = <PageHeader title="Migration" description="Move logs, traces and metrics from another system into OpenTelemetry storage, and convert queries and dashboards." />;

export function Migrate({ x }: { x: Store }) {
  const st = useStore(x);
  if (st.loading) return <div class="mg-page" data-testid="migrate" data-loading="true">{HEAD}<Skeleton lines={5} /></div>;
  if (!st.isAdmin) return <div class="mg-page" data-testid="migrate">{HEAD}<Alert tone="warning" title="Administrators only">Migration reads from one system and writes into another, so only an administrator can use this page.</Alert></div>;
  if (st.setupError) return <div class="mg-page" data-testid="migrate">{HEAD}<ErrorState title="Could not load migrations" message={st.setupError} retryAfter={st.setupWait} onRetry={() => void x.init()} /></div>;
  if (st.tool && st.view === "list") return <div class="mg-page" data-testid="migrate" data-view="tool">{HEAD}<Tools x={x} st={st} /><div><Button variant="ghost" data-testid="close-tool" onClick={() => x.closeTool()}>Back</Button></div></div>;
  return st.view === "wizard" ? <Wizard x={x} st={st} /> : <List x={x} st={st} />;
}
