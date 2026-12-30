import { rateLimited } from "../../../_shared/src/plain";
// The Workflows page model: the 15 built-in step kinds and their fields, editing the definition as plain data (immutable helpers addressed by a
// path), the plain-words text for the server's rule codes (WF001 to WF026), run and step states, the start form, and the "who can run it" text.
// Pure: no DOM, no network. The server stays the judge of every rule; this only helps a person write a definition and read what came back.

export type Json = Record<string, unknown>;
export type Path = (string | number)[];
export type Def = Json;

// ---------- step kinds ----------

export type FieldKind = "text" | "area" | "int" | "select" | "list" | "args" | "lines" | "bool";
export interface Field { key: string; label: string; kind: FieldKind; options?: string[]; hint?: string; required?: boolean; datalist?: "datasources" | "languages"; wide?: boolean }
export interface Kind { type: string; label: string; what: string; fields: Field[]; container?: "steps" | "branches" | "cases" }

const ARGS_HINT = "Optional settings as JSON, for example {\"range\": \"1h\"}.";
const RESOURCE = (label: string, hint: string): Field => ({ key: "resource", label, kind: "text", required: true, hint });

export const KINDS: Kind[] = [
  { type: "query", label: "Query", what: "Ask a data source a question and keep the rows.", fields: [
    { key: "datasource", label: "Data source", kind: "text", required: true, datalist: "datasources", hint: "Where the query runs." },
    { key: "language", label: "Query language", kind: "text", required: true, datalist: "languages" },
    { key: "query", label: "Query text", kind: "area", required: true, wide: true, hint: "Use ${params.name} for a parameter. A text parameter used here must list its allowed values (see Parameters)." },
    { key: "from", label: "From", kind: "text", hint: "For example now-1h." }, { key: "to", label: "To", kind: "text", hint: "For example now." },
    { key: "maxRows", label: "Most rows", kind: "int" }, { key: "cache", label: "Cache", kind: "select", options: ["use", "bypass"] },
  ] },
  { type: "transform", label: "Reshape rows", what: "Combine, filter, sort or otherwise reshape rows already in the run.", fields: [
    { key: "input", label: "Input", kind: "lines", required: true, wide: true, hint: "One value per line, for example ${steps.q1.output}. Several lines are combined." },
    { key: "op", label: "Operation", kind: "select", required: true, options: ["union", "join", "project", "filter", "aggregate", "sort", "limit", "rename", "derive"] },
    { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT },
  ] },
  { type: "write", label: "Write", what: "Save rows to an index or a dataset.", fields: [
    { key: "target.kind", label: "Target type", kind: "select", required: true, options: ["index", "dataset"] },
    { key: "target.datasource", label: "Target data source", kind: "text", datalist: "datasources" },
    { key: "target.name", label: "Target name", kind: "text", required: true, hint: "Lowercase letters, digits, . _ - only." },
    { key: "input", label: "Rows to write", kind: "text", required: true, hint: "For example ${steps.merge.output}." },
    { key: "mode", label: "How to write", kind: "select", options: ["append", "upsert", "replace"] },
    { key: "key", label: "Key columns (upsert)", kind: "list", hint: "Comma separated column names." },
    { key: "idempotencyKey", label: "Repeat-safe key", kind: "text", required: true, hint: "Makes a retry write once. Include ${run.id}, for example ${run.id}-save." },
    { key: "maxRows", label: "Most rows", kind: "int" },
  ] },
  { type: "visualization.refresh", label: "Refresh a visualization", what: "Rebuild a saved visualization.", fields: [RESOURCE("Visualization id", "The id of the visualization."), { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT }] },
  { type: "metric.refresh", label: "Refresh a metric", what: "Recompute a saved metric.", fields: [RESOURCE("Metric id", "The id of the metric."), { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT }] },
  { type: "dashboard.refresh", label: "Refresh a dashboard", what: "Refresh a dashboard so it shows fresh data.", fields: [RESOURCE("Dashboard id", "The id of the dashboard."), { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT }] },
  { type: "report.render", label: "Render a report", what: "Render a report and store the result.", fields: [RESOURCE("Report id", "The id of the report."), { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT }] },
  { type: "workflow.call", label: "Run another workflow", what: "Start another workflow as part of this one.", fields: [
    { key: "workflow", label: "Workflow id", kind: "text", required: true }, { key: "wait", label: "Wait for it to finish", kind: "bool" }, { key: "args", label: "Parameters", kind: "args", wide: true, hint: "Parameters for the other workflow as JSON." },
  ] },
  { type: "action.call", label: "Call an extension action", what: "Use an action an extension offers, the same as the command palette.", fields: [
    { key: "extension", label: "Extension id", kind: "text", required: true }, { key: "action", label: "Action", kind: "text", required: true }, { key: "args", label: "Settings", kind: "args", wide: true, hint: ARGS_HINT },
  ] },
  { type: "sequence", label: "Group in order", what: "Steps that run one after another.", container: "steps", fields: [] },
  { type: "parallel", label: "Run side by side", what: "Branches that run at the same time.", container: "branches", fields: [
    { key: "join", label: "Finish when", kind: "select", options: ["all", "any"], hint: "all: every branch is done. any: the first one is done and the rest stop." },
    { key: "onBranchError", label: "If a branch fails", kind: "select", options: ["failFast", "collect"] }, { key: "maxConcurrency", label: "At most at once", kind: "int" },
  ] },
  { type: "loop", label: "Repeat for each item", what: "Run steps once for every item in a list.", container: "steps", fields: [
    { key: "forEach", label: "List to go through", kind: "text", required: true, hint: "For example ${params.services}." },
    { key: "as", label: "Name of one item", kind: "text", required: true, hint: "Letters and digits, for example svc." },
    { key: "maxIterations", label: "Most repeats", kind: "int", required: true, hint: "1 to 1000. A longer list stops the run rather than being cut." }, { key: "maxConcurrency", label: "At most at once", kind: "int" },
  ] },
  { type: "decision", label: "Decide", what: "Run the first group of steps whose condition is true.", container: "cases", fields: [] },
  { type: "wait", label: "Wait", what: "Pause for a short time.", fields: [{ key: "durationMs", label: "Wait (milliseconds)", kind: "int", required: true, hint: "100 to 300000." }] },
  { type: "fail", label: "Stop with a message", what: "End the run as failed with your message, for example when a check does not hold.", fields: [{ key: "message", label: "Message", kind: "text", required: true, wide: true }] },
];
export const KIND_BY_TYPE: Record<string, Kind> = Object.fromEntries(KINDS.map((k) => [k.type, k]));
export const kindLabel = (t: unknown) => KIND_BY_TYPE[String(t)]?.label ?? String(t ?? "step");

