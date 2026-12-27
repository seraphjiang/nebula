// Controls (OSD "input controls"): a row of inputs (option list, range, text). Option lists and ranges take their choices from the
// frames (the distinct values or min and max of a column). Nothing is filtered here: a change emits an `options` event with the new
// values, and the host (Dashboards) turns them into dashboard variables.
import { useMemo, useState } from "preact/hooks";
import type { Frame } from "@nebula/sdk";
import { defineType, hasRoom, type ViewProps } from "../runtime";

export type Value = string | number | string[] | { min: number | null; max: number | null };
export interface Control { id: string; kind: "options" | "range" | "text"; label: string; field: string; multiple: boolean }
export interface Options { controls: Control[]; values: Record<string, Value> }
export const defaults: Options = { controls: [], values: {} };
const MAX_CHOICES = 500;

/** Distinct values of a column over all frames, in first-seen order (capped). */
export function choices(frames: readonly Frame[], field: string): string[] {
  const seen = new Set<string>();
  for (const f of frames) {
    const i = f?.fields?.findIndex((x) => x.name === field) ?? -1;
    if (i < 0) continue;
    for (const v of f.values[i] ?? []) { if (v === null || v === undefined || v === "") continue; seen.add(String(v)); if (seen.size >= MAX_CHOICES) return [...seen]; }
  }
  return [...seen];
}
/** Smallest and largest number of a column. */
export function extent(frames: readonly Frame[], field: string): { min: number; max: number } | null {
  let min = Infinity, max = -Infinity;
  for (const f of frames) { const i = f?.fields?.findIndex((x) => x.name === field) ?? -1; if (i < 0) continue; for (const v of f.values[i] ?? []) { const n = typeof v === "number" ? v : Number(v); if (Number.isFinite(n) && v !== null && v !== "") { if (n < min) min = n; if (n > max) max = n; } } }
  return min <= max ? { min, max } : null;
}

function View(p: ViewProps<Options>) {
  const { o } = p;
  const [vals, setVals] = useState<Record<string, Value>>(o.values);
  // follow a new saved value set during render (no effect: an effect leaves a timer behind that outlives destroy())
  const [seen, setSeen] = useState(o.values);
  if (seen !== o.values) { setSeen(o.values); setVals(o.values); }
  const valid = useMemo(() => o.controls.filter((c) => c && typeof c.id === "string" && /^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(c.id)), [o.controls]);
  if (!hasRoom(p.size)) return <div />;
  if (!valid.length) return <div class="nbc nbc-empty" role="status" data-testid="viz-controls">No controls yet. Add one in the panel options.</div>;
  const set = (id: string, v: Value | undefined) => {
    const next = { ...vals }; if (v === undefined) delete next[id]; else next[id] = v;
    setVals(next); p.emit({ type: "options", patch: { values: next } });
  };
  return (
    <form class="nbv-ctl" data-testid="viz-controls" aria-label="Controls" onSubmit={(e) => e.preventDefault()}>
      {valid.map((c) => {
        const id = `c-${c.id}`, label = c.label || c.id, cur = vals[c.id];
        if (c.kind === "text") return <label class="nbv-field" key={c.id}><span>{label}</span><input type="text" data-testid={`ctl-${c.id}`} value={typeof cur === "string" ? cur : ""} maxLength={500} onChange={(e) => set(c.id, (e.currentTarget as HTMLInputElement).value || undefined)} /></label>;
        if (c.kind === "range") {
          const ex = extent(p.input.frames, c.field), r = typeof cur === "object" && cur && !Array.isArray(cur) ? cur : { min: null, max: null };
          const one = (k: "min" | "max", t: string) => <label class="nbv-field" key={k}><span>{label} {t}</span><input type="text" inputMode="decimal" data-testid={`ctl-${c.id}-${k}`} placeholder={ex ? String(ex[k]) : ""} value={r[k] ?? ""} onChange={(e) => { const raw = (e.currentTarget as HTMLInputElement).value.trim(), n = Number(raw); const nv = { ...r, [k]: raw === "" || !Number.isFinite(n) ? null : n }; set(c.id, nv.min === null && nv.max === null ? undefined : nv); }} /></label>;
          return <div class="nbv-ctl-range" key={c.id} style={{ display: "contents" }}>{one("min", "from")}{one("max", "to")}</div>;
        }
        const list = choices(p.input.frames, c.field), ids = Array.isArray(cur) ? cur : typeof cur === "string" && cur ? [cur] : [];
        if (c.multiple) return (
          <fieldset class="nbv-field" key={c.id} data-testid={`ctl-${c.id}`}><legend>{label}</legend>
            {list.length === 0 && <span class="nbc-note">No values in the data.</span>}
            {list.map((v) => <label class="nbv-check" key={v}><input type="checkbox" checked={ids.includes(v)} onChange={(e) => { const on = (e.currentTarget as HTMLInputElement).checked, n = on ? [...ids, v] : ids.filter((x) => x !== v); set(c.id, n.length ? n : undefined); }} />{v}</label>)}
          </fieldset>);
        return (
          <label class="nbv-field" key={c.id} for={id}><span>{label}</span>
            <select id={id} data-testid={`ctl-${c.id}`} value={ids[0] ?? ""} onChange={(e) => set(c.id, (e.currentTarget as HTMLSelectElement).value || undefined)}>
              <option value="">All</option>{list.map((v) => <option key={v} value={v}>{v}</option>)}
            </select>
          </label>);
      })}
    </form>
  );
}
export default defineType<Options>({ defaults, view: View });
