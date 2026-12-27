import { FriendlyError } from "../../../_shared/src/errdetails";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { cellText, frameLength, frameToObjects, framesToSeries, uniqueNames, type Frame } from "@nebula/sdk";
import { Alert, Badge, Button, EmptyState, Icon, Input, PageHeader, Select, Skeleton } from "@nebula/ui";
import { ChartPanel, Chips, DataToolbar, ErrorState, KeyHint, RangePicker, SidePanel, ToolbarGroup, Workbench, rangeLabel } from "@nebula/ui/data";
import { rangeError } from "../../../_shared/src/timerange";
import { TimeSeriesChart } from "../../../_shared/src/chart";
import type { ExtensionContext } from "@nebula/sdk";
import { LANG_LABEL, fieldStats, metricsLink, plain, serviceOf, shapeOf, spanRows, traceIdOf, traceLink } from "./logic";
import type { Explorer, State } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
function useStore(x: Explorer): State {
  const [, bump] = useState(0);
  useEffect(() => x.subscribe(() => bump((n) => n + 1)), [x]);
  return x.get();
}
const fmtTime = (ms: number, span: number) => {
  const d = new Date(ms), p = (n: number) => String(n).padStart(2, "0");
  return span > 36e5 * 36 ? `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:00` : `${p(d.getHours())}:${p(d.getMinutes())}`;
};

// ---------- histogram ----------
function Histogram({ x, st }: { x: Explorer; st: State }) {
  const h = st.hist;
  const wrap = useRef<HTMLDivElement>(null);
  const [w, setW] = useState(640);
  const [hot, setHot] = useState<number | null>(null);
  useEffect(() => {
    const el = wrap.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => setW(Math.max(220, Math.floor(el.clientWidth))));
    ro.observe(el); setW(Math.max(220, Math.floor(el.clientWidth)));
    return () => ro.disconnect();
  }, [!!h]);
  if (!h) return null;
  const max = Math.max(1, ...h.buckets.map((b) => b.count));
  const total = h.buckets.reduce((a, b) => a + b.count, 0);
  const width = h.buckets.length > 1 ? h.buckets[1]!.t - h.buckets[0]!.t : h.to - h.from;
  const L = 34, R = 6, T = 6, B = 20, H = 132, iw = w - L - R, ih = H - T - B, bw = iw / h.buckets.length;
  const span = h.to - h.from;
  const brush = (t: number) => x.setRange({ from: new Date(t).toISOString(), to: new Date(t + width).toISOString() });
  const nt = Math.max(2, Math.min(6, Math.floor(iw / 110)));
  const xticks = Array.from({ length: nt }, (_, i) => h.from + (span * i) / (nt - 1));
  const hb = hot === null ? null : h.buckets[hot];
  return (
    <ChartPanel title="Events over time" subtitle={<>{total.toLocaleString()} events{h.interval ? ` per ${h.interval}` : ""}</>} testId="histogram-panel"
      footer={hb ? <span class="nb-num ex-hot">{new Date(hb.t).toLocaleString()}: <b>{hb.count.toLocaleString()}</b> events</span> : st.histNote || "Click a bar to zoom in on that interval."}>
      <figure class="ex-hist" ref={wrap} data-testid="histogram" data-source={h.source} data-total={total}>
        <svg width={w} height={H} viewBox={`0 0 ${w} ${H}`} role="img" aria-label={`Histogram: ${total} events in ${h.buckets.length} time buckets, peak ${max}`} onPointerLeave={() => setHot(null)}>
          {[0, 0.5, 1].map((f) => <g key={f}><line class="ex-grid" x1={L} x2={w - R} y1={T + ih * (1 - f)} y2={T + ih * (1 - f)} /><text class="ex-tick" x={L - 6} y={T + ih * (1 - f)} text-anchor="end" dominant-baseline="middle">{Math.round(max * f).toLocaleString()}</text></g>)}
          {h.buckets.map((b, i) => {
            const bh = (b.count / max) * ih;
            return <g key={i}>
              <rect class="ex-hit" x={L + i * bw} y={T} width={bw} height={ih} onPointerEnter={() => setHot(i)} onClick={() => brush(b.t)} />
              <rect class="ex-bar-r" data-hot={hot === i} x={L + i * bw + Math.min(1, bw * 0.12)} y={T + ih - bh} width={Math.max(1, bw - Math.min(2, bw * 0.24))} height={Math.max(bh, b.count ? 1.5 : 0)} rx={Math.min(2, bw / 4)} data-count={b.count} onClick={() => brush(b.t)} onPointerEnter={() => setHot(i)} />
            </g>;
          })}
          {xticks.map((t, i) => <text key={i} class="ex-tick" x={Math.min(w - R - 18, Math.max(L + 18, L + ((t - h.from) / span) * iw))} y={H - 5} text-anchor="middle">{fmtTime(t, span)}</text>)}
        </svg>
      </figure>
    </ChartPanel>
  );
}

