// Forms generated from the JSON Schemas a datasource type publishes (configSchema, credentialSchema). Pure functions, no DOM.
// Supported: string (enum, pattern, length), integer/number (min, max), boolean, array of strings, anything else as JSON text,
// and the conditional `allOf: [{ if: { properties: { x: { const } } }, then: { required } }]` pattern the connectors use.
// The server validates again; this only gives people early, field-level feedback.

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);

export type Kind = "text" | "textarea" | "number" | "integer" | "boolean" | "enum" | "list" | "json";
export interface Field {
  key: string; label: string; description?: string; kind: Kind;
  options?: string[]; required: boolean; default?: unknown;
  min?: number; max?: number; minLength?: number; maxLength?: number; pattern?: string;
  /** Shown under "Advanced" when the form is long. */
  advanced: boolean;
  /** Part of the connection target (a URL, host, region, auth or TLS setting): where a credential would be sent. The server binds stored secrets to these (R9-01). */
  endpoint: boolean;
}
/** Raw form state: strings for inputs, booleans for switches. */
export type Values = Record<string, string | boolean>;

const typeOf = (p: Obj): string => {
  const t = p.type;
  const one = Array.isArray(t) ? t.find((x) => x !== "null") : t;
  return typeof one === "string" ? one : p.enum ? "string" : "string";
};
const humanize = (k: string) => k.replace(/([a-z0-9])([A-Z])/g, "$1 $2").replace(/[_-]+/g, " ").replace(/^./, (c) => c.toUpperCase());
const MULTILINE = /pem|cert|key$|privatekey|ca$/i;

/** Fields of an object schema, in schema order. `basic` required or leading properties stay visible, the rest are advanced. */
export function fieldsOf(schema: unknown, opts: { basic?: number } = {}): Field[] {
  if (!isObj(schema) || !isObj(schema.properties)) return [];
  const req = new Set(Array.isArray(schema.required) ? (schema.required as string[]) : []);
  const basic = opts.basic ?? 6;
  const out: Field[] = [];
  let i = 0;
  for (const [key, raw] of Object.entries(schema.properties)) {
    if (!isObj(raw)) continue;
    const t = typeOf(raw);
    const en = Array.isArray(raw.enum) && raw.enum.every((x) => typeof x === "string") ? (raw.enum as string[]) : undefined;
    let kind: Kind = "text";
    if (en) kind = "enum";
    else if (t === "boolean") kind = "boolean";
    else if (t === "integer") kind = "integer";
    else if (t === "number") kind = "number";
    else if (t === "array" && isObj(raw.items) && typeOf(raw.items) === "string") kind = "list";
    else if (t === "array" || t === "object") kind = "json";
    else if ((raw.maxLength as number) > 512 || MULTILINE.test(key)) kind = "textarea";
    out.push({
      key, label: typeof raw.title === "string" ? raw.title : humanize(key), description: typeof raw.description === "string" ? raw.description : undefined,
      kind, options: en, required: req.has(key), default: raw.default,
      min: num(raw.minimum), max: num(raw.maximum), minLength: num(raw.minLength), maxLength: num(raw.maxLength),
      pattern: typeof raw.pattern === "string" ? raw.pattern : undefined,
      advanced: !req.has(key) && i >= basic, endpoint: isEndpoint(key, raw),
    });
    i++;
  }
  return out;
}
/** Same rule as the server: everything is part of the target except limits and the narrowing allowlist, unless the schema says `x-nebula-endpoint`. */
const HARMLESS = new Set(["timeoutSeconds", "pageSize", "maxResponseBytes", "allowedAddressRanges", "maxRows"]);
const isEndpoint = (key: string, raw: Obj) => (typeof raw["x-nebula-endpoint"] === "boolean" ? (raw["x-nebula-endpoint"] as boolean) : !HARMLESS.has(key));
const num = (v: unknown) => (typeof v === "number" ? v : undefined);

