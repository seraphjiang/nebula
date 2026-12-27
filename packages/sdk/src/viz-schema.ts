// Options and editor schema helpers for visualization types (ADR 0002 section 4.3): defaults from `default`,
// validation with the SDK's JSON Schema subset, and the shape of editorSchema the panel editor renders.
import { validateJsonSchema } from "./jsonschema";

export type VizWidget = "segmented" | "select" | "toggle" | "number" | "color" | "unit" | "thresholds" | "field-picker" | "text" | "code" | "slider" | "palette";

export interface VizEditorField {
  /** JSON pointer into the options object, e.g. "/legend/position". */
  path: string;
  widget: VizWidget;
  label: string;
  help?: string;
  /** Condition over the options, e.g. "/kind == 'bar'". Hidden when false. */
  when?: string;
  /** field-picker: the column kind to offer. */
  bind?: { field: "number" | "string" | "time" | "any" };
}
export interface VizEditorSection { id: string; title: string; fields: VizEditorField[] }
export interface VizEditorSchema { sections: VizEditorSection[] }

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

/** Fills `default` values of an object schema (recursively through `properties`) into a copy of `value`. Never overwrites a present value. */
export function applyDefaults(schema: unknown, value: unknown, depth = 0): unknown {
  if (!isObj(schema) || depth > 16) return value;
  let out = value;
  if (out === undefined && "default" in schema) out = structuredClone(schema.default);
  const props = schema.properties;
  if (isObj(props) && (out === undefined || isObj(out))) {
    const base: Record<string, unknown> = isObj(out) ? { ...out } : {};
    let touched = isObj(out);
    for (const [k, sub] of Object.entries(props)) {
      const filled = applyDefaults(sub, base[k], depth + 1);
      if (filled !== undefined) { base[k] = filled; touched = true; }
    }
    if (touched) out = base;
  }
  return out;
}

export type OptionsResult = { ok: true; options: unknown } | { ok: false; error: string };

/** Defaults filled, then validated against optionsSchema. The stored value is never modified; on error the host shows "Reset options". */
export function resolveOptions(optionsSchema: unknown, saved: unknown): OptionsResult {
  const options = applyDefaults(optionsSchema, saved === null ? undefined : saved);
  if (!isObj(optionsSchema) || Object.keys(optionsSchema).length === 0) return { ok: true, options: options ?? {} };
  const bad = validateJsonSchema(optionsSchema, options ?? {});
  return bad ? { ok: false, error: bad } : { ok: true, options: options ?? {} };
}

/** Structural check of an editorSchema: sections with fields whose path points into the options schema's properties. Returns problems (empty = fine). */
export function checkEditorSchema(editor: unknown, optionsSchema?: unknown): string[] {
  const out: string[] = [];
  if (!isObj(editor) || !Array.isArray(editor.sections)) return ["editorSchema.sections must be an array"];
  const widgets = new Set<string>(["segmented", "select", "toggle", "number", "color", "unit", "thresholds", "field-picker", "text", "code", "slider", "palette"]);
  for (const [i, s] of (editor.sections as unknown[]).entries()) {
    if (!isObj(s) || typeof s.id !== "string" || typeof s.title !== "string" || !Array.isArray(s.fields)) { out.push(`sections[${i}] needs id, title and fields`); continue; }
    for (const [j, f] of (s.fields as unknown[]).entries()) {
      if (!isObj(f) || typeof f.path !== "string" || !f.path.startsWith("/") || typeof f.label !== "string") { out.push(`sections[${i}].fields[${j}] needs a path starting with / and a label`); continue; }
      if (typeof f.widget !== "string" || !widgets.has(f.widget)) out.push(`sections[${i}].fields[${j}]: unknown widget ${String(f.widget)}`);
      else if (isObj(optionsSchema) && !pathExists(optionsSchema, f.path)) out.push(`sections[${i}].fields[${j}]: ${f.path} is not in optionsSchema`);
    }
  }
  return out;
}

function pathExists(schema: Record<string, unknown>, ptr: string): boolean {
  let cur: unknown = schema;
  for (const seg of ptr.split("/").slice(1)) {
    if (!isObj(cur)) return false;
    const props = cur.properties;
    if (!isObj(props) || !(seg in props)) return false;
    cur = props[seg];
  }
  return true;
}
