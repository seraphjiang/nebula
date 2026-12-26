import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { cellText, frameLength, frameToObjects, framesToSeries, uniqueNames, type Frame } from "@nebula/sdk";
import { Alert, Badge, Button, EmptyState, Input, Select, Skeleton } from "@nebula/ui";
import { TimeRangePicker } from "../../../_shared/src/timerange";
import { TimeSeriesChart } from "../../../_shared/src/chart";
import type { ExtensionContext } from "@nebula/sdk";
import { LANG_LABEL, fieldStats, shapeOf, spanRows, traceIdOf, traceLink } from "./logic";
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
  if (!h) return null;
  const max = Math.max(1, ...h.buckets.map((b) => b.count));
  const total = h.buckets.reduce((a, b) => a + b.count, 0);
  const width = h.buckets.length > 1 ? h.buckets[1]!.t - h.buckets[0]!.t : h.to - h.from;
  const W = 600, H = 90, bw = W / h.buckets.length;
  const brush = (t: number) => x.setRange({ from: new Date(t).toISOString(), to: new Date(t + width).toISOString() });
  return (
    <figure class="ex-hist" data-testid="histogram" data-source={h.source} data-total={total}>
      <svg viewBox={`0 0 ${W} ${H + 16}`} preserveAspectRatio="none" role="img" aria-label={`Histogram: ${total} events in ${h.buckets.length} time buckets, peak ${max}`}>
        {h.buckets.map((b, i) => {
          const bh = (b.count / max) * H;
          return <rect key={i} class="ex-bar-r" x={i * bw + 0.5} y={H - bh} width={Math.max(1, bw - 1)} height={Math.max(bh, b.count ? 1 : 0)} data-count={b.count} onClick={() => brush(b.t)}><title>{`${new Date(b.t).toLocaleString()}: ${b.count}`}</title></rect>;
        })}
        <text class="viz-tick" x="0" y={H + 12}>{fmtTime(h.buckets[0]!.t, h.to - h.from)}</text>
        <text class="viz-tick" x={W} y={H + 12} text-anchor="end">{fmtTime(h.buckets[h.buckets.length - 1]!.t, h.to - h.from)}</text>
      </svg>
      <figcaption class="nb-hint">{total.toLocaleString()} events{h.interval ? ` per ${h.interval}` : ""}. {st.histNote || "Click a bar to zoom in."}</figcaption>
    </figure>
  );
}

