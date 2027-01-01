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
import { runPanelQuery } from "./run";
import { languageOf } from "../../../_shared/src/panel-query";
import { REPEAT_DEFAULT, REPEAT_MAX, resolveDatasource, type PanelRepeat, type PanelV2, type Variable, type VarValues } from "../../../_shared/src/panel-model";
import { canRetry, humanError } from "../../../_shared/src/plain";
import { ErrDetails } from "../../../_shared/src/errdetails";
import { PanelViz, resolveType } from "./viz-adapter";
import { formModel, getAt, parseControl, setAt, valueOf, whenHolds, type FormFieldDef, type FormSection } from "./viz-form";

/** Types offered by the picker: the registry's enabled types (ctx.viz). The kit's VizHost ranks by fit when no type is saved; a page cannot read a type's `score` (R41-01). */
export interface TypeChoice { id: string; title: string; description?: string; info?: VizTypeInfo }

export const CATEGORY_TITLE: Record<string, string> = { basic: "Charts", time: "Time", geo: "Maps", text: "Text and controls", builder: "Builders", experimental: "Experimental" };

export function typeChoices(ctx: ExtensionContext, result: QueryResult | null): TypeChoice[] {
  const shape = result?.frames[0]?.meta?.shape;
  const reg = ctx.viz?.list(shape === "timeseries" || shape === "table" || shape === "trace" ? { shape } : undefined) ?? [];
  const all = ctx.viz?.list() ?? [];
  const byId = new Map<string, TypeChoice>();
  for (const i of reg.length ? reg : all) byId.set(i.id, { id: i.id, title: i.title, description: i.description, info: i });
  return [...byId.values()].sort((a, b) => a.title.localeCompare(b.title));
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
  // a schema with arrays or objects has no generated form, but its text property is still the query
  const fields = queryForm(schema) ?? Object.entries<Schema>(schema?.properties ?? {}).filter(([, v]) => v.type === "string" && !v.enum && !v.format && !v.pattern).map(([name]) => ({ name, kind: "string" as const, required: (schema?.required ?? []).includes(name) }));
  if (!fields.length) return undefined;
  const strings = fields.filter((f) => f.kind === "string");
  return (strings.find((f) => /^(query|expr|expression|sql|ppl|promql|q|search|text|statement)$/i.test(f.name)) ?? strings.find((f) => f.required))?.name;
}
const without = (schema: Schema, key: string): Schema => {
  const { [key]: _drop, ...props } = schema.properties ?? {};
  return { ...schema, properties: props, required: (schema.required ?? []).filter((r: string) => r !== key) };
};

/** The query language a data source type speaks, for the label of the query field. */
/** A starting query for sources whose schema and examples give none: it must be valid, so the first preview is a real answer. */
export const STARTER: Record<string, unknown> = { prometheus: { type: "range", expr: "up" } };
export const LANGUAGE: Record<string, string> = { prometheus: "PromQL", clickhouse: "SQL", opensearch: "OpenSearch query" };

/** Display names of the query languages (PromQL, PPL, SQL), never a shouted id. */
export const languageLabel = (l: string): string => ({ promql: "PromQL", ppl: "PPL", sql: "SQL", logql: "LogQL", traceql: "TraceQL" } as Record<string, string>)[l.toLowerCase()] ?? l;

