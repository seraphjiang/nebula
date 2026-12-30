// Panel queries as language queries (M8.10). A panel stores {datasourceId, language, query}; running it sends the text and the
// variable values apart to POST /v1/query, where the server binds each value for the language (core/server/query/vars.go).
// Nothing here puts a variable value into query text. Pure, no DOM.
import type { PanelQuery, VarValues } from "./panel-model";

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);
const str = (v: unknown): v is string => typeof v === "string";

/** What POST /v1/query takes from a panel query (the rest of the body is the range and the row limit). */
export interface LanguageCall { language: string; text: string; mode?: "range" | "instant"; step?: string; params?: Obj; timeField?: string }

/** The keys a native query of each built-in type may hold and still be exactly a language query. Any other key (a database, a discover mode) is not carried by /v1/query. */
const KNOWN = { ppl: ["type", "query"], sql: ["type", "query", "sql", "params"], promql: ["type", "expr", "step"] } as const;
const onlyKeys = (o: Obj, ks: readonly string[]) => Object.keys(o).every((k) => ks.includes(k) || o[k] === undefined || o[k] === "");

/** The language call a stored panel query means, or undefined when it is not a query in a language the server binds variables for. */
export function languageCall(q: Pick<PanelQuery, "language" | "query">): LanguageCall | undefined {
  const o = q.query;
  if (!isObj(o)) return undefined;
  // the shape of a generic language query: {language, text, mode?, step?, params?, timeField?}
  if (str(o.language) && str(o.text)) {
    const lang = q.language ?? o.language;
    return { language: lang, text: o.text, ...(o.mode === "range" || o.mode === "instant" ? { mode: o.mode } : {}), ...(str(o.step) && o.step ? { step: o.step } : {}), ...(isObj(o.params) ? { params: o.params } : {}), ...(str(o.timeField) && o.timeField ? { timeField: o.timeField } : {}) };
  }
  const want = q.language;
  if (str(o.expr) && (want === undefined || want === "promql") && onlyKeys(o, KNOWN.promql)) {
    return { language: "promql", text: o.expr, mode: o.type === "instant" ? "instant" : "range", ...(str(o.step) && o.step ? { step: o.step } : {}) };
  }
  if (str(o.sql) && (want === undefined || want === "sql") && onlyKeys(o, KNOWN.sql)) {
    return { language: "sql", text: o.sql, ...(isObj(o.params) ? { params: o.params } : {}) };
  }
  if ((o.type === "ppl" || o.type === "sql") && str(o.query) && (want === undefined || want === o.type) && onlyKeys(o, KNOWN.ppl)) return { language: o.type, text: o.query };
  return undefined;
}

/** The language a stored query is in (for saving it on the panel), or undefined. */
export const languageOf = (q: Pick<PanelQuery, "language" | "query">): string | undefined => languageCall(q)?.language;

const REF = /\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)/g;
/** Names of variables the text refers to. */
export function refsIn(text: string, known: readonly string[]): string[] {
  const out = new Set<string>();
  for (const m of text.matchAll(REF)) { const n = (m[1] ?? m[2])!; if (known.includes(n)) out.add(n); }
  return [...out];
}

/** The body of POST /v1/query for one panel query, or an Error to show when it cannot be sent safely. Only the variables the text uses travel. */
export function languageBody(q: PanelQuery, values: VarValues, range: { from: string; to: string }, maxRows: number): Obj | Error {
  const c = languageCall(q);
  if (!c) {
    const used = refsIn(JSON.stringify(q.query) ?? "", Object.keys(values));
    return used.length ? new Error(`This panel uses ${used.map((n) => "$" + n).join(", ")} in a query that is not in a language the server can bind variables for (PPL, SQL or PromQL). Rewrite the query as PPL, SQL or PromQL, or remove the variable.`) : new Error("");
  }
  const vars: Record<string, string | string[]> = {};
  for (const n of refsIn(c.text, Object.keys(values))) vars[n] = values[n]!;
  return {
    datasource: q.datasourceId, language: c.language, text: c.text, timeRange: range, maxRows,
    ...(c.mode ? { mode: c.mode } : {}), ...(c.step ? { step: c.step } : {}), ...(c.params ? { params: c.params } : {}), ...(c.timeField ? { timeField: c.timeField } : {}),
    ...(Object.keys(vars).length ? { vars } : {}),
  };
}
