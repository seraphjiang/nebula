// Results as events (X24.2 S3): one line per event (time, severity gutter, service, message), expandable in place with Fields and JSON, or a Table of chosen columns.
// Rows come in pages of 100 as the list is scrolled; j and k move, Enter or o opens, t opens the trace, m the metrics of the service.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { cellText, frameLength, frameToObjects, type Frame } from "@nebula/sdk";
import { Icon } from "@nebula/ui";
import { RowMenu, Segmented } from "@nebula/ui/data";
import { clock, corrRetryMs, fillRoute, parseSearch, sevClass, serviceOf } from "./logic";
import { linkTo, refusalsOf, type CorrRow } from "../../../_shared/src/correlate";
import type { Explorer, State } from "./store";

const PAGE = 100;
/** X39: the structured fields of an event as compact `name=value` chips (at most 3, short scalar values), for the fields that are not already a column. The full set stays in the expanded key-value block. */
const CHIPS = 3, CHIP_LEN = 28;
function chipFields(r: Record<string, unknown>, names: string[], skip: Set<string>): { n: string; v: string }[] {
  const out: { n: string; v: string }[] = [];
  for (const n of names) {
    if (skip.has(n) || out.length >= CHIPS) continue;
    const v = r[n];
    if (v === null || v === undefined || v === "" || typeof v === "object") continue;
    out.push({ n, v: cellText(v) });
  }
  return out;
}
const short = (v: string) => (v.length > CHIP_LEN ? v.slice(0, CHIP_LEN - 1) + "\u2026" : v);
/** G4.1: the actions other extensions contribute to explorer.row-actions, as a menu for one row. Those whose fields this row lacks are left out. */
function RowActions({ x, r, i }: { x: Explorer; r: Record<string, unknown>; i: number }) {
  const items = x.rowActions().flatMap((a) => { const to = fillRoute(a.route, r); return to ? [{ id: a.id, label: a.label, testId: `row-action-${a.id}`, onSelect: () => x.go(to) }] : []; });
  return items.length ? <RowMenu label={`More actions for event ${i + 1}`} testId={`row-actions-${i}`} items={items} /> : null;
}
const hasActions = (x: Explorer, r: Record<string, unknown>) => x.rowActions().some((a) => fillRoute(a.route, r));
const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");

/** Wrap the free-text words of the search in <mark>. */
function Marked({ text, words }: { text: string; words: string[] }) {
  if (!words.length || !text) return <>{text}</>;
  const re = new RegExp("(" + words.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "ig");
  return <>{text.split(re).map((p, i) => (i % 2 ? <mark key={i}>{p}</mark> : p))}</>;
}

function useMore(total: number, reset: unknown) {
  const [limit, setLimit] = useState(PAGE);
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => setLimit(PAGE), [reset]);
  useEffect(() => {
    const el = end.current;
    if (!el || typeof IntersectionObserver === "undefined" || limit >= total) return;
    const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) setLimit((l) => Math.min(total, l + PAGE)); }, { rootMargin: "200px" });
    io.observe(el);
    return () => io.disconnect();
  }, [limit, total]);
  return { limit, end, more: () => setLimit((l) => Math.min(total, l + PAGE)) };
}