// ---------- field sidebar ----------
function Fields({ x, st, frame }: { x: Explorer; st: State; frame: Frame }) {
  const stats = useMemo(() => fieldStats(frame), [frame]);
  const [open, setOpen] = useState<string>("");
  const [q, setQ] = useState("");
  const shown = stats.filter((f) => f.name.toLowerCase().includes(q.toLowerCase()));
  const can = st.lang === "ppl";
  return (
    <section aria-label="Fields" class="ex-fields" data-testid="field-sidebar">
      <h2 class="ex-h2">Fields <span class="nb-hint">({stats.length})</span></h2>
      <Input aria-label="Filter fields" placeholder="Filter fields" value={q} onInput={(e) => setQ((e.currentTarget as HTMLInputElement).value)} />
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
                            <button type="button" class="ex-mini" aria-label={`Filter for ${f.name} = ${t.value}`} data-testid={`filter-in-${tid(f.name)}-${i}`} onClick={() => x.addFilter(f.name, t.value)}>+</button>
                            <button type="button" class="ex-mini" aria-label={`Filter out ${f.name} = ${t.value}`} data-testid={`filter-out-${tid(f.name)}-${i}`} onClick={() => x.addFilter(f.name, t.value, true)}>-</button>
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
      </ul>
    </section>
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
  return (
    <div class="ex-tablewrap">
      <table class="nb-table ex-table" data-testid="results-table" aria-label="Results">
        <thead><tr><th scope="col" class="ex-c0"><span class="nb-sr">Expand</span></th>{cols.map((n) => <th key={n} scope="col">{n}</th>)}<th scope="col">Links</th></tr></thead>
        <tbody>
          {rows.slice(0, limit).map((r, i) => {
            const open = st.expanded.includes(i), trace = traceIdOf(r);
            return [
              <tr key={i} data-row={i} data-open={open}>
                <td class="ex-c0"><button type="button" class="ex-mini" aria-expanded={open} aria-label={`${open ? "Collapse" : "Expand"} row ${i + 1}`} data-testid={`row-toggle-${i}`} onClick={() => x.toggleRow(i)}>{open ? "v" : ">"}</button></td>
                {cols.map((n) => <td key={n} class={typeof r[n] === "number" ? "nb-num" : ""} title={cellText(r[n])}>{cellText(r[n]).slice(0, 140)}</td>)}
                <td>{trace && <a class="ex-link" href={traceLink(trace, st.dsId)} data-testid={`trace-link-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openTrace(trace); }}>Trace</a>}</td>
              </tr>,
              open && (
                <tr key={i + "d"} class="ex-detail"><td colSpan={cols.length + 2}>
                  <div class="ex-json-h"><strong>Document</strong>{hasMore && <span class="nb-hint"> {names.length - MAX_COLS} more fields only here</span>}</div>
                  <pre class="ex-json" data-testid={`row-json-${i}`}>{JSON.stringify(r, null, 2)}</pre>
                  {trace && <p><a class="ex-link" href={traceLink(trace, st.dsId)} onClick={(e) => { e.preventDefault(); x.openTrace(trace); }}>Open trace {trace.slice(0, 8)}...</a></p>}
                </td></tr>
              ),
            ];
          })}
        </tbody>
      </table>
      {rows.length > limit && <div class="ex-more"><Button variant="outline" size="sm" onClick={() => setLimit(limit + PAGE)}>Show {Math.min(PAGE, rows.length - limit)} more of {rows.length - limit}</Button></div>}
      {frame.meta?.truncated && <p class="viz-note">Result cut by the row limit ({st.maxRows}). Narrow the query or the time range.</p>}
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

function Results({ x, st }: { x: Explorer; st: State }) {
  if (st.status === "running" && !st.out) return <div class="ex-loading" role="status" aria-label="Running query" data-testid="loading"><Skeleton lines={5} /></div>;
  if (st.status === "error") return <Alert tone="danger" title="The query failed"><span data-testid="error">{st.error}</span>{st.errorHint && <span class="nb-hint"> {st.errorHint}</span>}</Alert>;
  if (!st.out) return <EmptyState icon="search" title="Run a query to see results" description={`Type a ${LANG_LABEL[st.lang] ?? st.lang} query above and press Run (Ctrl+Enter). Pick a time range to limit it.`} />;
  const frames = st.out.frames;
  const total = frames.reduce((n, f) => n + frameLength(f), 0);
  if (!frames.length || total === 0) return <EmptyState icon="inbox" title="No results" description="The query ran but returned no rows. Widen the time range or relax the filter." />;
  return (
    <div class="ex-results" data-busy={st.status === "running"}>
      {st.out.warnings.map((w) => <p key={w} class="viz-note" role="status">{w}</p>)}
      {frames.map((f, i) => {
        const shape = shapeOf(f), series = shape === "timeseries" ? framesToSeries([f]) : [];
        return (
          <div key={i} class="ex-frame" data-shape={shape}>
            {frames.length > 1 && <h3 class="ex-h3">{f.name || `Frame ${i + 1}`} <Badge>{shape}</Badge></h3>}
            {series.length > 0 && <TimeSeriesChart series={series} label={f.name || "Result"} />}
            {shape === "trace" ? <Spans frame={f} /> : <DocTable x={x} st={st} frame={f} />}
          </div>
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
        {errs.map((d, i) => <p key={i} class="nb-error" role="alert">Line {d.line}, column {d.column}: {d.message}</p>)}
        {warns.map((d, i) => <p key={"w" + i} class="nb-hint">Line {d.line}, column {d.column}: {d.message}</p>)}
        {st.analysis?.valid && !errs.length && st.analysis.summary && <p class="nb-hint" data-testid="query-summary">{st.analysis.summary}</p>}
      </div>
      {st.analysis && st.analysis.completions.length > 0 && st.text.trim() && (
        <p class="ex-comps" aria-label="Suggestions" data-testid="completions">{st.analysis.completions.slice(0, 12).map((c) => (
          <button key={c.kind + c.label} type="button" class="ex-chip" title={c.detail} onClick={() => insert(c)}>{c.label}</button>))}</p>
      )}
    </div>
  );
}

export function Explorer({ ctx, x, navigate, go }: { ctx: ExtensionContext; x: Explorer; navigate: (p: string) => void; go?: (p: string) => void }) {
  const st = useStore(x);
  const [name, setName] = useState("");
  const [copied, setCopied] = useState("");
  const first = st.out?.frames.find((f) => shapeOf(f) !== "trace") ?? st.out?.frames[0];
  const save = () => x.save(name, st.savedScope).then(() => setName(""), (e) => x.setNotice(String(e.message ?? e)));
  const copy = async () => {
    const link = location.origin + (document.querySelector("base")?.getAttribute("href")?.replace(/\/$/, "") ?? "") + x.shareLink();
    try { await navigator.clipboard.writeText(link); setCopied("Link copied."); } catch { setCopied(link); }
    navigate(x.shareLink()); // the address bar now holds the same link
  };
  if (st.loading) return <div class="ex" role="status" aria-label="Loading"><Skeleton lines={4} /></div>;
  if (st.setupError) return <div class="ex"><Alert tone="danger" title="Explorer could not start">{st.setupError}</Alert></div>;
  if (!st.datasources.length) {
    return <div class="ex"><h1 class="ex-h">Explorer</h1><EmptyState icon="inbox" title="No data source to explore" description="Explorer needs an OpenSearch or ClickHouse datasource (PPL or SQL). An administrator can add one under Settings, Data sources." actions={<Button data-testid="no-datasource-link" onClick={() => (go ?? navigate)("/settings/datasources")}>Open Data sources</Button>} /></div>;
  }
  return (
    <div class="ex" data-testid="explorer">
      <h1 class="ex-h">Explorer</h1>
      <div class="ex-bar">
        <Select label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => void x.setDatasource((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} />
        <TimeRangePicker value={st.range} onChange={(r) => x.setRange(r)} />
        {st.lang === "ppl" && <Input label="Time field" data-testid="time-field" value={st.timeField} onChange={(e) => x.setTimeField((e.currentTarget as HTMLInputElement).value)} />}
        <Button data-testid="run" onClick={() => void x.run()} loading={st.status === "running"}>Run</Button>
      </div>
      <QueryBar x={x} st={st} />
      <div class="ex-status" aria-live="polite">
        {st.status === "ok" && st.out && <p class="nb-hint" data-testid="status"><Badge tone="success">ok</Badge> {st.out.frames.reduce((n, f) => n + frameLength(f), 0)} rows in {st.out.ms} ms</p>}
        {st.notice && <p class="nb-hint" data-testid="notice">{st.notice}</p>}
      </div>
      <div class="ex-grid">
        <aside class="ex-side">
          {first && st.out && shapeOf(first) !== "trace" && <Fields x={x} st={st} frame={first} />}
          <section aria-label="Saved queries" class="ex-saved-box" data-testid="saved">
            <h2 class="ex-h2">Saved queries</h2>
            <div class="ex-save">
              <Input aria-label="Name for this query" data-testid="save-name" placeholder="Name" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
              <select class="nb-select" aria-label="Who can see it" value={st.savedScope} onChange={(e) => x.setSavedScope((e.currentTarget as HTMLSelectElement).value as "user" | "tenant")}>
                <option value="user">Only me</option><option value="tenant">Workspace (admin)</option>
              </select>
              <Button size="sm" variant="outline" data-testid="save" disabled={!name.trim() || !st.text.trim()} onClick={() => void save()}>Save</Button>
              <Button size="sm" variant="ghost" data-testid="share" disabled={!st.text.trim()} onClick={() => void copy()}>Copy link</Button>
            </div>
            {copied && <p class="nb-hint" data-testid="copied">{copied}</p>}
            {!st.saved.length ? <p class="nb-hint">None yet.</p> : (
              <ul class="ex-saved">
                {st.saved.map((q) => (
                  <li key={q.scope + q.id}>
                    <button type="button" class="ex-open" data-testid={`saved-${tid(q.name)}`} onClick={() => void x.openSaved(q.id)}>{q.name} <Badge>{q.language}</Badge>{q.scope === "tenant" ? <Badge tone="info">shared</Badge> : <Badge>private</Badge>}</button>
                    {q.scope === "tenant" && <span class="nb-hint ex-owner" data-testid={`owner-${tid(q.name)}`}>by {q.createdBy ?? "unknown"}</span>}
                    {x.canModify(q) && <button type="button" class="ex-del" aria-label={`Delete ${q.name}`} onClick={() => void x.deleteSaved(q.id).catch((e) => x.setNotice(String(e.message ?? e)))}>x</button>}
                  </li>
                ))}
              </ul>
            )}
          </section>
        </aside>
        <main class="ex-main" aria-label="Results">
          <Histogram x={x} st={st} />
          <Results x={x} st={st} />
        </main>
      </div>
    </div>
  );
}
