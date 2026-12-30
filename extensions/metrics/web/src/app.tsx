import { ErrDetails, ErrText, FriendlyError } from "../../../_shared/src/errdetails";
import { humanError } from "../../../_shared/src/plain";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Badge, Button, EmptyState, Icon, Input, Select, Skeleton } from "@nebula/ui";
import { BarChart, TimeSeries } from "@nebula/ui/charts";
import { ChartPanel, Chips, DataToolbar, ErrorState, KeyHint, RangePicker, Segmented, SidePanel, ToolbarGroup, Workbench, rangeLabel } from "@nebula/ui/data";
import { rangeError } from "../../../_shared/src/timerange";
import { plain } from "../../../_shared/src/plain";
import { OptionsButton, PageTitle, RangeLinkToggle, ScopeNotes, the } from "../../../_shared/src/scope";
import { validService } from "../../../_shared/src/links";
import { HelpLink } from "../../../_shared/src/help-link";
import { ChangesStrip } from "../../../_shared/src/changes-strip";
import { lookback } from "../../../_shared/src/changes";
import { JourneyStrip } from "../../../_shared/src/journey-strip";
import { STEPS, UNITS, parseErrorSentence, rangeMs, servicesOf, suggest, type Kind, type Mode } from "./logic";
import { usePhoneFold } from "../../../_shared/src/phone-fold";
import { Builder } from "./builderview";
import { describeBuilder } from "./builder";
import type { Metrics, State } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
function useStore(x: Metrics): State {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]); // X25.flake-6: a change between the first render and this subscription is not lost
  return x.get();
}