function RowDetail({ x, st, r, i, names, c }: { x: Explorer; st: State; r: Record<string, unknown>; i: number; names: string[]; c?: CorrRow }) {
  const [tab, setTab] = useState<"fields" | "json">("fields");
  const trace = traceOf(c), svc = serviceOf(r);
  const [copied, setCopied] = useState(false);
  return (
    <div class="ex-detail" data-testid={`row-detail-${i}`}>
      <div class="ex-dtabs">
        <div class="ex-dtl" role="tablist" aria-label="Event detail">
          {(["fields", "json"] as const).map((t) => <button key={t} type="button" role="tab" class="ex-lang" aria-selected={tab === t} data-testid={`detail-${t}-${i}`} onClick={() => setTab(t)}>{t === "fields" ? "Fields" : "JSON"}</button>)}
        </div>
        <span class="ex-dgrow" />
        {trace && <a class="ex-link ex-pivot" href={trace.href} data-testid={`trace-link-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openLink(trace.href, svc); }}>{trace.title}</a>}
        {svc && <a class="ex-link ex-pivot" href={x.metricsHref(svc)} data-testid={`metrics-link-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openMetrics(svc); }}>Metrics for {svc}</a>}
        <button type="button" class="ex-linkbtn" onClick={async () => { try { await navigator.clipboard.writeText(JSON.stringify(r, null, 2)); setCopied(true); } catch { /* clipboard blocked */ } }}>{copied ? "Copied" : "Copy"}</button>
      </div>
      {refusalsOf(c).map((f) => <p key={f.name + f.field} class="nb-hint" data-testid={`corr-refused-${i}`}>No link for \"{f.title}\": {f.reason}.</p>)}
      {tab === "json" ? <pre class="ex-json" data-testid={`row-json-${i}`}>{JSON.stringify(r, null, 2)}</pre> : (
        <dl class="ex-kv" data-testid={`row-fields-${i}`}>
          {names.map((n) => {
            const v = r[n], t = typeof v === "object" && v !== null ? JSON.stringify(v) : cellText(v);
            return (
              <div key={n} class="ex-kvrow">
                <dt>{n}</dt>
                <dd title={t}><span class="ex-kvv">{t}</span>
                  {st.mode !== "sql" && v !== null && v !== undefined && typeof v !== "object" && (
                    <span class="ex-kvact">
                      <button type="button" class="ex-mini" aria-label={`Filter for ${n} = ${t}`} title="Filter for this value" data-testid={`row-in-${i}-${tid(n)}`} onClick={() => x.addFilter(n, t)}>+</button>
                      <button type="button" class="ex-mini" aria-label={`Filter out ${n} = ${t}`} title="Filter out this value" onClick={() => x.addFilter(n, t, true)}>-</button>
                    </span>
                  )}
                </dd>
              </div>
            );
          })}
        </dl>
      )}
    </div>
  );
}

/** G8.2: the correlation links of the rows on screen, fetched in pages as the list grows (the server expands the records; nothing here builds a trace link). */
export function useCorr(x: Explorer, rows: Record<string, unknown>[], limit: number, frame: unknown): (CorrRow | undefined)[] {
  const [got, setGot] = useState<{ frame: unknown; rows: (CorrRow | undefined)[] }>({ frame, rows: [] });
  const [again, setAgain] = useState({ frame, n: 0 }); // failed calls for this frame; a change of frame starts again at 0 (R181-04b)
  const fails = again.frame === frame ? again.n : 0;
  const want = Math.min(limit, rows.length);
  useEffect(() => {
    let live = true, timer: ReturnType<typeof setTimeout> | undefined;
    const have = got.frame === frame ? got.rows.length : 0;
    if (want <= have) return;
    void x.correlate(rows.slice(have, want)).then((r) => {
      if (!live) return;
      if (r) { setAgain({ frame, n: 0 }); setGot((g) => ({ frame, rows: [...(g.frame === frame ? g.rows : []), ...r] })); return; }
      const wait = corrRetryMs(fails + 1); // a failed call is not kept as "no links": ask again after a short time, a few times
      if (wait !== undefined) timer = setTimeout(() => { if (live) setAgain({ frame, n: fails + 1 }); }, wait);
    });
    return () => { live = false; if (timer) clearTimeout(timer); };
  }, [x, rows, want, frame, got.frame, got.rows.length, fails]);
  return got.frame === frame ? got.rows : [];
}
const traceOf = (c: CorrRow | undefined) => linkTo(c, "/traces");

export function Events({ x, st, frame }: { x: Explorer; st: State; frame: Frame }) {
  const names = useMemo(() => frame.fields.map((f) => f.name), [frame]);
  const rows = useMemo(() => frameToObjects(frame, 5000), [frame]);
  const cols = x.eventCols();
  const words = useMemo(() => (st.mode === "search" ? parseSearch(st.text).flatMap((t) => (t.kind === "text" ? [t.value] : [])) : []), [st.mode, st.text]);
  const { limit, end } = useMore(rows.length, frame);
  const corr = useCorr(x, rows, limit, frame);
  const skip = useMemo(() => new Set([cols.time, cols.severity, cols.service, cols.message].filter(Boolean) as string[]), [cols.time, cols.severity, cols.service, cols.message]);
  const [cur, setCur] = useState(0);
  const wrap = useRef<HTMLDivElement>(null);
  useEffect(() => setCur(0), [frame]);
  useEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const h = (e: KeyboardEvent) => {
      const t = e.composedPath()[0] as HTMLElement | undefined;
      if (!t || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || e.ctrlKey || e.metaKey || e.altKey) return;
      const move = (n: number) => { const c = Math.max(0, Math.min(Math.min(limit, rows.length) - 1, n)); setCur(c); queueMicrotask(() => (el.querySelector(`[data-row="${c}"] .ex-evbtn`) as HTMLElement | null)?.focus()); };
      const inList = !!(e.composedPath() as EventTarget[]).includes(el);
      if (e.key === "j" || (inList && e.key === "ArrowDown")) { e.preventDefault(); move(cur + 1); }
      else if (e.key === "k" || (inList && e.key === "ArrowUp")) { e.preventDefault(); move(cur - 1); }
      else if (inList && e.key === "Home") { e.preventDefault(); move(0); }
      else if (inList && e.key === "End") { e.preventDefault(); move(Math.min(limit, rows.length) - 1); }
      else if (e.key === "o") { e.preventDefault(); x.toggleRow(cur); }
      else if (e.key === "t") { const tl = traceOf(corr[cur]); if (tl) { e.preventDefault(); x.openLink(tl.href, rows[cur] && serviceOf(rows[cur]!)); } }
      else if (e.key === "m") { const s = rows[cur] && serviceOf(rows[cur]!); if (s) { e.preventDefault(); x.openMetrics(s); } }
    };
    document.addEventListener("keydown", h);
    return () => document.removeEventListener("keydown", h);
  }, [cur, limit, rows, x, corr]);
  return (
    <div class="ex-events" ref={wrap} data-testid="events">
      <div role="list" aria-label="Events">
      {rows.slice(0, limit).map((r, i) => {
        const open = st.expanded.includes(i), sev = cols.severity ? String(r[cols.severity] ?? "") : "", cls = sevClass(sev);
        return (
          <div key={i} class="ex-ev" role="listitem" data-testid="event-row" data-row={i} data-open={open} data-cur={i === cur} data-sev={cls} data-severity={sev.toUpperCase()}>
            <button type="button" class="ex-evbtn" aria-expanded={open} data-testid={`row-toggle-${i}`} tabIndex={i === cur ? 0 : -1} onFocus={() => setCur(i)} onClick={() => { setCur(i); x.toggleRow(i); }}>
              {cols.time && <span class="ex-evt nb-num" title={cellText(r[cols.time])}>{clock(r[cols.time])}</span>}
              {cols.severity && <span class="ex-evs" data-level={sev.toLowerCase().slice(0, 5)}>{sev ? sev.toUpperCase().slice(0, 5) : ""}</span>}
              {cols.service && <span class="ex-evsvc" title={cellText(r[cols.service])}>{cellText(r[cols.service])}</span>}
              <span class="ex-evmsg" title={cols.message ? cellText(r[cols.message]) : ""}>{cols.message ? <Marked text={cellText(r[cols.message])} words={words} /> : names.slice(0, 4).map((n) => cellText(r[n])).join("  ")}</span>
              {cols.message && (() => { const cf = chipFields(r, names, skip); return cf.length ? <span class="ex-chips" data-testid={`row-chips-${i}`}>{cf.map((c) => <span key={c.n} class="ex-chip" title={`${c.n}=${c.v}`}><b>{c.n}</b>{short(c.v)}</span>)}</span> : null; })()}
            </button>
            {(() => { const t = traceOf(corr[i]), sv = serviceOf(r); return (t || sv || hasActions(x, r)) ? (
              <span class="ex-rel" data-show={i === cur || open} aria-label="Related" data-testid={`row-related-${i}`}>
                {t && <a class="ex-link" href={t.href} data-testid={`row-related-trace-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openLink(t.href, sv); }}>Trace</a>}
                {sv && <a class="ex-link" href={x.metricsHref(sv)} data-testid={`row-related-metrics-${i}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); x.openMetrics(sv); }}>Metrics</a>}
                <RowActions x={x} r={r} i={i} />
              </span>) : null; })()}
            {open && <RowDetail x={x} st={st} r={r} i={i} names={names} c={corr[i]} />}
          </div>
        );
      })}
      </div>
      <div ref={end} class="ex-end" aria-hidden="true" />
      <p class="ex-footer" data-testid="events-footer" aria-live="polite">Showing {Math.min(limit, rows.length).toLocaleString()} of {rows.length.toLocaleString()}</p>
    </div>
  );
}