/** Keys that become required given the current values (the `if`/`then` blocks of allOf). Only `const` and `enum` conditions are understood. */
export function conditionalRequired(schema: unknown, values: Values): Set<string> {
  const out = new Set<string>();
  if (!isObj(schema) || !Array.isArray(schema.allOf)) return out;
  for (const rule of schema.allOf) {
    if (!isObj(rule) || !isObj(rule.if) || !isObj(rule.then) || !Array.isArray(rule.then.required)) continue;
    const props = isObj(rule.if.properties) ? rule.if.properties : {};
    const ok = Object.entries(props).every(([k, c]) => {
      if (!isObj(c)) return true;
      const v = values[k];
      if ("const" in c) return String(v ?? "") === String(c.const);
      if (Array.isArray(c.enum)) return c.enum.map(String).includes(String(v ?? ""));
      return true;
    });
    if (ok) for (const k of rule.then.required as string[]) out.add(k);
  }
  return out;
}

/** Form state for a set of fields: from an existing object (edit) or the schema defaults (create). */
export function initialValues(fields: Field[], existing?: Obj): Values {
  const v: Values = {};
  for (const f of fields) {
    const cur = existing ? existing[f.key] : undefined;
    const x = cur !== undefined ? cur : f.default;
    if (f.kind === "boolean") v[f.key] = x === true;
    else if (f.kind === "list") v[f.key] = Array.isArray(x) ? x.map(String).join("\n") : "";
    else if (f.kind === "json") v[f.key] = x === undefined ? "" : JSON.stringify(x);
    else v[f.key] = x === undefined || x === null ? "" : String(x);
  }
  return v;
}

export interface Built { value: Obj; errors: Record<string, string> }

/** Typed object from the form state. Empty optional fields are left out; errors are keyed by field. */
export function buildValue(fields: Field[], values: Values, schema?: unknown): Built {
  const value: Obj = {}, errors: Record<string, string> = {};
  const cond = conditionalRequired(schema, values);
  for (const f of fields) {
    const raw = values[f.key];
    const required = f.required || cond.has(f.key);
    if (f.kind === "boolean") {
      if (raw === true || (f.default === true && raw === false)) value[f.key] = raw === true;
      continue;
    }
    const s = String(raw ?? "").trim();
    if (s === "") { if (required) errors[f.key] = "Required."; continue; }
    switch (f.kind) {
      case "integer": case "number": {
        const n = Number(s);
        if (!Number.isFinite(n) || (f.kind === "integer" && !Number.isInteger(n))) { errors[f.key] = f.kind === "integer" ? "Enter a whole number." : "Enter a number."; break; }
        if (f.min !== undefined && n < f.min) { errors[f.key] = `At least ${f.min}.`; break; }
        if (f.max !== undefined && n > f.max) { errors[f.key] = `At most ${f.max}.`; break; }
        value[f.key] = n; break;
      }
      case "list": value[f.key] = s.split(/\r?\n/).map((x) => x.trim()).filter(Boolean); break;
      case "json": try { value[f.key] = JSON.parse(s); } catch { errors[f.key] = "Enter valid JSON."; } break;
      default: {
        const e = textError(f, s);
        if (e) errors[f.key] = e; else value[f.key] = s;
      }
    }
  }
  return { value, errors };
}

function textError(f: Field, s: string): string | undefined {
  if (f.minLength !== undefined && s.length < f.minLength) return `At least ${f.minLength} characters.`;
  if (f.maxLength !== undefined && s.length > f.maxLength) return `At most ${f.maxLength} characters.`;
  if (f.pattern) { try { if (!new RegExp(f.pattern).test(s)) return "Does not match the expected format."; } catch { /* a pattern JS cannot read: the server decides */ } }
  return undefined;
}

/**
 * Secrets are write-only. On create: the filled fields (required ones must be filled). On edit (`editing`): a string sets, `null` removes (the "Remove" box), untouched stays out so the
 * stored value is kept.
 */
export function buildSecrets(fields: Field[], values: Values, remove: Record<string, boolean> = {}, schema?: unknown, editing = false): { secrets: Record<string, string | null>; errors: Record<string, string> } {
  const secrets: Record<string, string | null> = {}, errors: Record<string, string> = {};
  const cond = conditionalRequired(schema, values);
  for (const f of fields) {
    const s = String(values[f.key] ?? "");
    if (remove[f.key]) secrets[f.key] = null;
    else if (s !== "") { const e = f.maxLength !== undefined && s.length > f.maxLength ? `At most ${f.maxLength} characters.` : undefined; if (e) errors[f.key] = e; else secrets[f.key] = s; }
    else if (!editing && (f.required || cond.has(f.key))) errors[f.key] = "Required."; // when editing, the stored secret stays
  }
  return { secrets, errors };
}
