// Panel editor (X28.6): type chooser fed by the registry, options form generated from the type's schema, a real query
// field instead of raw JSON, a live preview, and the dashboard variables dialog. No type-specific code lives here.
import { useEffect, useMemo, useState } from "preact/hooks";
import type { ExtensionContext, QueryResult, VizTypeInfo } from "@nebula/sdk";
import { Alert, Button, Checkbox, Dialog, Icon, Input, Select } from "@nebula/ui";
import { RangePicker } from "@nebula/ui/data";
import { QueryEditor } from "../../../_shared/src/qeditor";
import { rangeError, type Range } from "../../../_shared/src/timerange";
import { useType } from "../../../_shared/src/hooks";
import { formModel as queryForm, startingQuery, validate, type Schema } from "../../../_shared/src/schema";
import { LEGACY_VIZ, interpolateDeep, type PanelV2, type Variable, type VarValues } from "../../../_shared/src/panel-model";
import { humanError } from "../../../_shared/src/plain";
import { PanelViz, resolveType } from "./viz-adapter";
import { formModel, getAt, parseControl, setAt, valueOf, whenHolds, type FormFieldDef, type FormSection } from "./viz-form";

/** Types offered by the picker: the registry's enabled types, plus the three built-ins while the pages still draw them themselves. */
export interface TypeChoice { id: string; title: string; description?: string; info?: VizTypeInfo }
const BUILTIN: TypeChoice[] = [
  { id: LEGACY_VIZ.timeseries!, title: "Time series" }, { id: LEGACY_VIZ.table!, title: "Table" }, { id: LEGACY_VIZ.stat!, title: "Single value" },
];

export function typeChoices(ctx: ExtensionContext, result: QueryResult | null): TypeChoice[] {
  const reg = ctx.viz?.list() ?? [];
  const byId = new Map<string, TypeChoice>();
  for (const i of reg) byId.set(i.id, { id: i.id, title: i.title, description: i.description, info: i });
  for (const b of BUILTIN) if (!byId.has(b.id)) byId.set(b.id, b);
  const rank = (c: TypeChoice): number => {
    const impl = ctx.viz?.impl(c.id);
    if (!impl?.score || !result) return -1;
    try { return impl.score({ frames: result.frames }); } catch { return -1; }
  };
  return [...byId.values()].map((c) => ({ c, s: rank(c) })).sort((a, b) => b.s - a.s || a.c.title.localeCompare(b.c.title)).map((x) => x.c);
}

/** One control per field of the generated options form. All targets are 40 px high (css `.of`). */
function Control({ f, options, onChange }: { f: FormFieldDef; options: unknown; onChange: (f: FormFieldDef, raw: string | boolean) => void }) {
  const v = valueOf(options, f);
  const id = "of" + f.path.replace(/[^A-Za-z0-9]/g, "-");
  if (f.widget === "toggle") return <Checkbox label={f.label} description={f.help} checked={v === true} onChange={(e) => onChange(f, (e.currentTarget as HTMLInputElement).checked)} />;
  if (f.widget === "select") return <Select id={id} label={f.label} hint={f.help} value={String(v ?? "")} onChange={(e) => onChange(f, (e.currentTarget as HTMLSelectElement).value)} options={[{ value: "", label: "(default)" }, ...(f.options ?? [])]} />;
  if (f.widget === "segmented") return (
    <div class="nb-field of-seg-wrap" role="group" aria-label={f.label}>
      <span class="nb-label">{f.label}</span>
      <div class="of-seg">{(f.options ?? []).map((o) => <button key={o.value} type="button" aria-pressed={String(v ?? "") === o.value} onClick={() => onChange(f, o.value)}>{o.label}</button>)}</div>
      {f.help && <span class="nb-hint">{f.help}</span>}
    </div>
  );
  if (f.widget === "code") return (
    <div class="nb-field"><label class="nb-label" for={id}>{f.label} (JSON)</label>
      <textarea id={id} class="qe-json" rows={4} spellcheck={false} defaultValue={v === undefined ? "" : JSON.stringify(v, null, 2)} onChange={(e) => onChange(f, (e.currentTarget as HTMLTextAreaElement).value)} />
      {f.help && <span class="nb-hint">{f.help}</span>}</div>
  );
  const num = f.widget === "number" || f.widget === "slider";
  return <Input id={id} label={f.label} hint={f.help} type={f.widget === "slider" ? "range" : num ? "number" : "text"} min={f.min} max={f.max} step={f.step} value={v === undefined ? "" : String(v)} onInput={(e) => onChange(f, (e.currentTarget as HTMLInputElement).value)} />;
}

