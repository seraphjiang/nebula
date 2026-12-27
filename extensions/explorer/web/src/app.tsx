import { FriendlyError } from "../../../_shared/src/errdetails";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { frameLength, framesToSeries, type Frame } from "@nebula/sdk";
import { Button, EmptyState, Icon, Input, Select, Skeleton } from "@nebula/ui";
import { ChartPanel, DataToolbar, ErrorState, KeyHint, RangePicker, SidePanel, ToolbarGroup, Workbench, rangeLabel } from "@nebula/ui/data";
import { rangeError } from "../../../_shared/src/timerange";
import { TimeSeriesChart } from "../../../_shared/src/chart";
import type { ExtensionContext } from "@nebula/sdk";
import { WIDE_RANGE, fieldStats, plain, shapeOf, spanRows } from "./logic";
import { DocTable, Events, ViewToggle } from "./events";
import { QueryBar } from "./querybar";
import type { Explorer, State } from "./store";

/** "last 15 minutes" reads as "the last 15 minutes" in a sentence. */
const the = (l: string) => (/^last /i.test(l) ? "the " + l.toLowerCase() : l.toLowerCase());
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
  if (!h || !st.histOpen) return null;
  const max = Math.max(1, ...h.buckets.map((b) => b.count));
  const total = h.buckets.reduce((a, b) => a + b.count, 0);
  const width = h.buckets.length > 1 ? h.buckets[1]!.t - h.buckets[0]!.t : h.to - h.from;
  const L = 34, R = 6, T = 6, B = 20, H = 96, iw = w - L - R, ih = H - T - B, bw = iw / h.buckets.length;
  const span = h.to - h.from;
  const brush = (t: number) => x.setRange({ from: new Date(t).toISOString(), to: new Date(t + width).toISOString() });
  const nt = Math.max(2, Math.min(6, Math.floor(iw / 110)));
  const xticks = Array.from({ length: nt }, (_, i) => h.from + (span * i) / (nt - 1));
  const hb = hot === null ? null : h.buckets[hot];
  return (
    <ChartPanel title="Events over time" subtitle={<>{total.toLocaleString()} events{h.interval ? ` per ${h.interval}` : ""}</>} testId="histogram-panel"
      footer={hb ? <span class="nb-num ex-hot">{new Date(hb.t).toLocaleString()}: <b>{hb.count.toLocaleString()}</b> events</span> : st.histNote || undefined}>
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
  const can = st.lang === "ppl" || st.mode === "search";
  return (
    <SidePanel title="Fields" count={stats.length} testId="field-sidebar" label="Fields">
      {!frame ? <p class="nb-hint ex-sidehint">{st.status === "running" ? "Reading fields..." : "Fields of the result appear here. Click one to see its top values and filter by them."}</p> : (
        <>
          <Input aria-label="Filter fields" placeholder="Filter fields" class="ex-ffilter" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
          <ul class="ex-flist">
            {shown.map((f) => (
              <li key={f.name}>
                <button type="button" class="ex-field" aria-expanded={open === f.name} data-testid={`field-${tid(f.name)}`} onClick={() => setOpen(open === f.name ? "" : f.name)}>
                  <span class="ex-fname">{f.name}</span><span class="ex-ftype" title={`${f.nonNull} rows have a value`}>{f.type} {frame ? Math.round((f.nonNull / Math.max(1, frameLength(frame))) * 100) : 0}%</span>
                </button>
                {open === f.name && (
                  <div class="ex-top" data-testid="field-popover" data-field={f.name}><div data-testid={`top-${tid(f.name)}`}>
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
                    {st.view === "table" && <button type="button" class="ex-linkbtn" data-testid={`col-${tid(f.name)}`} onClick={() => x.addColumn(f.name)}>{x.tableCols().includes(f.name) ? "Remove column" : "Add as column"}</button>}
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

function NoResults({ x, st }: { x: Explorer; st: State }) {
  const pills = st.mode === "search" ? st.text.trim() : "";
  const days = st.alt;
  return (
    <div class="ex-noresults" data-testid="no-results">
      <EmptyState icon="inbox" title="No events match"
        description={<>{pills ? <>Nothing matches <code class="ex-code">{pills}</code> in {the(rangeLabel(st.range))}.</> : <>Nothing arrived in {the(rangeLabel(st.range))}.</>}{days ? <> The same search finds <b data-testid="alt-count">{days.count.toLocaleString()}</b> in the last {days.label}.</> : null}</>}
        actions={<>
          {(days || st.range.from !== WIDE_RANGE.from) && <Button data-testid="widen" onClick={() => x.setRange(WIDE_RANGE)}>Widen to last 24 hours</Button>}
          {pills && st.text.trim().includes(" ") && <Button variant="outline" size="sm" data-testid="drop-last" onClick={() => void x.runText(st.text.trim().split(/\s+/).slice(0, -1).join(" "))}>Remove the last term</Button>}
          {pills && <Button variant="outline" size="sm" data-testid="clear-search" onClick={() => void x.runText("")}>Clear the search</Button>}
        </>} />
    </div>
  );
}

function Results({ x, st, go }: { x: Explorer; st: State; go: (p: string) => void }) {
  if (st.status === "running" && !st.out) return <ChartPanel title="Events" loading skeletonHeight={180} testId="loading" />;
  if (st.status === "error") {
    if (st.errKind === "datasource") return (
      <ErrorState title={`${x.ds()?.name ?? "The data source"} did not answer`} message={plain(st.error) || "The request failed."} hint="Your search is kept." testId="error-datasource" onRetry={() => void x.run()}
        actions={<><Button size="sm" variant="outline" data-testid="test-connection" onClick={() => go("/settings/datasources")}>Test connection</Button>{st.datasources.length > 1 && <Button size="sm" variant="ghost" data-testid="switch-datasource" onClick={() => (document.activeElement as HTMLElement | null)?.blur()}>Switch data source above</Button>}</>} />
    );
    return <ErrorState title={st.errKind === "denied" ? "You cannot run this search" : "The search failed"} message={plain(st.error) || "The request failed."} hint={plain(st.errorHint)} testId="error" onRetry={() => void x.run()} />;
  }
  if (!st.out) return <ChartPanel title="Events" loading skeletonHeight={180} testId="loading" />;
  const frames = st.out.frames;
  const total = frames.reduce((n, f) => n + frameLength(f), 0);
  if (!frames.length || total === 0) return <NoResults x={x} st={st} />;
  return (
    <div class="ex-results" data-busy={st.status === "running"} data-testid="results">
      {st.out.warnings.map((w) => <p key={w} class="viz-note" role="status">{w}</p>)}
      {frames.map((f, i) => {
        const shape = shapeOf(f), series = shape === "timeseries" ? framesToSeries([f]) : [];
        const n = frameLength(f);
        const events = shape === "table" && f === frames.find((y) => shapeOf(y) === "table");
        return (
          <ChartPanel key={i} title={frames.length > 1 ? f.name || `Frame ${i + 1}` : "Events"} subtitle={<>{n.toLocaleString()} {shape === "trace" ? "spans" : "rows"}</>} busy={st.status === "running"} actions={events ? <ViewToggle x={x} st={st} /> : undefined}>
            <div class="ex-frame" data-shape={shape}>
              {series.length > 0 && <TimeSeriesChart series={series} label={f.name || "Result"} />}
              {shape === "trace" ? <Spans frame={f} /> : events && st.view === "events" && x.eventCols().message ? <Events x={x} st={st} frame={f} /> : <DocTable x={x} st={st} frame={f} />}
            </div>
          </ChartPanel>
        );
      })}
    </div>
  );
}

export function Explorer({ ctx, x, navigate, go }: { ctx: ExtensionContext; x: Explorer; navigate: (p: string) => void; go?: (p: string) => void }) {
  const st = useStore(x);
  const [opts, setOpts] = useState(false), [copied, setCopied] = useState("");
  const jump = go ?? navigate;
  const rootRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const h = (e: KeyboardEvent) => {
      const t = e.composedPath()[0] as HTMLElement | undefined;
      if (!t || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t.isContentEditable || e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "/") { e.preventDefault(); rootRef.current?.querySelector<HTMLTextAreaElement>('[data-testid="query-text"]')?.focus(); }
      else if (e.key === "h") x.setHistOpen(!x.get().histOpen);
    };
    document.addEventListener("keydown", h);
    return () => document.removeEventListener("keydown", h);
  }, [x]);
  const first = st.out?.frames.find((f) => shapeOf(f) !== "trace") ?? st.out?.frames[0];
  if (st.loading) return <div class="ex" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="ex"><FriendlyError title="Explorer could not start" error={st.setupError} onRetry={() => void x.init()} /></div>;
  if (!st.datasources.length) {
    return <div class="ex" data-testid="explorer"><div data-testid="empty-no-datasource"><EmptyState icon="inbox" title="No data source to explore" description="Explorer needs an OpenSearch or ClickHouse data source. Install the example data to try it, or add your own." actions={<><Button data-testid="install-sample" onClick={() => jump("/sample-data")}>Install sample data</Button><Button variant="outline" data-testid="no-datasource-link" onClick={() => jump("/settings/datasources")}>Add data source</Button></>} /></div></div>;
  }
  const rows = st.out ? st.out.frames.reduce((n, f) => n + frameLength(f), 0) : 0;
  const copy = async () => {
    const link = location.origin + (document.querySelector("base")?.getAttribute("href")?.replace(/\/$/, "") ?? "") + x.shareLink();
    try { await navigator.clipboard.writeText(link); setCopied("Link copied."); } catch { setCopied(link); }
    navigate(x.shareLink()); // the address bar now holds the same link
  };
  return (
    <div class="ex" data-testid="explorer" ref={rootRef}>
      <DataToolbar testId="scope-bar" label="Explorer scope" summary={rangeLabel(st.range)} actions={<>
        <span class="ex-run-hint"><KeyHint keys={["Mod", "Enter"]} label="Run the search" /></span>
        <Button data-testid="run" onClick={() => void x.run()} loading={st.status === "running"}>Run</Button>
      </>} secondary={opts ? (
        <>
          {st.lang === "ppl" && <ToolbarGroup label="Time field" inline><Input aria-label="Time field" data-testid="time-field" value={st.timeField} onChange={(e) => x.setTimeField((e.currentTarget as HTMLInputElement).value)} /></ToolbarGroup>}
          <ToolbarGroup label="Row limit" inline><Input aria-label="Row limit" type="number" min={1} max={10000} value={String(st.maxRows)} onChange={(e) => x.setMaxRows(Number((e.currentTarget as HTMLInputElement).value))} /></ToolbarGroup>
        </>
      ) : undefined}>
        <h1 class="ex-h1">Explorer</h1>
        <ToolbarGroup label="Data source" primary><Select aria-label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => void x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} /></ToolbarGroup>
        <ToolbarGroup label="Time range"><RangePicker value={st.range} validate={rangeError} onChange={(r) => x.setRange(r)} />
          <button type="button" class="ex-link-toggle" data-testid="range-link" aria-pressed={!st.linked} title={st.linked ? "This range is shared with other pages. Choose to keep a range of its own for this page." : "This page keeps its own range. Choose to follow the shared range again."} onClick={() => x.setLinked(!st.linked)}>{st.linked ? "Shared range" : "Own range"}</button>
        </ToolbarGroup>
        <ToolbarGroup label="More"><button type="button" class="ex-linkbtn ex-optbtn" data-testid="options" aria-expanded={opts} onClick={() => setOpts(!opts)}>Options</button></ToolbarGroup>
      </DataToolbar>
      <QueryBar x={x} st={st} copy={() => void copy()} copied={copied} />
      <div class="ex-status" aria-live="polite">
        {st.bannerOpen && (
          <p class="ex-banner" data-testid="defaults-banner">Showing the latest events from {x.ds()?.name} for {the(rangeLabel(st.range))}. Nothing to fill in; change the data source or range any time.
            <button type="button" class="ex-linkbtn" data-testid="dismiss-banner" onClick={() => x.dismissBanner()}>Got it</button></p>
        )}
        {st.widened && (
          <p class="ex-banner" data-testid="widened-note">Nothing arrived in {the(rangeLabel(st.widened.from))}, so this shows {the(rangeLabel(st.range))}.
            <button type="button" class="ex-linkbtn" data-testid="widen-undo" onClick={() => x.undoWiden()}>Back to {the(rangeLabel(st.widened.from))}</button></p>
        )}
        {st.status === "ok" && st.out && rows > 0 && <p class="ex-meta" data-testid="status"><Icon name="check" size={13} /> {rows} rows in {st.out.ms} ms</p>}
        {st.notice && <p class="nb-hint" data-testid="notice">{plain(st.notice) || st.notice}</p>}
      </div>
      <Workbench id="explorer.main" sidebarLabel="fields" sidebar={<Fields x={x} st={st} frame={first && st.out && shapeOf(first) !== "trace" ? first : undefined} />}>
        <Histogram x={x} st={st} />
        <Results x={x} st={st} go={jump} />
      </Workbench>
    </div>
  );
}
