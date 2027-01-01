import { FriendlyError } from "../../../_shared/src/errdetails";
import { useEffect, useRef, useState } from "preact/hooks";
import { Badge, Button, EmptyState, Icon, Input, Select, Skeleton, Tabs } from "@nebula/ui";
import { ChartPanel, DataToolbar, ErrorState, KeyHint, RangePicker, RowMenu, ToolbarGroup, rangeLabel } from "@nebula/ui/data";
import { rangeError } from "../../../_shared/src/timerange";
import { OptionsButton, PageTitle, RangeLinkToggle, ScopeNotes, the } from "../../../_shared/src/scope";
import { validService } from "../../../_shared/src/links";
import { plural } from "../../../_shared/src/count";
import { usePhoneFold } from "../../../_shared/src/phone-fold";
import { HelpLink } from "../../../_shared/src/help-link";
import { ChangesStrip } from "../../../_shared/src/changes-strip";
import { lookback } from "../../../_shared/src/changes";
import { JourneyStrip } from "../../../_shared/src/journey-strip";
import { trailAt } from "../../../_shared/src/journey";
import { refusalsOf, type CorrRow } from "../../../_shared/src/correlate";
import type { ExtensionContext } from "@nebula/sdk";
import { fmtMs, pct, type Node, type TraceRow } from "./model";
import type { Backend } from "./queries";
import { Waterfall } from "./waterfall";
import type { State, TraceStore } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
function useStore(x: TraceStore): State {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]); // X25.flake-6: a change between the first render and this subscription is not lost
  return x.get();
}
const fmtStart = (ms: number) => (ms ? new Date(ms).toISOString().replace("T", " ").slice(0, 19) + "Z" : "");
const tid2 = tid;

// ---------- search ----------
function Bar({ value, max, error, label }: { value: number; max: number; error?: boolean; label: string }) {
  const w = max > 0 ? Math.max(2, (value / max) * 100) : 2;
  return (
    <svg class="tr-bar" viewBox="0 0 100 12" width="100" height="12" role="img" aria-label={label}>
      <rect class="tr-bar-bg" x="0" y="2" width="100" height="8" rx="2" />
      <rect class={error ? "tr-bar-fg tr-bar-err" : "tr-bar-fg"} x="0" y="2" width={w} height="8" rx="2" />
    </svg>
  );
}

function Pivot({ href, label, go, testId }: { href: string; label: string; go: () => void; testId?: string }) {
  return <a class="tr-link tr-pivot" href={href} data-testid={testId} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); go(); }}>{label}</a>;
}

