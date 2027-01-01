// Dashboard model v2 (ADR 0002 section 5): a panel names a visualization type by id (`viz: {type, version, options}`)
// instead of the closed v1 union, runs 1..n queries, and the dashboard carries variables and a `requires` list of the
// type ids it uses. v1 documents are mapped in memory (nothing is rewritten until an explicit save). Pure, no DOM.
import { DASHBOARD_SCHEMA_VERSION, EXPORT_KIND, clampBox, importDashboard, newId, settle, type Dashboard, type Panel } from "./models";
import type { Range } from "./timerange";

export const DASHBOARD_SCHEMA_V2 = 2;
/** G11.3 (ADR 0012): version 3 adds the variable kind `datasource`, the panel `repeat` and a datasource id written as a variable ($name). A document says 3 only when it uses one of them. */
export const DASHBOARD_SCHEMA_V3 = 3;
export const TEMPLATE_POINT = "dashboards.template";

/** The ids v1 panels map to. The pack that owns them (`nebula.viz-basic`, X28.3) lists the same ids; the old names are its aliases. */
export const LEGACY_VIZ: Readonly<Record<string, string>> = {
  timeseries: "nebula.viz.timeseries", table: "nebula.viz.table", stat: "nebula.viz.stat", bar: "nebula.viz.bar", heatmap: "nebula.viz.heatmap",
};
const LEGACY_BACK = Object.fromEntries(Object.entries(LEGACY_VIZ).map(([k, v]) => [v, k]));
/** The v1 name of a type id the built-in renderers still draw (until the pages switch to VizHost at G3), else undefined. */
export const builtinName = (typeId: string): "timeseries" | "table" | "stat" | undefined => {
  const n = LEGACY_BACK[typeId];
  return n === "timeseries" || n === "table" || n === "stat" ? n : undefined;
};

/** `language` (ppl, sql, promql, ...) is what the query is written in; with it the panel runs through POST /v1/query like Explorer and Metrics, and variables are bound by the server.
 *  Panels saved before it existed have none: it is read from the shape of the stored query (panel-query.ts) and written on the next save. */
export interface PanelQuery { ref: string; datasourceId: string; language?: string; query: unknown; maxRows?: number }
export interface PanelViz { type: string; version?: string; options: Record<string, unknown> }
export interface PanelV2 {
  id: string; title: string; description?: string;
  viz: PanelViz;
  queries: PanelQuery[];
  x: number; y: number; w: number; h: number;
  /** When set the panel ignores the dashboard time range. */
  timeRange?: Range;
  /** G11.3 (schemaVersion 3): draw the panel once per selected value of a multi value variable, one under the other. */
  repeat?: PanelRepeat;
}
/** `max` is how many copies at most (default REPEAT_DEFAULT, largest REPEAT_MAX); the page says when it drew fewer than there were values. */
export interface PanelRepeat { variable: string; max?: number }
export const REPEAT_DEFAULT = 12;
export const REPEAT_MAX = 20;
/** The most panels one dashboard draws after repeating (the rest is left out with a note): a dashboard of 200 panels with a repeat must not draw 4,000. */
export const REPEAT_PANELS_MAX = 100;

/** A dashboard variable. `$name` or `${name}` in a query string or in markdown text is replaced by the current value. */
export interface Variable {
  name: string;
  label?: string;
  kind: "custom" | "text" | "query" | "datasource";
  /** A `query` variable takes its choices from the first column of this query (run with the viewer's own rights, no variables inside it). */
  source?: { datasourceId: string; language: string; text: string };
  /** A `datasource` variable (schemaVersion 3) offers the data sources of this type (absent: all); its value is a data source id. */
  dsType?: string;
  /** Choices of a custom variable. */
  options?: string[];
  multi?: boolean;
  /** Value used until someone picks another (comma separated for multi). */
  default: string;
  /** Legacy keys of the importers (informational, never run): the variable's type and query text in the source product. */
  type?: string; query?: string;
}
export interface Requirement { id: string; version?: string }

export interface DashboardV2 {
  id: string; name: string; description?: string; tags?: string[];
  timeRange: Range;
  panels: PanelV2[];
  variables: Variable[];
  /** Type ids the panels use, recomputed on every save: lets an import say which packs to install first. */
  requires: Requirement[];
  schemaVersion: 2 | 3;
  updatedAt: string;
  /** Documented extension keys written by the importers (core/migrate/dashboards): where the dashboard came from and the datasource placeholders. Kept on a round trip. */
  migration?: Record<string, unknown>;
  datasources?: unknown[];
}

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);
export const isV2Panel = (p: unknown): p is PanelV2 => isObj(p) && isObj(p.viz) && typeof (p.viz as Obj).type === "string";