// ---------- one query row ----------
function QueryRow({ x, st, id, text, canRemove }: { x: Metrics; st: State; id: string; text: string; canRemove: boolean }) {
  const ta = useRef<HTMLTextAreaElement>(null);
  const an = st.analyses[id], errs = an?.diagnostics.filter((d) => d.severity === "error") ?? [], warns = an?.diagnostics.filter((d) => d.severity === "warning") ?? [];
  const err = st.errors[id];
  const problems = [...errs, ...warns];
  const sync = () => { const el = ta.current; if (el) x.setCursor(id, el.selectionStart ?? el.value.length); };
  return (
    <div class="mx-q" data-testid={`query-${id}`} data-active={st.active === id}>
      <span class="mx-qid" aria-hidden="true">{id}</span>
      <div class="mx-qbody">
        <textarea ref={ta} class="mx-text" data-testid={`query-text-${id}`} aria-label={`PromQL query ${id}`} rows={2} spellcheck={false} value={text} placeholder={id === "A" ? "rate(http_server_requests_total[5m])" : "another PromQL expression"}
          aria-invalid={errs.length || err ? "true" : undefined} aria-describedby={`mx-diag-${id}`}
          onInput={(e) => { const el = e.currentTarget as HTMLTextAreaElement; x.setText(id, el.value, el.selectionStart ?? el.value.length); }}
          onFocus={sync} onClick={sync} onKeyUp={(e) => { if (!/^(Control|Meta|Shift|Alt)$/.test(e.key)) sync(); }}
          onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); void x.run(); } }} />
        <div id={`mx-diag-${id}`} class="mx-diag" aria-live="polite" data-testid={`diagnostics-${id}`}>
          {problems.slice(0, 1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"} role={d.severity === "error" ? "alert" : undefined}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}
          {problems.length > 1 && <details class="mx-more-problems"><summary>{problems.length - 1} more {problems.length === 2 ? "problem" : "problems"}</summary>
            {problems.slice(1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}</details>}
          {an?.valid && !errs.length && an.summary && <p class="nb-hint" data-testid={`summary-${id}`}>{an.summary}</p>}
          {err && st.queries.length > 1 && <p class="nb-error" role="alert" data-testid={`error-${id}`}><ErrText error={err} /></p>}
        </div>
      </div>
      {canRemove && <button type="button" class="mx-x" aria-label={`Remove query ${id}`} data-testid={`remove-${id}`} onClick={() => x.removeQuery(id)}><Icon name="x" size={14} /></button>}
    </div>
  );
}

function Suggestions({ x, st }: { x: Metrics; st: State }) {
  const q = st.queries.find((c) => c.id === st.active);
  if (!q || !q.text.trim() && !st.metrics.length) return null;
  if (st.values && st.values.items.length) {
    return <Chips label={`Values of ${st.values.label}`} lead={`${st.values.label}:`} mono testId="value-suggestions" items={st.values.items.map((v) => ({ label: v, onPick: () => x.complete(v, true) }))} />;
  }
  const comps = st.analyses[st.active]?.completions ?? [];
  if (!comps.length || !q.text.trim()) return null;
  return <Chips label="Suggestions" mono testId="completions" items={comps.slice(0, 14).map((c) => ({ key: c.kind + c.label, label: c.label, title: `${c.kind}${c.detail ? ": " + c.detail : ""}`, onPick: () => x.complete(c.insert ?? c.label) }))} />;
}

function MetricBrowser({ x, st }: { x: Metrics; st: State }) {
  const [q, setQ] = useState("");
  const list = useMemo(() => suggest(st.metrics, q, 24), [st.metrics, q]);
  if (!st.metrics.length) return st.namesNote ? <p class="nb-hint" data-testid="names-note">{st.namesNote}</p> : null;
  return (
    <details class="mx-browse" data-testid="metric-browser">
      <summary>Metrics ({st.metrics.length})</summary>
      <Input aria-label="Filter metrics" placeholder="Filter metrics" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
      <Chips label="Metric names" mono items={list.map((m) => ({ label: m, testId: `metric-${tid(m)}`, onPick: () => x.pickMetric(m) }))} />
      {st.labels.length > 0 && <p class="nb-hint">Labels: {st.labels.join(", ")}</p>}
    </details>
  );
}

// ---------- results ----------
function Results({ x, st }: { x: Metrics; st: State }) {
  if (st.status === "running" && !Object.keys(st.results).length) return <ChartPanel title="Chart" loading skeletonHeight={240} testId="loading" />;
  if (st.status === "error") { const h = humanError(st.error), sentence = parseErrorSentence(st.error) || h.summary; return <ErrorState title="The query failed" message={(<>{sentence}<ErrDetails detail={st.error} /></>) as never} testId="error" retryAfter={st.retryAfter} onRetry={() => void x.run()} />; }
  if (st.status === "idle") return <EmptyState icon="search" title={st.qmode === "builder" ? "Ready to draw" : "Run a query to see a chart"} description={st.qmode === "builder" ? "Press Run to draw this metric." : "Type PromQL above, or switch to the builder, then run it."} actions={<><span class="sc-run-hint"><KeyHint keys={["Mod", "Enter"]} />&nbsp;to run</span></>} />;
  const series = x.allSeries();
  const warns = st.queries.flatMap((q) => st.results[q.id]?.warnings ?? []);
  const note = (<>{Object.keys(st.errors).length > 0 && st.status === "ok" && <p class="nb-error" role="alert" data-testid="partial-error"><ErrText error={st.error} /></p>}{warns.map((w) => <p key={w} class="nb-hint" role="status">{w}</p>)}</>);
  if (!series.length) return <div>{note}<EmptyState icon="inbox" title="No data" description={<>{st.qmode === "builder" ? <><b>{describeBuilder(st.builder)}</b> has no samples in {the(rangeLabel(st.range))}. </> : "The query ran but returned no series in this range. "}Widen the range, check the metric name or relax a label filter.</>} actions={<><Button variant="outline" size="sm" data-testid="widen" onClick={() => x.setRange({ from: "now-24h", to: "now" })}>Try the last 24 hours</Button>{st.qmode === "builder" && st.builder.filters.length > 0 && <Button variant="ghost" size="sm" data-testid="clear-filters" onClick={() => x.patchBuilder({ filters: [] })}>Remove the filters</Button>}</>} /></div>;
  const services = servicesOf(series);
  const links = services.length > 0 && (
    <span class="mx-links" data-testid="trace-links">Traces for {services.map((v) => <a key={v} class="mx-link" href={x.tracesLinkFor(v)} data-testid={`traces-link-${tid(v)}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openTraces(v); }}>{v}</a>)}</span>
  );
  const unit = st.unit || series[0]?.unit;
  if (st.mode === "instant") {
    return (
      <ChartPanel title="Latest value per series" subtitle={<>{series.length} series</>} busy={st.status === "running"} footer={links || undefined}>
        {note}<div data-testid="instant"><BarChart label="Latest value per series" items={series.map((s) => ({ label: s.name, value: s.points[s.points.length - 1]!.v }))} unit={unit} limit={60} testId="instant-bars" /></div>
      </ChartPanel>
    );
  }
  const r = rangeMs(st.range);
  return (
    <ChartPanel title="Chart" subtitle={<>{series.length} series{st.step ? ` · step ${st.step}` : ` · step about ${x.autoStepLabel()}`}</>} busy={st.status === "running"} testId="chart-area" footer={links || undefined}
      actions={st.zoomStack.length > 0 ? <Button variant="outline" size="sm" data-testid="reset-zoom" onClick={() => void x.resetZoom()}>Reset zoom</Button> : undefined}>
      {note}
      <TimeSeries series={series} label={st.queries.length > 1 ? "Metrics, queries " + st.queries.map((q) => q.id).join(" and ") : "Metrics"} kind={st.kind} unit={st.unit || undefined} range={r ?? undefined} height={260}
        onZoom={(z) => void x.zoom(z)} testId="metrics-chart" />
    </ChartPanel>
  );
}

export function MetricsApp({ x, navigate, go }: { x: Metrics; navigate: (p: string) => void; go?: (p: string) => void }) {
  const st = useStore(x);
  const [name, setName] = useState("");
  const [copied, setCopied] = useState("");
  const [opts, setOpts] = useState(false);
  const [fold, setFold] = useState<boolean | null>(null); // null: follow the content (open once something is saved)
  const savedOpen = fold ?? st.saved.length > 0;
  const root = useRef<HTMLDivElement>(null);
  const phone = usePhoneFold(st.status === "ok", () => root.current?.querySelector("[data-testid=chart-area], [data-testid=instant]") ?? root.current?.querySelector(".mx-status"));
  // the service this chart is about: the one a pivot filtered on, else the first one in the series (Related opens logs and traces of it)
  const filt = st.builder.filters.find((f) => f.op === "=" && /^(service|service_name|job)$/.test(f.label) && validService(f.value));
  const rel = filt?.value ?? servicesOf(x.allSeries(), 1)[0] ?? "";
  const copy = async (what: "promql" | "link") => {
    const text = what === "promql" ? x.promql() : location.origin + (document.querySelector("base")?.getAttribute("href")?.replace(/\/$/, "") ?? "") + x.shareLink();
    try { await navigator.clipboard.writeText(text); setCopied(what === "promql" ? "PromQL copied." : "Link copied."); } catch { setCopied(text); }
    if (what === "link") navigate(x.shareLink()); // the address bar now holds the same link
  };
  const save = () => x.save(name, st.savedScope).then(() => setName(""), (e) => x.setNotice(String(e.message ?? e)));
  if (st.loading) return <div class="mx" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="mx"><FriendlyError title="Metrics could not start" error={st.setupError} onRetry={() => void x.init()} /></div>;
  if (!st.datasources.length) return <div class="mx"><EmptyState icon="inbox" title="No Prometheus data source" description="Metrics needs a Prometheus datasource. An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => (go ?? navigate)("/settings/datasources")}>Open Data sources</Button>} /></div>;
  const hasText = st.queries.some((q) => q.text.trim());
  return (
    <div class="mx" data-testid="metrics" ref={root}>
      <DataToolbar testId="scope-bar" label="Metrics scope" summary={st.mode === "instant" ? `Instant, ${rangeLabel(st.range)}` : rangeLabel(st.range)} secondary={opts ? <>
        {st.mode === "range" && <ToolbarGroup label="Step" inline><Select aria-label="Step" data-testid="step-select" value={st.step} onChange={(e) => x.setStep((e.currentTarget as HTMLSelectElement).value)} options={STEPS.map((v) => ({ value: v, label: v || `Auto (about ${x.autoStepLabel()})` }))} /></ToolbarGroup>}
        <ToolbarGroup label="Unit" inline><Select aria-label="Unit" data-testid="unit-select" value={st.unit} onChange={(e) => x.setUnit((e.currentTarget as HTMLSelectElement).value)} options={UNITS.map((u) => ({ value: u.id, label: u.label }))} /></ToolbarGroup>
        {st.mode === "range" && <ToolbarGroup label="Chart" inline><Segmented label="Chart type" value={st.kind} onChange={(k) => x.setKind(k as Kind)} options={[{ value: "line", label: "Lines", testId: "kind-line" }, { value: "area", label: "Area", testId: "kind-area" }, { value: "bars", label: "Bars", testId: "kind-bars" }]} /></ToolbarGroup>}
        <ToolbarGroup label="Query type" inline><Segmented label="Query type" value={st.mode} onChange={(m) => x.setMode(m as Mode)} options={[{ value: "range", label: "Range", testId: "mode-range" }, { value: "instant", label: "Instant", testId: "mode-instant" }]} /></ToolbarGroup>
      </> : undefined} actions={<>
        <HelpLink topic="metrics" section="query" />
        <span class="sc-run-hint"><KeyHint keys={["Mod", "Enter"]} label="Run the queries" /></span>
        <Button data-testid="run" onClick={() => { phone.arm(); void x.run(); }} loading={st.status === "running"}>Run</Button>
      </>}>
        <PageTitle>Metrics</PageTitle>
        <ToolbarGroup label="Data source" primary><Select aria-label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => void x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} /></ToolbarGroup>
        <ToolbarGroup label={st.mode === "instant" ? "Evaluate at the end of" : "Time range"}><RangePicker value={st.range} validate={rangeError} onChange={(r) => x.setRange(r)} label={st.mode === "instant" ? "Evaluate at the end of" : "Time range"} />
          <RangeLinkToggle linked={st.linked} onChange={(l) => x.setLinked(l)} /></ToolbarGroup>
        <ToolbarGroup label="More"><OptionsButton open={opts} onToggle={() => setOpts(!opts)} /></ToolbarGroup>
      </DataToolbar>
      <JourneyStrip path="/metrics" navigate={(p) => (go ?? navigate)(p)} related={rel ? [
        { kind: "logs", label: `Logs for ${rel}`, href: x.logsHref(rel), go: () => x.openLogs(rel) },
        { kind: "traces", label: `Traces for ${rel}`, href: x.tracesLinkFor(rel), go: () => x.openTraces(rel) },
      ] : []} />
      <ChangesStrip ctx={x.ctx} range={lookback(st.range)} service={filt?.value} choices={servicesOf(x.allSeries(), 8)} go={(p) => (go ?? navigate)(p)} />
      {phone.folded && <div class="mx-fold" data-testid="query-summary"><span class="mx-fold-text">{st.qmode === "builder" ? describeBuilder(st.builder) : st.queries.map((q) => q.text.trim()).filter(Boolean).join("  |  ") || "No query"}</span><Button size="sm" variant="outline" data-testid="edit-query" onClick={phone.edit}>Edit query</Button></div>}
      <div class="mx-queries" data-mode={st.qmode} hidden={phone.folded}>
        {st.qmode === "builder" ? <Builder x={x} st={st} /> : (
          <>
            <QueryRow x={x} st={st} id="A" text={st.queries[0]!.text} canRemove={st.queries.length > 1} />
            <p class="mx-modebar">{x.canBuild() ? <button type="button" class="sc-btn" data-testid="to-builder" onClick={() => { try { x.setQueryMode("builder"); } catch (e) { x.setNotice((e as Error).message); } }}>Use the builder</button> : <span class="nb-hint" data-testid="no-builder">This PromQL has no builder form; it stays PromQL.</span>}</p>
          </>
        )}
        {st.queries.slice(1).map((q) => <QueryRow key={q.id} x={x} st={st} id={q.id} text={q.text} canRemove />)}
        {st.qmode === "promql" && <Suggestions x={x} st={st} />}
        <div class="mx-qactions">
          <Button size="sm" variant="outline" data-testid="add-query" disabled={st.queries.length >= 6} onClick={() => x.addQuery()}><Icon name="plus" size={14} />Add query</Button>
          <Button size="sm" variant="ghost" data-testid="copy-promql" disabled={!st.queries.find((q) => q.id === st.active)?.text.trim()} onClick={() => void copy("promql")}><Icon name="copy" size={14} />Copy as PromQL</Button>
          <Button size="sm" variant="ghost" data-testid="share" disabled={!hasText} onClick={() => void copy("link")}><Icon name="external" size={14} />Copy link</Button>
          {copied && <span class="nb-hint" data-testid="copied">{copied}</span>}
        </div>
      </div>
      <div class="mx-status sc-notes" aria-live="polite">
        <ScopeNotes banner={st.bannerOpen ? <>Showing {describeBuilder(st.builder)} from {x.ds()?.name} for {the(rangeLabel(st.range))}. Nothing to fill in; change the metric, filters or range any time.</> : null} widened={st.widened} range={st.range} onDismiss={() => x.dismissBanner()} onUndo={() => x.undoWiden()} />
        {st.status === "ok" && <p class="sc-meta" data-testid="status"><Icon name="check" size={13} /> {x.allSeries().length} series in {Math.max(0, ...Object.values(st.results).map((r) => r.ms))} ms</p>}
        {st.notice && <p class="nb-hint" data-testid="notice">{plain(st.notice) || st.notice}</p>}
      </div>
      <Workbench id="metrics.main" sidebarLabel="saved queries" defaultSize={256} sidebar={<>
        <MetricBrowser x={x} st={st} />
        <SidePanel title="Saved queries" count={st.saved.length} testId="saved" label="Saved queries" collapsible open={savedOpen} onToggle={() => setFold(!savedOpen)}>
          <form class="mx-save" onSubmit={(e) => { e.preventDefault(); if (name.trim() && hasText) void save(); }}>
            <Input aria-label="Name for this query" data-testid="save-name" placeholder="Name this query" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
            <Button size="sm" variant="outline" type="submit" data-testid="save" disabled={!name.trim() || !hasText}>Save</Button>
            <select class="nb-select nb-select-sm mx-scope" aria-label="Who can see it" value={st.savedScope} onChange={(e) => x.setSavedScope((e.currentTarget as HTMLSelectElement).value as "user" | "tenant")}>
              <option value="user">Only me</option><option value="tenant">Workspace (admin)</option>
            </select>
          </form>
          {!st.saved.length ? <p class="nb-hint mx-sidehint">Nothing saved yet.</p> : (
            <ul class="mx-saved">
              {st.saved.map((q) => (
                <li key={q.scope + q.id}>
                  <button type="button" class="mx-open" data-testid={`saved-${tid(q.name)}`} onClick={() => void x.openSaved(q.id)}><span class="mx-open-name">{q.name}</span>{q.scope === "tenant" && <Badge tone="info">shared</Badge>}</button>
                  <button type="button" class="mx-del" aria-label={`Delete ${q.name}`} onClick={() => void x.deleteSaved(q.id)}><Icon name="trash" size={14} /></button>
                  <span class="nb-hint mx-owner" data-testid={`owner-${tid(q.name)}`}>by {q.owner || "unknown"}</span>
                </li>
              ))}
            </ul>
          )}
        </SidePanel>
      </>}>
        <Results x={x} st={st} />
      </Workbench>
    </div>
  );
}