export function QueryField(p: { languages?: string[]; language?: string; schema?: Schema; value: unknown; onChange: (v: unknown | undefined, errors: string[]) => void; variables: string[] }) {
  const key = useMemo(() => primaryField(p.schema), [p.schema]);
  const obj = (p.value && typeof p.value === "object" && !Array.isArray(p.value) ? p.value : {}) as Record<string, unknown>;
  if (!key || !p.schema) return <QueryEditor schema={p.schema} value={p.value} onChange={p.onChange} idPrefix="pd" />;
  const hasLang = ((p.schema.properties?.type as { enum?: string[] } | undefined)?.enum ?? []).some((e) => (p.languages ?? []).includes(e));
  const rest = hasLang ? without(without(p.schema, key), "type") : without(p.schema, key); // the Language choice below is the `type`
  const hasMore = Object.keys(rest.properties ?? {}).length > 0;
  // X25.52 (P5-10): the settings besides the query (for PromQL the raw {"type":"range"} JSON) sit behind "Advanced"; they open by themselves when one is required and still empty, and always for a source without a query language (a mode or a row count is its main setting, not an extra)
  const needsMore = (rest.required ?? []).some((k: string) => (obj[k] === undefined || obj[k] === "") && (rest.properties?.[k] as { default?: unknown } | undefined)?.default === undefined); // a setting that has a default is already filled in (P8-09): the box and the JSON must not disagree
  const text = typeof obj[key] === "string" ? (obj[key] as string) : "";
  const set = (next: Record<string, unknown>) => { const e = validate(p.schema, next); p.onChange(e.length ? undefined : next, e); };
  // X25.p19-1/p19-2: a source whose query has a `type` that names its languages (OpenSearch: ppl and sql) offers them as a Language choice built from what the source type declares
  const typeEnum = ((p.schema.properties?.type as { enum?: string[] } | undefined)?.enum ?? []);
  const langs = (p.languages ?? []).filter((l) => typeEnum.includes(l));
  const lang = typeof obj.type === "string" && langs.includes(obj.type) ? obj.type : "";
  const restValue = Object.fromEntries(Object.entries(obj).filter(([k]) => k !== key && !(hasLang && k === "type")));
  return (
    <div class="qf" data-testid="query-field">
      {langs.length > 0 && <Select label="Language" data-testid="pd-language" value={lang} onChange={(e) => { const next = { type: (e.currentTarget as HTMLSelectElement).value, [key]: text }; p.onChange(next, validate(p.schema, next)); }} /* only the language and its text: the settings of the other kinds (index, body, pattern) are not part of a PPL or SQL query, and a query with only these two keys runs as a language query that takes variables */
        options={[...(lang ? [] : [{ value: "", label: "Choose a language" }]), ...langs.map((l) => ({ value: l, label: languageLabel(l) }))]} />}
      <div class="nb-field">
        <label class="nb-label" for="pd-query">Query{lang ? ` (${languageLabel(lang)})` : p.language ? ` (${p.language})` : ""}</label>
        <textarea id="pd-query" class="qf-input" rows={3} spellcheck={false} value={text} data-testid="pd-query"
          onInput={(e) => set({ ...obj, [key]: (e.currentTarget as HTMLTextAreaElement).value })} />
        <span class="nb-hint">{p.variables.length ? `Variables you can use: ${p.variables.map((v) => "$" + v).join(", ")}.` : "Add dashboard variables to use $name here."}</span>
      </div>
      {hasMore && (
        <details class="qf-more" data-testid="query-advanced" open={needsMore || !p.language}><summary>{p.language ? "Advanced" : "Query settings"}</summary>
          <QueryEditor schema={rest} value={restValue} idPrefix="pd" onChange={(v, e) => { if (v === undefined) { p.onChange(undefined, e); return; } set({ ...(v as object), ...(hasLang && obj.type !== undefined ? { type: obj.type } : {}), [key]: text }); }} />
        </details>
      )}
    </div>
  );
}

export interface PanelDialogProps {
  ctx: ExtensionContext; panel: PanelV2; isNew: boolean;
  dss: { id: string; name: string; type: string; queryLanguages?: string[] }[];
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
  const [perrFatal, setPerrFatal] = useState(false);
  const [perr, setPerr] = useState<{ summary: string; detail: string } | null>(null);
  const [rev, setRev] = useState(0);
  const [runs, setRuns] = useState(0);
  useEffect(() => { const d = p.ctx.viz?.onChange(() => setRev((n) => n + 1)); return () => d?.dispose(); }, [p.ctx]);
  // G11.3: a data source written as a variable ($ds) runs on the source the variable has now; the panel keeps the reference
  const eff = resolveDatasource(dsId, p.values);
  const dsType = p.dss.find((d) => d.id === eff)?.type;
  const [repeat, setRepeat] = useState<PanelRepeat | undefined>(p.panel.repeat);
  const multiVars = p.variables.filter((v) => v.multi && v.kind !== "text");
  const info = useType(p.ctx, dsType);
  const [seededFor, setSeededFor] = useState(JSON.stringify(q0?.query ?? {}) !== "{}" ? (q0?.datasourceId ?? "") : "");
  // A new panel runs nothing until the person changes something or presses Run preview: no error before anyone asked (P4-01).
  const [armed, setArmed] = useState(!p.isNew);
  // The previous source's query, kept to carry over what the new source also understands (P4-02).
  const [carry, setCarry] = useState<Record<string, unknown>>({});
  // `info` belongs to the type that was loaded last: wait until it is the type of the chosen source before seeding, or the old source's starter is applied.
  useEffect(() => {
    if (!info || info.type !== dsType || seededFor === dsId) return;
    const start = (info.examples?.length ? startingQuery(info.querySchema, info.examples) : STARTER[info.type] ?? startingQuery(info.querySchema, info.examples)) as Record<string, unknown>;
    const keep = Object.fromEntries(Object.entries(carry).filter(([k, v]) => k in ((info.querySchema as Schema).properties ?? {}) && k !== "type" && k !== primaryField(info.querySchema as Schema) && v !== undefined && v !== ""));
    setQuery(start && typeof start === "object" ? { ...start, ...keep } : start); setSeededFor(dsId);
  }, [info, dsType, dsId, seededFor, carry]);