// ---------- v1 to v2 ----------
export function upgradePanel(p: Panel | PanelV2): PanelV2 {
  if (isV2Panel(p)) return { ...p, viz: { ...p.viz, options: isObj(p.viz.options) ? p.viz.options : {} }, queries: Array.isArray(p.queries) ? p.queries : [] };
  const { datasourceId, query, maxRows, viz, ...rest } = p as Panel;
  const type = LEGACY_VIZ[String(viz)] ?? String(viz);
  return { ...rest, viz: { type, options: {} }, queries: [{ ref: "A", datasourceId, query, ...(maxRows !== undefined ? { maxRows } : {}) }] };
}

export const requiresOf = (panels: readonly PanelV2[]): Requirement[] => {
  const seen = new Map<string, Requirement>();
  for (const p of panels) if (!seen.has(p.viz.type)) seen.set(p.viz.type, { id: p.viz.type, ...(p.viz.version ? { version: p.viz.version } : {}) });
  return [...seen.values()].sort((a, b) => a.id.localeCompare(b.id));
};

/** The name a datasource reference ($name or ${name}) of a query names, or undefined when the id is an ordinary data source id. */
const DS_REF = /^\$(?:\{([A-Za-z_][A-Za-z0-9_]{0,30})\}|([A-Za-z_][A-Za-z0-9_]{0,30}))$/;
export const datasourceRef = (id: string): string | undefined => { const m = DS_REF.exec(id); return m ? (m[1] ?? m[2]) : undefined; };

/** True when the dashboard uses something only schemaVersion 3 can say. */
export const usesV3 = (d: { panels: readonly PanelV2[]; variables: readonly Variable[] }): boolean =>
  d.variables.some((v) => v.kind === "datasource") || d.panels.some((p) => !!p.repeat || p.queries.some((q) => typeof q.datasourceId === "string" && q.datasourceId.startsWith("$")));
/** The lowest version that can say this dashboard: a document that uses nothing new stays 2, so an older build still reads it (ADR 0012, G11.3). */
// R184-03: it goes down again once nothing uses a version 3 feature (the rule is the lowest version that can say it, not the highest the document ever had); the Go twin is dashformat.NeededVersion, both read testdata/needed-version.json
export const neededVersion = (d: { schemaVersion?: number; panels: readonly PanelV2[]; variables: readonly Variable[] }): 2 | 3 => (usesV3(d) ? 3 : 2);

export function upgradeDashboard(d: Dashboard | DashboardV2): DashboardV2 {
  const panels = (d.panels as (Panel | PanelV2)[]).map(upgradePanel);
  const v = (d as Partial<DashboardV2>).variables;
  const variables = Array.isArray(v) ? v : [];
  return { ...d, panels, variables, requires: requiresOf(panels), schemaVersion: neededVersion({ schemaVersion: (d as { schemaVersion?: number }).schemaVersion, panels, variables }) };
}

/** Back to the v1 shape, only for what v1 can say (type ids of the three built-ins). Used when exporting for an older Nebula. */
export function downgradeDashboard(d: DashboardV2): { ok: true; dashboard: Dashboard } | { ok: false; unsupported: string[] } {
  const bad = d.panels.filter((p) => !builtinName(p.viz.type)).map((p) => p.viz.type);
  if (bad.length) return { ok: false, unsupported: [...new Set(bad)] };
  const panels: Panel[] = d.panels.map((p) => {
    const { viz, queries, ...rest } = p;
    const q = queries[0];
    return { ...rest, viz: builtinName(viz.type)!, datasourceId: q?.datasourceId ?? "", query: q?.query ?? {}, ...(q?.maxRows !== undefined ? { maxRows: q.maxRows } : {}) } as Panel;
  });
  const { variables: _v, requires: _r, schemaVersion: _s, panels: _p, ...head } = d;
  return { ok: true, dashboard: { ...head, panels } };
}

