// Options form of a visualization type, derived from its `editorSchema` (sections of fields bound to JSON pointers into
// the options) or, when a type ships none, from the properties of its `optionsSchema`. Pure functions, no DOM: the
// panel editor renders the model, a type never contributes editor UI code (ADR 0002 section 4.3).
export type Widget = "toggle" | "number" | "slider" | "select" | "segmented" | "text" | "color" | "code";
export interface FormFieldDef {
  path: string; widget: Widget; label: string; help?: string;
  options?: { value: string; label: string }[];
  min?: number; max?: number; step?: number;
  /** Condition over the current options, as in the ADR: "/kind == 'bar'". */
  when?: string;
  def?: unknown;
}
export interface FormSection { id: string; title: string; fields: FormFieldDef[] }
type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);

/** Widgets the form draws itself; any other widget name (thresholds, unit, palette, field-picker) falls back to a plain control for the schema type. */
const KNOWN = new Set<Widget>(["toggle", "number", "slider", "select", "segmented", "text", "color", "code"]);

export const getAt = (o: unknown, path: string): unknown => {
  let cur: unknown = o;
  for (const k of path.split("/").slice(1)) { if (!isObj(cur)) return undefined; cur = cur[k.replace(/~1/g, "/").replace(/~0/g, "~")]; }
  return cur;
};

/** Returns a copy with the value set; undefined removes the key (and empty parents). Keys `__proto__`, `constructor`, `prototype` are refused. */
export function setAt(o: Obj, path: string, value: unknown): Obj {
  const keys = path.split("/").slice(1).map((k) => k.replace(/~1/g, "/").replace(/~0/g, "~"));
  if (!keys.length || keys.some((k) => k === "__proto__" || k === "constructor" || k === "prototype")) return o;
  const rec = (cur: unknown, i: number): Obj => {
    const base: Obj = isObj(cur) ? { ...cur } : {};
    const k = keys[i]!;
    if (i === keys.length - 1) { if (value === undefined) delete base[k]; else base[k] = value; return base; }
    const child = rec(base[k], i + 1);
    if (Object.keys(child).length === 0) delete base[k]; else base[k] = child;
    return base;
  };
  return rec(o, 0);
}

const subSchema = (schema: unknown, path: string): Obj | undefined => {
  let cur = schema;
  for (const k of path.split("/").slice(1)) { if (!isObj(cur) || !isObj(cur.properties)) return undefined; cur = cur.properties[k]; }
  return isObj(cur) ? cur : undefined;
};

/** "/kind == 'bar'" and "/kind != 'bar'". Anything else is treated as true (never hide a field because the condition is unreadable). */
export function whenHolds(when: string | undefined, options: unknown): boolean {
  if (!when) return true;
  const m = /^\s*(\/[^\s=!]*)\s*(==|!=)\s*(?:'([^']*)'|"([^"]*)"|(true|false|-?\d+(?:\.\d+)?))\s*$/.exec(when);
  if (!m) return true;
  const have = getAt(options, m[1]!);
  const want = m[3] ?? m[4] ?? m[5]!;
  const eq = String(have) === want;
  return m[2] === "==" ? eq : !eq;
}

const titleCase = (s: string) => s.replace(/([a-z0-9])([A-Z])/g, "$1 $2").replace(/[-_]/g, " ").replace(/^./, (c) => c.toUpperCase());

function fieldFromSchema(path: string, s: Obj | undefined, label?: string): FormFieldDef | null {
  if (!s) return { path, widget: "text", label: label ?? titleCase(path.split("/").pop() ?? "") };
  const name = label ?? (typeof s.title === "string" ? s.title : titleCase(path.split("/").pop() ?? ""));
  const base = { path, label: name, ...(typeof s.description === "string" ? { help: s.description } : {}), ...(s.default !== undefined ? { def: s.default } : {}) };
  if (Array.isArray(s.enum)) return { ...base, widget: s.enum.length <= 4 ? "segmented" : "select", options: s.enum.map((v) => ({ value: String(v), label: titleCase(String(v)) })) };
  if (s.type === "boolean") return { ...base, widget: "toggle" };
  if (s.type === "number" || s.type === "integer") {
    const min = typeof s.minimum === "number" ? s.minimum : undefined, max = typeof s.maximum === "number" ? s.maximum : undefined;
    return { ...base, widget: "number", ...(min !== undefined ? { min } : {}), ...(max !== undefined ? { max } : {}), step: s.type === "integer" ? 1 : 0.1 };
  }
  if (s.type === "string") return { ...base, widget: s.format === "color" ? "color" : "text" };
  return { ...base, widget: "code" }; // arrays and free objects: JSON text, validated by the options schema
}

