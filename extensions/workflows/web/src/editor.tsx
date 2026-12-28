// The definition editor: step outline, inspector for the selected step, parameters, run settings and a JSON tab that round trips with the form.
// The form edits plain data through the helpers of model.ts; the server's validation (POST /v1/workflows/validate) comes in as `problems`.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Checkbox, Dialog, Icon, Input, Select, Tabs } from "@nebula/ui";
import type { DataSourceRef } from "./store";
import {
  COMMON_FIELDS, KINDS, KIND_BY_TYPE, PARAM_TYPES, RUN_AS, enumText, getAt, getField, insertStep, keyOf, kindLabel, moveStep, newStep, paramRows, parseEnum, parseField, problemsFor, problemsUnder, slugify,
  readField, removeStep, setAt, setField, slotsOf, stepName, stepSummary, walk, type Def, type Field, type Json, type Path, type Plain, type Slot,
} from "./model";

const same = (a: Path | null, b: Path | null) => !!a && !!b && keyOf(a) === keyOf(b);

export interface EditorProps {
  def: Def; onChange: (d: Def) => void; problems: Plain[]; hidden?: boolean; checking: boolean; readOnly: boolean; isNew: boolean;
  datasources: DataSourceRef[]; sel: Path | null; onSel: (p: Path | null) => void;
}

// ---------- problems ----------

export function ProblemList({ problems, checking, onPick, hidden }: { problems: Plain[]; checking: boolean; onPick: (p: Path) => void; hidden?: boolean }) {
  if (hidden) return null;
  if (!problems.length) return <p class="wf-ok" data-testid="valid" role="status"><Icon name={checking ? "refresh" : "check-circle"} size={14} />{checking ? "Checking..." : "No problems found. The server accepts this definition."}</p>;
  return (
    <div class="wf-problems" data-testid="problems" role="status" aria-label={`${problems.length} ${problems.length === 1 ? "problem" : "problems"} to fix`}>
      <p class="wf-prob-head"><Icon name="alert-circle" size={14} />{problems.length} {problems.length === 1 ? "problem" : "problems"} to fix{checking ? " (checking again...)" : ""}</p>
      <ul>{problems.map((p, i) => (
        <li key={i} data-testid="problem" data-code={p.code}>
          <span class="wf-prob-text" title={`Rule ${p.code}`}>{p.text}</span>
          {p.detail && <details class="wf-prob-more"><summary>Details</summary><span class="wf-prob-detail">{p.detail}</span></details>}
          {p.step && <Button size="sm" variant="ghost" onClick={() => onPick(p.step as Path)}>Go to the step</Button>}
        </li>
      ))}</ul>
    </div>
  );
}

// ---------- outline ----------

function AddStep({ onAdd, label, ro }: { onAdd: (type: string) => void; label: string; ro: boolean }) {
  const [v, setV] = useState("");
  if (ro) return null;
  return (
    <Select label={label} value={v} class="wf-add" data-testid="add-step"
      options={[{ value: "", label: "Add a step..." }, ...KINDS.map((k) => ({ value: k.type, label: k.label }))]}
      onChange={(e: Event) => { const t = (e.target as HTMLSelectElement).value; setV(""); if (t) onAdd(t); }} />
  );
}

function List({ p, list, depth }: { p: EditorProps; list: Path; depth: number }) {
  const steps = (getAt(p.def, list) as Json[] | undefined) ?? [];
  return (
    <>
      <ul class="wf-outline" data-depth={depth}>
        {steps.map((s, i) => {
          const path = [...list, i], n = problemsUnder(p.problems, path), on = same(p.sel, path);
          return (
            <li key={String(s.id) + i}>
              <button type="button" class="wf-step" aria-current={on ? "true" : undefined} data-testid={`step-${String(s.id)}`} data-type={String(s.type)} onClick={() => p.onSel(path)}>
                <span class="wf-step-n">{i + 1}</span>
                <span class="wf-step-t"><strong>{kindLabel(s.type)}</strong> <span class="wf-id">{String(s.id)}</span><span class="wf-step-s">{stepSummary(s)}</span></span>
                {n > 0 && <Badge tone="danger">{n} {n === 1 ? "problem" : "problems"}</Badge>}
              </button>
              {slotsOf(s, path).map((sl) => <Slot key={keyOf(sl.path)} p={p} slot={sl} depth={depth + 1} />)}
            </li>
          );
        })}
      </ul>
    </>
  );
}