// ---------- field sidebar ----------
function Fields({ x, st, frame }: { x: Explorer; st: State; frame: Frame | undefined }) {
  const stats = useMemo(() => (frame ? fieldStats(frame) : []), [frame]);
  const [open, setOpen] = useState<string>("");
  const [q, setQ] = useState("");
  const shown = stats.filter((f) => f.name.toLowerCase().includes(q.toLowerCase()));
  const can = st.lang === "ppl";
  return (
    <SidePanel title="Fields" count={stats.length} testId="field-sidebar" label="Fields">
      {!frame ? <p class="nb-hint ex-sidehint">{st.status === "running" ? "Reading fields..." : "Fields of the result appear here. Click one to see its top values and filter by them."}</p> : (
        <>
          <Input aria-label="Filter fields" placeholder="Filter fields" class="ex-ffilter" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
          <ul class="ex-flist">
            {shown.map((f) => (
              <li key={f.name}>
                <button type="button" class="ex-field" aria-expanded={open === f.name} data-testid={`field-${tid(f.name)}`} onClick={() => setOpen(open === f.name ? "" : f.name)}>
                  <span class="ex-fname">{f.name}</span><span class="ex-ftype">{f.type}</span>
                </button>
                {open === f.name && (
                  <div class="ex-top" data-testid={`top-${tid(f.name)}`}>
                    {f.top.length === 0 ? <p class="nb-hint">{f.type === "json" ? "Object values are shown in the expanded row." : "No values in this result."}</p> : (
                      <>
                        <p class="nb-hint">Top {f.top.length} of {f.distinct} values, {f.nonNull} rows</p>
                        <ul>
                          {f.top.map((t, i) => (
                            <li key={t.value} class="ex-topv">
                              <span class="ex-topbar" style={{ width: `${Math.max(3, t.pct)}%` }} aria-hidden="true" />
                              <span class="ex-topt" title={t.value}>{t.value}</span>
                              <span class="ex-topn">{t.count} ({t.pct}%)</span>
                              {can && <>
                                <button type="button" class="ex-mini" aria-label={`Filter for ${f.name} = ${t.value}`} title="Filter for this value" data-testid={`filter-in-${tid(f.name)}-${i}`} onClick={() => x.addFilter(f.name, t.value)}>+</button>
                                <button type="button" class="ex-mini" aria-label={`Filter out ${f.name} = ${t.value}`} title="Filter out this value" data-testid={`filter-out-${tid(f.name)}-${i}`} onClick={() => x.addFilter(f.name, t.value, true)}>-</button>
                              </>}
                            </li>
                          ))}
                        </ul>
                      </>
                    )}
                  </div>
                )}
              </li>
            ))}
            {!shown.length && <li class="nb-hint ex-sidehint">No field matches "{q}".</li>}
          </ul>
        </>
      )}
    </SidePanel>
  );
}

