// A small JSON Schema subset validator and form model, enough for connector QuerySchemas
// (type, enum, const, required, properties, additionalProperties, bounds, pattern, items, anyOf/oneOf).
// Unknown keywords are ignored, so a richer schema never blocks a query the server would accept.
import { patternIsSafe, PATTERN_MAX_INPUT } from "../../../packages/sdk/src/jsonschema";
export type Schema = Record<string, any>; // eslint-disable-line @typescript-eslint/no-explicit-any

const typeOf = (v: unknown): string => (v === null ? "null" : Array.isArray(v) ? "array" : typeof v);
const isType = (t: string, v: unknown): boolean =>
  t === "integer" ? Number.isInteger(v) : t === "number" ? typeof v === "number" && Number.isFinite(v) : typeOf(v) === t;

/** Returns human readable problems ("$.rows: must be <= 1000"); empty when valid. */
export function validate(schema: Schema | undefined, value: unknown, path = "$"): string[] {
  if (!schema || typeof schema !== "object") return [];
  const errs: string[] = [];
  const t = schema.type;
  if (t !== undefined) {
    const ts: string[] = Array.isArray(t) ? t : [t];
    if (!ts.some((x) => isType(x, value))) return [`${path}: must be ${ts.join(" or ")}, got ${typeOf(value)}`];
  }
  if ("const" in schema && JSON.stringify(schema.const) !== JSON.stringify(value)) errs.push(`${path}: must equal ${JSON.stringify(schema.const)}`);
  if (Array.isArray(schema.enum) && !schema.enum.some((e: unknown) => JSON.stringify(e) === JSON.stringify(value))) {
    errs.push(`${path}: must be one of ${schema.enum.map((e: unknown) => JSON.stringify(e)).join(", ")}`);
  }
  if (typeof value === "number") {
    if (typeof schema.minimum === "number" && value < schema.minimum) errs.push(`${path}: must be >= ${schema.minimum}`);
    if (typeof schema.maximum === "number" && value > schema.maximum) errs.push(`${path}: must be <= ${schema.maximum}`);
  }
  if (typeof value === "string") {
    if (typeof schema.minLength === "number" && value.length < schema.minLength) errs.push(`${path}: must have at least ${schema.minLength} characters`);
    if (typeof schema.maxLength === "number" && value.length > schema.maxLength) errs.push(`${path}: must have at most ${schema.maxLength} characters`);
    if (typeof schema.pattern === "string") {
      // R176-02: the same guard as packages/sdk/src/jsonschema.ts: no backtracking-prone pattern and no long value reaches the RegExp; the value is refused instead.
      if (value.length > PATTERN_MAX_INPUT) errs.push(`${path}: too long to check against its pattern (more than ${PATTERN_MAX_INPUT} characters)`);
      else if (!patternIsSafe(schema.pattern)) errs.push(`${path}: its pattern is too complex to check in the browser, so the value is not accepted here`);
      else { try { if (!new RegExp(schema.pattern).test(value)) errs.push(`${path}: must match ${schema.pattern}`); } catch { /* bad pattern: ignore */ } }
    }
  }
  if (Array.isArray(value)) {
    if (typeof schema.minItems === "number" && value.length < schema.minItems) errs.push(`${path}: needs at least ${schema.minItems} items`);
    if (schema.items) value.forEach((x, i) => errs.push(...validate(schema.items, x, `${path}[${i}]`)));
  }
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const o = value as Record<string, unknown>;
    for (const r of schema.required ?? []) if (!(r in o)) errs.push(`${path}.${r}: is required`);
    const props: Schema = schema.properties ?? {};
    for (const [k, v] of Object.entries(o)) {
      if (k in props) errs.push(...validate(props[k], v, `${path}.${k}`));
      else if (schema.additionalProperties === false) errs.push(`${path}.${k}: is not allowed (known: ${Object.keys(props).join(", ") || "none"})`);
      else if (schema.additionalProperties && typeof schema.additionalProperties === "object") errs.push(...validate(schema.additionalProperties, v, `${path}.${k}`));
    }
  }
  for (const key of ["anyOf", "oneOf"] as const) {
    const alts: Schema[] | undefined = schema[key];
    if (Array.isArray(alts) && alts.length && !alts.some((s) => validate(s, value, path).length === 0)) errs.push(`${path}: does not match any allowed shape`);
  }
  return errs;
}

export interface FormField {
  name: string;
  kind: "enum" | "string" | "number" | "integer" | "boolean";
  options?: string[];
  description?: string;
  required: boolean;
  default?: unknown;
  min?: number;
  max?: number;
}

/** A form can be generated only when every property is a primitive (or enum). Otherwise null: use the JSON editor. */
export function formModel(schema: Schema | undefined): FormField[] | null {
  if (!schema || schema.type !== "object" || !schema.properties) return null;
  const out: FormField[] = [];
  for (const [name, p] of Object.entries<Schema>(schema.properties)) {
    const req = (schema.required ?? []).includes(name);
    const base = { name, description: p.description, required: req, default: p.default, min: p.minimum, max: p.maximum };
    if (Array.isArray(p.enum) && p.enum.every((e: unknown) => typeof e === "string")) out.push({ ...base, kind: "enum", options: p.enum });
    else if (p.type === "string") out.push({ ...base, kind: "string" });
    else if (p.type === "integer" || p.type === "number" || p.type === "boolean") out.push({ ...base, kind: p.type });
    else return null;
  }
  return out;
}

/** A starting query: the first connector example when there is one, else the schema defaults, else {}. */
export function startingQuery(schema: Schema | undefined, examples?: { query: unknown }[]): unknown {
  if (examples?.length) return examples[0]!.query;
  const out: Record<string, unknown> = {};
  for (const [k, p] of Object.entries<Schema>(schema?.properties ?? {})) if (p.default !== undefined) out[k] = p.default;
  return out;
}

/** Parse JSON text; returns the value or a readable error with the position when the engine reports it. */
export function parseJson(text: string): { ok: true; value: unknown } | { ok: false; error: string } {
  try { return { ok: true, value: JSON.parse(text) }; } catch (e) { return { ok: false, error: "Invalid JSON: " + String((e as Error).message) }; }
}