export function OptionsForm(p: { sections: FormSection[]; options: Record<string, unknown>; onChange: (next: Record<string, unknown>) => void; errors: string[] }) {
  const [bad, setBad] = useState<Record<string, string>>({});
  const set = (f: FormFieldDef, raw: string | boolean) => {
    const r = parseControl(f, raw);
    if (!r.ok) { setBad((b) => ({ ...b, [f.path]: r.error })); return; }
    setBad((b) => { if (!(f.path in b)) return b; const { [f.path]: _, ...rest } = b; return rest; });
    p.onChange(setAt(p.options, f.path, r.value));
  };
  if (!p.sections.length) return <p class="nb-hint" data-testid="of-none">This visualization has no options.</p>;
  return (
    <div class="of" data-testid="options-form">
      {p.sections.map((s) => (
        <fieldset key={s.id} class="of-sec"><legend>{s.title}</legend>
          {s.fields.filter((f) => whenHolds(f.when, p.options)).map((f) => <div key={f.path} class="of-row"><Control f={f} options={p.options} onChange={set} />{bad[f.path] && <span class="nb-error" role="alert">{bad[f.path]}</span>}</div>)}
        </fieldset>
      ))}
      {p.errors.length > 0 && <ul class="qe-errs" role="alert">{p.errors.map((e, i) => <li key={i} class="nb-error">{e}</li>)}</ul>}
    </div>
  );
}

/** The one string property that is "the query" of a connector (query, expr, sql, ...), when the schema has an obvious one. */
export function primaryField(schema: Schema | undefined): string | undefined {
  const fields = queryForm(schema);
  if (!fields) return undefined;
  const strings = fields.filter((f) => f.kind === "string");
  return (strings.find((f) => /^(query|expr|expression|sql|ppl|promql|q|search|text|statement)$/i.test(f.name)) ?? strings.find((f) => f.required))?.name;
}
const without = (schema: Schema, key: string): Schema => {
  const { [key]: _drop, ...props } = schema.properties ?? {};
  return { ...schema, properties: props, required: (schema.required ?? []).filter((r: string) => r !== key) };
};

export function QueryField(p: { schema?: Schema; value: unknown; onChange: (v: unknown | undefined, errors: string[]) => void; variables: string[] }) {
  const key = useMemo(() => primaryField(p.schema), [p.schema]);
  const obj = (p.value && typeof p.value === "object" && !Array.isArray(p.value) ? p.value : {}) as Record<string, unknown>;
  if (!key || !p.schema) return <QueryEditor schema={p.schema} value={p.value} onChange={p.onChange} idPrefix="pd" />;
  const rest = without(p.schema, key);
  const hasMore = Object.keys(rest.properties ?? {}).length > 0;
  const text = typeof obj[key] === "string" ? (obj[key] as string) : "";
  const set = (next: Record<string, unknown>) => { const e = validate(p.schema, next); p.onChange(e.length ? undefined : next, e); };
  const restValue = Object.fromEntries(Object.entries(obj).filter(([k]) => k !== key));
  return (
    <div class="qf" data-testid="query-field">
      <div class="nb-field">
        <label class="nb-label" for="pd-query">Query</label>
        <textarea id="pd-query" class="qf-input" rows={3} spellcheck={false} value={text} data-testid="pd-query"
          onInput={(e) => set({ ...obj, [key]: (e.currentTarget as HTMLTextAreaElement).value })} />
        <span class="nb-hint">{p.variables.length ? `Variables you can use: ${p.variables.map((v) => "$" + v).join(", ")}.` : "Add dashboard variables to use $name here."}</span>
      </div>
      {hasMore && (
        <details class="qf-more" open><summary>Query settings</summary>
          <QueryEditor schema={rest} value={restValue} idPrefix="pd" onChange={(v, e) => { if (v === undefined) { p.onChange(undefined, e); return; } set({ ...(v as object), [key]: text }); }} />
        </details>
      )}
    </div>
  );
}

export interface PanelDialogProps {
  ctx: ExtensionContext; panel: PanelV2; isNew: boolean;
  dss: { id: string; name: string; type: string }[];
  variables: Variable[]; values: VarValues;
  range: Range;
  onClose: () => void; onSave: (q: PanelV2) => void;
}