// ---------- export and import ----------
export function exportDashboardV2(d: DashboardV2): string {
  const out: DashboardV2 = { ...d, requires: requiresOf(d.panels), schemaVersion: neededVersion(d) };
  return JSON.stringify({ kind: EXPORT_KIND, schemaVersion: out.schemaVersion, dashboard: out }, null, 2);
}

export type ImportV2 = { ok: true; dashboard: DashboardV2; requires: Requirement[] } | { ok: false; errors: string[] };

/** Reads a v1 or v2 file. v1 goes through the v1 validator and the in-memory mapper; v2 is validated here. */
export function importDashboardV2(text: string, opts: { freshId?: boolean; now?: string } = {}): ImportV2 {
  let raw: unknown;
  let bad = false;
  // R177-03: the reviver sees every key of the text at any depth, so a prototype key is found before anything is built from the document (a v1 file too)
  try { raw = JSON.parse(text, function (k, v) { if (FORBIDDEN_KEYS.has(k)) bad = true; return v; }); } catch (e) { return { ok: false, errors: ["Not valid JSON: " + (e as Error).message] }; }
  if (bad) return { ok: false, errors: ["The file has a key that is not allowed (__proto__, constructor or prototype)."] };
  if (!isObj(raw)) return { ok: false, errors: ["Expected a JSON object."] };
  const ver = typeof raw.schemaVersion === "number" ? raw.schemaVersion : 0;
  if (ver > DASHBOARD_SCHEMA_V3) return { ok: false, errors: [`This file uses schema version ${ver}; this build understands up to ${DASHBOARD_SCHEMA_V3}. Update Nebula and try again.`] };
  if (ver <= DASHBOARD_SCHEMA_VERSION) {
    const r = importDashboard(text, opts);
    if (!r.ok) return r;
    const dashboard = upgradeDashboard(r.dashboard);
    return { ok: true, dashboard, requires: dashboard.requires };
  }
  if (raw.kind !== undefined && raw.kind !== EXPORT_KIND) return { ok: false, errors: [`Unexpected kind ${JSON.stringify(raw.kind)}; expected ${EXPORT_KIND}.`] };
  const d = isObj(raw.dashboard) ? raw.dashboard : raw;
  if (isObj(raw.dashboard) && typeof d.schemaVersion === "number" && d.schemaVersion !== ver) return { ok: false, errors: [`The file says schema version ${ver} and the dashboard inside it says ${d.schemaVersion}.`] };
  const r = parseV2(d, { ...opts, version: ver });
  return r.ok ? { ok: true, dashboard: r.dashboard, requires: r.dashboard.requires } : r;
}

const VAR_NAME = /^[A-Za-z_][A-Za-z0-9_]{0,30}$/;