function Results({ x, st, onService }: { x: TraceStore; st: State; onService?: (service: string) => void }) {
  const r = st.search;
  if (r.phase === "idle") return <ChartPanel title="Traces" loading skeletonHeight={200} testId="loading" />;
  if (r.phase === "error") return <FriendlyError title="The search failed" error={r.error} retryAfter={r.retryAfter} testId="search-error" onRetry={() => void x.search()} retrying={false} />;
  if (r.phase === "loading" && !r.rows.length) return <ChartPanel title="Traces" loading skeletonHeight={200} testId="loading" />;
  if (!r.rows.length) {
    const any = st.form.service || st.form.operation || st.form.minMs || st.form.maxMs || st.form.tags || st.form.status !== "any";
    return <EmptyState icon="inbox" title="No traces match" description={<>{any ? "No trace matches these filters" : "No traces arrived"} in {the(rangeLabel(st.range))}. Widen the time range{any ? " or relax a filter" : ""}.</>}
      actions={<>{st.range.from !== "now-24h" && <Button data-testid="widen" onClick={() => x.setRange({ from: "now-24h", to: "now" })}>Widen to last 24 hours</Button>}{any && <Button variant="outline" size="sm" data-testid="clear-filters" onClick={() => { x.resetForm(); void x.search(); }}>Clear the filters</Button>}</>} />;
  }
  const max = Math.max(...r.rows.map((t) => t.durationMs), 0.001);
  const errored = r.rows.filter((t) => t.errors > 0).length, slowest = r.rows.reduce((m, t) => (t.durationMs > m.durationMs ? t : m), r.rows[0]);
  const sorted = r.rows.map((t) => t.durationMs).sort((u, v) => u - v), median = sorted[sorted.length >> 1];
  const svcs = st.red.phase === "ok" ? st.red.rows.slice(0, 8) : [];
  const rmax = Math.max(...svcs.map((v) => v.p95), 0.001);
  return (
    <div class="tr-split" data-testid="trace-split">
    <div class="tr-main">
    <dl class="tr-stats" data-testid="trace-summary" aria-label="Summary of these results">
      <div><dt>Traces</dt><dd>{r.rows.length}</dd></div>
      <div data-tone={errored ? "danger" : undefined}><dt>With errors</dt><dd>{errored}</dd></div>
      <div><dt>Median</dt><dd>{fmtMs(median)}</dd></div>
      <div><dt>Slowest</dt><dd><a class="tr-link" href={x.traceHref(slowest.traceId)} data-testid="trace-slowest" onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openTrace(slowest.traceId); }}>{fmtMs(slowest.durationMs)}</a></dd></div>
    </dl>
    <ChartPanel title="Traces" subtitle={<span class="tr-meta-ok" data-testid="search-status"><Icon name="check" size={13} /> {plural(r.rows.length, "trace")} in {r.ms} ms</span>} busy={r.phase === "loading"}
      footer={st.dsId && x.backend() === "opensearch" ? "Counts include only the spans that match your filters." : "Spans, errors and duration cover the whole trace."}>
      <div class="tr-wrap">
        <table class="tr-table tr-cards" data-testid="trace-results">
          <caption class="nb-sr">Traces matching the filters</caption>
          <thead><tr><th scope="col">Start (UTC)</th><th scope="col">Root</th><th scope="col">Trace</th><th scope="col" class="nb-num">Spans</th><th scope="col" class="nb-num">Errors</th><th scope="col">Duration</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
          <tbody>
            {r.rows.map((t: TraceRow, i) => (
              <tr key={t.traceId} data-testid={`trace-row-${i}`} data-trace={t.traceId}>
                <td class="tr-start" data-label="Start (UTC)">{fmtStart(t.startMs)}</td>
                <td data-label="Root">{t.rootService ? <><b>{t.rootService}</b> {t.rootOperation}</> : <span class="nb-hint">{t.rootOperation || "not in range"}</span>}</td>
                <td data-label="Trace"><a class="tr-link tr-mono" href={x.traceHref(t.traceId)} data-testid={`trace-open-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openTrace(t.traceId); }}>{t.traceId.slice(0, 12)}</a></td>
                <td class="nb-num" data-label="Spans">{t.spans}</td>
                <td class="nb-num" data-label="Errors">{t.errors ? <Badge tone="danger">{t.errors}</Badge> : "0"}</td>
                <td data-label="Duration"><div class="tr-dur"><Bar value={t.durationMs} max={max} error={t.errors > 0} label={`Duration ${fmtMs(t.durationMs)}`} /><span class="nb-num tr-dur-n">{fmtMs(t.durationMs)}</span></div></td>
                <td class="tr-act" data-label="Actions"><RowMenu label={`Actions for trace ${t.traceId.slice(0, 12)}`} testId={`trace-menu-${i}`} items={[
                  { id: "open", label: "Open trace", icon: "external", onSelect: () => x.openTrace(t.traceId) },
                  ...(t.rootService ? [{ id: "metrics", label: `Metrics for ${t.rootService}`, icon: "layers", testId: `metrics-link-${i}`, onSelect: () => x.openMetrics(t.rootService) }] : []),
                ]} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </ChartPanel>
    </div>
    {svcs.length > 0 && onService && (
      <aside class="tr-side" aria-label="Services in this range" data-testid="trace-services-side">
        <h2 class="tr-side-h">Services in this range</h2>
        <ul class="tr-side-list">{svcs.map((v) => (
          <li key={v.service}><button type="button" class="tr-svc-row" data-testid={`side-svc-${tid(v.service)}`} onClick={() => onService(v.service)}>
            <span class="tr-svc-top"><b>{v.service}</b><span class="nb-num">{v.requests} req</span></span>
            <span class="tr-svc-bot"><Bar value={v.p95} max={rmax} label={`p95 ${fmtMs(v.p95)}`} /><span class="nb-num">p95 {fmtMs(v.p95)}</span>{v.errorRate > 0 && <Badge tone={v.errorRate > 0.05 ? "danger" : "warning"}>{pct(v.errorRate)} errors</Badge>}</span>
          </button></li>))}
        </ul>
      </aside>
    )}
    </div>
  );
}

function SearchForm({ x, st }: { x: TraceStore; st: State }) {
  const f = st.form, set = (p: Partial<State["form"]>) => x.setForm(p);
  const [opts, setOpts] = useState(false);
  const active = !!(f.service || f.status !== "any" || f.minMs || f.operation || f.maxMs || f.tags);
  const [fil, setFil] = useState(active); // the filter bar is folded until asked for (it opens by itself when a filter comes in force, a link or the agent): the list is the first thing on the page
  useEffect(() => { if (active) setFil(true); }, [active]);
  const b = x.backend();
  const go = (e: Event) => { e.preventDefault(); void x.search(); };
  // status and the typed filters apply as soon as they are chosen; the text boxes on Enter or when you leave them
  useEffect(() => { void x.loadRed(); }, [st.dsId, st.range.from, st.range.to]);
  return (
    <form class="tr-form" onSubmit={go} aria-label="Trace search" data-testid="search-form" onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); void x.search(); } }}>
      <DataToolbar testId="scope-bar" label="Traces scope" summary={rangeLabel(st.range)} actions={<>
        <HelpLink topic="traces" section="search" />
        <span class="sc-run-hint"><KeyHint keys={["Mod", "Enter"]} label="Search" /></span>
        <Button type="submit" data-testid="search" loading={st.search.phase === "loading"}>Search</Button>
      </>} secondary={opts ? <>
        <div class="tr-filters">
          <Input label="Operation" data-testid="f-operation" value={f.operation} onInput={(e) => set({ operation: (e.currentTarget as HTMLInputElement).value })} />
          <Input label="Max duration" data-testid="f-max" inputMode="decimal" placeholder="e.g. 2s" value={f.maxMs} onInput={(e) => set({ maxMs: (e.currentTarget as HTMLInputElement).value })} />
          <Input label="Limit" data-testid="f-limit" inputMode="numeric" value={f.limit} onInput={(e) => set({ limit: (e.currentTarget as HTMLInputElement).value })} />
          <label class="nb-field tr-tags"><span class="nb-label">Tags (key=value, one per line)</span>
            <textarea class="nb-input tr-ta" rows={1} data-testid="f-tags" value={f.tags} onInput={(e) => set({ tags: (e.currentTarget as HTMLTextAreaElement).value })} /></label>
        </div>
        {b && <Sources x={x} st={st} b={b} />}
      </> : undefined}>
        <PageTitle>Traces</PageTitle>
        <ToolbarGroup label="Data source" primary><Select aria-label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} /></ToolbarGroup>
        <ToolbarGroup label="Time range"><RangePicker value={st.range} validate={rangeError} onChange={(r) => x.setRange(r)} />
          <RangeLinkToggle linked={st.linked} onChange={(l) => x.setLinked(l)} /></ToolbarGroup>
        <ToolbarGroup label="More"><button type="button" class="sc-btn sc-opt" data-testid="filters-toggle" aria-expanded={fil} aria-controls="tr-fbar" onClick={() => setFil(!fil)}>Filters{active ? " (on)" : ""}</button><OptionsButton open={opts} onToggle={() => setOpts(!opts)} /></ToolbarGroup>
      </DataToolbar>
      <datalist id="tr-services">{st.red.rows.map((r) => <option key={r.service} value={r.service} />)}</datalist>
      {fil && <div class="tr-fbar" id="tr-fbar" role="group" aria-label="Trace filters" data-testid="filter-bar">
        <Input label="Service" data-testid="f-service" list="tr-services" placeholder="Any service" value={f.service} onInput={(e) => set({ service: (e.currentTarget as HTMLInputElement).value })} onChange={() => void x.search()} />
        
        <Select label="Status" data-testid="f-status" value={f.status} onChange={(e) => { set({ status: (e.currentTarget as HTMLSelectElement).value as State["form"]["status"] }); void x.search(); }} options={[{ value: "any", label: "Any" }, { value: "error", label: "Error" }, { value: "ok", label: "Not error" }]} />
        <Input label="Slower than" data-testid="f-min" inputMode="decimal" placeholder="e.g. 500ms" value={f.minMs} onInput={(e) => set({ minMs: (e.currentTarget as HTMLInputElement).value })} onChange={() => void x.search()} />
        {(f.service || f.status !== "any" || f.minMs || f.operation || f.maxMs || f.tags) && <Button type="button" variant="ghost" size="sm" data-testid="clear" onClick={() => { x.resetForm(); void x.search(); }}>Clear filters</Button>}
      </div>}
    </form>
  );
}

function Sources({ x, st, b }: { x: TraceStore; st: State; b: Backend }) {
  const src = st.sources[b];
  const [err, setErr] = useState("");
  const apply = (p: Partial<typeof src>) => x.setSources(b, { ...src, ...p }).then(() => setErr(""), (e) => setErr(String(e.message ?? e)));
  const noun = b === "opensearch" ? "index" : "table";
  return (
    <details class="tr-src"><summary>Where the data lives</summary>
      <div class="tr-row">
        <Input label={`Trace ${noun}`} data-testid="src-traces" value={src.traces} onChange={(e) => void apply({ traces: (e.currentTarget as HTMLInputElement).value.trim() })} />
        <Input label={`Log ${noun}`} data-testid="src-logs" value={src.logs} error={err || undefined} onChange={(e) => void apply({ logs: (e.currentTarget as HTMLInputElement).value.trim() })} />
        {st.datasources.length > 1 && <Select label="Logs from" data-testid="log-ds" value={st.logDsId} onChange={(e) => x.setLogDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: d.name }))} />}
      </div>
    </details>
  );
}

// ---------- services (RED) and dependencies ----------
function Services({ x, st, onTraces }: { x: TraceStore; st: State; onTraces: (service: string) => void }) {
  useEffect(() => { void x.loadRed(); }, [st.dsId, st.range.from, st.range.to]);
  const r = st.red;
  if (r.phase === "error") return <FriendlyError title="Could not load service metrics" error={r.error} retryAfter={r.retryAfter} testId="red-error" onRetry={() => void x.loadRed()} />;
  if (r.phase !== "ok") return <ChartPanel title="Services" loading skeletonHeight={160} />;
  if (!r.rows.length) return <EmptyState icon="inbox" title="No server spans in this range" description="Widen the time range, or check that the trace source holds server spans." />;
  const max = Math.max(...r.rows.map((s) => s.p95), 0.001);
  return (
    <ChartPanel title="Services" subtitle="rate, errors and duration from server spans">
      <div class="tr-wrap">
        <table class="tr-table tr-cards" data-testid="red-table">
          <caption class="nb-sr">Rate, errors and duration per service, from server spans</caption>
          <thead><tr><th scope="col">Service</th><th scope="col" class="nb-num">Requests</th><th scope="col" class="nb-num">Rate /s</th><th scope="col" class="nb-num">Errors</th><th scope="col">p95</th><th scope="col" class="nb-num">p50</th><th scope="col" class="nb-num">p99</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
          <tbody>{r.rows.map((s) => (
            <tr key={s.service} data-testid={`red-${tid(s.service)}`}>
              <th scope="row"><a class="tr-link" href={`/traces?service=${encodeURIComponent(s.service)}`} data-testid={`red-traces-${tid(s.service)}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); onTraces(s.service); }}>{s.service}</a></th><td class="nb-num" data-label="Requests">{s.requests}</td><td class="nb-num" data-label="Rate /s">{s.ratePerSec.toFixed(s.ratePerSec < 1 ? 3 : 1)}</td>
              <td class="nb-num" data-label="Errors">{s.errorRate > 0 ? <Badge tone={s.errorRate > 0.05 ? "danger" : "warning"}>{pct(s.errorRate)}</Badge> : "0%"} <span class="nb-hint">({s.errors})</span></td>
              <td data-label="p95"><div class="tr-dur"><Bar value={s.p95} max={max} label={`p95 ${fmtMs(s.p95)}`} /><span class="nb-num tr-dur-n">{fmtMs(s.p95)}</span></div></td><td class="nb-num" data-label="p50">{fmtMs(s.p50)}</td><td class="nb-num" data-label="p99">{fmtMs(s.p99)}</td>
              <td class="tr-act" data-label="Actions"><RowMenu label={`Actions for ${s.service}`} testId={`red-menu-${tid(s.service)}`} items={[
                { id: "traces", label: "Show traces", icon: "list", onSelect: () => onTraces(s.service) },
                { id: "metrics", label: "Open metrics", icon: "layers", testId: `red-metrics-${tid(s.service)}`, onSelect: () => x.openMetrics(s.service) },
              ]} /></td>
            </tr>))}</tbody>
        </table>
      </div>
    </ChartPanel>
  );
}
function Dependencies({ x, st }: { x: TraceStore; st: State }) {
  useEffect(() => { void x.loadDeps(); }, [st.dsId, st.range.from, st.range.to]);
  const d = st.deps;
  if (d.phase === "error") return <FriendlyError title="Could not load dependencies" error={d.error} retryAfter={d.retryAfter} testId="deps-error" onRetry={() => void x.loadDeps()} />;
  if (d.phase !== "ok") return <ChartPanel title="Dependencies" loading skeletonHeight={160} />;
  if (!d.edges.length) return <EmptyState icon="inbox" title="No calls between services found" description={`Looked at the latest ${d.sampled} spans in this range.`} />;
  return (
    <ChartPanel title="Dependencies" subtitle="who calls whom" footer={`From the latest ${d.sampled} spans in the range; a call is counted when both the caller span and the callee span are in that sample.`}>
      <div class="tr-wrap">
        <table class="tr-table tr-cards" data-testid="deps-table">
          <caption class="nb-sr">Calls between services</caption>
          <thead><tr><th scope="col">Caller</th><th scope="col" aria-hidden="true" /><th scope="col">Callee</th><th scope="col" class="nb-num">Calls</th><th scope="col" class="nb-num">Errors</th><th scope="col" class="nb-num">Avg duration</th></tr></thead>
          <tbody>{d.edges.map((e) => (
            <tr key={e.caller + e.callee} data-testid={`dep-${tid(e.caller)}-${tid(e.callee)}`}><td data-label="Caller">{e.caller}</td><td class="tr-arrow" aria-hidden="true">{"\u2192"}</td><td data-label="Callee">{e.callee}</td><td class="nb-num" data-label="Calls">{e.calls}</td><td class="nb-num" data-label="Errors">{e.errors}</td><td class="nb-num" data-label="Avg duration">{fmtMs(e.avgMs)}</td></tr>))}</tbody>
        </table>
      </div>
    </ChartPanel>
  );
}