export function DocTable({ x, st, frame }: { x: Explorer; st: State; frame: Frame }) {
  const rows = useMemo(() => frameToObjects(frame, 5000), [frame]);
  const cols = x.tableCols();
  const all = frame.fields.map((f) => f.name);
  const { limit, end } = useMore(rows.length, frame);
  const corr = useCorr(x, rows, limit, frame);
  const [adding, setAdding] = useState(false);
  const link = (href: string, label: string, testId: string | undefined, go: () => void) => <a class="ex-link" href={href} data-testid={testId} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); go(); }}>{label}</a>;
  return (
    <div class="ex-tablewrap">
      <div class="ex-colbar" data-testid="columns">
        <span class="nb-hint">Columns {cols.length}</span>
        {cols.map((c) => <span key={c} class="ex-col"><span>{c}</span><button type="button" class="ex-pill-x" aria-label={`Remove column ${c}`} onClick={() => x.removeColumn(c)}><Icon name="x" size={12} /></button></span>)}
        <button type="button" class="ex-linkbtn" aria-expanded={adding} onClick={() => setAdding(!adding)}>Add column</button>
        {st.columns && <button type="button" class="ex-linkbtn" data-testid="columns-reset" onClick={() => x.setColumns(null)}>Reset</button>}
        {adding && <select class="nb-select nb-select-sm" aria-label="Add a column" value="" onChange={(e) => { const v = (e.currentTarget as HTMLSelectElement).value; if (v) x.addColumn(v); setAdding(false); }}><option value="">Choose a field</option>{all.filter((n) => !cols.includes(n)).map((n) => <option key={n} value={n}>{n}</option>)}</select>}
      </div>
      <div class="ex-scroll">
        <table class="ex-table" data-testid="results-table" aria-label="Results">
          <thead><tr><th scope="col" class="ex-c0"><span class="nb-sr">Expand</span></th>{cols.map((n) => <th key={n} scope="col">{n}</th>)}<th scope="col">Open</th></tr></thead>
          <tbody>
            {rows.slice(0, limit).map((r, i) => {
              const open = st.expanded.includes(i), trace = traceOf(corr[i]), svc = serviceOf(r);
              return [
                <tr key={i} data-row={i} data-open={open}>
                  <td class="ex-c0"><button type="button" class="ex-mini ex-twisty" aria-expanded={open} aria-label={`${open ? "Collapse" : "Expand"} row ${i + 1}`} data-testid={`row-toggle-${i}`} onClick={() => x.toggleRow(i)}>{open ? "v" : ">"}</button></td>
                  {cols.map((n) => <td key={n} class={typeof r[n] === "number" ? "nb-num" : ""} data-sev={n.toLowerCase().includes("severity") ? cellText(r[n]).toLowerCase() : undefined} title={cellText(r[n])}>{cellText(r[n]).slice(0, 140)}</td>)}
                  <td class="ex-links">{trace && link(trace.href, "Trace", `trace-link-${i}`, () => x.openLink(trace.href, svc))}{svc && link(x.metricsHref(svc), "Metrics", `metrics-link-${i}`, () => x.openMetrics(svc))}<RowActions x={x} r={r} i={i} /></td>
                </tr>,
                open && (
                  <tr key={i + "d"} class="ex-drow"><td colSpan={cols.length + 2}>
                    <RowDetail x={x} st={st} r={r} i={i} names={all} c={corr[i]} />
                  </td></tr>
                ),
              ];
            })}
          </tbody>
        </table>
      </div>
      <div ref={end} class="ex-end" aria-hidden="true" />
      <p class="ex-footer" data-testid="events-footer" aria-live="polite">Showing {Math.min(limit, rows.length).toLocaleString()} of {rows.length.toLocaleString()}</p>
    </div>
  );
}

export function ViewToggle({ x, st }: { x: Explorer; st: State }) {
  return <Segmented label="Show results as" size="sm" value={st.view} onChange={(v) => x.setView(v as "events" | "table")}
    options={[{ value: "events", label: "Events", testId: "view-events" }, { value: "table", label: "Table", testId: "view-table" }]} />;
}
