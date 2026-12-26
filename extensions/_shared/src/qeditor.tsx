// Query editor driven by a connector's QuerySchema: a generated form when the schema is flat, and always a JSON
// editor with live schema validation. onChange gets the parsed value only when it is valid JSON; errors are shown.
import { useEffect, useMemo, useState } from "preact/hooks";
import { Select } from "@nebula/ui";
import { formModel, parseJson, validate, type FormField, type Schema } from "./schema";

export function QueryEditor(p: { schema?: Schema; value: unknown; onChange: (v: unknown | undefined, errors: string[]) => void; idPrefix?: string }) {
  const fields = useMemo(() => formModel(p.schema), [p.schema]);
  const [mode, setMode] = useState<"form" | "json">(fields ? "form" : "json");
  const [text, setText] = useState(() => JSON.stringify(p.value ?? {}, null, 2));
  const [errs, setErrs] = useState<string[]>([]);
  // The parent replaced the value (loading a saved query, changing datasource): show it.
  useEffect(() => {
    const cur = parseJson(text);
    if (!cur.ok || JSON.stringify(cur.value) !== JSON.stringify(p.value)) { setText(JSON.stringify(p.value ?? {}, null, 2)); setErrs(p.value === undefined ? [] : validate(p.schema, p.value)); }
  }, [p.value]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (!fields && mode === "form") setMode("json"); }, [fields, mode]);

  const commit = (t: string) => {
    setText(t);
    const r = parseJson(t);
    if (!r.ok) { setErrs([r.error]); p.onChange(undefined, [r.error]); return; }
    const e = validate(p.schema, r.value);
    setErrs(e);
    p.onChange(e.length ? undefined : r.value, e);
  };
  const obj = (() => { const r = parseJson(text); return r.ok && r.value && typeof r.value === "object" && !Array.isArray(r.value) ? (r.value as Record<string, unknown>) : {}; })();
  const setField = (f: FormField, raw: unknown) => {
    const next = { ...obj };
    if (raw === "" || raw === undefined || (typeof raw === "number" && Number.isNaN(raw))) delete next[f.name]; else next[f.name] = raw;
    commit(JSON.stringify(next, null, 2));
  };
  const pre = p.idPrefix ?? "qe";
  return (
    <div class="qe">
      {fields && (
        <div class="qe-modes" role="group" aria-label="Editor mode">
          {(["form", "json"] as const).map((m) => <button key={m} type="button" class="qe-mode" aria-pressed={mode === m} onClick={() => setMode(m)}>{m === "form" ? "Form" : "JSON"}</button>)}
        </div>
      )}
      {mode === "form" && fields ? (
        <div class="qe-form">
          {fields.map((f) => {
            const id = `${pre}-${f.name}`, v = obj[f.name];
            const hint = f.description;
            if (f.kind === "enum") return <Select key={f.name} id={id} label={f.name} hint={hint} value={String(v ?? f.default ?? "")} options={[...(f.required || f.default !== undefined ? [] : [{ value: "", label: "(unset)" }]), ...f.options!.map((o) => ({ value: o, label: o }))]} onChange={(e) => setField(f, (e.currentTarget as HTMLSelectElement).value)} />;
            if (f.kind === "boolean") return (
              <div class="nb-field" key={f.name}><label class="nb-label" for={id}><input id={id} type="checkbox" checked={Boolean(v ?? f.default)} onChange={(e) => setField(f, (e.currentTarget as HTMLInputElement).checked)} /> {f.name}</label>{hint && <span class="nb-hint">{hint}</span>}</div>
            );
            const num = f.kind === "number" || f.kind === "integer";
            return (
              <div class="nb-field" key={f.name}>
                <label class="nb-label" for={id}>{f.name}{f.required ? " *" : ""}</label>
                <input id={id} class="nb-input" type={num ? "number" : "text"} min={f.min} max={f.max} step={f.kind === "integer" ? 1 : "any"} placeholder={f.default !== undefined ? String(f.default) : ""}
                  value={v === undefined ? "" : String(v)} onInput={(e) => { const s = (e.currentTarget as HTMLInputElement).value; setField(f, num ? (s === "" ? "" : Number(s)) : s); }} />
                {hint && <span class="nb-hint">{hint}</span>}
              </div>
            );
          })}
        </div>
      ) : (
        <div class="nb-field">
          <label class="nb-label" for={pre + "-json"}>Query (JSON)</label>
          <textarea id={pre + "-json"} class="qe-json" spellcheck={false} rows={8} value={text} aria-invalid={errs.length ? "true" : undefined} aria-describedby={pre + "-errs"}
            onInput={(e) => commit((e.currentTarget as HTMLTextAreaElement).value)} />
        </div>
      )}
      <ul id={pre + "-errs"} class="qe-errs" role={errs.length ? "alert" : undefined}>{errs.map((e, i) => <li key={i} class="nb-error">{e}</li>)}</ul>
    </div>
  );
}