export function SearchPage({ x }: { x: TraceStore }) {
  const st = useStore(x);
  const [tab, setTab] = useState("traces");
  const root = useRef<HTMLDivElement>(null);
  const phone = usePhoneFold(st.search.phase === "ok", () => root.current?.querySelector("[role=tablist]") ?? root.current?.querySelector("[data-testid=trace-results]"));
  useEffect(() => { if (st.ready && st.dsId && st.search.phase === "idle") void x.openList(); }, [st.ready, st.dsId, st.search.phase]);
  if (st.loading) return <div class="tr" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="tr"><FriendlyError title="Traces could not start" error={st.setupError} onRetry={() => void x.init()} /></div>;
  if (!st.datasources.length) return <div class="tr"><h1 class="nb-page-title" data-testid="empty-page-title" style={{ marginBottom: "12px" }}>Traces</h1><EmptyState icon="inbox" title="No data source with traces" description="Traces needs an OpenSearch or ClickHouse datasource holding OpenTelemetry spans. An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => x.navigate("/settings/datasources")}>Open Data sources</Button>} /></div>;
  const svc = validService(st.form.service.trim()) ? st.form.service.trim() : "";
  const showTraces = (service: string) => { x.setForm({ service }); setTab("traces"); void x.search(); };
  return (
    <div class="tr" data-testid="traces" ref={root}>
      {phone.folded && <div class="tr-fold" data-testid="query-summary"><span class="tr-fold-text">{[svc || "All services", rangeLabel(st.range), st.form.status !== "any" ? (st.form.status === "error" ? "errors only" : "not errors") : ""].filter(Boolean).join(", ")}</span><Button size="sm" variant="outline" data-testid="edit-query" onClick={phone.edit}>Edit search</Button></div>}
      <div hidden={phone.folded} class="tr-formwrap" onSubmitCapture={phone.arm}><SearchForm x={x} st={st} /></div>
      <JourneyStrip path="/traces" navigate={(p) => x.navigate(p)} related={svc ? [
        { kind: "logs", label: `Logs for ${svc}`, href: x.logsHref(svc), go: () => x.openLogs(svc) },
        { kind: "metrics", label: `Metrics for ${svc}`, href: x.metricsHref(svc), go: () => x.openMetrics(svc) },
      ] : []} />
      <ChangesStrip ctx={x.ctx} range={lookback(st.range)} service={svc || undefined} prefer={{ datasource: st.logDsId || st.dsId, source: st.sources[(x.ds()?.type as "opensearch" | "clickhouse") ?? "opensearch"]?.logs }} go={(p) => x.navigate(p)} />
      <div class="sc-notes" aria-live="polite">
        <ScopeNotes banner={st.bannerOpen ? <>Showing the latest traces from {x.ds()?.name} for {the(rangeLabel(st.range))}. Nothing to fill in; filter or change the range any time.</> : null} widened={st.widened} range={st.range} onDismiss={() => x.dismissBanner()} onUndo={() => x.undoWiden()} />
      </div>
      <Tabs label="Trace views" value={tab} onChange={setTab} tabs={[
        { id: "traces", label: "Traces", content: <Results x={x} st={st} onService={showTraces} /> },
        { id: "services", label: "Services", content: <Services x={x} st={st} onTraces={showTraces} /> },
        { id: "deps", label: "Dependencies", content: <Dependencies x={x} st={st} /> },
      ]} />
    </div>
  );
}