export function PanelDialog(p: PanelDialogProps) {
  const q0 = p.panel.queries[0];
  const [title, setTitle] = useState(p.panel.title);
  const [dsId, setDsId] = useState(q0?.datasourceId ?? "");
  const [query, setQuery] = useState<unknown>(q0?.query ?? {});
  const [typeId, setTypeId] = useState(p.panel.viz.type);
  const [options, setOptions] = useState<Record<string, unknown>>(p.panel.viz.options);
  const [valid, setValid] = useState(true);
  const [own, setOwn] = useState<Range | null>(p.panel.timeRange ?? null);
  const [res, setRes] = useState<QueryResult | null>(null);
  const [perr, setPerr] = useState("");
  const [rev, setRev] = useState(0);
  useEffect(() => { const d = p.ctx.viz?.onChange(() => setRev((n) => n + 1)); return () => d?.dispose(); }, [p.ctx]);
  const dsType = p.dss.find((d) => d.id === dsId)?.type;
  const info = useType(p.ctx, dsType);
  const [seededFor, setSeededFor] = useState(JSON.stringify(q0?.query ?? {}) !== "{}" ? (q0?.datasourceId ?? "") : "");
  useEffect(() => { if (info && seededFor !== dsId) { setQuery(startingQuery(info.querySchema, info.examples)); setSeededFor(dsId); } }, [info, dsId, seededFor]);

  const choices = useMemo(() => typeChoices(p.ctx, res), [p.ctx, res, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const current = choices.find((c) => c.id === typeId);
  const resolved = resolveType(p.ctx, typeId);
  const typeInfo = p.ctx.viz?.get(typeId);
  const sections = useMemo(() => formModel(typeInfo?.optionsSchema, typeInfo?.editorSchema), [typeInfo]);
  const optErrs = useMemo(() => (typeInfo?.optionsSchema ? validate(typeInfo.optionsSchema as Schema, options) : []), [typeInfo, options]);

  // Live preview: run the query (debounced) with the variables filled in, draw it with the chosen type and options.
  const qkey = JSON.stringify([dsId, query, p.values, own ?? p.range]);
  useEffect(() => {
    if (!dsId || !valid || seededFor !== dsId) return;
    const ac = new AbortController();
    const t = setTimeout(() => {
      p.ctx.data.query(dsId, { query: interpolateDeep(query, p.values), timeRange: own ?? p.range, maxRows: 200, signal: ac.signal })
        .then((r) => { if (!ac.signal.aborted) { setRes(r); setPerr(""); } }, (e) => { if (!ac.signal.aborted) { setRes(null); setPerr(humanError(e).summary); } });
    }, 400);
    return () => { clearTimeout(t); ac.abort(); };
  }, [qkey, valid, seededFor]); // eslint-disable-line react-hooks/exhaustive-deps

  const ok = valid && title.trim() && dsId && optErrs.length === 0;
  const draft: PanelV2 = { ...p.panel, title: title.trim() || "Panel", viz: { type: typeId, version: typeInfo?.version ?? p.panel.viz.version, options }, queries: [{ ref: q0?.ref ?? "A", datasourceId: dsId, query, ...(q0?.maxRows !== undefined ? { maxRows: q0.maxRows } : {}) }], timeRange: own ?? undefined };
  return (
    <Dialog open onClose={p.onClose} title={p.isNew ? "Add panel" : "Edit panel"}
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button disabled={!ok} data-testid="pd-apply" onClick={() => p.onSave(draft)}>Apply</Button></>}>
      <div class="pd pd-wide">
        <div class="pd-preview" data-testid="pd-preview" aria-label="Preview" role="region">
          {!dsId ? <p class="nb-hint">Choose a data source to see a preview.</p>
            : perr ? <Alert tone="danger">{perr}</Alert>
            : res ? <PanelViz ctx={p.ctx} panel={draft} result={res} height={220} mode="preview" />
            : <p class="nb-hint" role="status">Loading preview...</p>}
        </div>
        <div class="pd-form">
          <Input label="Title" value={title} onInput={(e) => setTitle((e.currentTarget as HTMLInputElement).value)} />
          <Select label="Datasource" value={dsId} onChange={(e) => { setSeededFor(""); setQuery({}); setRes(null); setDsId((e.currentTarget as HTMLSelectElement).value); }}
            options={[{ value: "", label: "Select..." }, ...p.dss.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))]} />
          {info && seededFor === dsId && <QueryField schema={info.querySchema} value={query} variables={p.variables.map((v) => v.name)} onChange={(v, e) => { setValid(e.length === 0); if (v !== undefined) setQuery(v); }} />}
          <Select label="Visualization" data-testid="pd-type" value={typeId}
            hint={current?.description ?? (resolved.status === "ok" ? undefined : `Not available here (${resolved.status}). Pick another type or keep it to restore later.`)}
            onChange={(e) => { setTypeId((e.currentTarget as HTMLSelectElement).value); setOptions({}); }}
            options={[...(current ? [] : [{ value: typeId, label: `${typeId} (not available)` }]), ...choices.map((c, i) => ({ value: c.id, label: c.title + (i === 0 && res && p.ctx.viz?.impl(c.id)?.score ? " (recommended)" : "") }))]} />
          {typeInfo ? <OptionsForm sections={sections} options={options} onChange={setOptions} errors={optErrs} /> : null}
          <Checkbox label="Use its own time range" description="Otherwise the panel follows the dashboard's range." checked={own !== null} onChange={(e) => setOwn((e.currentTarget as HTMLInputElement).checked ? { from: "now-1h", to: "now" } : null)} />
          {own && <RangePicker value={own} validate={rangeError} onChange={setOwn} label="Panel time range" />}
        </div>
      </div>
    </Dialog>
  );
}

