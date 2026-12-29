// A deliberately small JSON Schema subset validator for frontend action input and generative UI props.
// Supported: type, enum, const, properties, required, additionalProperties:false, items, min/max, min/maxLength, maxItems.
// Anything else in a schema is ignored (never evaluated). Returns a list of human-readable problems.
// Fail closed (R115-01): only own keys count (never names inherited from Object.prototype), `__proto__` is never accepted, and a value nested
// deeper than 8 levels or an array longer than 200 items is an error, not something that is skipped.
type S = Record<string, unknown>;
const MAX_DEPTH = 8, MAX_ITEMS = 200;
const own = (o: object, k: string) => Object.hasOwn(o, k);

export function validate(schema: unknown, v: unknown, path = "input", depth = 0): string[] {
  if (!schema || typeof schema !== "object") return [];
  if (depth > MAX_DEPTH) return [`${path} is nested too deeply`];
  const s = schema as S;
  const errs: string[] = [];
  const t = s.type;
  const kind = v === null ? "null" : Array.isArray(v) ? "array" : typeof v === "number" && Number.isInteger(v) ? "integer" : typeof v;
  if (typeof t === "string") {
    const ok = t === kind || (t === "number" && kind === "integer");
    if (!ok) return [`${path} must be ${t}`];
  }
  if (Array.isArray(s.enum) && !s.enum.some((x) => JSON.stringify(x) === JSON.stringify(v))) errs.push(`${path} must be one of ${JSON.stringify(s.enum)}`);
  if ("const" in s && JSON.stringify(s.const) !== JSON.stringify(v)) errs.push(`${path} must equal ${JSON.stringify(s.const)}`);
  if (typeof v === "string") {
    if (typeof s.minLength === "number" && v.length < s.minLength) errs.push(`${path} is too short`);
    if (typeof s.maxLength === "number" && v.length > s.maxLength) errs.push(`${path} is too long`);
  }
  if (typeof v === "number") {
    if (typeof s.minimum === "number" && v < s.minimum) errs.push(`${path} must be >= ${s.minimum}`);
    if (typeof s.maximum === "number" && v > s.maximum) errs.push(`${path} must be <= ${s.maximum}`);
  }
  if (Array.isArray(v)) {
    if (typeof s.maxItems === "number" && v.length > s.maxItems) errs.push(`${path} has too many items`);
    if (v.length > MAX_ITEMS) errs.push(`${path} has more than ${MAX_ITEMS} items`);
    else if (s.items) v.forEach((x, i) => errs.push(...validate(s.items, x, `${path}[${i}]`, depth + 1)));
  }
  if (v && typeof v === "object" && !Array.isArray(v)) {
    const o = v as S, props = (s.properties ?? {}) as Record<string, unknown>;
    for (const r of Array.isArray(s.required) ? (s.required as string[]) : []) if (!own(o, r)) errs.push(`${path}.${r} is required`);
    for (const [k, x] of Object.entries(o)) {
      if (k === "__proto__" || (k in Object.prototype && !own(props, k))) errs.push(`${path}.${k} is not allowed`);
      else if (own(props, k)) errs.push(...validate(props[k], x, `${path}.${k}`, depth + 1));
      else if (s.additionalProperties === false) errs.push(`${path}.${k} is not allowed`);
    }
  }
  return errs;
}