  const choices = useMemo(() => typeChoices(p.ctx, res), [p.ctx, res, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const current = choices.find((c) => c.id === typeId);
  const [find, setFind] = useState("");
  const shown = choices.filter((c) => !find.trim() || c.id === typeId || `${c.title} ${c.description ?? ""}`.toLowerCase().includes(find.trim().toLowerCase()));
  const resolved = resolveType(p.ctx, typeId);
  const typeInfo = p.ctx.viz?.get(typeId);
  const sections = useMemo(() => formModel(typeInfo?.optionsSchema, typeInfo?.editorSchema), [typeInfo]);
  const optErrs = useMemo(() => (typeInfo?.optionsSchema ? validate(typeInfo.optionsSchema as Schema, options) : []), [typeInfo, options]);

  // Live preview: run the query (debounced) with the variables filled in, draw it with the chosen type and options.
  const qkey = JSON.stringify([dsId, eff, query, p.values, own ?? p.range]);
  useEffect(() => {
    if (!dsId || !eff || !valid || seededFor !== dsId || !armed) return;
    const ac = new AbortController();
    const t = setTimeout(() => {
      runPanelQuery(p.ctx, { ref: "A", datasourceId: eff, language: languageOf({ query }), query }, p.values, own ?? p.range, ac.signal)
        .then((r) => { if (!ac.signal.aborted) { setRes(r); setPerr(null); setPerrFatal(false); } }, (e) => { if (!ac.signal.aborted) { setRes(null); setPerr(humanError(e)); setPerrFatal(!canRetry(e)); } });
    }, 400);
    return () => { clearTimeout(t); ac.abort(); };
  }, [qkey, valid, seededFor, armed, runs]); // eslint-disable-line react-hooks/exhaustive-deps

  const ok = valid && !(perr && perrFatal) && title.trim() && dsId && optErrs.length === 0;
  const draft: PanelV2 = { ...p.panel, title: title.trim() || "Panel", viz: { type: typeId, version: typeInfo?.version ?? p.panel.viz.version, options }, repeat, queries: [{ ref: q0?.ref ?? "A", datasourceId: dsId, ...(languageOf({ query }) ? { language: languageOf({ query }) } : {}), query, ...(q0?.maxRows !== undefined ? { maxRows: q0.maxRows } : {}) }], timeRange: own ?? undefined };
  return (
    <Dialog open onClose={p.onClose} title={p.isNew ? "Add panel" : "Edit panel"}
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button disabled={!ok} data-testid="pd-apply" onClick={() => p.onSave(draft)}>Apply</Button></>}>
      <div class="pd pd-wide">
        <div class="pd-preview" data-testid="pd-preview" aria-label="Preview" role="region">
          {!dsId ? <p class="nb-hint">Choose a data source to see a preview.</p>
            : !armed ? <div class="pd-idle"><p class="nb-hint">Write a query, then run the preview.</p><Button size="sm" variant="outline" data-testid="pd-run" onClick={() => setArmed(true)}><Icon name="refresh" size={14} />Run preview</Button></div>
            : perr ? <Alert tone="danger"><span role="alert">{perr.summary}</span><span data-testid="pd-details"><ErrDetails detail={perr.detail} /></span><Button size="sm" variant="ghost" data-testid="pd-rerun" onClick={() => setRuns((n) => n + 1)}>Run again</Button></Alert>
            : res ? <PanelViz ctx={p.ctx} panel={draft} result={res} height={220} mode="preview" />
            : <p class="nb-hint" role="status">Loading preview...</p>}
        </div>
        <div class="pd-form">
          <Input label="Title" value={title} onInput={(e) => setTitle((e.currentTarget as HTMLInputElement).value)} />
          <Select label="Data source" value={dsId} onChange={(e) => { setCarry(query && typeof query === "object" && !Array.isArray(query) ? (query as Record<string, unknown>) : {}); setSeededFor(""); setQuery({}); setRes(null); setPerr(null); setPerrFatal(false); setArmed(true); setDsId((e.currentTarget as HTMLSelectElement).value); }}
            options={[{ value: "", label: "Select..." }, ...p.variables.filter((v) => v.kind === "datasource").map((v) => ({ value: "$" + v.name, label: `Variable $${v.name} (the source picked above the dashboard)` })), ...p.dss.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))]} />
          {info && info.type === dsType && seededFor === dsId && <QueryField languages={p.dss.find((d) => d.id === eff)?.queryLanguages} language={LANGUAGE[dsType ?? ""]} schema={info.querySchema} value={query} variables={p.variables.map((v) => v.name)} onChange={(v, e) => { setValid(e.length === 0); setArmed(true); if (v !== undefined) setQuery(v); }} />}
          {choices.length > 8 && <Input label="Find a visualization" type="search" data-testid="pd-type-find" value={find} placeholder="Name or what it shows" onInput={(e) => setFind((e.currentTarget as HTMLInputElement).value)} />}
          <Select label="Visualization" data-testid="pd-type" value={typeId}
            hint={current?.description ?? (resolved.status === "ok" ? undefined : `Not available here (${resolved.status}). Pick another type or keep it to restore later.`)}
            onChange={(e) => { setTypeId((e.currentTarget as HTMLSelectElement).value); setOptions({}); }}
            options={[...(current ? [] : [{ value: typeId, label: `${typeId} (not available)` }]), ...shown.map((c) => ({ value: c.id, label: c.title, group: choices.length > 6 ? CATEGORY_TITLE[c.info?.category ?? ""] ?? "Other" : undefined }))]} />
          {typeInfo ? <OptionsForm sections={sections} options={options} onChange={setOptions} errors={optErrs} /> : null}
          <Checkbox label="Use its own time range" description="Otherwise the panel follows the dashboard's range." checked={own !== null} onChange={(e) => setOwn((e.currentTarget as HTMLInputElement).checked ? { from: "now-1h", to: "now" } : null)} />
          {own && <RangePicker value={own} validate={rangeError} onChange={setOwn} label="Panel time range" />}
          {(multiVars.length > 0 || repeat) && (
            <div class="pd-repeat" data-testid="pd-repeat-box">
              <Select label="Repeat for each value of" data-testid="pd-repeat" value={repeat?.variable ?? ""} hint="The panel is drawn once for every value picked, one under the other."
                onChange={(e) => { const n = (e.currentTarget as HTMLSelectElement).value; setRepeat(n ? { variable: n, ...(repeat?.max ? { max: repeat.max } : {}) } : undefined); }}
                options={[{ value: "", label: "Do not repeat" }, ...(repeat && !multiVars.some((v) => v.name === repeat.variable) ? [{ value: repeat.variable, label: `$${repeat.variable} (not a variable with several values)` }] : []), ...multiVars.map((v) => ({ value: v.name, label: "$" + v.name }))]} />
              {repeat && <Input label="Most copies" type="number" data-testid="pd-repeat-max" min={1} max={REPEAT_MAX} value={String(repeat.max ?? REPEAT_DEFAULT)} hint={`At most ${REPEAT_MAX}; the dashboard draws at most 100 panels.`}
                onInput={(e) => { const n = Math.floor(Number((e.currentTarget as HTMLInputElement).value)); setRepeat({ variable: repeat.variable, ...(Number.isFinite(n) && n >= 1 ? { max: Math.min(n, REPEAT_MAX) } : {}) }); }} />}
            </div>
          )}
        </div>
      </div>
    </Dialog>
  );
}