// ---------- saved queries ----------
function Saved({ x, st, navigate }: { x: Explorer; st: State; navigate: (p: string) => void }) {
  const [name, setName] = useState("");
  const [copied, setCopied] = useState("");
  const [fold, setFold] = useState<boolean | null>(null); // null: follow the content (open once something is saved)
  const open = fold ?? st.saved.length > 0;
  const save = () => x.save(name, st.savedScope).then(() => setName(""), (e) => x.setNotice(String(e.message ?? e)));
  const copy = async () => {
    const link = location.origin + (document.querySelector("base")?.getAttribute("href")?.replace(/\/$/, "") ?? "") + x.shareLink();
    try { await navigator.clipboard.writeText(link); setCopied("Link copied."); } catch { setCopied(link); }
    navigate(x.shareLink()); // the address bar now holds the same link
  };
  return (
    <SidePanel title="Saved queries" count={st.saved.length} testId="saved" label="Saved queries" collapsible open={open} onToggle={() => setFold(!open)}
      actions={<Button size="sm" variant="ghost" data-testid="share" disabled={!st.text.trim()} onClick={() => void copy()} title="Copy a link to this query"><Icon name="copy" size={14} />Copy link</Button>}>
      <form class="ex-save" onSubmit={(e) => { e.preventDefault(); if (name.trim() && st.text.trim()) void save(); }}>
        <Input aria-label="Name for this query" data-testid="save-name" placeholder="Name this query" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
        <Button size="sm" variant="outline" type="submit" data-testid="save" disabled={!name.trim() || !st.text.trim()}>Save</Button>
        <select class="nb-select nb-select-sm ex-scope" aria-label="Who can see it" value={st.savedScope} onChange={(e) => x.setSavedScope((e.currentTarget as HTMLSelectElement).value as "user" | "tenant")}>
          <option value="user">Only me</option><option value="tenant">Workspace (admin)</option>
        </select>
      </form>
      {copied && <p class="nb-hint" data-testid="copied">{copied}</p>}
      {!st.saved.length ? <p class="nb-hint ex-sidehint">Nothing saved yet.</p> : (
        <ul class="ex-saved">
          {st.saved.map((q) => (
            <li key={q.scope + q.id}>
              <button type="button" class="ex-open" data-testid={`saved-${tid(q.name)}`} onClick={() => void x.openSaved(q.id)} title={q.text}>
                <span class="ex-open-name">{q.name}</span><Badge>{q.language}</Badge>{q.scope === "tenant" && <Badge tone="info">shared</Badge>}
              </button>
              {q.scope === "tenant" && <span class="nb-hint ex-owner" data-testid={`owner-${tid(q.name)}`}>by {q.createdBy ?? "unknown"}</span>}
              {x.canModify(q) && <button type="button" class="ex-del" aria-label={`Delete ${q.name}`} onClick={() => void x.deleteSaved(q.id).catch((e) => x.setNotice(String(e.message ?? e)))}><Icon name="trash" size={14} /></button>}
            </li>
          ))}
        </ul>
      )}
    </SidePanel>
  );
}