/** Settings every step has. */
export const COMMON_FIELDS: Field[] = [
  { key: "title", label: "Title (optional)", kind: "text", wide: true },
  { key: "timeoutMs", label: "Time limit (milliseconds)", kind: "int", hint: "Per attempt. Leave empty for the workflow's default." },
  { key: "onError", label: "If this step fails", kind: "select", options: ["fail", "continue"], hint: "fail: the run stops. continue: later steps can check its status." },
  { key: "retry.attempts", label: "Tries (2 to 10)", kind: "int", hint: "Leave empty for no retry." },
];

// ---------- reading and writing the definition ----------

export const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;
export const keyOf = (p: Path) => p.join("/");

export function getAt(root: unknown, path: Path): unknown {
  let cur: unknown = root;
  for (const k of path) { if (cur === null || typeof cur !== "object") return undefined; cur = (cur as Record<string | number, unknown>)[k]; }
  return cur;
}

/** Copy the definition, set (or with undefined, delete) the value at a path, creating objects on the way. */
export function setAt(def: Def, path: Path, value: unknown): Def {
  const out = clone(def);
  let cur = out as Record<string | number, unknown>;
  path.forEach((k, i) => {
    if (i === path.length - 1) { if (value === undefined) { if (Array.isArray(cur)) cur.splice(Number(k), 1); else delete cur[k]; } else cur[k] = value; return; }
    if (cur[k] === null || typeof cur[k] !== "object") cur[k] = typeof path[i + 1] === "number" ? [] : {};
    cur = cur[k] as Record<string | number, unknown>;
  });
  return out;
}

/** Set one field of a step, "retry.attempts" style. Empty values remove the member (and an emptied retry or target object goes with it). */
export function setField(def: Def, stepPath: Path, key: string, value: unknown): Def {
  const parts = key.split(".");
  const empty = value === undefined || value === "" || (Array.isArray(value) && !value.length);
  let out = setAt(def, [...stepPath, ...parts], empty ? undefined : value);
  if (parts.length > 1) { const holder = getAt(out, [...stepPath, parts[0]]); if (holder && typeof holder === "object" && !Object.keys(holder).length) out = setAt(out, [...stepPath, parts[0]], undefined); }
  return out;
}
export const getField = (def: Def, stepPath: Path, key: string) => getAt(def, [...stepPath, ...key.split(".")]);

export interface Slot { path: Path; label: string; kind: "steps" | "branch" | "case" | "otherwise"; removable?: boolean }
/** The lists of steps inside a step: a group and a loop have one, a parallel has one per branch, a decision one per case and an otherwise. */
export function slotsOf(step: Json, at: Path): Slot[] {
  const t = String(step.type);
  if (t === "sequence" || t === "loop") return [{ path: [...at, "steps"], label: "Steps", kind: "steps" }];
  if (t === "parallel") return ((step.branches as Json[] | undefined) ?? []).map((b, i) => ({ path: [...at, "branches", i, "steps"], label: `Branch ${String(b.id ?? i + 1)}`, kind: "branch" as const, removable: true }));
  if (t === "decision") {
    const cases = ((step.cases as Json[] | undefined) ?? []).map((c, i) => ({ path: [...at, "cases", i, "steps"], label: `When ${String(c.when || "(condition)")}`, kind: "case" as const, removable: true }));
    return [...cases, { path: [...at, "otherwise"], label: "Otherwise", kind: "otherwise" as const }];
  }
  return [];
}

