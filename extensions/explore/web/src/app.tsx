import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ExtensionContext, QueryResult } from "@nebula/sdk";
import { Badge, Button, Card, Select, Input, Tabs } from "@nebula/ui";
import { QueryEditor } from "../../../_shared/src/qeditor";
import { DEFAULT_RANGE, TimeRangePicker, type Range } from "../../../_shared/src/timerange";
import { ResultView } from "../../../_shared/src/results";
import { useDatasources, useType } from "../../../_shared/src/hooks";
import { humanError } from "../../../_shared/src/plain";
import { startingQuery } from "../../../_shared/src/schema";
import { QUERY_PREFIX, newId, type SavedQuery } from "../../../_shared/src/models";
import { framesToSeries, frameLength } from "@nebula/sdk";

export function Explore({ ctx, query: params }: { ctx: ExtensionContext; query: URLSearchParams }) {
  const ds = useDatasources(ctx);
  const [dsId, setDsId] = useState(params.get("ds") ?? "");
  const type = ds.list.find((d) => d.id === dsId)?.type;
  const info = useType(ctx, type);
  const [query, setQuery] = useState<unknown>({});
  const [valid, setValid] = useState(true);
  const [range, setRange] = useState<Range>(DEFAULT_RANGE);
  const [maxRows, setMaxRows] = useState(1000);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [result, setResult] = useState<QueryResult | null>(null);
  const [took, setTook] = useState(0);
  const [saved, setSaved] = useState<SavedQuery[]>([]);
  const [name, setName] = useState("");
  const [note, setNote] = useState("");
  const [tab, setTab] = useState("chart");
  const abort = useRef<AbortController | null>(null);
  // The editor is shown only once its starting query is in place, so nothing the user types can be overwritten by a late seed.
  const [seededFor, setSeededFor] = useState("");

  const loadSaved = useCallback(() => ctx.storage.list<SavedQuery>("user", QUERY_PREFIX).then((l) => setSaved(l.map((e) => e.value).sort((a, b) => a.name.localeCompare(b.name))), (e) => setErr(humanError(e).summary)), [ctx]);
  useEffect(() => { void loadSaved(); }, [loadSaved]);

  // Select the first datasource when none (valid) is chosen.
  useEffect(() => { if (ds.list.length && !ds.list.some((d) => d.id === dsId)) setDsId(ds.list[0]!.id); }, [ds.list, dsId]);
  // Seed an example query when the datasource type becomes known (unless a saved query is loading).
  useEffect(() => {
    if (!info || seededFor === dsId) return;
    if (!params.get("q")) { setQuery(startingQuery(info.querySchema, info.examples)); setValid(true); }
    setSeededFor(dsId);
  }, [info, dsId, params, seededFor]);
  // ?q=<saved id> opens a saved query.
  useEffect(() => {
    const id = params.get("q");
    if (id && saved.length) { const s = saved.find((x) => x.id === id); if (s) open(s); }
  }, [saved.length, params]); // eslint-disable-line react-hooks/exhaustive-deps

  const open = (s: SavedQuery) => { setSeededFor(s.datasourceId); setDsId(s.datasourceId); setQuery(s.query); setValid(true); if (s.range) setRange(s.range); if (s.maxRows) setMaxRows(s.maxRows); setName(s.name); setNote(`Loaded "${s.name}".`); };

  const run = useCallback(async () => {
    if (!dsId || !valid) return;
    abort.current?.abort();
    const ac = (abort.current = new AbortController());
    setBusy(true); setErr(""); setNote("");
    const t0 = performance.now();
    try {
      const r = await ctx.data.query(dsId, { query, timeRange: range, maxRows, signal: ac.signal });
      if (ac.signal.aborted) return;
      setResult(r); setTook(Math.round(performance.now() - t0));
      setTab(framesToSeries(r.frames).length ? "chart" : "table");
    } catch (e) { if (!ac.signal.aborted) { setErr(humanError(e).summary); setResult(null); } }
    finally { if (!ac.signal.aborted) setBusy(false); }
  }, [ctx, dsId, valid, query, range, maxRows]);

  // Tell the agent what the user is looking at.
  useEffect(() => {
    const d = ctx.agent?.publishContext?.("explore", { datasourceId: dsId, datasourceType: type, query, timeRange: range, rows: result ? result.frames.map((f) => ({ name: f.name, rows: frameLength(f) })) : null, error: err || undefined });
    return () => d?.dispose();
  }, [ctx, dsId, type, query, range, result, err]);

  const save = async () => {
    const nm = name.trim();
    if (!nm || !dsId || !valid) return;
    const existing = saved.find((s) => s.name === nm && s.datasourceId === dsId);
    const q: SavedQuery = { id: existing?.id ?? newId(nm), name: nm, datasourceId: dsId, query, range, maxRows, updatedAt: new Date().toISOString() };
    try { await ctx.storage.set("user", QUERY_PREFIX + q.id, q); setNote(`Saved "${nm}".`); await loadSaved(); } catch (e) { setErr(humanError(e).summary); }
  };
  const remove = async (s: SavedQuery) => { try { await ctx.storage.delete("user", QUERY_PREFIX + s.id); await loadSaved(); setNote(`Deleted "${s.name}".`); } catch (e) { setErr(humanError(e).summary); } };

  const hasSeries = useMemo(() => !!result && framesToSeries(result.frames).length > 0, [result]);
  const onKey = (e: KeyboardEvent) => { if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); void run(); } };

  return (
    <div class="ex" onKeyDown={onKey}>
      <h1 class="ex-h">Explore</h1>
      {ds.error && <p class="nb-error" role="alert">Cannot list datasources: {ds.error}</p>}
      {!ds.loading && !ds.list.length && !ds.error && <p class="nb-hint">No datasources yet. An admin can add one through the API (POST /v1/datasources).</p>}
      <div class="ex-grid">
        <aside class="ex-side" aria-label="Saved queries">
          <Card title="Saved queries">
            {!saved.length && <p class="nb-hint">None yet. Run a query, name it and press Save.</p>}
            <ul class="ex-saved">
              {saved.map((s) => (
                <li key={s.id}>
                  <button type="button" class="ex-open" onClick={() => open(s)}>{s.name}</button>
                  <button type="button" class="ex-del" aria-label={`Delete ${s.name}`} onClick={() => void remove(s)}>×</button>
                </li>
              ))}
            </ul>
          </Card>
        </aside>
        <section class="ex-main" aria-label="Query">
          <div class="ex-bar">
            <Select label="Data source" value={dsId} onChange={(e) => { setDsId((e.currentTarget as HTMLSelectElement).value); setSeededFor(""); setResult(null); }}
              options={ds.list.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))} />
            <TimeRangePicker value={range} onChange={setRange} />
            <Input label="Max rows" type="number" min={1} max={100000} value={maxRows} onInput={(e) => setMaxRows(Math.max(1, Number((e.currentTarget as HTMLInputElement).value) || 1000))} />
          </div>
          {info && seededFor === dsId ? <QueryEditor schema={info.querySchema} value={query} onChange={(v, errs) => { setValid(errs.length === 0); if (v !== undefined) setQuery(v); }} idPrefix="ex" />
            : <p class="nb-hint">{dsId ? "Loading the query schema..." : "Pick a datasource."}</p>}
          {info?.examples && info.examples.length > 0 && (
            <p class="ex-examples"><span class="nb-hint">Examples:</span> {info.examples.map((x) => <button key={x.name} type="button" class="ex-chip" onClick={() => { setQuery(x.query); setValid(true); }}>{x.name}</button>)}</p>
          )}
          <div class="ex-actions">
            <Button onClick={() => void run()} disabled={busy || !valid || !dsId}>{busy ? "Running..." : "Run query"}</Button>
            <span class="nb-hint">Ctrl+Enter</span>
            <span class="ex-spacer" />
            <Input aria-label="Query name" placeholder="Name to save as" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
            <Button variant="outline" onClick={() => void save()} disabled={!name.trim() || !valid || !dsId}>Save</Button>
          </div>
          <div aria-live="polite" class="ex-status">
            {err && <p class="nb-error" role="alert">{err}</p>}
            {note && <p class="nb-hint">{note}</p>}
            {result && !err && <p class="nb-hint"><Badge tone="success">ok</Badge> {result.frames.length} frame(s), {result.frames.reduce((n, f) => n + frameLength(f), 0)} rows, {took} ms{result.warnings?.length ? `, warnings: ${result.warnings.join("; ")}` : ""}</p>}
          </div>
          {result && (
            <Tabs label="Result" value={tab} onChange={setTab} tabs={[
              { id: "chart", label: "Chart", disabled: !hasSeries, content: <ResultView result={result} viz="timeseries" label="Query result" /> },
              { id: "table", label: "Table", content: <ResultView result={result} viz="table" label="Query result" /> },
            ]} />
          )}
        </section>
      </div>
    </div>
  );
}