function Slot({ p, slot, depth }: { p: EditorProps; slot: Slot; depth: number }) {
  const arr = getAt(p.def, slot.path);
  const count = Array.isArray(arr) ? arr.length : 0;
  const add = (type: string) => { const s = newStep(p.def, type); p.onChange(insertStep(p.def, slot.path, count, s)); p.onSel([...slot.path, count]); };
  return (
    <div class="wf-slot" role="group" aria-label={slot.label}>
      <p class="wf-slot-h">{slot.label}</p>
      <List p={p} list={slot.path} depth={depth} />
      <AddStep ro={p.readOnly} label={`Add a step to: ${slot.label}`} onAdd={add} />
    </div>
  );
}

export function Outline(p: EditorProps) {
  const top = ["steps"] as Path, count = ((p.def.steps as unknown[]) ?? []).length;
  const add = (type: string) => { const s = newStep(p.def, type); p.onChange(insertStep(p.def, top, count, s)); p.onSel([...top, count]); };
  return (
    <div class="wf-outline-wrap" data-testid="outline">
      <List p={p} list={top} depth={0} />
      <AddStep ro={p.readOnly} label="Add a step to the end" onAdd={add} />
    </div>
  );
}

// ---------- inspector ----------

function FieldInput({ f, def, path, ro, onChange, datasources, probs }: { f: Field; def: Def; path: Path; ro: boolean; onChange: (d: Def) => void; datasources: DataSourceRef[]; probs: Plain[] }) {
  const stored = readField(def, path, f);
  const [text, setText] = useState(stored);
  const [bad, setBad] = useState("");
  const last = useRef(stored);
  useEffect(() => { if (stored !== last.current) { last.current = stored; setText(stored); setBad(""); } }, [stored]);
  const id = `wf-f-${keyOf(path).replace(/\//g, "-")}-${f.key.replace(/\./g, "-")}`;
  const serverErr = probs.find((x) => x.field === f.key || x.field.startsWith(f.key + "."));
  const commit = (t: string | boolean) => { const r = parseField(f, t); if (!r.ok) { setBad(r.text); return; } setBad(""); last.current = t; onChange(setField(def, path, f.key, r.value)); };
  const err = bad || (serverErr ? serverErr.text : undefined);
  const common = { label: f.label + (f.required ? " (required)" : ""), hint: f.hint, error: err, disabled: ro, id, "data-testid": `field-${f.key}` };
  if (f.kind === "bool") return <Checkbox label={f.label} checked={text === true} disabled={ro} data-testid={`field-${f.key}`} onChange={(e: Event) => { const v = (e.target as HTMLInputElement).checked; setText(v); commit(v); }} />;
  if (f.kind === "select") return <Select {...common} value={String(text)} options={[{ value: "", label: "Default" }, ...(f.options ?? []).map((o) => ({ value: o, label: o }))]} onChange={(e: Event) => { const v = (e.target as HTMLSelectElement).value; setText(v); commit(v); }} />;
  if (f.kind === "area" || f.kind === "lines" || f.kind === "args") {
    return (
      <div class="nb-field wf-wide">
        <label class="nb-label" for={id}>{common.label}</label>
        <textarea id={id} class="nb-input wf-area" rows={f.kind === "area" ? 5 : 3} value={String(text)} disabled={ro} data-testid={common["data-testid"]} aria-invalid={err ? "true" : undefined} aria-describedby={`${id}-d`}
          spellcheck={false} onInput={(e: Event) => setText((e.target as HTMLTextAreaElement).value)} onBlur={() => commit(String(text))} />
        <p class={err ? "wf-hint wf-err" : "wf-hint"} id={`${id}-d`} role={err ? "alert" : undefined}>{err ?? f.hint ?? ""}</p>
      </div>
    );
  }
  // P10-11: a data source is chosen by its name; the id is what the definition stores. Without a list (no right to read it) the id is typed.
  if (f.datalist === "datasources" && datasources.length > 0) {
    const cur = String(text), known = datasources.some((d) => d.id === cur);
    return <Select {...common} hint={undefined} value={cur} options={[{ value: "", label: "Choose a data source" }, ...(cur && !known ? [{ value: cur, label: `${cur} (not in the list)` }] : []), ...datasources.map((d) => ({ value: d.id, label: d.name }))]}
      onChange={(e: Event) => { const v = (e.target as HTMLSelectElement).value; setText(v); commit(v); }} />;
  }
  const list = f.datalist ? `${id}-l` : undefined;
  return (
    <>
      <Input {...common} type={f.kind === "int" ? "text" : "text"} inputMode={f.kind === "int" ? "numeric" : undefined} list={list} value={String(text)} autocomplete="off"
        onInput={(e: Event) => setText((e.target as HTMLInputElement).value)} onBlur={() => commit(String(text))} onKeyDown={(e: KeyboardEvent) => { if (e.key === "Enter") commit(String(text)); }} />
      {list && <datalist id={list}>{(f.datalist === "datasources" ? datasources.map((d) => d.id) : ["promql", "sql", "ppl", "logql", "kql"]).map((o) => <option key={o} value={o} />)}</datalist>}
    </>
  );
}