// ---------- results ----------
const MAX_COLS = 8, PAGE = 100;
function DocTable({ x, st, frame }: { x: Explorer; st: State; frame: Frame }) {
  const names = useMemo(() => uniqueNames(frame.fields), [frame]);
  const rows = useMemo(() => frameToObjects(frame, 5000), [frame]);
  const [limit, setLimit] = useState(PAGE);
  useEffect(() => setLimit(PAGE), [frame]);
  const cols = names.slice(0, MAX_COLS);
  const hasMore = names.length > MAX_COLS;
  const link = (href: string, label: string, testId: string | undefined, go: () => void) => <a class="ex-link" href={href} data-testid={testId} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); go(); }}>{label}</a>;
  return (
    <div class="ex-tablewrap">
      <table class="ex-table" data-testid="results-table" aria-label="Results">
        <thead><tr><th scope="col" class="ex-c0"><span class="nb-sr">Expand</span></th>{cols.map((n) => <th key={n} scope="col">{n}</th>)}<th scope="col">Open</th></tr></thead>
        <tbody>
          {rows.slice(0, limit).map((r, i) => {
            const open = st.expanded.includes(i), trace = traceIdOf(r), svc = serviceOf(r);
            return [
              <tr key={i} data-row={i} data-open={open}>
                <td class="ex-c0"><button type="button" class="ex-mini ex-twisty" aria-expanded={open} aria-label={`${open ? "Collapse" : "Expand"} row ${i + 1}`} data-testid={`row-toggle-${i}`} onClick={() => x.toggleRow(i)}>{open ? "v" : ">"}</button></td>
                {cols.map((n) => <td key={n} class={typeof r[n] === "number" ? "nb-num" : ""} data-sev={n.toLowerCase().includes("severity") ? cellText(r[n]).toLowerCase() : undefined} title={cellText(r[n])}>{cellText(r[n]).slice(0, 140)}</td>)}
                <td class="ex-links">{trace && link(traceLink(trace, st.dsId), "Trace", `trace-link-${i}`, () => x.openTrace(trace))}{svc && link(metricsLink(svc, st.range), "Metrics", `metrics-link-${i}`, () => x.openMetrics(svc))}</td>
              </tr>,
              open && (
                <tr key={i + "d"} class="ex-detail"><td colSpan={cols.length + 2}>
                  <div class="ex-json-h"><strong>Document</strong>{hasMore && <span class="nb-hint"> {names.length - MAX_COLS} more fields only here</span>}</div>
                  <pre class="ex-json" data-testid={`row-json-${i}`}>{JSON.stringify(r, null, 2)}</pre>
                  <p class="ex-detail-links">{trace && link(traceLink(trace, st.dsId), `Open trace ${trace.slice(0, 8)}...`, undefined, () => x.openTrace(trace))}{svc && link(metricsLink(svc, st.range), `Request rate of ${svc}`, undefined, () => x.openMetrics(svc))}</p>
                </td></tr>
              ),
            ];
          })}
        </tbody>
      </table>
      {rows.length > limit && <div class="ex-more"><Button variant="outline" size="sm" onClick={() => setLimit(limit + PAGE)}>Show {Math.min(PAGE, rows.length - limit)} more of {rows.length - limit}</Button></div>}
      {frame.meta?.truncated && <p class="viz-note ex-trunc">Result cut by the row limit ({st.maxRows}). Narrow the query or the time range.</p>}
    </div>
  );
}

function Spans({ frame }: { frame: Frame }) {
  const spans = useMemo(() => spanRows(frame), [frame]);
  const t0 = Math.min(...spans.map((s) => s.startMs)), t1 = Math.max(...spans.map((s) => s.startMs + s.durationMs), t0 + 1);
  return (
    <ul class="ex-spans" data-testid="spans" aria-label="Spans">
      {spans.map((s) => (
        <li key={s.traceId + s.spanId} style={{ paddingLeft: `${s.depth * 14}px` }}>
          <span class="ex-span-n">{s.service} <span class="nb-hint">{s.operation}</span></span>
          <span class="ex-span-track"><span class="ex-span-bar" data-status={s.status} style={{ left: `${((s.startMs - t0) / (t1 - t0)) * 100}%`, width: `${Math.max(0.5, (s.durationMs / (t1 - t0)) * 100)}%` }} /></span>
          <span class="nb-num ex-span-d">{s.durationMs} ms</span>
        </li>
      ))}
    </ul>
  );
}

function Starters({ x, label }: { x: Explorer; label?: string }) {
  const items = x.starters();
  if (!items.length) return null;
  return <Chips label="Starter queries" lead={label ?? "Try"} testId="starters" items={items.map((s) => ({ label: s.label, title: s.text, testId: `starter-${tid(s.label)}`, onPick: () => void x.runText(s.text) }))} />;
}

