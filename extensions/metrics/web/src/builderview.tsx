// The Metrics query builder view: metric, function, aggregation, group by, label filters, and the PromQL it compiles to.
import { useEffect, useId, useState } from "preact/hooks";
import { Button, Icon, Input, Select } from "@nebula/ui";
import { Chips } from "@nebula/ui/data";
import { AGGS, FNS, OPS, isQuantile, compileBuilder, describeBuilder, type Op } from "./builder";
import { suggest } from "./logic";
import type { Metrics, State } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");

function MetricField({ x, st }: { x: Metrics; st: State }) {
  const b = st.builder, [text, setText] = useState(b.metric), id = useId();
  useEffect(() => setText(b.metric), [b.metric]);
  const commit = (v: string) => { const t = v.trim(); if (t && t !== b.metric) { try { x.patchBuilder({ metric: t }); x.setNotice(""); } catch (e) { x.setNotice((e as Error).message); } } };
  return (
    <>
      <Input label="Metric" data-testid="b-metric" list={id} value={text} spellcheck={false} autocomplete="off" placeholder="Pick or type a metric"
        onInput={(e) => { const v = (e.currentTarget as HTMLInputElement).value; setText(v); if (st.metrics.includes(v)) commit(v); }}
        onChange={(e) => commit((e.currentTarget as HTMLInputElement).value)}
        onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); commit(text); } }} />
      <datalist id={id}>{suggest(st.metrics, text === b.metric ? "" : text, 60).map((m) => <option key={m} value={m} />)}</datalist>
    </>
  );
}

function AddFilter({ x, st, onDone }: { x: Metrics; st: State; onDone: () => void }) {
  const [label, setLabel] = useState(""), [op, setOp] = useState<Op>("="), [value, setValue] = useState(""), [values, setValues] = useState<string[]>([]), id = useId();
  const names = st.labels.length ? st.labels : [];
  useEffect(() => { let on = true; setValues([]); if (label) void x.labelValues(label).then((v) => on && setValues(v)); return () => { on = false; }; }, [label, st.builder.metric, st.dsId]);
  const add = () => { const l = label || names[0] || ""; if (!l || !value) return; try { x.addFilter({ label: l, op, value }); setValue(""); onDone(); } catch (e) { x.setNotice((e as Error).message); } };
  return (
    <form class="mx-addf" aria-label="Add a label filter" onSubmit={(e) => { e.preventDefault(); add(); }}>
      {names.length > 0 ? <Select aria-label="Filter label" data-testid="filter-label" value={label || names[0]!} onChange={(e) => setLabel((e.currentTarget as HTMLSelectElement).value)} options={names.map((n) => ({ value: n, label: n }))} />
        : <Input aria-label="Filter label" data-testid="filter-label" placeholder="label" value={label} onInput={(e) => setLabel((e.currentTarget as HTMLInputElement).value)} />}
      <Select aria-label="Filter comparison" data-testid="filter-op" value={op} onChange={(e) => setOp((e.currentTarget as HTMLSelectElement).value as Op)} options={OPS.map((o) => ({ value: o.id, label: o.label }))} />
      <Input aria-label="Filter value" data-testid="filter-value" list={id} placeholder="value" value={value} onInput={(e) => setValue((e.currentTarget as HTMLInputElement).value)} />
      <datalist id={id}>{suggest(values, value, 30).map((v) => <option key={v} value={v} />)}</datalist>
      <Button size="sm" variant="outline" type="submit" data-testid="filter-add" disabled={!value}>Add</Button>
    </form>
  );
}

export function Builder({ x, st }: { x: Metrics; st: State }) {
  const b = st.builder, bucket = /_bucket$/.test(b.metric), q = isQuantile(b.fn);
  const fns = FNS.filter((f) => bucket || !isQuantile(f.id));
  const groupable = st.labels.slice(0, 16);
  const [adding, setAdding] = useState(false);
  return (
    <div class="mx-builder" data-testid="builder">
      <Templates x={x} st={st} />
      <div class="mx-brow">
        <MetricField x={x} st={st} />
        <Select label="Show" data-testid="b-fn" value={b.fn} onChange={(e) => x.patchBuilder({ fn: (e.currentTarget as HTMLSelectElement).value as typeof b.fn })} options={fns.map((f) => ({ value: f.id, label: f.label }))} />
        {!q && <Select label="Combine" data-testid="b-agg" value={b.agg} onChange={(e) => x.patchBuilder({ agg: (e.currentTarget as HTMLSelectElement).value as typeof b.agg, by: (e.currentTarget as HTMLSelectElement).value ? b.by : [] })} options={AGGS.map((a) => ({ value: a.id, label: a.label }))} />}
      </div>
      {(b.agg || q) && groupable.length > 0 && (
        <div class="mx-group" role="group" aria-label="Group by" data-testid="group-by"><span class="mx-glabel">Group by</span>
          {groupable.map((l) => <button key={l} type="button" class="mx-tog" aria-pressed={b.by.includes(l)} data-testid={`group-${tid(l)}`} onClick={() => { try { x.toggleBy(l); } catch (e) { x.setNotice((e as Error).message); } }}>{l}</button>)}
        </div>
      )}
      <div class="mx-filters"><span class="mx-glabel">Filters</span>
        <ul class="mx-pills" aria-label="Label filters" data-testid="filter-pills">
          {b.filters.map((f, i) => (
            <li key={`${f.label}${f.op}${f.value}`} class="mx-pill" data-testid={`filter-pill-${i}`}><span>{f.label} {OPS.find((o) => o.id === f.op)!.label} <b>{f.value}</b></span>
              <button type="button" class="mx-pill-x" aria-label={`Remove filter ${f.label} ${f.op} ${f.value}`} data-testid={`filter-remove-${i}`} onClick={() => x.removeFilter(i)}><Icon name="x" size={12} /></button></li>
          ))}
        </ul>
        {!adding && <button type="button" class="sc-btn" data-testid="filter-add-open" onClick={() => setAdding(true)}>+ Add filter</button>}
      </div>
      {adding && <AddFilter x={x} st={st} onDone={() => setAdding(false)} />}
      <p class="mx-compiled" data-testid="compiled"><span class="nb-hint">PromQL</span> <code class="mx-code" data-testid="compiled-promql" title={describeBuilder(b)}>{compileBuilder(b)}</code>
        <button type="button" class="sc-btn" data-testid="edit-promql" onClick={() => x.setQueryMode("promql")}>Edit as PromQL</button></p>
    </div>
  );
}

/** The one-click starting points built from the metric names. */
export function Templates({ x, st }: { x: Metrics; st: State }) {
  const t = x.templates();
  if (!t.length) return null;
  return <Chips label="Starting points" lead="Start from" testId="templates" items={t.map((i) => ({ key: i.id, label: i.label, title: describeBuilder(i.builder), testId: `template-${i.id}`, onPick: () => { x.setBuilder(i.builder); } }))} />;
}