export interface Row { path: Path; step: Json; depth: number }
/** Every step in reading order, with its path and depth. */
export function walk(def: Def): Row[] {
  const out: Row[] = [];
  const list = (arr: unknown, at: Path, depth: number) => {
    if (!Array.isArray(arr)) return;
    arr.forEach((s, i) => {
      if (!s || typeof s !== "object") return;
      const p = [...at, i]; out.push({ path: p, step: s as Json, depth });
      for (const sl of slotsOf(s as Json, p)) list(getAt(def, sl.path), sl.path, depth + 1);
    });
  };
  list(def.steps, ["steps"], 0);
  return out;
}
export const countSteps = (def: Def) => walk(def).length;

export function allIds(def: Def): Set<string> {
  const ids = new Set<string>();
  for (const r of walk(def)) { ids.add(String(r.step.id)); if (r.step.type === "parallel") for (const b of (r.step.branches as Json[] | undefined) ?? []) ids.add(String(b.id)); }
  return ids;
}
export function freshId(def: Def, base: string): string {
  const b = base.replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "") || "step";
  const ids = allIds(def);
  for (let n = 1; ; n++) { const id = `${b}-${n}`; if (!ids.has(id)) return id; }
}

/** A new step of a kind, with the members the schema asks for already present (empty), so a person sees what to fill in. */
export function newStep(def: Def, type: string): Json {
  const id = freshId(def, type.split(".")[0]);
  switch (type) {
    case "query": return { id, type, datasource: "", language: "promql", query: "" };
    case "transform": return { id, type, input: "", op: "union" };
    case "write": return { id, type, target: { kind: "index", name: "" }, input: "", idempotencyKey: "${run.id}-" + id };
    case "workflow.call": return { id, type, workflow: "" };
    case "action.call": return { id, type, extension: "", action: "" };
    case "sequence": return { id, type, steps: [newLeaf(def, id)] };
    case "parallel": return { id, type, branches: [{ id: id + "-a", steps: [newLeaf(def, id + "-a")] }, { id: id + "-b", steps: [newLeaf(def, id + "-b")] }] };
    case "loop": return { id, type, forEach: "", as: "item", maxIterations: 100, steps: [newLeaf(def, id)] };
    case "decision": return { id, type, cases: [{ when: "", steps: [newLeaf(def, id)] }] };
    case "wait": return { id, type, durationMs: 1000 };
    case "fail": return { id, type, message: "" };
    default: return { id, type, resource: "" };
  }
}
// a placeholder step so a new group is valid in shape (groups need at least one step)
const newLeaf = (def: Def, near: string): Json => ({ id: freshId(def, "wait-" + near.slice(0, 30)), type: "wait", durationMs: 1000 });

export function insertStep(def: Def, list: Path, index: number, step: Json): Def {
  const out = clone(def);
  let arr = getAt(out, list) as Json[] | undefined;
  if (!Array.isArray(arr)) { out2(out, list, (arr = [])); }
  (arr as Json[]).splice(Math.max(0, Math.min(index, (arr as Json[]).length)), 0, step);
  return out;
}
function out2(def: Def, path: Path, v: unknown) { let cur = def as Record<string | number, unknown>; path.forEach((k, i) => { if (i === path.length - 1) cur[k] = v; else cur = cur[k] as Record<string | number, unknown>; }); }

export function removeStep(def: Def, path: Path): Def { return setAt(def, path, undefined); }
/** Move a step up (-1) or down (+1) within its own list. Returns the new definition and the new path (unchanged when it cannot move). */
export function moveStep(def: Def, path: Path, delta: -1 | 1): { def: Def; path: Path } {
  const list = path.slice(0, -1), i = Number(path[path.length - 1]), arr = getAt(def, list) as unknown[] | undefined;
  const j = i + delta;
  if (!Array.isArray(arr) || j < 0 || j >= arr.length) return { def, path };
  const out = clone(def), a = getAt(out, list) as unknown[];
  [a[i], a[j]] = [a[j], a[i]];
  return { def: out, path: [...list, j] };
}

export const stepName = (s: Json) => `${s.title ? String(s.title) : kindLabel(s.type)} (${String(s.id ?? "no id")})`;

/** A short line under a step in the outline: what it points at. */
export function stepSummary(s: Json): string {
  switch (s.type) {
    case "query": return [s.datasource, s.language].filter(Boolean).join(" ") || "choose a data source";
    case "transform": return String(s.op ?? "");
    case "write": { const t = (s.target ?? {}) as Json; return t.name ? `${String(t.kind)} ${String(t.name)}` : "choose a target"; }
    case "workflow.call": return String(s.workflow ?? "");
    case "action.call": return [s.extension, s.action].filter(Boolean).join(" ");
    case "loop": return `for each ${String(s.as ?? "item")}`;
    case "wait": return `${String(s.durationMs ?? "")} ms`;
    case "fail": return String(s.message ?? "");
    case "parallel": { const n = ((s.branches as unknown[]) ?? []).length; return `${n} ${n === 1 ? "branch" : "branches"}`; }
    case "decision": { const n = ((s.cases as unknown[]) ?? []).length; return `${n} ${n === 1 ? "case" : "cases"}`; }
    default: return s.resource ? String(s.resource) : "";
  }
}

// ---------- field values <-> text ----------