// R177-06: a name needs a BASE character: a letter, digit, symbol or punctuation mark that draws something. Invisible marks (U+034F, variation selectors, U+17B4, the Mongolian
// free variation selectors, tag variation selectors), the hangul fillers, the braille blank and the object replacement character do not count, and a lone combining mark has no base.
// The list is the one `cleanPageText` uses (shell/ext/pageframe.ts BLANK_LOOKING) plus U+FFFC and the Go validator's blank set.
const INVISIBLE = /[\u115F\u1160\u17B4\u17B5\u180B-\u180F\u2800\u3164\uFE00-\uFE0F\uFFA0\u034F\uFFFC]|[\u{E0100}-\u{E01EF}]/gu;
const BASE = /[\p{L}\p{N}\p{S}\p{P}]/u;
const isBlankName = (n: string): boolean => !BASE.test(n.replace(INVISIBLE, ""));
/** True when an object, at any depth, has an own key that would reach the prototype chain. */
/** R177-03: a key that reaches the prototype of an object, ANYWHERE in the document at any depth (the Go validator refuses the same names everywhere). Walks without recursion; a document of more than 200,000 values is refused as well (fail closed). */
const FORBIDDEN_KEYS = new Set(["__proto__", "constructor", "prototype"]);
export function hasForbiddenKey(root: unknown): boolean {
  const stack: unknown[] = [root];
  let seen = 0;
  while (stack.length) {
    const v = stack.pop();
    if (v === null || typeof v !== "object") continue;
    if (++seen > 200_000) return true;
    if (Array.isArray(v)) { for (const x of v) stack.push(x); continue; }
    for (const k of Object.keys(v)) { if (FORBIDDEN_KEYS.has(k)) return true; stack.push((v as Record<string, unknown>)[k]); }
  }
  return false;
}
/** Validates a v2 dashboard object (file or template). Collects every problem, never throws. */
export function parseV2(d: Obj, opts: { freshId?: boolean; now?: string; version?: number } = {}): { ok: true; dashboard: DashboardV2 } | { ok: false; errors: string[] } {
  const errors: string[] = [];
  // the version the document says (the envelope's, else its own, else 2): what only version 3 may use is refused below when it says less
  const ver = typeof d.schemaVersion === "number" ? d.schemaVersion : (opts.version ?? 2);
  if (ver !== 2 && ver !== 3) return { ok: false, errors: [`dashboard.schemaVersion must be 2 or 3.`] };
  if (hasForbiddenKey(d)) return { ok: false, errors: ["The dashboard has a key that is not allowed (__proto__, constructor or prototype)."] };
  // R176-03: a name made only of white space or invisible format characters (NBSP, tab, U+200B) is as empty as "" and is refused, as the Go validator does.
  if (typeof d.name !== "string" || isBlankName(d.name)) errors.push("dashboard.name must be a non-empty string.");
  else if ([...d.name.trim()].length > 200) errors.push("dashboard.name is longer than 200 characters.");
  const tr = d.timeRange;
  if (tr !== undefined && !(isObj(tr) && typeof tr.from === "string" && typeof tr.to === "string")) errors.push("dashboard.timeRange must be {from, to} strings.");
  if (d.panels !== undefined && !Array.isArray(d.panels)) errors.push("dashboard.panels must be an array.");
  const panels: PanelV2[] = [];
  const seen = new Set<string>();
  (Array.isArray(d.panels) ? d.panels : []).forEach((p: unknown, i: number) => {
    if (!isObj(p)) { errors.push(`panels[${i}] must be an object.`); return; }
    if (!isV2Panel(p)) { errors.push(`panels[${i}].viz must be {type, options}.`); return; }
    if (!/^[a-z][a-z0-9.:-]{2,80}$/.test(p.viz.type)) errors.push(`panels[${i}].viz.type is not a valid type id.`);
    if (p.viz.options !== undefined && !isObj(p.viz.options)) errors.push(`panels[${i}].viz.options must be an object.`);
    const qs = p.queries as unknown;
    if (qs !== undefined && !Array.isArray(qs)) errors.push(`panels[${i}].queries must be an array.`);
    (Array.isArray(qs) ? qs : []).forEach((q: unknown, j: number) => {
      if (!isObj(q) || typeof q.datasourceId !== "string") { errors.push(`panels[${i}].queries[${j}].datasourceId must be a string.`); return; }
      if (q.datasourceId.startsWith("$")) { // G11.3: a variable reference; the variable is checked once the variables are read
        if (!datasourceRef(q.datasourceId)) errors.push(`panels[${i}].queries[${j}].datasourceId is not a variable reference ($name or \${name}).`);
        else if (ver < 3) errors.push(`panels[${i}].queries[${j}].datasourceId: a variable reference needs schemaVersion 3.`);
      }
    });
    if (p.repeat !== undefined) {
      const r = p.repeat as unknown;
      if (!isObj(r) || typeof r.variable !== "string" || !VAR_NAME.test(r.variable) || Object.keys(r).some((k) => k !== "variable" && k !== "max")
        || (r.max !== undefined && !(Number.isInteger(r.max) && (r.max as number) >= 1 && (r.max as number) <= REPEAT_MAX))) errors.push(`panels[${i}].repeat must be {variable, max?} with max from 1 to ${REPEAT_MAX}.`);
      else if (ver < 3) errors.push(`panels[${i}].repeat needs schemaVersion 3.`);
    }
    for (const k of ["x", "y", "w", "h"] as const) if (p[k] !== undefined && !Number.isFinite(p[k])) errors.push(`panels[${i}].${k} must be a number.`);
    const id = typeof p.id === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(p.id) && !seen.has(p.id) ? p.id : newId("p");
    seen.add(id);
    panels.push(clampBox({ ...({ x: 0, y: 0, w: 6, h: 4, title: "Panel" } as Partial<PanelV2>), ...upgradePanel(p as PanelV2), id }));
  });
  const vars: Variable[] = [];
  (Array.isArray(d.variables) ? d.variables : []).forEach((v: unknown, i: number) => {
    if (!isObj(v) || typeof v.name !== "string" || !VAR_NAME.test(v.name)) { errors.push(`variables[${i}].name must be a letter or underscore followed by letters, digits or underscores.`); return; }
    if (vars.some((x) => x.name === v.name)) { errors.push(`variables[${i}].name "${v.name}" is used twice.`); return; }
    // G11.2: a kind this build does not know is refused, not read as "custom": a document of a newer format would lose its meaning without a word (ADR 0012)
    if (v.kind !== undefined && v.kind !== "custom" && v.kind !== "text" && v.kind !== "query" && v.kind !== "datasource") { errors.push(`variables[${i}].kind is not one of custom, text, query, datasource.`); return; }
    const kind = v.kind === "text" ? "text" : v.kind === "query" ? "query" : v.kind === "datasource" ? "datasource" : "custom";
    if (kind === "datasource") {
      if (ver < 3) { errors.push(`variables[${i}].kind datasource needs schemaVersion 3.`); return; }
      if (v.source !== undefined || v.options !== undefined) { errors.push(`variables[${i}] is a datasource variable: its choices are the data sources, so it has no source and no options.`); return; }
    }
    if (v.dsType !== undefined && (kind !== "datasource" || typeof v.dsType !== "string" || !/^[a-z][a-z0-9_-]{0,40}$/.test(v.dsType))) { errors.push(`variables[${i}].dsType is only for a datasource variable and must be a type id like prometheus.`); return; }
    const src = isObj(v.source) && typeof v.source.datasourceId === "string" && typeof v.source.text === "string" && typeof v.source.language === "string" && /^[a-z][a-z0-9_-]{0,20}$/.test(v.source.language) && [...v.source.text].length <= 4096 /* R176-03: code points, the unit the Go validator and the schema count */
      ? { datasourceId: v.source.datasourceId, language: v.source.language, text: v.source.text } : undefined;
    if (kind === "query" && !src) { errors.push(`variables[${i}] is a query variable and needs source {datasourceId, language, text}.`); return; }
    const options = Array.isArray(v.options) ? v.options.filter((o): o is string => typeof o === "string").slice(0, 200) : undefined;
    vars.push({ name: v.name, ...(typeof v.label === "string" ? { label: v.label } : {}), kind, ...(kind === "query" ? { source: src } : {}), ...(kind === "datasource" && typeof v.dsType === "string" ? { dsType: v.dsType } : {}), ...(kind === "custom" ? { options: options ?? [] } : {}), ...(v.multi === true && kind !== "text" ? { multi: true } : {}), ...(typeof v.type === "string" ? { type: v.type } : {}), ...(typeof v.query === "string" ? { query: v.query } : {}), default: typeof v.default === "string" ? v.default : (options?.[0] ?? "") });
  });
  // G11.3: what a repeat and a datasource reference name must exist and have the right kind
  (Array.isArray(d.panels) ? d.panels : []).forEach((p: unknown, i: number) => {
    if (!isObj(p)) return;
    const r = p.repeat;
    if (isObj(r) && typeof r.variable === "string") {
      const v = vars.find((x) => x.name === r.variable);
      if (!v) errors.push(`panels[${i}].repeat.variable must name a variable of this dashboard.`);
      else if (!v.multi || v.kind === "text") errors.push(`panels[${i}].repeat.variable must name a variable that allows several values.`);
    }
    (Array.isArray(p.queries) ? p.queries : []).forEach((q: unknown, j: number) => {
      const n = isObj(q) && typeof q.datasourceId === "string" ? datasourceRef(q.datasourceId) : undefined;
      if (n !== undefined && vars.find((x) => x.name === n)?.kind !== "datasource") errors.push(`panels[${i}].queries[${j}].datasourceId must name a datasource variable of this dashboard.`);
    });
  });
  if (errors.length) return { ok: false, errors };
  const idOk = typeof d.id === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$/.test(d.id);
  const settled = settle(panels);
  return { ok: true, dashboard: {
    id: !opts.freshId && idOk ? (d.id as string) : newId(String(d.name)),
    name: String(d.name).trim(),
    description: typeof d.description === "string" ? d.description : undefined,
    tags: Array.isArray(d.tags) ? d.tags.filter((t): t is string => typeof t === "string") : undefined,
    timeRange: isObj(tr) ? { from: String(tr.from), to: String(tr.to) } : { from: "now-1h", to: "now" },
    panels: settled, variables: vars, requires: requiresOf(settled), schemaVersion: ver,
    updatedAt: opts.now ?? new Date().toISOString(),
    // G11.2: the two documented extension keys of the importers survive a round trip (where it came from, which placeholders were bound)
    ...(isObj(d.migration) ? { migration: d.migration } : {}), ...(Array.isArray(d.datasources) ? { datasources: d.datasources } : {}),
  } };
}