export function Inspector({ p }: { p: EditorProps }) {
  const path = p.sel;
  const step = path ? (getAt(p.def, path) as Json | undefined) : undefined;
  const head = useRef<HTMLHeadingElement>(null);
  const [confirm, setConfirm] = useState(false);
  useEffect(() => { /* the heading takes focus only when the person picks a step, not on every keystroke */ }, []);
  if (!path || !step) return <div class="wf-insp" data-testid="inspector"><p class="wf-note">Choose a step in the list to edit it, or add one.</p></div>;
  const kind = KIND_BY_TYPE[String(step.type)];
  const mine = problemsFor(p.problems, path);
  const ro = p.readOnly;
  const i = Number(path[path.length - 1]), listArr = getAt(p.def, path.slice(0, -1)) as unknown[];
  const move = (d: -1 | 1) => { const r = moveStep(p.def, path, d); p.onChange(r.def); p.onSel(r.path); };
  const fields = [{ key: "id", label: "Step id", kind: "text" as const, required: true, hint: "Lowercase letters, digits, - and _. Used to refer to this step's result." }, ...(kind?.fields ?? []), ...COMMON_FIELDS];
  // a problem is printed once: beside its field when the form has one, else here; the list under the editor stays the one place that counts them all (P10-11)
  const loose = mine.filter((m) => !fields.some((f) => m.field === f.key || m.field.startsWith(f.key + ".")));
  return (
    <section class="wf-insp" data-testid="inspector" aria-labelledby="wf-insp-h">
      <h3 id="wf-insp-h" class="wf-insp-h" tabIndex={-1} ref={head}>{stepName(step)}</h3>
      <p class="wf-note">{kind?.what}</p>
      {loose.length > 0 && <div class="wf-insp-probs" data-testid="step-problems">{loose.map((m, k) => <Alert key={k} tone="danger"><span title={`Rule ${m.code}`}>{m.text}</span>{m.detail && <details class="wf-prob-more"><summary>Details</summary><span class="wf-prob-detail">{m.detail}</span></details>}</Alert>)}</div>}
      <div class="wf-fields" key={keyOf(path)}>
        {fields.map((f) => <FieldInput key={f.key} f={f} def={p.def} path={path} ro={ro} onChange={p.onChange} datasources={p.datasources} probs={mine} />)}
      </div>
      {step.type === "parallel" && <BranchControls p={p} path={path} />}
      {step.type === "decision" && <CaseControls p={p} path={path} />}
      {!ro && (
        <div class="wf-row" role="group" aria-label="Arrange this step">
          <Button size="sm" variant="outline" disabled={i === 0} onClick={() => move(-1)} data-testid="step-up"><Icon name="chevron-left" size={14} />Move earlier</Button>
          <Button size="sm" variant="outline" disabled={i >= listArr.length - 1} onClick={() => move(1)} data-testid="step-down">Move later<Icon name="chevron-right" size={14} /></Button>
          <Button size="sm" variant="danger" onClick={() => setConfirm(true)} data-testid="step-delete"><Icon name="trash" size={14} />Delete step</Button>
        </div>
      )}
      <Dialog open={confirm} onClose={() => setConfirm(false)} title="Delete this step?" description={`"${stepName(step)}" and any steps inside it are removed from the definition. The change is not saved until you press Save.`}
        actions={<><Button variant="ghost" onClick={() => setConfirm(false)}>Keep it</Button><Button variant="danger" data-testid="step-delete-confirm" onClick={() => { setConfirm(false); p.onChange(removeStep(p.def, path)); p.onSel(null); }}>Delete step</Button></>}>
        <p class="wf-note">Steps that use its result will show a problem until you change them.</p>
      </Dialog>
    </section>
  );
}