// ---------- one trace ----------
function Detail({ x, st, n }: { x: TraceStore; st: State; n: Node }) {
  const s = n.span, t0 = st.trace.info?.startMs ?? s.startMs;
  // G8.2: where this span leads, from the correlation records (its service's logs over its time window by default); the refusals are said, not dropped
  const [corr, setCorr] = useState<CorrRow>({ links: [] });
  useEffect(() => { let live = true; setCorr({ links: [] }); void x.correlateSpan(s).then((r) => { if (live) setCorr(r); }); return () => { live = false; }; }, [x, st.trace.id, s.spanId]);
  const here = corr.links.filter((l) => l.page !== "/traces");
  const attrs = Object.entries(s.attributes);
  return (
    <section class="tr-detail" aria-label="Span detail" data-testid="span-detail">
      <h2 class="tr-h2">{s.operation}</h2>
      <dl class="tr-dl">
        <dt>Service</dt><dd data-testid="d-service">{s.service}</dd>
        <dt>Status</dt><dd>{s.isError ? <Badge tone="danger">{s.status || "error"}</Badge> : s.status || "unset"}</dd>
        <dt>Kind</dt><dd>{s.kind || "n/a"}</dd>
        <dt>Start</dt><dd>+{fmtMs(s.startMs - t0)}</dd>
        <dt>Duration</dt><dd data-testid="d-duration">{fmtMs(s.durationMs)} <span class="nb-hint">(self {fmtMs(x.selfTime(n))})</span></dd>
        <dt>Span id</dt><dd class="tr-mono">{s.spanId}</dd>
        <dt>Parent</dt><dd class="tr-mono">{s.parentSpanId || "none (root)"}</dd>
      </dl>
      {(here.length > 0 || refusalsOf(corr).length > 0) && <div class="tr-related" data-testid="span-links" aria-label="Related to this span">
        {here.map((l, i) => <a key={l.name + i} class="tr-link" href={l.href} data-testid={`span-link-${i}`} data-record={l.name} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openLink(l.href); }}>{l.title}</a>)}
        {refusalsOf(corr).map((f) => <p key={f.name + f.field} class="nb-hint" data-testid="span-link-refused">No link for "{f.title}": {f.reason}.</p>)}
      </div>}
      <h3 class="tr-h3">Attributes</h3>
      {attrs.length ? <dl class="tr-dl" data-testid="d-attrs">{attrs.map(([k, v]) => [<dt key={k + "k"} class="tr-mono">{k}</dt>, <dd key={k + "v"} class="tr-mono">{typeof v === "object" ? JSON.stringify(v) : String(v)}</dd>])}</dl> : <p class="nb-hint">None.</p>}
      <h3 class="tr-h3">Events</h3>
      {s.events.length ? <ul class="tr-events" data-testid="d-events">{s.events.map((e, i) => <li key={i}><b>{e.name}</b>{e.timeMs ? <span class="nb-hint"> +{fmtMs(e.timeMs - t0)}</span> : null}{e.attributes && Object.keys(e.attributes).length ? <span class="tr-mono"> {JSON.stringify(e.attributes)}</span> : null}</li>)}</ul> : <p class="nb-hint">No events recorded for this span.</p>}
    </section>
  );
}
function Logs({ x, st }: { x: TraceStore; st: State }) {
  const l = st.trace.logs;
  return (
    <section class="tr-logs" aria-label="Linked logs" data-testid="linked-logs">
      <h2 class="tr-h2">Logs</h2>
      <div class="tr-row">
        <label class="tr-check"><input type="checkbox" data-testid="logs-span-only" checked={l.spanOnly} onChange={(e) => void x.loadLogs((e.currentTarget as HTMLInputElement).checked)} /> Only the selected span</label>
        {l.link && <a class="tr-link" data-testid="logs-explorer" href={l.link} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openExternal(l.link); }}>Open in Explorer</a>}
      </div>
      {l.phase === "error" ? <FriendlyError compact title="Could not load logs" error={l.error} retryAfter={l.retryAfter} testId="logs-error" onRetry={() => void x.loadLogs(l.spanOnly)} />
        : l.phase === "loading" && !l.rows.length ? <Skeleton lines={3} />
        : !l.rows.length ? <p class="nb-hint" data-testid="logs-empty">No log lines carry this trace id.</p>
        : <table class="tr-table" data-testid="logs-table"><caption class="nb-sr">Log lines of the trace</caption><thead><tr><th scope="col">Time</th><th scope="col">Service</th><th scope="col">Level</th><th scope="col">Message</th></tr></thead>
          <tbody>{l.rows.map((r, i) => <tr key={i} data-span={r.spanId}><td class="nb-num">{fmtStart(r.timeMs).slice(11)}</td><td>{r.service}</td><td>{r.severity && <Badge tone={/err|fatal|crit/i.test(r.severity) ? "danger" : /warn/i.test(r.severity) ? "warning" : "neutral"}>{r.severity}</Badge>}</td><td class="tr-msg">{r.body}</td></tr>)}</tbody></table>}
    </section>
  );
}