// ---------- variables ----------
export type VarValues = Record<string, string | string[]>;

const splitMulti = (s: string) => s.split(",").map((x) => x.trim()).filter(Boolean);

/** Current values: the saved defaults overlaid with what the person picked (from the URL or the toolbar). Unknown names are dropped. */
export function resolveVariables(vars: readonly Variable[], picked: Readonly<Record<string, string>> = {}): VarValues {
  const out: VarValues = {};
  for (const v of vars) {
    const raw = Object.prototype.hasOwnProperty.call(picked, v.name) ? picked[v.name]! : v.default;
    out[v.name] = v.multi ? splitMulti(raw) : raw;
  }
  return out;
}

const REF = /\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)/g;

/** Replace `$name` / `${name}` in a string. Several values join with a comma. Unknown names stay as written (a PromQL `$__rate_interval` is not ours). */
export function interpolate(text: string, values: VarValues): string {
  return text.replace(REF, (m, a: string | undefined, b: string | undefined) => {
    const k = (a ?? b)!;
    if (!Object.prototype.hasOwnProperty.call(values, k)) return m;
    const v = values[k]!;
    return Array.isArray(v) ? v.join(",") : v;
  });
}

/** Deep copy of a query (any JSON) with every string interpolated. Keys are never touched. */
export function interpolateDeep<T>(value: T, values: VarValues): T {
  if (typeof value === "string") return interpolate(value, values) as unknown as T;
  if (Array.isArray(value)) return value.map((v) => interpolateDeep(v, values)) as unknown as T;
  if (isObj(value)) return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, interpolateDeep(v, values)])) as T;
  return value;
}