function Results({ x, st }: { x: Explorer; st: State }) {
  if (st.status === "running" && !st.out) return <ChartPanel title="Results" loading skeletonHeight={180} testId="loading" />;
  if (st.status === "error") return <ErrorState title="The query failed" message={plain(st.error) || "The request failed."} hint={plain(st.errorHint)} testId="error" onRetry={() => void x.run()} />;
  if (!st.out) return (
    <EmptyState icon="search" title="Run a query to see results" description={`Type a ${LANG_LABEL[st.lang] ?? st.lang} query above and run it. Pick a time range to limit it.`}
      actions={<span class="ex-run-hint"><KeyHint keys={["Mod", "Enter"]} />&nbsp;to run</span>} />
  );
  const frames = st.out.frames;
  const total = frames.reduce((n, f) => n + frameLength(f), 0);
  if (!frames.length || total === 0) return <EmptyState icon="inbox" title="No results" description="The query ran but returned no rows. Widen the time range or relax the filter." actions={<Button variant="outline" size="sm" onClick={() => x.setRange({ from: "now-24h", to: "now" })}>Try the last 24 hours</Button>} />;
  return (
    <div class="ex-results" data-busy={st.status === "running"}>
      {st.out.warnings.map((w) => <p key={w} class="viz-note" role="status">{w}</p>)}
      {frames.map((f, i) => {
        const shape = shapeOf(f), series = shape === "timeseries" ? framesToSeries([f]) : [];
        const n = frameLength(f);
        return (
          <ChartPanel key={i} title={frames.length > 1 ? f.name || `Frame ${i + 1}` : "Results"} subtitle={<>{n.toLocaleString()} {shape === "trace" ? "spans" : "rows"} <Badge>{shape}</Badge></>} busy={st.status === "running"}>
            <div class="ex-frame" data-shape={shape}>
              {series.length > 0 && <TimeSeriesChart series={series} label={f.name || "Result"} />}
              {shape === "trace" ? <Spans frame={f} /> : <DocTable x={x} st={st} frame={f} />}
            </div>
          </ChartPanel>
        );
      })}
    </div>
  );
}