// ---------------------------------------------------------------- variables
const NAME = /^[A-Za-z_][A-Za-z0-9_]{0,30}$/;

export function VariablesDialog(p: { variables: Variable[]; dss: { id: string; name: string; type: string; queryLanguages?: string[] }[]; onClose: () => void; onSave: (v: Variable[]) => void }) {
  const [rows, setRows] = useState<Variable[]>(p.variables.map((v) => ({ ...v })));
  const names = rows.map((r) => r.name);
  const errs = rows.map((r) => (!NAME.test(r.name) ? "Use letters, digits and underscore; start with a letter." : names.filter((n) => n === r.name).length > 1 ? "Names must be unique." : ""));
  const upd = (i: number, patch: Partial<Variable>) => setRows((r) => r.map((x, j) => (j === i ? { ...x, ...patch } : x)));
  return (
    <Dialog open onClose={p.onClose} title="Variables" description="Use $name in a query to insert the value. Anyone viewing the dashboard can change the value."
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button data-testid="vars-apply" disabled={errs.some(Boolean) || rows.some((r) => r.kind === "query" && !(r.source?.datasourceId && r.source.text.trim()))} onClick={() => p.onSave(rows.map((r) => ({ ...r, options: r.kind === "custom" ? (r.options ?? []) : undefined, source: r.kind === "query" ? r.source : undefined, dsType: r.kind === "datasource" ? r.dsType : undefined, ...(r.kind === "datasource" ? { default: r.default ?? "" } : {}) })))}>Apply</Button></>}>
      <div class="vars" data-testid="vars-dialog">
        {rows.length === 0 && <p class="nb-hint">No variables yet.</p>}
        {rows.map((r, i) => (
          <div key={i} class="vars-row" role="group" aria-label={`Variable ${r.name || i + 1}`}>
            <Input label="Name" value={r.name} aria-invalid={errs[i] ? "true" : undefined} hint={errs[i] || undefined} onInput={(e) => upd(i, { name: (e.currentTarget as HTMLInputElement).value })} />
            <Select label="Kind" value={r.kind} onChange={(e) => upd(i, { kind: (e.currentTarget as HTMLSelectElement).value as Variable["kind"] })} options={[{ value: "custom", label: "Choices" }, { value: "query", label: "From a query" }, { value: "datasource", label: "Data source" }, { value: "text", label: "Free text" }]} />
            {r.kind === "custom" && <Input label="Choices (comma separated)" value={(r.options ?? []).join(", ")} onInput={(e) => { const o = (e.currentTarget as HTMLInputElement).value.split(",").map((x) => x.trim()).filter(Boolean); upd(i, { options: o, default: o.includes(r.default) ? r.default : (o[0] ?? "") }); }} />}
            {r.kind === "query" && <SourceFields src={r.source} dss={p.dss} onChange={(source) => upd(i, { source })} />}
            {r.kind === "datasource" && <Select label="Data source type" data-testid="var-dstype" value={r.dsType ?? ""} hint="Only the sources of this type are offered. Panels choose the variable as their data source." onChange={(e) => upd(i, { dsType: (e.currentTarget as HTMLSelectElement).value || undefined })}
              options={[{ value: "", label: "Any type" }, ...[...new Set(p.dss.map((d) => d.type))].sort().map((t) => ({ value: t, label: t }))]} />}
            {r.kind !== "datasource" && <Input label="Default" value={r.default} onInput={(e) => upd(i, { default: (e.currentTarget as HTMLInputElement).value })} />}
            {r.kind !== "text" && <Checkbox label="Allow several values" checked={!!r.multi} onChange={(e) => upd(i, { multi: (e.currentTarget as HTMLInputElement).checked })} />}
            <Button variant="ghost" size="sm" aria-label={`Remove variable ${r.name}`} onClick={() => setRows((x) => x.filter((_, j) => j !== i))}><Icon name="trash" size={14} />Remove</Button>
          </div>
        ))}
        <Button variant="outline" data-testid="vars-add" onClick={() => setRows((r) => [...r, { name: "", kind: "custom", options: [], default: "" }])}><Icon name="plus" size={14} />Add variable</Button>
      </div>
    </Dialog>
  );
}

