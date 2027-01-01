// A deliberately small JSON Schema checker for extension point contributions (browser side, defence in depth).
// The server validates with a full 2020-12 validator at install time and on every GET /v1/extension-points; this
// subset only has to catch a contribution that should never have arrived. Unknown keywords are ignored here
// (the server is authoritative), so it can reject less than the server, never more - with ONE exception, on purpose (R176-02): a `pattern` the browser cannot evaluate
// safely (a backtracking engine on the main thread) or a value too long for it is refused, not skipped (fail closed).
// Supported: type, enum, const, required, properties, additionalProperties (false or schema), items, minItems,
// maxItems, minLength, maxLength, pattern, minimum, maximum, oneOf, anyOf, allOf.

type Schema = Record<string, unknown>;

const typeOf = (v: unknown): string =>
  v === null ? "null" : Array.isArray(v) ? "array" : Number.isInteger(v) ? "integer" : typeof v;

/** Longest string a `pattern` is evaluated against in the browser. */
export const PATTERN_MAX_INPUT = 256;
/**
 * R176-02: true when a pattern can be run by a backtracking engine without a polynomial or exponential blow-up on the main thread. The same limits as the server's subset
 * (core/server/manifest/settings.go): R177-01: EVERY repeat that can match a variable length (`*`, `+`, `?`, `{n,}`, `{n,m}` with n != m) draws on one budget of 2 per pattern (counted
 * repeats are not linear in a sequence: `a{0,100}` five times hangs a tab); a fixed `{n}` costs nothing. No repeat over a group that holds a repeat or an alternation, no back
 * reference and no look-around.
 */
export function patternIsSafe(p: string): boolean {
  let variable = 0, inClass = false;
  const groups: { rep: boolean; alt: boolean }[] = [];
  let last: { rep: boolean; alt: boolean } | undefined; // the group just closed, for a repeat that follows it
  const count = (isVariable: boolean) => {
    if (isVariable) variable++;
    if (last && (last.rep || last.alt)) return false;
    if (groups.length) groups[groups.length - 1]!.rep = true;
    last = undefined; return true;
  };
  for (let i = 0; i < p.length; i++) {
    const c = p[i]!;
    if (c === "\\") { const n = p[i + 1]; if (n !== undefined && /[1-9k]/.test(n)) return false; i++; last = undefined; continue; }
    if (inClass) { if (c === "]") inClass = false; continue; }
    if (c === "[") { inClass = true; last = undefined; continue; }
    if (c === "(") {
      if (p[i + 1] === "?") { // (?:  (?=  (?!  (?<=  (?<!  (?<name>
        const k = p[i + 2];
        if (k === ":") i += 2;
        else if (k === "<" && p[i + 3] !== "=" && p[i + 3] !== "!") { const e = p.indexOf(">", i); if (e < 0) return false; i = e; }
        else return false; // look-ahead, look-behind or a modifier group
      }
      groups.push({ rep: false, alt: false }); last = undefined; continue;
    }
    if (c === ")") { const g = groups.pop(); if (!g) return false; if (g.alt) variable++; /* R178-03: a chain of alternation groups is exponential, so each one is a variable repeat in the budget */ last = g; if (groups.length && (g.rep)) groups[groups.length - 1]!.rep = true; continue; }
    if (c === "|") { if (groups.length) groups[groups.length - 1]!.alt = true; last = undefined; continue; }
    if (c === "*" || c === "+") { if (!count(true)) return false; continue; }
    if (c === "?") { if (p[i - 1] === "*" || p[i - 1] === "+" || p[i - 1] === "?" || p[i - 1] === "}") continue; if (!count(true)) return false; continue; } // a lazy marker after a repeat is not another repeat
    if (c === "{") {
      const m = /^\{(\d+)(,(\d*))?\}/.exec(p.slice(i));
      if (!m) { last = undefined; continue; }
      i += m[0].length - 1;
      const fixed = m[2] === undefined || m[3] === m[1]; // {n} and {n,n} match one length
      if (!count(!fixed)) return false;
      continue;
    }
    last = undefined;
  }
  return variable <= 2 && groups.length === 0;
}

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
    if (typeof s.pattern === "string") {
      // R176-02: a JS RegExp backtracks (5.8 s for `^.*.*.*.*.*.*.*.*.*.*X$` on 30 characters) and this runs on the main thread, so a pattern is only evaluated when its
      // shape is safe and the value is short. Anything else is REFUSED (fail closed), never skipped: the server (RE2, linear) is the authority on what it accepts.
      if (value.length > PATTERN_MAX_INPUT) return `${path}: too long to check against its pattern (more than ${PATTERN_MAX_INPUT} characters)`;
      if (!patternIsSafe(s.pattern)) return `${path}: its pattern is too complex to check in the browser, so the value is not accepted here`;
      try { if (!new RegExp(s.pattern, "u").test(value)) return `${path}: does not match ${s.pattern}`; } catch { /* bad pattern: server decides */ }
    }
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