/** Names a panel reads, so the toolbar can say which variables a panel follows and reload only those. */
export function variablesUsed(value: unknown, names: readonly string[]): string[] {
  const text = JSON.stringify(value) ?? "";
  return names.filter((n) => new RegExp("\\$\\{" + n + "\\}|\\$" + n + "(?![A-Za-z0-9_])").test(text));
}

// ---------- datasource variables and repeat (G11.3, schemaVersion 3) ----------
/** The data source id a query runs on once the variables are filled in: `$ds` or `${ds}` becomes the variable's value (the first one when it holds several); any other id is itself. */
export function resolveDatasource(id: string, values: VarValues): string {
  const n = datasourceRef(id);
  if (n === undefined || !Object.prototype.hasOwnProperty.call(values, n)) return id;
  const v = values[n]!;
  return Array.isArray(v) ? (v[0] ?? "") : v;
}
/** The panel with its data source references filled in. A panel that names no variable is returned as it is. */
export function bindDatasources(p: PanelV2, values: VarValues): PanelV2 {
  if (!p.queries.some((q) => q.datasourceId.startsWith("$"))) return p;
  return { ...p, queries: p.queries.map((q) => (q.datasourceId.startsWith("$") ? { ...q, datasourceId: resolveDatasource(q.datasourceId, values) } : q)) };
}

/** What the data source choices of a datasource variable are: the sources of its type (all when it has none), by name. */
export function datasourceChoices<T extends { id: string; name: string; type: string }>(v: Pick<Variable, "dsType">, list: readonly T[]): T[] {
  return list.filter((d) => !v.dsType || d.type === v.dsType).sort((a, b) => a.name.localeCompare(b.name));
}

export interface RepeatNote { panel: string; title: string; variable: string; shown: number; values: number; reason: "max" | "dashboard" | "none" }
export interface Expanded { panels: PanelV2[]; /** Values of the variables that differ for a copy: the copy's own value of the repeated variable. */ own: Record<string, VarValues>; notes: RepeatNote[] }