/** The trace id, shortened in the middle (the full id is the tooltip and what Copy puts on the clipboard). */
function TraceId({ id }: { id: string }) {
  const [done, setDone] = useState(false);
  const short = id.length > 16 ? `${id.slice(0, 8)}...${id.slice(-6)}` : id;
  const copy = async () => { try { await navigator.clipboard.writeText(id); setDone(true); setTimeout(() => setDone(false), 1500); } catch { /* clipboard blocked: the title still shows the id */ } };
  return <span class="tr-id"><code class="tr-mono" title={id} data-testid="trace-id" data-full={id}>{short}</code><button type="button" class="tr-copy" aria-label="Copy trace id" data-testid="copy-trace-id" onClick={() => void copy()}><Icon name={done ? "check" : "copy"} size={13} /></button></span>;
}

export function TracePage({ x, id, ds }: { x: TraceStore; id: string; ds?: string }) {
  const st = useStore(x);
  useEffect(() => { if (st.ready && (x.get().trace.id !== id || x.get().trace.phase === "error")) void x.loadTrace(id, ds || undefined); }, [st.ready, id, ds]);
  const t = st.trace;
  if (st.loading) return <div class="tr" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="tr"><FriendlyError title="Traces could not start" error={st.setupError} onRetry={() => void x.init()} /></div>;
  const rows = x.rows(), sel = x.selectedNode(), info = t.info;
  const hasChip = trailAt("/traces/x").length > 0;
  return (
    <div class="tr" data-testid="trace-page">
      {/* P10-13: one way back (the chip of a pivot, else the Traces link); Related sits under the title, so the title is the first thing on a phone */}
      {hasChip ? <JourneyStrip path="/traces/x" navigate={(p) => x.navigate(p)} related={[]} part="back" />
        : <p class="tr-back"><a class="tr-link" href="/traces" data-testid="back" onClick={(e) => { e.preventDefault(); x.navigate("/traces"); }}><Icon name="chevron-left" size={14} /> Traces</a></p>}
      {t.phase === "loading" || t.phase === "idle" ? <ChartPanel title="Trace" loading skeletonHeight={240} testId="trace-loading" />
        : t.phase === "error" && t.missing ? <div data-testid="trace-missing"><EmptyState icon="search" title="No spans found for this trace"
            description={`No spans were found for this trace in ${x.ds()?.name ?? "this source"}. It may be older than the source keeps, or it may be in another source: choose the source on Traces, or go back to where you came from.`}
            actions={<Button size="sm" variant="outline" onClick={() => x.navigate("/traces")}>Go to Traces</Button>} /></div>
        : t.phase === "error" ? <FriendlyError title="This trace could not be shown" error={t.error} retryAfter={t.retryAfter} testId="trace-error" onRetry={() => void x.loadTrace(id, ds || undefined)} />
        : info && (
          <>
            <header class="tr-head">
              <h1 class="nb-page-title" data-testid="trace-title">{info.rootService} {info.rootOperation}</h1>
              <p class="tr-meta" data-testid="trace-meta"><Badge>{fmtMs(info.durationMs)}</Badge> <Badge>{plural(info.spans, "span")}</Badge> <Badge>{plural(info.services.length, "service")}</Badge> {info.errors > 0 && <Badge tone="danger">{plural(info.errors, "error")}</Badge>} <span class="nb-hint">{fmtStart(info.startMs)}</span> <TraceId id={id} /></p>
            </header>
            <JourneyStrip path="/traces/x" navigate={(p) => x.navigate(p)} part="related" related={[
        ...(x.logsHref(info.rootService) ? [{ kind: "logs" as const, label: "Logs for this trace", href: x.logsHref(info.rootService), go: () => x.openLogs(info.rootService) }] : []),
        ...(info.rootService ? [{ kind: "metrics" as const, label: `Metrics for ${info.rootService}`, href: x.metricsHref(info.rootService), go: () => x.openMetrics(info.rootService) }] : []),
      ]} />
            <div class="tr-actions">
              <HelpLink topic="traces" section="waterfall" />
              <Button size="sm" variant="outline" onClick={() => x.expandAll()}>Expand all</Button><Button size="sm" variant="outline" onClick={() => x.collapseAll()}>Collapse all</Button>
              {info.services.length > 0 && <span class="tr-svc" data-testid="service-links">Metrics for {info.services.slice(0, 6).map((v) => <Pivot key={v} href={x.metricsHref(v)} label={v} testId={`svc-metrics-${tid(v)}`} go={() => x.openMetrics(v)} />)}</span>}
            </div>
            <Waterfall x={x} rows={rows} />
            <div class="tr-cols">{sel && <Detail x={x} st={st} n={sel} />}<Logs x={x} st={st} /></div>
          </>)}
    </div>
  );
}