function BranchControls({ p, path }: { p: EditorProps; path: Path }) {
  const branches = (getField(p.def, path, "branches") as Json[] | undefined) ?? [];
  const add = () => { const id = newStep(p.def, "parallel").id as string; const leaf = newStep(p.def, "wait"); const b = { id: id + "-x", steps: [leaf] }; p.onChange(setAt(p.def, [...path, "branches"], [...branches, b])); };
  const drop = (i: number) => p.onChange(setAt(p.def, [...path, "branches", i], undefined));
  if (p.readOnly) return null;
  return (
    <div class="wf-slotctl"><h4 class="wf-h4">Branches</h4>
      <ul class="wf-list">{branches.map((b, i) => <li key={i}><span>Branch {String(b.id)}</span><Button size="sm" variant="ghost" disabled={branches.length <= 2} onClick={() => drop(i)} aria-label={`Remove branch ${String(b.id)}`}>Remove</Button></li>)}</ul>
      <Button size="sm" variant="outline" disabled={branches.length >= 16} onClick={add} data-testid="branch-add"><Icon name="plus" size={14} />Add a branch</Button>
    </div>
  );
}

function CaseControls({ p, path }: { p: EditorProps; path: Path }) {
  const cases = (getField(p.def, path, "cases") as Json[] | undefined) ?? [];
  const add = () => p.onChange(setAt(p.def, [...path, "cases"], [...cases, { when: "", steps: [newStep(p.def, "wait")] }]));
  return (
    <div class="wf-slotctl"><h4 class="wf-h4">Conditions</h4>
      <ul class="wf-list">{cases.map((c, i) => (
        <li key={i}>
          <Input label={`Condition ${i + 1}`} value={String(c.when ?? "")} disabled={p.readOnly} hint={i === 0 ? "For example ${steps.q1.status} == \"ok\". The first true condition runs." : undefined} data-testid={`case-when-${i}`}
            onInput={(e: Event) => p.onChange(setAt(p.def, [...path, "cases", i, "when"], (e.target as HTMLInputElement).value))} />
          {!p.readOnly && <Button size="sm" variant="ghost" disabled={cases.length <= 1} onClick={() => p.onChange(setAt(p.def, [...path, "cases", i], undefined))} aria-label={`Remove condition ${i + 1}`}>Remove</Button>}
        </li>))}</ul>
      {!p.readOnly && <Button size="sm" variant="outline" disabled={cases.length >= 16} onClick={add} data-testid="case-add"><Icon name="plus" size={14} />Add a condition</Button>}
    </div>
  );
}

// ---------- parameters ----------

export function Params({ def, onChange, ro }: { def: Def; onChange: (d: Def) => void; ro: boolean }) {
  const rows = paramRows(def);
  const rename = (from: string, to: string) => {
    const next: Record<string, unknown> = {};
    for (const [k, v] of Object.entries((def.params as Json) ?? {})) next[k === from ? to : k] = v;
    onChange(setAt(def, ["params"], next));
  };
  const add = () => { let n = 1; while ((def.params as Json | undefined)?.["param" + n]) n++; onChange(setAt(def, ["params", "param" + n], { type: "string" })); };
  return (
    <div class="wf-params" data-testid="params">
      <p class="wf-note">Parameters are the values a person gives when they start a run. Use them in steps as <code>{"${params.name}"}</code>. A text parameter that is used inside query text must list the values it may take.</p>
      {!rows.length && <p class="wf-empty" data-testid="params-empty">No parameters. The workflow starts without asking anything.</p>}
      {rows.map(({ name, p }) => {
        const type = String(p.type ?? "string");
        const set = (k: string, v: unknown) => onChange(setAt(def, ["params", name, k], v === "" ? undefined : v));
        return (
          <fieldset class="wf-param" key={name} data-testid={`param-${name}`}><legend>{name}</legend>
            <div class="wf-fields">
              <Input label="Name" value={name} disabled={ro} hint="Starts with a lowercase letter; letters and digits." onChange={(e: Event) => { const v = (e.target as HTMLInputElement).value.trim(); if (v && v !== name) rename(name, v); }} data-testid={`param-name-${name}`} />
              <Select label="Type" value={type} disabled={ro} options={PARAM_TYPES.map((t) => ({ value: t, label: t }))} onChange={(e: Event) => set("type", (e.target as HTMLSelectElement).value)} data-testid={`param-type-${name}`} />
              <Input label="Allowed values (optional)" value={enumText(p)} disabled={ro} hint="Comma separated. Needed for text used in query text." data-testid={`param-enum-${name}`}
                onChange={(e: Event) => set("enum", parseEnum((e.target as HTMLInputElement).value, type) ?? "")} />
              <Input label="Default (optional)" value={p.default === undefined ? "" : String(p.default)} disabled={ro} data-testid={`param-default-${name}`}
                onChange={(e: Event) => { const t = (e.target as HTMLInputElement).value; set("default", t === "" ? "" : type === "number" || type === "integer" ? Number(t) : type === "boolean" ? t === "true" : t); }} />
              <Checkbox label="Required" checked={p.required === true} disabled={ro} onChange={(e: Event) => set("required", (e.target as HTMLInputElement).checked ? true : "")} />
            </div>
            {!ro && <Button size="sm" variant="ghost" onClick={() => onChange(setAt(def, ["params", name], undefined))} aria-label={`Remove parameter ${name}`}><Icon name="trash" size={14} />Remove</Button>}
          </fieldset>
        );
      })}
      {!ro && <Button size="sm" variant="outline" onClick={add} data-testid="param-add"><Icon name="plus" size={14} />Add a parameter</Button>}
    </div>
  );
}