/** The plain sentence for a note (shown above the grid; never a type id or a key name). */
export function repeatNoteText(n: RepeatNote): string {
  if (n.reason === "none") return `${n.title} repeats for each value of ${n.variable}, which has no value now, so it is drawn once.`;
  if (n.reason === "dashboard") return `${n.title} shows ${n.shown} of ${n.values} values of ${n.variable}: a dashboard draws at most ${REPEAT_PANELS_MAX} panels${n.shown === 1 ? ", so only the first value is drawn" : ""}.`;
  return `${n.title} shows ${n.shown} of ${n.values} values of ${n.variable}: a repeat draws at most ${n.shown}. Pick fewer values to see the rest.`;
}

/**
 * Draws each repeating panel once per selected value of its variable, one under the other (the width and height of the panel, the same column), and moves what
 * is below down by the height added. Bounded: at most `max` copies of a panel (default REPEAT_DEFAULT, largest REPEAT_MAX) and REPEAT_PANELS_MAX panels in all; what is
 * left out is said in `notes`. A copy has the id `<panel id>~<value>` and its own value of the variable in `own`, so a query reads `$name` as that single value and a
 * `$name` data source as that source. A title that does not mention the variable gets the value (or its label) added. Pure: the same dashboard and values give the same copies.
 */
/** X25.p38-2: a panel that repeats is drawn once while editing; it reads its first value of the repeating variable, as each copy reads one, so a quoted use of the variable is not a false error. */
export function editOwn(panels: readonly PanelV2[], values: VarValues): Record<string, VarValues> {
  const own: Record<string, VarValues> = {};
  for (const p of panels) {
    if (!p.repeat) continue;
    const v = values[p.repeat.variable];
    const first = (Array.isArray(v) ? v : v === undefined ? [] : [v]).find((x) => x !== "");
    if (first !== undefined) own[p.id] = { ...values, [p.repeat.variable]: first };
  }
  return own;
}

export function expandRepeats(panels: readonly PanelV2[], variables: readonly Variable[], values: VarValues, labels: Readonly<Record<string, Readonly<Record<string, string>>>> = {}): Expanded {
  const notes: RepeatNote[] = [];
  const own: Record<string, VarValues> = {};
  if (!panels.some((p) => p.repeat)) return { panels: panels.slice(), own, notes };
  const order = panels.map((p, i) => ({ p, i })).sort((a, b) => a.p.y - b.p.y || a.p.x - b.p.x || a.i - b.i);
  const valuesOf = (p: PanelV2): string[] => {
    const v = p.repeat ? values[p.repeat.variable] : undefined;
    const list = v === undefined ? [] : Array.isArray(v) ? v : [v];
    return [...new Set(list.filter((x) => x !== ""))];
  };
  // how many copies each repeating panel gets: its own cap first, then what is left of the dashboard's budget (panels drawn once count first)
  let budget = REPEAT_PANELS_MAX - panels.filter((p) => !p.repeat).length;
  const count = new Map<string, number>();
  for (const { p } of order) {
    if (!p.repeat) continue;
    const vs = valuesOf(p);
    const cap = Math.min(p.repeat.max ?? REPEAT_DEFAULT, REPEAT_MAX);
    const want = Math.min(vs.length, cap);
    const n = vs.length === 0 ? 1 : Math.max(1, Math.min(want, budget)); // R184-03: a repeating panel is always drawn at least once, even when the plain panels already fill the budget
    budget -= n;
    count.set(p.id, n);
    if (vs.length === 0) notes.push({ panel: p.id, title: p.title, variable: "$" + p.repeat.variable, shown: 1, values: 0, reason: "none" });
    else if (n < vs.length) notes.push({ panel: p.id, title: p.title, variable: "$" + p.repeat.variable, shown: n, values: vs.length, reason: n < want ? "dashboard" : "max" });
  }
  const added = (p: PanelV2) => Math.max(0, (count.get(p.id) ?? 1) - 1) * p.h;
  const out: PanelV2[] = [];
  for (const { p } of order) {
    const shift = panels.reduce((sum, r) => (r.repeat && r !== p && p.y >= r.y + r.h ? sum + added(r) : sum), 0);
    if (!p.repeat) { out.push(shift ? { ...p, y: p.y + shift } : p); continue; }
    const vs = valuesOf(p), n = count.get(p.id) ?? 0;
    if (vs.length === 0) { out.push(shift ? { ...p, y: p.y + shift } : p); continue; }
    const name = p.repeat.variable;
    const mentions = variablesUsed([p.title], [name]).length > 0;
    for (let k = 0; k < n; k++) {
      const value = vs[k]!;
      const mine: VarValues = { ...values, [name]: value };
      const label = labels[name]?.[value] ?? value;
      const id = `${p.id}~${value}`;
      out.push({ ...p, id, title: mentions ? interpolate(p.title, { ...mine, [name]: label }) : `${p.title} · ${label}`, y: p.y + shift + k * p.h });
      own[id] = mine;
    }
  }
  void variables;
  return { panels: out, own, notes };
}