// ---------- query bar ----------
function QueryBar({ x, st }: { x: Explorer; st: State }) {
  const ta = useRef<HTMLTextAreaElement>(null);
  const langs = x.langsOf(x.ds());
  const errs = st.analysis?.diagnostics.filter((d) => d.severity === "error") ?? [];
  const warns = st.analysis?.diagnostics.filter((d) => d.severity === "warning") ?? [];
  const problems = [...errs, ...warns];
  const insert = (c: { label: string; insert?: string }) => {
    const add = c.insert ?? c.label;
    const t = st.text;
    const glue = t && !/[\s|(,=]$/.test(t) ? " " : "";
    const base = /\w$/.test(t) && add.toLowerCase().startsWith(/\w+$/.exec(t)?.[0]?.toLowerCase() ?? "\0") ? t.replace(/\w+$/, "") : t + glue;
    x.setText(base + add);
    ta.current?.focus();
  };
  return (
    <div class="ex-query">
      <div class="ex-langs" role="tablist" aria-label="Query language">
        {langs.map((l) => <button key={l} type="button" role="tab" class="ex-lang" aria-selected={st.lang === l} data-testid={`lang-${l}`} onClick={() => x.setLanguage(l)}>{LANG_LABEL[l] ?? l}</button>)}
      </div>
      <textarea ref={ta} class="ex-text" data-testid="query-text" aria-label={`${LANG_LABEL[st.lang] ?? st.lang} query`} rows={3} spellcheck={false} value={st.text} placeholder={x.exampleFor(st.lang)}
        aria-invalid={errs.length ? "true" : undefined} aria-describedby="ex-diag"
        onInput={(e) => x.setText((e.currentTarget as HTMLTextAreaElement).value)}
        onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); void x.run(); } }} />
      <div id="ex-diag" class="ex-diag" aria-live="polite" data-testid="diagnostics">
        {problems.slice(0, 1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"} role={d.severity === "error" ? "alert" : undefined}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}
        {problems.length > 1 && <details class="ex-more-problems"><summary>{problems.length - 1} more {problems.length === 2 ? "problem" : "problems"}</summary>
          {problems.slice(1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}</details>}
        {st.analysis?.valid && !errs.length && st.analysis.summary && <p class="nb-hint" data-testid="query-summary">{st.analysis.summary}</p>}
      </div>
      {(!st.text.trim() || st.text === x.exampleFor(st.lang)) && <Starters x={x} label="Starters" />}
      {st.analysis && st.analysis.completions.length > 0 && st.text.trim() && (
        <Chips label="Suggestions" mono testId="completions" items={st.analysis.completions.slice(0, 12).map((c) => ({ key: c.kind + c.label, label: c.label, title: c.detail, onPick: () => insert(c) }))} />
      )}
    </div>
  );
}

export function Explorer({ ctx, x, navigate, go }: { ctx: ExtensionContext; x: Explorer; navigate: (p: string) => void; go?: (p: string) => void }) {
  const st = useStore(x);
  const first = st.out?.frames.find((f) => shapeOf(f) !== "trace") ?? st.out?.frames[0];
  if (st.loading) return <div class="ex" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="ex"><FriendlyError title="Explorer could not start" error={st.setupError} onRetry={() => void x.init()} /></div>;
  if (!st.datasources.length) {
    return <div class="ex"><PageHeader title="Explorer" /><EmptyState icon="inbox" title="No data source to explore" description="Explorer needs an OpenSearch or ClickHouse datasource (PPL or SQL). An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => (go ?? navigate)("/settings/datasources")}>Open Data sources</Button>} /></div>;
  }
  const rows = st.out ? st.out.frames.reduce((n, f) => n + frameLength(f), 0) : 0;
  return (
    <div class="ex" data-testid="explorer">
      <PageHeader title="Explorer" description="Search logs and events with PPL or SQL, then pivot to traces and metrics." />
      <DataToolbar label="Explorer options" summary={rangeLabel(st.range)} actions={<>
        <span class="ex-run-hint"><KeyHint keys={["Mod", "Enter"]} label="Run the query" /></span>
        <Button data-testid="run" onClick={() => void x.run()} loading={st.status === "running"}>Run</Button>
      </>}>
        <ToolbarGroup label="Data source" primary><Select aria-label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => void x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} /></ToolbarGroup>
        <ToolbarGroup label="Time range"><RangePicker value={st.range} validate={rangeError} onChange={(r) => x.setRange(r)} /></ToolbarGroup>
        {st.lang === "ppl" && <ToolbarGroup label="Time field" inline><Input aria-label="Time field" data-testid="time-field" value={st.timeField} onChange={(e) => x.setTimeField((e.currentTarget as HTMLInputElement).value)} /></ToolbarGroup>}
      </DataToolbar>
      <QueryBar x={x} st={st} />
      {(st.status === "ok" && st.out) || st.notice ? (
        <div class="ex-status" aria-live="polite">
          {st.status === "ok" && st.out && <p class="ex-meta" data-testid="status"><Icon name="check" size={13} /> {rows} rows in {st.out.ms} ms</p>}
          {st.notice && <p class="nb-hint" data-testid="notice">{plain(st.notice) || st.notice}</p>}
        </div>
      ) : <div class="ex-status" aria-live="polite" />}
      <Workbench id="explorer.main" sidebarLabel="fields" sidebar={<><Fields x={x} st={st} frame={first && st.out && shapeOf(first) !== "trace" ? first : undefined} /><Saved x={x} st={st} navigate={navigate} /></>}>
        <Histogram x={x} st={st} />
        <Results x={x} st={st} />
      </Workbench>
    </div>
  );
}