export function readField(def: Def, stepPath: Path, f: Field): string | boolean {
  const v = getField(def, stepPath, f.key);
  if (f.kind === "bool") return v === true;
  if (v === undefined || v === null) return "";
  if (f.kind === "list") return Array.isArray(v) ? v.join(", ") : String(v);
  if (f.kind === "lines") return Array.isArray(v) ? v.join("\n") : String(v);
  if (f.kind === "args") return typeof v === "string" ? v : JSON.stringify(v, null, 2);
  return String(v);
}

export interface Parsed { ok: true; value: unknown }
export interface Bad { ok: false; text: string }
/** Text typed in a field to the value stored in the definition. A number field with letters, or JSON that does not parse, is a plain refusal. */
export function parseField(f: Field, text: string | boolean): Parsed | Bad {
  if (f.kind === "bool") return { ok: true, value: text === true ? true : undefined };
  const t = String(text);
  if (f.kind === "int") {
    if (!t.trim()) return { ok: true, value: undefined };
    const n = Number(t);
    return Number.isInteger(n) ? { ok: true, value: n } : { ok: false, text: "Use a whole number." };
  }
  if (f.kind === "list") return { ok: true, value: t.split(",").map((x) => x.trim()).filter(Boolean) };
  if (f.kind === "lines") { const l = t.split("\n").map((x) => x.trim()).filter(Boolean); return { ok: true, value: l.length > 1 ? l : (l[0] ?? "") }; }
  if (f.kind === "args") {
    if (!t.trim()) return { ok: true, value: undefined };
    try { const v = JSON.parse(t); return v && typeof v === "object" && !Array.isArray(v) ? { ok: true, value: v } : { ok: false, text: "Settings are a JSON object, like {\"name\": \"value\"}." }; } catch { return { ok: false, text: "This is not valid JSON yet. Check the quotes and commas." }; }
  }
  return { ok: true, value: t };
}

// ---------- parameters ----------

export const PARAM_TYPES = ["string", "number", "integer", "boolean", "duration", "string[]", "object"] as const;
export interface ParamRow { name: string; p: Json }
export const paramRows = (def: Def): ParamRow[] => Object.entries((def.params as Record<string, Json> | undefined) ?? {}).map(([name, p]) => ({ name, p: p ?? {} }));
export const enumText = (p: Json) => (Array.isArray(p.enum) ? p.enum.join(", ") : "");
export function parseEnum(t: string, type: string): unknown[] | undefined {
  const l = t.split(",").map((x) => x.trim()).filter(Boolean);
  if (!l.length) return undefined;
  return type === "number" || type === "integer" ? l.map(Number).filter((n) => Number.isFinite(n)) : l;
}

// ---------- problems from POST /v1/workflows/validate, in plain words ----------

export interface Problem { code: string; path: string; message: string }
export interface Plain { code: string; text: string; detail: string; path: string; step: Path | null; field: string }

const WHY: Record<string, string> = {
  WF001: "The workflow is incomplete or not in the expected shape.",
  WF002: "A setting is not one Nebula knows. Check the spelling, or remove it.",
  WF003: "Only workflow format 1 is supported.",
  WF004: "The id must start with a lowercase letter and use only lowercase letters, digits and hyphens (up to 64 characters).",
  WF005: "The title must have 1 to 100 characters and no markup characters such as < or >.",
  WF006: "Every step needs its own id: lowercase letters, digits, - and _, starting with a letter.",
  WF007: "This is not a kind of step Nebula knows, or its settings do not fit the kind.",
  WF008: "This uses a parameter that is not declared. Add it under Parameters.",
  WF009: "A loop needs a most-repeats number from 1 to 1000.",
  WF010: "Run side by side needs 2 to 16 branches.",
  WF011: "The retry settings are out of range: 2 to 10 tries.",
  WF012: "A time limit is out of range, or longer than the whole workflow's time limit.",
  WF013: "Steps are nested too deeply (at most 6 levels). Flatten some groups.",
  WF014: "There are too many steps (at most 300 in total).",
  WF015: "A scheduled workflow cannot run as whoever happens to be signed in. Run it as a service identity or with a stored approval from its creator.",
  WF016: "Choose who the workflow runs as: the person who starts it, its creator through a stored approval (name it), or a service identity (name it).",
  WF017: "This looks like a password or key. Secrets never belong in a workflow; remove it.",
  WF018: "A write needs key columns for upsert, and every retried write needs a repeat-safe key.",
  WF019: "Web addresses do not belong in a workflow. Name a data source instead; its address is set by your administrator.",
  WF020: "An expression or query text is not valid.",
  WF021: "This uses the result of a step that has not finished at this point, or that sits in another branch.",
  WF022: "Workflows call each other in a loop, or too many levels deep (at most 3).",
  WF023: "A workflow that answers at once can run for at most 60 seconds. Shorten it, or allow it to run in the background.",
  WF024: "The memory limit must be between 16 and 4096 MB.",
  WF025: "An assistant may not start a workflow that writes or runs as a stored identity without asking first.",
  WF026: "A trigger is listed twice, or a schedule runs more often than once a minute.",
};