// ---------- missing types ----------
export type TypeStatus = "ok" | "upgrade" | "incompatible" | "disabled" | "blocked" | "missing";
export interface Needed { type: string; status: Exclude<TypeStatus, "ok" | "upgrade">; panels: string[] }

/** Panels whose type cannot draw, grouped by type, for the dashboard banner ("2 panels need Sankey"). `status` answers from the registry. */
export function neededTypes(panels: readonly PanelV2[], status: (type: string, version?: string) => TypeStatus): Needed[] {
  const by = new Map<string, Needed>();
  for (const p of panels) {
    const s = status(p.viz.type, p.viz.version);
    if (s === "ok" || s === "upgrade") continue;
    const e = by.get(p.viz.type) ?? { type: p.viz.type, status: s, panels: [] };
    e.panels.push(p.id);
    by.set(p.viz.type, e);
  }
  return [...by.values()].sort((a, b) => a.type.localeCompare(b.type));
}

// ---------- dashboards.template point (id dashboards.template, version 1.0.0) ----------
export interface TemplateContribution {
  id: string; title: string; description?: string;
  /** Visualization type ids the template uses; the empty state offers Install for the ones that are not available. */
  requires: string[];
  /** Kinds of data it fits, free text ids such as "otel-traces", "otel-logs", "otel-metrics". */
  datasetKinds: string[];
  /** Path of the template JSON inside the contributing extension (informational; the contributor delivers it through the implementation). */
  path: string;
}
/** Whether a template can be turned into a dashboard now. When not, `reason` says why in one sentence and `action` offers the way out (a route in this app). */
export interface TemplateReadiness { ready: boolean; reason?: string; action?: TemplateAction }
/** The way out of a not ready template. `route` is the fallback page. With `install` the Dashboards page offers the install in a dialog and returns to the template:
 *  `sources` are the data sources of the type the template needs (the first is preselected), `run(sourceId)` resolves when the data is there and rejects with a sentence otherwise. */
export interface TemplateAction { label: string; route: string; install?: { what: string; sources: { id: string; name: string }[]; run(sourceId: string): Promise<void> } }
/** What the contributor attaches with `ctx.points.contribute("dashboards.template", id, impl)`.
 *  `load` returns the template file; it is also used for the preview, so it must work before the data exists (data source names stay symbolic, the page never creates from a not ready template).
 *  `ready` (optional, additive) tells whether the data the template queries is there; without it a template is always ready. */
export interface TemplateImpl { load(): Promise<unknown>; ready?(): Promise<TemplateReadiness> }

export const TEMPLATE_POINT_SCHEMA = {
  type: "object", required: ["id", "title", "requires", "datasetKinds", "path"], additionalProperties: false,
  properties: {
    id: { type: "string", pattern: "^[a-z][a-z0-9-]{0,40}$" },
    title: { type: "string", minLength: 1, maxLength: 60 },
    description: { type: "string", maxLength: 240 },
    requires: { type: "array", maxItems: 20, items: { type: "string", pattern: "^[a-z][a-z0-9.-]{2,80}$" } },
    datasetKinds: { type: "array", maxItems: 10, items: { type: "string", pattern: "^[a-z][a-z0-9-]{0,40}$" } },
    path: { type: "string", pattern: "^[A-Za-z0-9][A-Za-z0-9/_.-]{0,120}$" },
  },
} as const;

/** A template file becomes a new dashboard with fresh ids; its own panel positions are kept. Returns errors when the file is not a v1 or v2 dashboard. */
export function fromTemplate(file: unknown, now = new Date().toISOString()): ImportV2 {
  const text = JSON.stringify(file);
  if (text === undefined) return { ok: false, errors: ["The template is empty."] };
  const doc = isObj(file) && isObj(file.dashboard) ? file : { schemaVersion: isObj(file) && typeof file.schemaVersion === "number" ? file.schemaVersion : DASHBOARD_SCHEMA_V2, dashboard: file };
  return importDashboardV2(JSON.stringify(doc), { freshId: true, now });
}