// ---------------------------------------------------------------- variables
const NAME = /^[A-Za-z_][A-Za-z0-9_]{0,30}$/;

export function VariablesDialog(p: { variables: Variable[]; onClose: () => void; onSave: (v: Variable[]) => void }) {
  const [rows, setRows] = useState<Variable[]>(p.variables.map((v) => ({ ...v })));
  const names = rows.map((r) => r.name);
  const errs = rows.map((r) => (!NAME.test(r.name) ? "Use letters, digits and underscore; start with a letter." : names.filter((n) => n === r.name).length > 1 ? "Names must be unique." : ""));
  const upd = (i: number, patch: Partial<Variable>) => setRows((r) => r.map((x, j) => (j === i ? { ...x, ...patch } : x)));
  return (
    <Dialog open onClose={p.onClose} title="Variables" description="Use $name in a query to insert the value. Anyone viewing the dashboard can change the value."
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button data-testid="vars-apply" disabled={errs.some(Boolean)} onClick={() => p.onSave(rows.map((r) => ({ ...r, options: r.kind === "custom" ? (r.options ?? []) : undefined })))}>Apply</Button></>}>
      <div class="vars" data-testid="vars-dialog">
        {rows.length === 0 && <p class="nb-hint">No variables yet.</p>}
        {rows.map((r, i) => (
          <div key={i} class="vars-row" role="group" aria-label={`Variable ${r.name || i + 1}`}>
            <Input label="Name" value={r.name} aria-invalid={errs[i] ? "true" : undefined} hint={errs[i] || undefined} onInput={(e) => upd(i, { name: (e.currentTarget as HTMLInputElement).value })} />
            <Select label="Kind" value={r.kind} onChange={(e) => upd(i, { kind: (e.currentTarget as HTMLSelectElement).value as Variable["kind"] })} options={[{ value: "custom", label: "Choices" }, { value: "text", label: "Free text" }]} />
            {r.kind === "custom" && <Input label="Choices (comma separated)" value={(r.options ?? []).join(", ")} onInput={(e) => { const o = (e.currentTarget as HTMLInputElement).value.split(",").map((x) => x.trim()).filter(Boolean); upd(i, { options: o, default: o.includes(r.default) ? r.default : (o[0] ?? "") }); }} />}
            <Input label="Default" value={r.default} onInput={(e) => upd(i, { default: (e.currentTarget as HTMLInputElement).value })} />
            {r.kind === "custom" && <Checkbox label="Allow several values" checked={!!r.multi} onChange={(e) => upd(i, { multi: (e.currentTarget as HTMLInputElement).checked })} />}
            <Button variant="ghost" size="sm" aria-label={`Remove variable ${r.name}`} onClick={() => setRows((x) => x.filter((_, j) => j !== i))}><Icon name="trash" size={14} />Remove</Button>
          </div>
        ))}
        <Button variant="outline" data-testid="vars-add" onClick={() => setRows((r) => [...r, { name: "", kind: "custom", options: [], default: "" }])}><Icon name="plus" size={14} />Add variable</Button>
      </div>
    </Dialog>
  );
}

export { getAt };
