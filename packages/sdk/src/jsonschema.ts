// A deliberately small JSON Schema checker for extension point contributions (browser side, defence in depth).
// The server validates with a full 2020-12 validator at install time and on every GET /v1/extension-points; this
// subset only has to catch a contribution that should never have arrived. Unknown keywords are ignored here
// (the server is authoritative), so it can reject less than the server, never more.
// Supported: type, enum, const, required, properties, additionalProperties (false or schema), items, minItems,
// maxItems, minLength, maxLength, pattern, minimum, maximum, oneOf, anyOf, allOf.

type Schema = Record<string, unknown>;

const typeOf = (v: unknown): string =>
  v === null ? "null" : Array.isArray(v) ? "array" : Number.isInteger(v) ? "integer" : typeof v;

/** Returns undefined when `value` matches `schema`, else a short reason with a path. */
export function validateJsonSchema(schema: unknown, value: unknown, path = "$", depth = 0): string | undefined {
  if (schema === true || schema === undefined) return undefined;
  if (schema === false) return `${path}: not allowed`;
  if (typeof schema !== "object" || schema === null || depth > 32) return undefined;
  const s = schema as Schema;
  const t = typeOf(value);
  if (s.type !== undefined) {
    const types = Array.isArray(s.type) ? (s.type as string[]) : [s.type as string];
    const ok = types.some((x) => x === t || (x === "number" && (t === "integer" || t === "number")));
    if (!ok) return `${path}: expected ${types.join("|")}, got ${t}`;
  }
  if (Array.isArray(s.enum) && !s.enum.some((e) => JSON.stringify(e) === JSON.stringify(value))) return `${path}: not one of the allowed values`;
  if ("const" in s && JSON.stringify(s.const) !== JSON.stringify(value)) return `${path}: must equal ${JSON.stringify(s.const)}`;
  if (typeof value === "string") {
    if (typeof s.minLength === "number" && [...value].length < s.minLength) return `${path}: shorter than ${s.minLength}`;
    if (typeof s.maxLength === "number" && [...value].length > s.maxLength) return `${path}: longer than ${s.maxLength}`;
    if (typeof s.pattern === "string") { try { if (!new RegExp(s.pattern, "u").test(value)) return `${path}: does not match ${s.pattern}`; } catch { /* bad pattern: server decides */ } }
  }
  if (typeof value === "number") {
    if (typeof s.minimum === "number" && value < s.minimum) return `${path}: below ${s.minimum}`;
    if (typeof s.maximum === "number" && value > s.maximum) return `${path}: above ${s.maximum}`;
  }
  if (Array.isArray(value)) {
    if (typeof s.minItems === "number" && value.length < s.minItems) return `${path}: fewer than ${s.minItems} items`;
    if (typeof s.maxItems === "number" && value.length > s.maxItems) return `${path}: more than ${s.maxItems} items`;
    if (s.items !== undefined) for (let i = 0; i < value.length; i++) { const r = validateJsonSchema(s.items, value[i], `${path}[${i}]`, depth + 1); if (r) return r; }
  }
  if (t === "object") {
    const o = value as Record<string, unknown>;
    for (const k of (Array.isArray(s.required) ? (s.required as string[]) : [])) if (!(k in o)) return `${path}: missing "${k}"`;
    const props = (s.properties ?? {}) as Record<string, unknown>;
    for (const [k, sub] of Object.entries(props)) if (k in o) { const r = validateJsonSchema(sub, o[k], `${path}.${k}`, depth + 1); if (r) return r; }
    if (s.additionalProperties !== undefined && s.additionalProperties !== true) {
      for (const k of Object.keys(o)) if (!(k in props)) { const r = validateJsonSchema(s.additionalProperties, o[k], `${path}.${k}`, depth + 1); if (r) return r; }
    }
  }
  if (Array.isArray(s.allOf)) for (const sub of s.allOf) { const r = validateJsonSchema(sub, value, path, depth + 1); if (r) return r; }
  if (Array.isArray(s.anyOf) && !s.anyOf.some((sub) => !validateJsonSchema(sub, value, path, depth + 1))) return `${path}: matches none of anyOf`;
  if (Array.isArray(s.oneOf) && s.oneOf.filter((sub) => !validateJsonSchema(sub, value, path, depth + 1)).length !== 1) return `${path}: must match exactly one of oneOf`;
  return undefined;
}