const unquote = (p: string) => p.split("/").filter(Boolean);
/** The longest prefix of a pointer such as /steps/2/branches/0/steps/1/query that is a step, and what follows it. */
export function locate(def: Def, pointer: string): { step: Path | null; field: string } {
  const seg = unquote(pointer).map((s) => (/^\d+$/.test(s) ? Number(s) : s));
  let best: Path | null = null, at = -1;
  for (let n = 1; n <= seg.length; n++) {
    const prefix = seg.slice(0, n), v = getAt(def, prefix);
    if (prefix[0] === "steps" && v && typeof v === "object" && "type" in (v as Json)) { best = prefix; at = n; }
  }
  return { step: best, field: at >= 0 ? seg.slice(at).join(".") : seg.join(".") };
}

/** A person for display: "you" for the signed-in user, the sign-in name when the directory is known, never a raw id such as u_0326... */
export function personName(id: string | undefined, dir: { me: string; byId: Record<string, string> } | null): string {
  if (!id) return "unknown";
  if (dir && id === dir.me) return "you";
  if (dir?.byId[id]) return dir.byId[id];
  return /^u_[0-9a-f]+$/i.test(id) ? "another person" : id;
}
export const TRIGGER_TEXT: Record<string, string> = { manual: "started by hand", api: "started through the API", schedule: "on a schedule", event: "started by an event", agent: "started by an assistant" };
export const triggerText = (t: string | undefined) => TRIGGER_TEXT[String(t ?? "manual")] ?? String(t).replace(/_/g, " ");

/** The field of a step (by its label) a pointer ends in, or the pointer's last words. */
function fieldLabel(def: Def, step: Path | null, field: string): string {
  if (!field) return "";
  const s = step ? (getAt(def, step) as Json | undefined) : undefined;
  const k = s ? KIND_BY_TYPE[String(s.type)] : undefined, head = field.split(".")[0];
  return k?.fields.find((f) => f.key === head)?.label ?? ({ id: "Id", title: "Title", description: "Description", run: "Who it runs as", params: "Parameters", triggers: "Ways to start", steps: "Steps" } as Record<string, string>)[head] ?? head;
}
/** Required fields of a step that are empty: what "a required member is missing" means for a person. */
function emptyRequired(def: Def, step: Path | null): string[] {
  const s = step ? (getAt(def, step) as Json | undefined) : undefined; const k = s ? KIND_BY_TYPE[String(s.type)] : undefined;
  if (!s || !k) return [];
  return k.fields.filter((f) => f.required && (s[f.key] === undefined || s[f.key] === "" || (Array.isArray(s[f.key]) && !(s[f.key] as unknown[]).length))).map((f) => f.label);
}
/** Where a problem is, in words: "Step query-1 (Query), Data source". */
export function whereText(def: Def, step: Path | null, field: string): string {
  const s = step ? (getAt(def, step) as Json | undefined) : undefined;
  const lead = s ? `Step ${String(s.id || "(no id yet)")} (${KIND_BY_TYPE[String(s.type)]?.label ?? String(s.type)})` : "";
  const f = fieldLabel(def, step, field);
  return [lead, f].filter(Boolean).join(", ");
}
/** One line per distinct problem, each naming the step and field, the same sentence never twice (P9-02). */
export function tidyProblems(list: Plain[], def: Def): Plain[] {
  const out: Plain[] = [], seen = new Set<string>();
  for (const p of list) {
    const missing = p.code === "WF001" && p.step ? emptyRequired(def, p.step) : [];
    const items = missing.length ? missing.map((m) => ({ ...p, text: `${m} is required.`, field: m, detail: "" })) : [p];
    for (const q of items) {
      const where = missing.length ? whereText(def, q.step, "") : whereText(def, q.step, q.field);
      const text = where ? `${where}: ${q.text}` : q.text;
      const k = keyOf(q.step ?? []) + "|" + text;
      if (seen.has(k)) continue;
      seen.add(k); out.push({ ...q, text });
    }
  }
  return out;
}

export function plainProblem(p: Problem, def: Def): Plain {
  const { step, field } = locate(def, p.path);
  let text = WHY[p.code] ?? "This part of the workflow is not valid.";
  if (p.code === "WF020" && /enum/.test(p.message)) text = "A text parameter used in query text must list the values it may take, so nobody can change the shape of the query. Add its allowed values under Parameters, or use a number or yes/no value.";
  else if (p.code === "WF020" && /output of another step/.test(p.message)) text = "Query text may use parameters and loop items only, not the result of another step.";
  else if (p.code === "WF020" && /not closed/.test(p.message)) text = "An expression is missing its closing brace.";
  else if (p.code === "WF018" && /upsert/.test(p.message)) text = "Writing with upsert needs key columns: the columns that identify a row.";
  else if (p.code === "WF018" && /idempotency/.test(p.message)) text = "A retried write needs a repeat-safe key, so a second try does not write twice.";
  else if (p.code === "WF012" && /wait/.test(p.message)) text = "This wait is longer than the whole workflow is allowed to run.";
  else if (p.code === "WF006" && /twice/.test(p.message)) text = "Two steps have the same id. Each id must be used once.";
  else if (p.code === "WF002" && /\bsecret|credential|password|token\b/i.test(p.message)) text = WHY.WF017;
  else if (/^\/run\/as/.test(p.path)) {
    const as = ((def.run ?? {}) as Json).as as Json | undefined;
    if (as?.kind === "creator" && !as.delegation) text = "Give the stored approval a name.";
    else if (as?.kind === "service" && !as.identity) text = "Name the service identity this workflow runs as.";
  }
  // the server's own words give the specific name or value; keep them as the detail when they add something
  const detail = p.message && !text.includes(p.message) ? p.message : "";
  return { code: p.code, text, detail, path: p.path, step, field };
}

