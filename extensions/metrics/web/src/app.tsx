import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, EmptyState, Input, Select, Skeleton } from "@nebula/ui";
import { BarChart, TimeSeries } from "@nebula/ui/charts";
import { TimeRangePicker } from "../../../_shared/src/timerange";
import { STEPS, UNITS, rangeMs, suggest, type Kind, type Mode } from "./logic";
import type { Metrics, State } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
function useStore(x: Metrics): State {
  const [, bump] = useState(0);
  useEffect(() => x.subscribe(() => bump((n) => n + 1)), [x]);
  return x.get();
}

// ---------- one query row ----------
function QueryRow({ x, st, id, text, canRemove }: { x: Metrics; st: State; id: string; text: string; canRemove: boolean }) {
  const ta = useRef<HTMLTextAreaElement>(null);
  const an = st.analyses[id], errs = an?.diagnostics.filter((d) => d.severity === "error") ?? [], warns = an?.diagnostics.filter((d) => d.severity === "warning") ?? [];
  const err = st.errors[id];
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
          {errs.map((d, i) => <p key={i} class="nb-error" role="alert">Line {d.line}, column {d.column}: {d.message}</p>)}
          {warns.map((d, i) => <p key={"w" + i} class="nb-hint">Line {d.line}, column {d.column}: {d.message}</p>)}
          {an?.valid && !errs.length && an.summary && <p class="nb-hint" data-testid={`summary-${id}`}>{an.summary}</p>}
          {err && <p class="nb-error" role="alert" data-testid={`error-${id}`}>{err}</p>}
        </div>
      </div>
      {canRemove && <button type="button" class="mx-x" aria-label={`Remove query ${id}`} data-testid={`remove-${id}`} onClick={() => x.removeQuery(id)}>x</button>}
    </div>
  );
}

function Suggestions({ x, st }: { x: Metrics; st: State }) {
  const q = st.queries.find((c) => c.id === st.active);
  if (!q || !q.text.trim() && !st.metrics.length) return null;
  if (st.values && st.values.items.length) {
    return (
      <p class="mx-comps" aria-label={`Values of ${st.values.label}`} data-testid="value-suggestions">
        <span class="nb-hint">{st.values.label}:</span>
        {st.values.items.map((v) => <button key={v} type="button" class="mx-chip" onClick={() => x.complete(v, true)}>{v}</button>)}
      </p>
    );
  }
  const comps = st.analyses[st.active]?.completions ?? [];
  if (!comps.length || !q.text.trim()) return null;
  return (
    <p class="mx-comps" aria-label="Suggestions" data-testid="completions">
      {comps.slice(0, 14).map((c) => <button key={c.kind + c.label} type="button" class="mx-chip" title={`${c.kind}${c.detail ? ": " + c.detail : ""}`} data-kind={c.kind} onClick={() => x.complete(c.insert ?? c.label)}>{c.label}</button>)}
    </p>
  );
}

function MetricBrowser({ x, st }: { x: Metrics; st: State }) {
  const [q, setQ] = useState("");
  const list = useMemo(() => suggest(st.metrics, q, 24), [st.metrics, q]);
  if (!st.metrics.length) return st.namesNote ? <p class="nb-hint" data-testid="names-note">{st.namesNote}</p> : null;
  return (
    <details class="mx-browse" data-testid="metric-browser">
      <summary>Metrics ({st.metrics.length})</summary>
      <Input aria-label="Filter metrics" placeholder="Filter metrics" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
      <p class="mx-comps">{list.map((m) => <button key={m} type="button" class="mx-chip" data-testid={`metric-${tid(m)}`} onClick={() => x.complete(m)}>{m}</button>)}</p>
      {st.labels.length > 0 && <p class="nb-hint">Labels: {st.labels.join(", ")}</p>}
    </details>
  );
}