/** The query behind a query variable: a data source, the language it takes and the text. The first text column of the result is the list of choices. */
function SourceFields(p: { src?: Variable["source"]; dss: { id: string; name: string; type: string; queryLanguages?: string[] }[]; onChange: (s: NonNullable<Variable["source"]>) => void }) {
  const src = p.src ?? { datasourceId: "", language: "", text: "" };
  const ds = p.dss.find((d) => d.id === src.datasourceId);
  const langs = ds?.queryLanguages ?? [];
  return (
    <div class="vars-src" data-testid="var-source">
      <Select label="Data source" value={src.datasourceId} onChange={(e) => { const id = (e.currentTarget as HTMLSelectElement).value; const l = p.dss.find((d) => d.id === id)?.queryLanguages ?? []; p.onChange({ ...src, datasourceId: id, language: l.includes(src.language) ? src.language : (l[0] ?? "") }); }}
        options={[{ value: "", label: "Select..." }, ...p.dss.map((d) => ({ value: d.id, label: `${d.name} (${d.type})` }))]} />
      <Select label="Language" value={src.language} onChange={(e) => p.onChange({ ...src, language: (e.currentTarget as HTMLSelectElement).value })} options={langs.map((l) => ({ value: l, label: languageLabel(l) }))} />
      <div class="nb-field">
        <label class="nb-label" for="var-src-text">Query for the choices</label>
        <textarea id="var-src-text" class="qf-input" rows={2} spellcheck={false} data-testid="var-src-text" value={src.text} onInput={(e) => p.onChange({ ...src, text: (e.currentTarget as HTMLTextAreaElement).value })} />
        <span class="nb-hint">The first text column is the list. It runs with your own access, and cannot use other variables.</span>
      </div>
    </div>
  );
}

export { getAt };