export function problemsFor(list: Plain[], step: Path | null): Plain[] { const k = step ? keyOf(step) : null; return list.filter((p) => (p.step ? keyOf(p.step) : null) === k); }
/** Problems under a step (itself and everything inside it): the number shown in the outline. */
export function problemsUnder(list: Plain[], step: Path): number { const k = keyOf(step); return list.filter((p) => p.step && (keyOf(p.step) === k || keyOf(p.step).startsWith(k + "/"))).length; }

// ---------- a draft to start from ----------

export function blankWorkflow(): Def {
  return { format: 1, id: "", title: "", description: "", params: {}, run: { as: { kind: "user" }, mode: "either", maxRuntimeMs: 300000 }, triggers: [{ type: "manual" }, { type: "api" }], steps: [{ id: "pause-1", type: "wait", durationMs: 1000 }] };
}
export const slugify = (t: string) => t.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").replace(/^[^a-z]+/, "").slice(0, 64);

export const RUN_AS: { kind: string; label: string; what: string }[] = [
  { kind: "user", label: "The person who starts it", what: "Each run can do only what that person can do." },
  { kind: "creator", label: "Its creator, through a stored approval", what: "For runs without a person present. The creator approves it once; it ends on a date and stops when the workflow's steps change." },
  { kind: "service", label: "A service identity", what: "A separate account an administrator set up for automation." },
];
export function runAsText(def: Def): string {
  const a = ((def.run as Json | undefined)?.as ?? {}) as Json;
  if (a.kind === "creator") return `its creator, through the stored approval "${String(a.delegation ?? "")}"`;
  if (a.kind === "service") return `the service identity "${String(a.identity ?? "")}"`;
  return "the person who starts it";
}

// ---------- runs ----------

export type Tone = "neutral" | "primary" | "success" | "warning" | "danger" | "info";
export const RUN_STATE: Record<string, { label: string; tone: Tone; done: boolean }> = {
  queued: { label: "Waiting to start", tone: "neutral", done: false }, starting: { label: "Starting", tone: "info", done: false }, running: { label: "Running", tone: "info", done: false },
  paused: { label: "Paused", tone: "warning", done: false },
  succeeded: { label: "Succeeded", tone: "success", done: true }, failed: { label: "Failed", tone: "danger", done: true }, cancelled: { label: "Cancelled", tone: "neutral", done: true },
  timed_out: { label: "Took too long", tone: "warning", done: true }, limit_exceeded: { label: "Hit a limit", tone: "warning", done: true },
};
export const runState = (s: string | undefined) => RUN_STATE[String(s)] ?? { label: s ? String(s).replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone, done: false };
export const isDone = (s: string | undefined) => runState(s).done;

export const STEP_STATE: Record<string, { label: string; tone: Tone }> = {
  pending: { label: "Not started", tone: "neutral" }, queued: { label: "Waiting", tone: "neutral" }, running: { label: "Running", tone: "info" }, retrying: { label: "Trying again", tone: "warning" },
  ok: { label: "Done", tone: "success" }, succeeded: { label: "Done", tone: "success" }, failed: { label: "Failed", tone: "danger" }, skipped: { label: "Skipped", tone: "neutral" }, cancelled: { label: "Cancelled", tone: "neutral" },
};
export const stepState = (s: string | undefined) => STEP_STATE[String(s)] ?? { label: s ? String(s).replace(/_/g, " ") : "Unknown", tone: "neutral" as Tone };

export const ERROR_CLASS: Record<string, string> = {
  denied: "Not allowed", invalid: "Not valid", timeout: "Took too long", unavailable: "Not available", rate_limited: "Too many requests", executor_lost: "The worker stopped", limit_exceeded: "Hit a limit", error: "Failed", cancelled: "Cancelled",
};
export const errorClass = (c: string | undefined) => ERROR_CLASS[String(c)] ?? (c ? String(c).replace(/_/g, " ") : "Failed");

export function duration(a?: string, b?: string, now = Date.now()): string {
  const s = a ? Date.parse(a) : NaN; if (!Number.isFinite(s)) return "";
  const e = b ? Date.parse(b) : now, ms = Math.max(0, e - s);
  if (ms < 1000) return `${ms} ms`;
  const sec = Math.round(ms / 1000);
  return sec < 60 ? `${sec} s` : sec < 3600 ? `${Math.floor(sec / 60)} min ${sec % 60} s` : `${Math.floor(sec / 3600)} h ${Math.floor((sec % 3600) / 60)} min`;
}

// ---------- the start form ----------

