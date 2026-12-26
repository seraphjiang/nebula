import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, EmptyState, Input, Select, Skeleton, Tabs } from "@nebula/ui";
import { TimeRangePicker } from "../../../_shared/src/timerange";
import type { ExtensionContext } from "@nebula/sdk";
import { fmtMs, pct, type Node, type TraceRow } from "./model";
import type { Backend } from "./queries";
import { Waterfall } from "./waterfall";
import type { State, TraceStore } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
function useStore(x: TraceStore): State {
  const [, bump] = useState(0);
  useEffect(() => x.subscribe(() => bump((n) => n + 1)), [x]);
  return x.get();
}
const fmtStart = (ms: number) => (ms ? new Date(ms).toISOString().replace("T", " ").slice(0, 19) + "Z" : "");
const traceHref = (id: string, ds: string) => `/traces/${encodeURIComponent(id)}?ds=${encodeURIComponent(ds)}`;

// ---------- search ----------
function Bar({ value, max, error, label }: { value: number; max: number; error?: boolean; label: string }) {
  const w = max > 0 ? Math.max(2, (value / max) * 140) : 2;
  return (
    <svg class="tr-bar" viewBox="0 0 140 12" width="140" height="12" role="img" aria-label={label}>
      <rect class="tr-bar-bg" x="0" y="2" width="140" height="8" rx="2" />
      <rect class={error ? "tr-bar-fg tr-bar-err" : "tr-bar-fg"} x="0" y="2" width={w} height="8" rx="2" />
    </svg>
  );
}