// ---------- settings: name, who it runs as, limits, triggers ----------

export function Settings({ def, onChange, ro, isNew }: { def: Def; onChange: (d: Def) => void; ro: boolean; isNew: boolean }) {
  const run = (def.run ?? {}) as Json, as = (run.as ?? { kind: "user" }) as Json, kind = String(as.kind ?? "user");
  const trig = ((def.triggers as Json[] | undefined) ?? []).map((t) => String(t.type));
  const toggle = (t: string, on: boolean) => {
    const cur = ((def.triggers as Json[] | undefined) ?? []);
    onChange(setAt(def, ["triggers"], on ? [...cur, { type: t }] : cur.filter((x) => x.type !== t)));
  };
  const setAs = (k: string) => onChange(setAt(def, ["run", "as"], k === "user" ? { kind: "user" } : k === "creator" ? { kind: "creator", delegation: "" } : { kind: "service", identity: "" }));
  const secs = typeof run.maxRuntimeMs === "number" ? String(Math.round((run.maxRuntimeMs as number) / 1000)) : "";
  return (
    <div class="wf-settings" data-testid="settings">
      <div class="wf-fields">
        <Input label="Title" value={String(def.title ?? "")} disabled={ro} required data-testid="wf-title" onInput={(e: Event) => { const t = (e.target as HTMLInputElement).value; const follow = isNew && (!def.id || def.id === slugify(String(def.title ?? ""))); onChange(follow ? setAt(setAt(def, ["title"], t), ["id"], slugify(t)) : setAt(def, ["title"], t)); }} />
        <Input label="Id" value={String(def.id ?? "")} disabled={ro || !isNew} required data-testid="wf-id" hint={isNew ? "Lowercase letters, digits and hyphens. It cannot change after the first save." : "The id cannot change."}
          onInput={(e: Event) => onChange(setAt(def, ["id"], (e.target as HTMLInputElement).value))} />
        <div class="wf-wide"><Input label="Description (optional)" value={String(def.description ?? "")} disabled={ro} onInput={(e: Event) => onChange(setAt(def, ["description"], (e.target as HTMLInputElement).value || undefined))} /></div>
      </div>
      <h3 class="wf-h4">Who it runs as</h3>
      <div class="wf-fields">
        <Select label="Runs as" value={kind} disabled={ro} data-testid="run-as" options={RUN_AS.map((r) => ({ value: r.kind, label: r.label }))} hint={RUN_AS.find((r) => r.kind === kind)?.what} onChange={(e: Event) => setAs((e.target as HTMLSelectElement).value)} />
        {kind === "creator" && <Input label="Name of the stored approval" required value={String(as.delegation ?? "")} disabled={ro} data-testid="run-as-delegation" hint="Give it a short name, such as nightly-report. You approve it on the Who can run it tab after saving." onInput={(e: Event) => onChange(setAt(def, ["run", "as", "delegation"], (e.target as HTMLInputElement).value))} />}
        {kind === "service" && <Input label="Service identity" required hint="The name of the service identity that runs it." value={String(as.identity ?? "")} disabled={ro} data-testid="run-as-identity" onInput={(e: Event) => onChange(setAt(def, ["run", "as", "identity"], (e.target as HTMLInputElement).value))} />}
      </div>
      <h3 class="wf-h4">Limits and ways to start</h3>
      <div class="wf-fields">
        <Input label="Longest run (seconds)" value={secs} disabled={ro} data-testid="run-max" inputMode="numeric" hint="1 to 86400." onChange={(e: Event) => { const n = Number((e.target as HTMLInputElement).value); if (Number.isFinite(n) && n > 0) onChange(setAt(def, ["run", "maxRuntimeMs"], Math.round(n * 1000))); }} />
        <Select label="Answers" value={String(run.mode ?? "either")} disabled={ro} options={[{ value: "either", label: "At once or in the background" }, { value: "sync", label: "At once (up to 60 seconds)" }, { value: "async", label: "In the background" }]} onChange={(e: Event) => onChange(setAt(def, ["run", "mode"], (e.target as HTMLSelectElement).value))} />
      </div>
      <fieldset class="wf-trig"><legend>It can be started from</legend>
        <Checkbox label="This page (a person pressing Run)" checked={trig.includes("manual")} disabled={ro} onChange={(e: Event) => toggle("manual", (e.target as HTMLInputElement).checked)} />
        <Checkbox label="The API" checked={trig.includes("api")} disabled={ro} onChange={(e: Event) => toggle("api", (e.target as HTMLInputElement).checked)} />
        {trig.some((t) => t === "mcp" || t === "schedule") && <p class="wf-note">Assistant and schedule triggers are set in the JSON tab.</p>}
      </fieldset>
    </div>
  );
}