export interface StartField { name: string; type: string; required: boolean; options: string[] | null; def: unknown; hint: string; description: string; max?: number; min?: number; maxLength?: number }
export function startFields(def: Def): StartField[] {
  return paramRows(def).map(({ name, p }) => {
    const type = String(p.type ?? "string"), opts = Array.isArray(p.enum) ? p.enum.map(String) : null;
    const hint = type === "duration" ? "For example 30m or 1h." : type === "string[]" ? "One value per line." : type === "object" ? "JSON, like {\"a\": 1}." : "";
    return { name, type, required: p.required === true, options: opts, def: p.default, hint, description: String(p.description ?? ""), max: typeof p.max === "number" ? p.max : undefined, min: typeof p.min === "number" ? p.min : undefined, maxLength: typeof p.maxLength === "number" ? p.maxLength : undefined };
  });
}
export function initialValues(fields: StartField[]): Record<string, string | boolean> {
  const out: Record<string, string | boolean> = {};
  for (const f of fields) {
    if (f.type === "boolean") out[f.name] = f.def === true;
    else if (f.type === "string[]") out[f.name] = Array.isArray(f.def) ? f.def.join("\n") : "";
    else if (f.type === "object") out[f.name] = f.def && typeof f.def === "object" ? JSON.stringify(f.def) : "";
    else out[f.name] = f.def === undefined || f.def === null ? (f.options?.[0] && f.required ? f.options[0] : "") : String(f.def);
  }
  return out;
}
/** The values typed in the start form to the `params` of the request. Empty optional values are left out; a bad number or JSON is a plain refusal beside its field. */
export function buildParams(fields: StartField[], v: Record<string, string | boolean>): { params: Json; errors: Record<string, string> } {
  const params: Json = {}, errors: Record<string, string> = {};
  for (const f of fields) {
    const raw = v[f.name];
    if (f.type === "boolean") { params[f.name] = raw === true; continue; }
    const t = String(raw ?? "").trim();
    if (!t) { if (f.required) errors[f.name] = "This is needed to start."; continue; }
    if (f.type === "number" || f.type === "integer") {
      const n = Number(t);
      if (!Number.isFinite(n) || (f.type === "integer" && !Number.isInteger(n))) errors[f.name] = f.type === "integer" ? "Use a whole number." : "Use a number.";
      else if (f.min !== undefined && n < f.min) errors[f.name] = `Use ${f.min} or more.`;
      else if (f.max !== undefined && n > f.max) errors[f.name] = `Use ${f.max} or less.`;
      else params[f.name] = n;
    } else if (f.type === "string[]") params[f.name] = t.split("\n").map((x) => x.trim()).filter(Boolean);
    else if (f.type === "object") { try { const o = JSON.parse(t); if (o && typeof o === "object" && !Array.isArray(o)) params[f.name] = o; else errors[f.name] = "Use a JSON object."; } catch { errors[f.name] = "This is not valid JSON yet."; } }
    else if (f.options && !f.options.includes(t)) errors[f.name] = "Choose one of the listed values.";
    else if (f.maxLength && t.length > f.maxLength) errors[f.name] = `Use at most ${f.maxLength} characters.`;
    else params[f.name] = t;
  }
  return { params, errors };
}

/** A path under /workflows with every segment encoded, so an id can never split or end a route. */
export const wfPath = (...parts: string[]) => "/workflows" + parts.map((x) => "/" + encodeURIComponent(x)).join("");

// ---------- who can run it ----------

export interface Lent { datasources: string[]; dashboards: string[]; resources: string[]; actions: string[]; children: string[] }
const NEVER_LENT = ["admin", "run", "agent", "approve:auto"];
/** The abilities a stored approval can lend: what the server computed (its ceiling), without the four it never lends to a run. */
export const lentScopes = (ceiling: readonly string[] | undefined) => (ceiling ?? []).filter((x) => !NEVER_LENT.includes(x));
/** What the steps point at, from the definition: data sources (queries and write targets), dashboards, other saved items and extension actions, and the
 *  workflows it calls. Abilities come from the server's preview, not from here. */
export function authorityPreview(def: Def): Lent {
  const out = { ds: new Set<string>(), dash: new Set<string>(), res: new Set<string>(), act: new Set<string>(), kids: new Set<string>() };
  for (const r of walk(def)) {
    const s = r.step;
    if (s.type === "query" && s.datasource) out.ds.add(String(s.datasource));
    if (s.type === "write" && (s.target as Json | undefined)?.datasource) out.ds.add(String((s.target as Json).datasource));
    if (s.type === "dashboard.refresh" && s.resource) out.dash.add(String(s.resource));
    if ((s.type === "visualization.refresh" || s.type === "metric.refresh" || s.type === "report.render") && s.resource) out.res.add(`${kindLabel(s.type)}: ${String(s.resource)}`);
    if (s.type === "action.call" && s.extension) out.act.add(`${String(s.extension)} ${String(s.action ?? "")}`.trim());
    if (s.type === "workflow.call" && s.workflow) out.kids.add(String(s.workflow));
  }
  return { datasources: [...out.ds], dashboards: [...out.dash], resources: [...out.res], actions: [...out.act], children: [...out.kids] };
}
/** Adds the targets of a child workflow's own steps (labelled with the child) to a preview, so what a called workflow reaches is shown too. */
export function withChild(into: Lent, child: string, def: Def): Lent {
  const c = authorityPreview(def), tag = (l: string[]) => l.map((x) => `${x} (in ${child})`);
  const uniq = (a: string[]) => [...new Set(a)];
  return { datasources: uniq([...into.datasources, ...tag(c.datasources)]), dashboards: uniq([...into.dashboards, ...tag(c.dashboards)]), resources: uniq([...into.resources, ...tag(c.resources)]), actions: uniq([...into.actions, ...tag(c.actions)]), children: uniq([...into.children, ...c.children.filter((x) => x !== child).map((x) => `${x} (called by ${child})`)]) };
}
export const endsText = (iso: string | undefined) => (iso && Number.isFinite(Date.parse(iso)) ? new Date(iso).toLocaleDateString() : "a date the server sets");