function Results({ x, st }: { x: TraceStore; st: State }) {
  const r = st.search;
  if (r.phase === "idle") return <EmptyState icon="search" title="Search traces" description="Set filters and press Search. Leave them empty to list the latest traces." />;
  if (r.phase === "error") return <Alert tone="danger" title="The search failed"><span data-testid="search-error">{r.error}</span></Alert>;
  if (r.phase === "loading" && !r.rows.length) return <Skeleton lines={5} />;
  if (!r.rows.length) return <EmptyState icon="inbox" title="No traces match" description="Widen the time range or relax a filter." />;
  const max = Math.max(...r.rows.map((t) => t.durationMs), 0.001);
  return (
    <div class="tr-wrap" aria-busy={r.phase === "loading"}>
      <p class="nb-hint" data-testid="search-status"><Badge tone="success">ok</Badge> {r.rows.length} traces in {r.ms} ms</p>
      <table class="tr-table" data-testid="trace-results">
        <caption class="nb-sr">Traces matching the filters</caption>
        <thead><tr><th scope="col">Start (UTC)</th><th scope="col">Root</th><th scope="col">Trace</th><th scope="col" class="nb-num">Spans</th><th scope="col" class="nb-num">Errors</th><th scope="col">Duration</th></tr></thead>
        <tbody>
          {r.rows.map((t: TraceRow, i) => (
            <tr key={t.traceId} data-testid={`trace-row-${i}`} data-trace={t.traceId}>
              <td class="nb-num">{fmtStart(t.startMs)}</td>
              <td>{t.rootService ? <><b>{t.rootService}</b> {t.rootOperation}</> : <span class="nb-hint">{t.rootOperation || "not in range"}</span>}</td>
              <td><a class="tr-link" href={traceHref(t.traceId, st.dsId)} data-testid={`trace-open-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openTrace(t.traceId); }}>{t.traceId.slice(0, 12)}</a></td>
              <td class="nb-num">{t.spans}</td>
              <td class="nb-num">{t.errors ? <Badge tone="danger">{t.errors}</Badge> : "0"}</td>
              <td class="tr-dur"><Bar value={t.durationMs} max={max} error={t.errors > 0} label={`Duration ${fmtMs(t.durationMs)}`} /><span class="nb-num">{fmtMs(t.durationMs)}</span></td>
            </tr>
          ))}
        </tbody>
      </table>
      <p class="nb-hint">{st.dsId && x.backend() === "opensearch" ? "Spans, errors and duration are counted over the matching spans of each trace." : "Spans, errors and duration cover the whole trace."}</p>
    </div>
  );
}

function SearchForm({ x, st }: { x: TraceStore; st: State }) {
  const f = st.form, set = (p: Partial<State["form"]>) => x.setForm(p);
  const b = x.backend();
  const go = (e: Event) => { e.preventDefault(); void x.search(); };
  return (
    <form class="tr-form" onSubmit={go} aria-label="Trace search" data-testid="search-form">
      <div class="tr-row">
        <Select label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} />
        <TimeRangePicker value={st.range} onChange={(r) => x.setRange(r)} />
      </div>
      <div class="tr-row">
        <Input label="Service" data-testid="f-service" list="tr-services" value={f.service} onInput={(e) => set({ service: (e.currentTarget as HTMLInputElement).value })} />
        <datalist id="tr-services">{st.red.rows.map((r) => <option key={r.service} value={r.service} />)}</datalist>
        <Input label="Operation" data-testid="f-operation" value={f.operation} onInput={(e) => set({ operation: (e.currentTarget as HTMLInputElement).value })} />
        <Input label="Min duration (ms)" data-testid="f-min" inputMode="decimal" value={f.minMs} onInput={(e) => set({ minMs: (e.currentTarget as HTMLInputElement).value })} />
        <Input label="Max duration (ms)" data-testid="f-max" inputMode="decimal" value={f.maxMs} onInput={(e) => set({ maxMs: (e.currentTarget as HTMLInputElement).value })} />
        <Select label="Status" data-testid="f-status" value={f.status} onChange={(e) => set({ status: (e.currentTarget as HTMLSelectElement).value as State["form"]["status"] })} options={[{ value: "any", label: "Any" }, { value: "error", label: "Error" }, { value: "ok", label: "Not error" }]} />
        <Input label="Limit" data-testid="f-limit" inputMode="numeric" value={f.limit} onInput={(e) => set({ limit: (e.currentTarget as HTMLInputElement).value })} />
      </div>
      <div class="tr-row">
        <label class="nb-field tr-tags"><span class="nb-label">Tags (key=value, one per line)</span>
          <textarea class="nb-input tr-ta" rows={2} data-testid="f-tags" value={f.tags} onInput={(e) => set({ tags: (e.currentTarget as HTMLTextAreaElement).value })} /></label>
        <div class="tr-actions"><Button type="submit" data-testid="search" loading={st.search.phase === "loading"}>Search</Button><Button type="button" variant="ghost" onClick={() => x.resetForm()}>Clear</Button></div>
      </div>
      {b && <Sources x={x} st={st} b={b} />}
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
function Services({ x, st }: { x: TraceStore; st: State }) {
  useEffect(() => { void x.loadRed(); }, [st.dsId, st.range.from, st.range.to]);
  const r = st.red;
  if (r.phase === "error") return <Alert tone="danger" title="Could not load service metrics"><span data-testid="red-error">{r.error}</span></Alert>;
  if (r.phase !== "ok") return <Skeleton lines={4} />;
  if (!r.rows.length) return <EmptyState icon="inbox" title="No server spans in this range" />;
  const max = Math.max(...r.rows.map((s) => s.p95), 0.001);
  return (
    <div class="tr-wrap">
      <table class="tr-table" data-testid="red-table">
        <caption class="nb-sr">Rate, errors and duration per service, from server spans</caption>
        <thead><tr><th scope="col">Service</th><th scope="col" class="nb-num">Requests</th><th scope="col" class="nb-num">Rate /s</th><th scope="col" class="nb-num">Errors</th><th scope="col">p95</th><th scope="col" class="nb-num">p50</th><th scope="col" class="nb-num">p99</th></tr></thead>
        <tbody>{r.rows.map((s) => (
          <tr key={s.service} data-testid={`red-${tid(s.service)}`}>
            <th scope="row">{s.service}</th><td class="nb-num">{s.requests}</td><td class="nb-num">{s.ratePerSec.toFixed(s.ratePerSec < 1 ? 3 : 1)}</td>
            <td class="nb-num">{s.errorRate > 0 ? <Badge tone={s.errorRate > 0.05 ? "danger" : "warning"}>{pct(s.errorRate)}</Badge> : "0%"} <span class="nb-hint">({s.errors})</span></td>
            <td class="tr-dur"><Bar value={s.p95} max={max} label={`p95 ${fmtMs(s.p95)}`} /><span class="nb-num">{fmtMs(s.p95)}</span></td><td class="nb-num">{fmtMs(s.p50)}</td><td class="nb-num">{fmtMs(s.p99)}</td>
          </tr>))}</tbody>
      </table>
    </div>
  );
}
function Dependencies({ x, st }: { x: TraceStore; st: State }) {
  useEffect(() => { void x.loadDeps(); }, [st.dsId, st.range.from, st.range.to]);
  const d = st.deps;
  if (d.phase === "error") return <Alert tone="danger" title="Could not load dependencies"><span data-testid="deps-error">{d.error}</span></Alert>;
  if (d.phase !== "ok") return <Skeleton lines={4} />;
  if (!d.edges.length) return <EmptyState icon="inbox" title="No calls between services found" description={`Looked at the latest ${d.sampled} spans in this range.`} />;
  return (
    <div class="tr-wrap">
      <table class="tr-table" data-testid="deps-table">
        <caption class="nb-sr">Calls between services</caption>
        <thead><tr><th scope="col">Caller</th><th scope="col" aria-hidden="true" /><th scope="col">Callee</th><th scope="col" class="nb-num">Calls</th><th scope="col" class="nb-num">Errors</th><th scope="col" class="nb-num">Avg duration</th></tr></thead>
        <tbody>{d.edges.map((e) => (
          <tr key={e.caller + e.callee} data-testid={`dep-${tid(e.caller)}-${tid(e.callee)}`}><td>{e.caller}</td><td aria-hidden="true">{"\u2192"}</td><td>{e.callee}</td><td class="nb-num">{e.calls}</td><td class="nb-num">{e.errors}</td><td class="nb-num">{fmtMs(e.avgMs)}</td></tr>))}</tbody>
      </table>
      <p class="nb-hint">From the latest {d.sampled} spans in the range; a call is counted when both the caller span and the callee span are in that sample.</p>
    </div>
  );
}

export function SearchPage({ x }: { x: TraceStore }) {
  const st = useStore(x);
  const [tab, setTab] = useState("traces");
  if (st.loading) return <div class="tr" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="tr"><Alert tone="danger" title="Traces could not start">{st.setupError}</Alert></div>;
  if (!st.datasources.length) return <div class="tr"><h1 class="tr-h">Traces</h1><EmptyState icon="inbox" title="No data source with traces" description="Traces needs an OpenSearch or ClickHouse datasource holding OpenTelemetry spans. An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => x.navigate("/settings/datasources")}>Open Data sources</Button>} /></div>;
  return (
    <div class="tr" data-testid="traces">
      <h1 class="tr-h">Traces</h1>
      <SearchForm x={x} st={st} />
      <Tabs label="Trace views" value={tab} onChange={setTab} tabs={[
        { id: "traces", label: "Traces", content: <Results x={x} st={st} /> },
        { id: "services", label: "Services", content: <Services x={x} st={st} /> },
        { id: "deps", label: "Dependencies", content: <Dependencies x={x} st={st} /> },
      ]} />
    </div>
  );
}

// ---------- one trace ----------
function Detail({ x, st, n }: { x: TraceStore; st: State; n: Node }) {
  const s = n.span, t0 = st.trace.info?.startMs ?? s.startMs;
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
      {l.phase === "error" ? <Alert tone="danger" title="Could not load logs"><span data-testid="logs-error">{l.error}</span></Alert>
        : l.phase === "loading" && !l.rows.length ? <Skeleton lines={3} />
        : !l.rows.length ? <p class="nb-hint" data-testid="logs-empty">No log lines carry this trace id.</p>
        : <table class="tr-table" data-testid="logs-table"><caption class="nb-sr">Log lines of the trace</caption><thead><tr><th scope="col">Time</th><th scope="col">Service</th><th scope="col">Level</th><th scope="col">Message</th></tr></thead>
          <tbody>{l.rows.map((r, i) => <tr key={i} data-span={r.spanId}><td class="nb-num">{fmtStart(r.timeMs).slice(11)}</td><td>{r.service}</td><td>{r.severity && <Badge tone={/err|fatal|crit/i.test(r.severity) ? "danger" : /warn/i.test(r.severity) ? "warning" : "neutral"}>{r.severity}</Badge>}</td><td class="tr-msg">{r.body}</td></tr>)}</tbody></table>}
    </section>
  );
}

export function TracePage({ x, id, ds }: { x: TraceStore; id: string; ds?: string }) {
  const st = useStore(x);
  useEffect(() => { if (st.ready && (x.get().trace.id !== id || x.get().trace.phase === "error")) void x.loadTrace(id, ds || undefined); }, [st.ready, id, ds]);
  const t = st.trace;
  if (st.loading) return <div class="tr" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="tr"><Alert tone="danger" title="Traces could not start">{st.setupError}</Alert></div>;
  const rows = x.rows(), sel = x.selectedNode(), info = t.info;
  return (
    <div class="tr" data-testid="trace-page">
      <p class="tr-back"><a class="tr-link" href="/traces" data-testid="back" onClick={(e) => { e.preventDefault(); x.navigate("/traces"); }}>Traces</a> / <span class="tr-mono" data-testid="trace-id">{id}</span></p>
      {t.phase === "loading" || t.phase === "idle" ? <Skeleton lines={6} />
        : t.phase === "error" ? <Alert tone="danger" title="This trace could not be shown"><span data-testid="trace-error">{t.error}</span></Alert>
        : info && (
          <>
            <h1 class="tr-h" data-testid="trace-title">{info.rootService} {info.rootOperation}</h1>
            <p class="tr-meta" data-testid="trace-meta"><Badge>{fmtMs(info.durationMs)}</Badge> <Badge>{info.spans} spans</Badge> <Badge>{info.services.length} services</Badge> {info.errors > 0 && <Badge tone="danger">{info.errors} errors</Badge>} <span class="nb-hint">{fmtStart(info.startMs)}</span></p>
            <div class="tr-row"><Button size="sm" variant="outline" onClick={() => x.expandAll()}>Expand all</Button><Button size="sm" variant="outline" onClick={() => x.collapseAll()}>Collapse all</Button></div>
            <Waterfall x={x} rows={rows} />
            <div class="tr-cols">{sel && <Detail x={x} st={st} n={sel} />}<Logs x={x} st={st} /></div>
          </>)}
    </div>
  );
}