// ---------- results ----------
function Results({ x, st }: { x: Metrics; st: State }) {
  if (st.status === "running" && !Object.keys(st.results).length) return <div role="status" aria-label="Running query" data-testid="loading"><Skeleton lines={6} /></div>;
  if (st.status === "error") return <Alert tone="danger" title="The query failed"><span data-testid="error">{st.error}</span></Alert>;
  if (st.status === "idle") return <EmptyState icon="search" title="Run a query to see a chart" description="Type PromQL above (or pick a metric), choose a time range and press Run (Ctrl+Enter)." />;
  const series = x.allSeries();
  const warns = st.queries.flatMap((q) => st.results[q.id]?.warnings ?? []);
  const note = (<>{Object.keys(st.errors).length > 0 && st.status === "ok" && <p class="nb-error" role="alert" data-testid="partial-error">{st.error}</p>}{warns.map((w) => <p key={w} class="nb-hint" role="status">{w}</p>)}</>);
  if (!series.length) return <div>{note}<EmptyState icon="inbox" title="No data" description="The query ran but returned no series in this range. Widen the range, check the metric name or relax a label filter." /></div>;
  if (st.mode === "instant") {
    return <div data-busy={st.status === "running"}>{note}<div data-testid="instant"><BarChart label="Latest value per series" items={series.map((s) => ({ label: s.name, value: s.points[s.points.length - 1]!.v }))} unit={st.unit || series[0]?.unit} limit={60} testId="instant-bars" /></div></div>;
  }
  const r = rangeMs(st.range);
  return (
    <div data-busy={st.status === "running"} data-testid="chart-area">
      {note}
      <TimeSeries series={series} label={st.queries.length > 1 ? "Metrics, queries " + st.queries.map((q) => q.id).join(" and ") : "Metrics"} kind={st.kind} unit={st.unit || undefined} range={r ?? undefined} height={260}
        onZoom={(z) => void x.zoom(z)} testId="metrics-chart" />
    </div>
  );
}