const walk = (schema: Obj, prefix: string, out: FormFieldDef[], depth: number) => {
  const props = isObj(schema.properties) ? schema.properties : {};
  for (const [k, v] of Object.entries(props)) {
    const p = `${prefix}/${k.replace(/~/g, "~0").replace(/\//g, "~1")}`;
    const s = isObj(v) ? v : undefined;
    if (s && s.type === "object" && isObj(s.properties) && depth < 2) walk(s, p, out, depth + 1);
    else { const f = fieldFromSchema(p, s); if (f) out.push(f); }
  }
};

/** The form of a type. At most 60 fields, so a hostile or huge schema cannot stall the dialog. */
export function formModel(optionsSchema: unknown, editorSchema: unknown): FormSection[] {
  const sections: FormSection[] = [];
  const secs = isObj(editorSchema) && Array.isArray(editorSchema.sections) ? editorSchema.sections : [];
  for (const sec of secs) {
    if (!isObj(sec) || !Array.isArray(sec.fields)) continue;
    const fields: FormFieldDef[] = [];
    for (const f of sec.fields) {
      if (!isObj(f) || typeof f.path !== "string" || !f.path.startsWith("/")) continue;
      const sub = subSchema(optionsSchema, f.path);
      const auto = fieldFromSchema(f.path, sub, typeof f.label === "string" ? f.label : undefined)!;
      const w = typeof f.widget === "string" && KNOWN.has(f.widget as Widget) ? (f.widget as Widget) : auto.widget;
      const options = Array.isArray(f.options) ? f.options.map((o) => (isObj(o) ? { value: String(o.value), label: String(o.label ?? o.value) } : { value: String(o), label: titleCase(String(o)) })) : auto.options;
      fields.push({ ...auto, widget: w, ...(options ? { options } : {}), ...(typeof f.help === "string" ? { help: f.help } : {}), ...(typeof f.when === "string" ? { when: f.when } : {}),
        ...(typeof f.min === "number" ? { min: f.min } : {}), ...(typeof f.max === "number" ? { max: f.max } : {}), ...(typeof f.step === "number" ? { step: f.step } : {}) });
    }
    if (fields.length) sections.push({ id: typeof sec.id === "string" ? sec.id : String(sections.length), title: typeof sec.title === "string" ? sec.title : "Options", fields });
  }
  if (!sections.length && isObj(optionsSchema)) {
    const fields: FormFieldDef[] = [];
    walk(optionsSchema, "", fields, 0);
    if (fields.length) sections.push({ id: "options", title: "Options", fields });
  }
  let left = 60;
  return sections.map((s) => { const f = s.fields.slice(0, Math.max(0, left)); left -= f.length; return { ...s, fields: f }; }).filter((s) => s.fields.length);
}

/** Value of a field as the control shows it: the saved value, else the schema default. */
export const valueOf = (options: unknown, f: FormFieldDef): unknown => { const v = getAt(options, f.path); return v === undefined ? f.def : v; };

/** Parse the text of a control into the value to store. undefined clears the key. `code` is JSON; an unreadable one returns an error. */
export function parseControl(f: FormFieldDef, raw: string | boolean): { ok: true; value: unknown } | { ok: false; error: string } {
  if (f.widget === "toggle") return { ok: true, value: raw === true };
  if (typeof raw !== "string") return { ok: true, value: raw };
  if (f.widget === "number" || f.widget === "slider") {
    if (raw.trim() === "") return { ok: true, value: undefined };
    const n = Number(raw);
    return Number.isFinite(n) ? { ok: true, value: n } : { ok: false, error: `${f.label} must be a number.` };
  }
  if (f.widget === "code") {
    if (raw.trim() === "") return { ok: true, value: undefined };
    try { return { ok: true, value: JSON.parse(raw) }; } catch { return { ok: false, error: `${f.label} is not valid JSON.` }; }
  }
  return { ok: true, value: raw === "" ? undefined : raw };
}