// ---------- JSON ----------

export function JsonTab({ def, onApply, ro }: { def: Def; onApply: (d: Def) => void; ro: boolean }) {
  const pretty = JSON.stringify(def, null, 2);
  const [text, setText] = useState(pretty);
  const [err, setErr] = useState("");
  const last = useRef(pretty);
  useEffect(() => { if (pretty !== last.current) { last.current = pretty; setText(pretty); setErr(""); } }, [pretty]);
  const apply = () => {
    try { const v = JSON.parse(text); if (!v || typeof v !== "object" || Array.isArray(v)) { setErr("A workflow is a JSON object, starting with {."); return; } setErr(""); last.current = JSON.stringify(v, null, 2); onApply(v as Def); } catch { setErr("This is not valid JSON yet. Check the quotes, commas and brackets."); }
  };
  return (
    <div class="wf-json" data-testid="json-tab">
      <p class="wf-note">The same definition as text. Changes here and in the form always match: press Apply to bring your edits into the form.</p>
      <label class="nb-label" for="wf-json-ta">Definition (JSON)</label>
      <textarea id="wf-json-ta" class="nb-input wf-area wf-mono" rows={18} value={text} readOnly={ro} spellcheck={false} data-testid="json-text" aria-invalid={err ? "true" : undefined} aria-describedby="wf-json-err" onInput={(e: Event) => setText((e.target as HTMLTextAreaElement).value)} />
      <p id="wf-json-err" class="wf-hint wf-err" role={err ? "alert" : undefined} data-testid="json-error">{err}</p>
      {!ro && <div class="wf-row"><Button size="sm" onClick={apply} data-testid="json-apply">Apply to the form</Button><Button size="sm" variant="ghost" onClick={() => { setText(pretty); setErr(""); }}>Reset the text</Button></div>}
    </div>
  );
}

// ---------- the whole editor ----------

export function Editor(p: EditorProps & { tab: string; onTab: (t: string) => void }) {
  const steps = walk(p.def).length;
  return (
    <div class="wf-editor" data-testid="editor">
      {p.readOnly && <Alert tone="info">You can look at this workflow but not change it. Ask someone who can edit it, or an owner, for edit access.</Alert>}
      <Tabs variant="pill" label="Edit sections" value={p.tab} onChange={p.onTab} tabs={[
        { id: "steps", label: `Steps (${steps})`, content: (
          <div class="wf-split">
            <div class="wf-pane"><h2 class="wf-h3">Steps</h2><Outline {...p} /></div>
            <div class="wf-pane"><Inspector p={p} /></div>
          </div>) },
        { id: "params", label: `Parameters (${paramRows(p.def).length})`, content: <Params def={p.def} onChange={p.onChange} ro={p.readOnly} /> },
        { id: "settings", label: "Settings", content: <Settings def={p.def} onChange={p.onChange} ro={p.readOnly} isNew={p.isNew} /> },
        { id: "json", label: "JSON", content: <JsonTab def={p.def} onApply={p.onChange} ro={p.readOnly} /> },
      ]} />
      <ProblemList hidden={p.hidden} problems={p.problems} checking={p.checking} onPick={(s) => { p.onTab("steps"); p.onSel(s); }} />
    </div>
  );
}
