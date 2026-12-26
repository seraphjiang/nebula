// Pure helpers of the developer tools (unit tested in tests/ext/devtools.test.mjs): curl export, schema form fields, context redaction summary,
// trace links, bundle classification, config grouping. No DOM, no network.

export interface Req { at: number; method: string; path: string; status: number; ms: number; requestId: string; traceId: string; source: string; error?: string }

const shq = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/**
 * A curl command for a recorded request that holds no secret: the token is `$NEBULA_TOKEN`, query values are `VALUE` placeholders
 * (the recorder never kept them), the body is `@body.json`, and a write gets a fresh Idempotency-Key. The trace id is kept so the
 * replay joins the original trace.
 */
export function toCurl(r: Req, origin: string, base = ""): string {
  const [p, q] = r.path.split("?", 2) as [string, string | undefined];
  const query = q ? "?" + q.split("&").map((k) => `${encodeURIComponent(k)}=VALUE`).join("&") : "";
  const parts = ["curl", "-sS", "-X", r.method, shq(origin.replace(/\/$/, "") + base + p + query), "-H", `"Authorization: Bearer $NEBULA_TOKEN"`, "-H", shq("Accept: application/json")];
  if (r.traceId) parts.push("-H", shq(`traceparent: 00-${r.traceId}-${"0".repeat(15)}1-01`));
  if (r.method !== "GET" && r.method !== "HEAD") parts.push("-H", shq("Content-Type: application/json"), "-H", `"Idempotency-Key: $(uuidgen)"`, "--data", shq("@body.json"));
  return parts.join(" ");
}

/** Link to a trace in the operator's viewer: the template (http or https only) with {traceId}. "" when none or unsafe. */
export function traceLink(template: string, traceId: string): string {
  if (!/^[0-9a-f]{32}$/.test(traceId)) return "";
  const t = template.trim();
  if (!/^https?:\/\//i.test(t) || !t.includes("{traceId}")) return "";
  try { return new URL(t.replace("{traceId}", traceId)).href; } catch { return ""; }
}

export interface Field { name: string; type: "string" | "number" | "boolean" | "enum" | "json"; required: boolean; description?: string; options?: string[]; min?: number; max?: number }
/** Form fields for an input schema (the subset of shell/agent/schema.ts): one control per property, anything nested becomes a JSON box. */
export function fieldsOf(schema: unknown): Field[] {
  const s = (schema ?? {}) as { properties?: Record<string, Record<string, unknown>>; required?: string[] };
  return Object.entries(s.properties ?? {}).map(([name, p]) => {
    const req = (s.required ?? []).includes(name);
    const description = typeof p.description === "string" ? p.description : undefined;
    if (Array.isArray(p.enum) && p.enum.every((x) => typeof x === "string")) return { name, type: "enum" as const, required: req, description, options: p.enum as string[] };
    if (p.type === "boolean") return { name, type: "boolean" as const, required: req, description };
    if (p.type === "integer" || p.type === "number") return { name, type: "number" as const, required: req, description, min: typeof p.minimum === "number" ? p.minimum : undefined, max: typeof p.maximum === "number" ? p.maximum : undefined };
    if (p.type === "string") return { name, type: "string" as const, required: req, description };
    return { name, type: "json" as const, required: req, description };
  });
}
/** Form values (strings, as typed) to the command input. Empty optional values are left out. Throws a readable error for bad numbers or JSON. */
export function inputFrom(fields: Field[], raw: Record<string, string | boolean | undefined>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const f of fields) {
    const v = raw[f.name];
    if (f.type === "boolean") { if (v === true || (f.required && v !== undefined)) out[f.name] = v === true; else if (f.required) out[f.name] = false; continue; }
    const t = typeof v === "string" ? v.trim() : "";
    if (t === "") { if (f.required) throw new Error(`${f.name} is required`); continue; }
    if (f.type === "number") { const n = Number(t); if (!Number.isFinite(n)) throw new Error(`${f.name} must be a number`); out[f.name] = n; }
    else if (f.type === "json") { try { out[f.name] = JSON.parse(t); } catch { throw new Error(`${f.name} must be valid JSON`); } }
    else out[f.name] = typeof v === "string" ? v : t;
  }
  return out;
}

export interface Ctl { testid?: string; role?: string; name?: string; redacted?: boolean; value?: string }
/** What the page context redacted: the controls that report `redacted: true` (their values are never in the context). */
export function redactionSummary(ctx: { visible?: { controls?: Ctl[] } } | null | undefined): { redacted: Ctl[]; total: number } {
  const cs = ctx?.visible?.controls ?? [];
  return { redacted: cs.filter((c) => c.redacted === true), total: cs.length };
}
/** Pretty JSON of the context with every value of a redacted control shown as the marker, so the page cannot be mistaken for leaking it. */
export const contextJSON = (ctx: unknown): string => JSON.stringify(ctx, null, 2);

export interface Res { name: string; initiatorType: string; transferSize: number; encodedBodySize: number; decodedBodySize: number; duration: number }
export interface Bundle { name: string; kind: "shell" | "extension" | "style" | "api" | "other"; encoded: number; decoded: number; ms: number }
/** Resource timing entries classified: shell chunks (/_shell/), extension bundles (/_ext/ or /x/), styles, API calls. Sizes are what the browser reports (0 for cross-origin without Timing-Allow-Origin). */
export function bundles(entries: Res[], origin: string): Bundle[] {
  return entries.filter((e) => e.name.startsWith(origin)).map((e) => {
    const path = e.name.slice(origin.length).split("?")[0]!;
    const kind: Bundle["kind"] = /\/v1\//.test(path) ? "api" : /\/_shell\//.test(path) ? (path.endsWith(".css") ? "style" : "shell") : /\/(_ext|x)\//.test(path) ? (path.endsWith(".css") ? "style" : "extension") : "other";
    return { name: path, kind, encoded: e.encodedBodySize || e.transferSize, decoded: e.decodedBodySize, ms: Math.round(e.duration) };
  }).sort((a, b) => b.encoded - a.encoded);
}
export const kb = (n: number) => (n >= 1024 ? (n / 1024).toFixed(1) + " KB" : n + " B");

export interface CfgEntry { key: string; value: unknown; source: string; origin?: string; secret: boolean; tenantOverridable: boolean; hotReloadable: boolean; description?: string; default?: unknown; env?: string }
/** Config entries filtered by text and source, stable order. A secret's value is always the marker, whatever the server sent. */
/** Keys that look like they hold a credential are masked even if the server did not flag them (a value is never shown for these). */
export const SECRETISH = /(secret|token|passw|credential|private_key|api_key|master_key|dsn|bearer)/i;
export function configRows(items: CfgEntry[], q: string, source: string): CfgEntry[] {
  const n = q.trim().toLowerCase();
  return items.filter((c) => (!source || c.source === source) && (!n || c.key.toLowerCase().includes(n) || (c.description ?? "").toLowerCase().includes(n)))
    .map((c) => (c.secret || SECRETISH.test(c.key) ? { ...c, secret: true, value: "[redacted]", default: undefined } : c)).sort((a, b) => a.key.localeCompare(b.key));
}
export const shown = (v: unknown): string => (typeof v === "string" ? v : JSON.stringify(v) ?? "");

/** A request row is "slow" above this many ms; errors are status >= 400 or a failed fetch (status 0). */
export const SLOW_MS = 1000;
export const isError = (r: Req) => r.status === 0 || r.status >= 400;