export function MetricsApp({ x, navigate, go }: { x: Metrics; navigate: (p: string) => void; go?: (p: string) => void }) {
  const st = useStore(x);
  const [name, setName] = useState("");
  const [copied, setCopied] = useState("");
  const copy = async (what: "promql" | "link") => {
    const text = what === "promql" ? x.promql() : location.origin + (document.querySelector("base")?.getAttribute("href")?.replace(/\/$/, "") ?? "") + x.shareLink();
    try { await navigator.clipboard.writeText(text); setCopied(what === "promql" ? "PromQL copied." : "Link copied."); } catch { setCopied(text); }
    if (what === "link") navigate(x.shareLink()); // the address bar now holds the same link
  };
  const save = () => x.save(name, st.savedScope).then(() => setName(""), (e) => x.setNotice(String(e.message ?? e)));
  if (st.loading) return <div class="mx" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="mx"><Alert tone="danger" title="Metrics could not start">{st.setupError}</Alert></div>;
  if (!st.datasources.length) return <div class="mx"><h1 class="mx-h">Metrics</h1><EmptyState icon="inbox" title="No Prometheus data source" description="Metrics needs a Prometheus datasource. An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => (go ?? navigate)("/settings/datasources")}>Open Data sources</Button>} /></div>;
  const hasText = st.queries.some((q) => q.text.trim());
  return (
    <div class="mx" data-testid="metrics">
      <h1 class="mx-h">Metrics</h1>
      <div class="mx-bar">
        <Select label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => void x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} />
        <div class="mx-modes" role="group" aria-label="Query type">
          {(["range", "instant"] as Mode[]).map((m) => <button key={m} type="button" class="mx-mode" aria-pressed={st.mode === m} data-testid={`mode-${m}`} onClick={() => x.setMode(m)}>{m === "range" ? "Range" : "Instant"}</button>)}
        </div>
        <TimeRangePicker value={st.range} onChange={(r) => x.setRange(r)} label={st.mode === "instant" ? "Evaluate at the end of" : "Time range"} />
        {st.mode === "range" && <Select label="Step" data-testid="step-select" value={st.step} onChange={(e) => x.setStep((e.currentTarget as HTMLSelectElement).value)} options={STEPS.map((s) => ({ value: s, label: s || `Auto (about ${x.autoStepLabel()})` }))} />}
        <Select label="Unit" data-testid="unit-select" value={st.unit} onChange={(e) => x.setUnit((e.currentTarget as HTMLSelectElement).value)} options={UNITS.map((u) => ({ value: u.id, label: u.label }))} />
        {st.mode === "range" && <Select label="Chart" data-testid="kind-select" value={st.kind} onChange={(e) => x.setKind((e.currentTarget as HTMLSelectElement).value as Kind)} options={[{ value: "line", label: "Lines" }, { value: "area", label: "Area" }, { value: "bars", label: "Bars" }]} />}
        <Button data-testid="run" onClick={() => void x.run()} loading={st.status === "running"}>Run</Button>
        {st.zoomStack.length > 0 && <Button variant="outline" data-testid="reset-zoom" onClick={() => void x.resetZoom()}>Reset zoom</Button>}
      </div>
      <div class="mx-queries">
        {st.queries.map((q) => <QueryRow key={q.id} x={x} st={st} id={q.id} text={q.text} canRemove={st.queries.length > 1} />)}
        <Suggestions x={x} st={st} />
        <div class="mx-qactions">
          <Button size="sm" variant="outline" data-testid="add-query" disabled={st.queries.length >= 6} onClick={() => x.addQuery()}>Add query</Button>
          <Button size="sm" variant="ghost" data-testid="copy-promql" disabled={!st.queries.find((q) => q.id === st.active)?.text.trim()} onClick={() => void copy("promql")}>Copy as PromQL</Button>
          <Button size="sm" variant="ghost" data-testid="share" disabled={!hasText} onClick={() => void copy("link")}>Copy link</Button>
          {copied && <span class="nb-hint" data-testid="copied">{copied}</span>}
        </div>
        <MetricBrowser x={x} st={st} />
      </div>
      <div class="mx-status" aria-live="polite">
        {st.status === "ok" && <p class="nb-hint" data-testid="status"><Badge tone="success">ok</Badge> {x.allSeries().length} series in {Math.max(0, ...Object.values(st.results).map((r) => r.ms))} ms</p>}
        {st.notice && <p class="nb-hint" data-testid="notice">{st.notice}</p>}
      </div>
      <div class="mx-grid">
        <main class="mx-main" aria-label="Results"><Results x={x} st={st} /></main>
        <aside class="mx-side">
          <section aria-label="Saved queries" data-testid="saved">
            <h2 class="mx-h2">Saved queries</h2>
            <div class="mx-save">
              <Input aria-label="Name for this query" data-testid="save-name" placeholder="Name" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
              <select class="nb-select" aria-label="Who can see it" value={st.savedScope} onChange={(e) => x.setSavedScope((e.currentTarget as HTMLSelectElement).value as "user" | "tenant")}>
                <option value="user">Only me</option><option value="tenant">Workspace (admin)</option>
              </select>
              <Button size="sm" variant="outline" data-testid="save" disabled={!name.trim() || !hasText} onClick={() => void save()}>Save</Button>
            </div>
            {!st.saved.length ? <p class="nb-hint">None yet.</p> : (
              <ul class="mx-saved">
                {st.saved.map((q) => (
                  <li key={q.scope + q.id}>
                    <button type="button" class="mx-open" data-testid={`saved-${tid(q.name)}`} onClick={() => void x.openSaved(q.id)}>{q.name}{q.scope === "tenant" && <Badge tone="info">shared</Badge>}</button>
                    <span class="nb-hint" data-testid={`owner-${tid(q.name)}`}>by {q.owner || "unknown"}</span>
                    <button type="button" class="mx-x" aria-label={`Delete ${q.name}`} onClick={() => void x.deleteSaved(q.id)}>x</button>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </aside>
      </div>
    </div>
  );
}