export interface Access { ownedByMe?: boolean; workspace?: boolean; mine: string[]; grants?: { kind: string; id: string; level: string; name?: string }[] }
export const can = (a: Access | null | undefined, action: string) => !!a?.mine?.includes(action);
export const LEVEL_TEXT: Record<string, string> = { visible: "Can see it exists", read: "Can open it", write: "Can edit it", manage: "Can edit, delete and share it", execute: "Can run it" };

export function whoCanRun(def: Def | null, a: Access | null): string[] {
  const lines = ["Starting a workflow needs its own permission, \"Can run it\". Editing or administering a workflow does not give it, and it can only be given to named people and groups, never to everyone."];
  if (a) lines.push(can(a, "execute") ? "You can run this workflow." : "You cannot run this workflow. Ask someone who can share it to give you \"Can run it\".");
  const as = ((def?.run as Json | undefined)?.as ?? {}) as Json;
  if (as.kind === "creator") lines.push("It runs as its creator through a stored approval. The approval ends on a date, and it stops working when the steps, who it runs as, the triggers or the parameters change: someone with edit access then approves it again.");
  else if (as.kind === "service") lines.push("It runs as a service identity, so a run can do what that identity can do, not what you can do.");
  else lines.push("It runs as the person who starts it, so a run can do only what that person can do. Giving someone \"Can run it\" does not give them more access to the data.");
  return lines;
}

export const DELEGATION_STATUS: Record<string, { label: string; tone: Tone; text: string }> = {
  active: { label: "Active", tone: "success", text: "Scheduled and background runs can use it." },
  expired: { label: "Ended", tone: "warning", text: "It passed its end date. Approve it again to run in the background." },
  review_due: { label: "Needs a review", tone: "warning", text: "It has not been reviewed in time. Approve it again to continue." },
  stale: { label: "Out of date", tone: "warning", text: "The workflow changed after it was approved. Approve it again to continue." },
  revoked: { label: "Revoked", tone: "neutral", text: "It was taken back and cannot be used." },
};

// ---------- server refusals in plain words ----------

export interface Said { code: string; text: string; status: number; /** seconds the server asked to wait (429 only) */ retryAfter?: number }
export function said(e: unknown): Said {
  const x = e as { code?: string; message?: string; hint?: string; status?: number };
  const code = x?.code ?? "", status = x?.status ?? 0;
  const rl = rateLimited(e); if (rl) return { code, text: rl.text, status, retryAfter: rl.retryAfter };
  const map: Record<string, string> = {
    session_required: "Only a signed-in person can do this, not an access token. Use the web app.",
    version_conflict: "Someone saved this workflow after you opened it. Reload to see their changes, then make yours again.",
    stale_version: "Someone saved this workflow after you opened it. Reload to see their changes, then make yours again.",
    delegation_invalid: "The stored approval no longer matches this version of the workflow. Approve it again.",
    not_implemented: "This is not available on this server yet.",
    quota_exceeded: "Too many runs are going at once. Try again in a moment.",
    unavailable: "Workflows are not available right now.",
    step_up_required: "At this security level you must confirm your identity again before an approval is stored, and this server cannot ask for that yet. Approval is not available here.",
    four_eyes_unavailable: "At this security level a second person must approve as well, and this server cannot ask for that yet. Approval is not available here.",
    disabled: "Starting workflows is turned off on this server.",
  };
  // these arrive from the server already in plain words (they name what changed or what cannot be read)
  if (["child_changed", "child_not_readable", "version_required", "preview_outdated"].includes(code) && x.message) return { code, text: x.message.replace(/^./, (c) => c.toUpperCase()) + (/[.!?]$/.test(x.message) ? " " : ". ") + (x.hint ?? ""), status };
  if (map[code]) return { code, text: map[code], status };
  if (status === 409) return { code, text: map.version_conflict, status };
  if (status === 403) { const m = String(x.message ?? "").trim(); return { code, text: "You do not have permission for this." + (m ? " " + m.replace(/^./, (c) => c.toUpperCase()) + (/[.!?]$/.test(m) ? "" : ".") : ""), status }; }
  if (status === 404) return { code, text: "That workflow or run was not found, or you cannot see it.", status };
  if (status === 401) return { code, text: "Your session has ended. Sign in again.", status };
  if (status >= 500) return { code, text: "Nebula had a problem answering. Try again in a moment.", status };
  const m = String(x?.message ?? "").trim();
  const dev = /\/v1\/|[{}]|\bat \w+\.\w+/.test(m);
  const stop = (t: string) => (/[.!?]$/.test(t) ? t : t + ".");
  return { code, text: m && !dev ? stop(m.replace(/^./, (c) => c.toUpperCase())) + (x.hint ? " " + stop(String(x.hint).trim().replace(/^./, (c) => c.toUpperCase())) : "") : "Something went wrong. Try again.", status };
}
