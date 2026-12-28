// X41.1 workflow definition format (docs/WORKFLOWS.md, ADR 0006): the examples under docs/examples/workflows are valid against
// schema/workflow.schema.json and the semantic rules, every rule code of the doc table can be provoked or is marked as an engine rule,
// and the schema's x-rule annotations only use documented codes. The semantic checker here is the reference for X41.2 (not runtime code).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const schema = JSON.parse(readFileSync(join(root, "schema/workflow.schema.json"), "utf8"));
const dir = join(root, "docs/examples/workflows");
const docText = readFileSync(join(root, "docs/WORKFLOWS.md"), "utf8");
const ajv = new Ajv2020({ allErrors: true, strict: false });
addFormats(ajv);
const validate = ajv.compile(schema);
const examples = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith(".json")).map((f) => [f, JSON.parse(readFileSync(join(dir, f), "utf8"))]));
const clone = (o) => JSON.parse(JSON.stringify(o));

const STEP_KINDS = new Set(["sequence", "parallel", "loop", "decision"]);
const SYNC_CAP_MS = 60000;
const SECRET_KEY = /(password|passwd|secret|token|api[_-]?key|authorization|credential|private[_-]?key|cookie)/i;
const SECRET_VAL = [/\bBearer\s+[A-Za-z0-9._~+/=-]{8,}/, /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\./, /\b(?:AKIA|ASIA)[A-Z0-9]{16}\b/, /\bnbl_[A-Za-z0-9_-]{12,}/, /:\/\/[^/\s:@]*:[^@\s/]{3,}@/];

// children of a step in document order, as lists of lists (a parallel's branches are separate scopes)
function groups(s) {
  if (s.type === "sequence" || s.type === "loop") return [s.steps];
  if (s.type === "parallel") return s.branches.map((b) => b.steps);
  if (s.type === "decision") return [...s.cases.map((c) => c.steps), ...(s.otherwise ? [s.otherwise] : [])];
  return [];
}

export function semantic(wf) {
  const codes = new Set();
  const add = (c) => codes.add(c);
  const params = new Set(Object.keys(wf.params ?? {}));
  const seen = new Set();
  let count = 0, maxDepth = 0;
  const hasWrite = JSON.stringify(wf.steps).includes('"type":"write"');
  const refs = (v, defined, vars) => {
    if (typeof v === "string") {
      for (const m of v.matchAll(/\$\{([^}]*)\}/g)) {
        const e = m[1];
        for (const p of e.matchAll(/\bparams\.([A-Za-z0-9_]+)/g)) if (!params.has(p[1])) add("WF008");
        for (const p of e.matchAll(/\bsteps\.([a-z][a-z0-9_-]*)/g)) if (!defined.has(p[1])) add("WF021");
        const head = /^\s*([A-Za-z_]\w*)/.exec(e)?.[1];
        if (head && !["params", "steps", "run", "now"].includes(head) && !vars.has(head)) add("WF020");
        if ((e.match(/\(/g) ?? []).length !== (e.match(/\)/g) ?? []).length) add("WF020");
      }
      if (/\bhttps?:\/\/|\bfile:\/\//i.test(v)) add("WF019");
      if (SECRET_VAL.some((re) => re.test(v))) add("WF017");
    } else if (Array.isArray(v)) v.forEach((x) => refs(x, defined, vars));
    else if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) { if (SECRET_KEY.test(k)) add("WF017"); refs(x, defined, vars); }
  };
  const walk = (steps, defined, vars, depth) => {
    maxDepth = Math.max(maxDepth, depth);
    for (const s of steps) {
      count++;
      if (seen.has(s.id)) add("WF006"); seen.add(s.id);
      const own = Object.fromEntries(Object.entries(s).filter(([k]) => !["steps", "branches", "cases", "otherwise"].includes(k)));
      refs(own, defined, vars);
      if (s.timeoutMs && s.timeoutMs > wf.run.maxRuntimeMs) add("WF012");
      if (s.type === "write" && s.mode === "upsert" && !s.key) add("WF018");
      if (s.type === "write" && s.retry && !s.idempotencyKey) add("WF018");
      if (s.type === "parallel") {
        const after = new Set(defined);
        for (const b of s.branches) { if (seen.has(b.id)) add("WF006"); seen.add(b.id); const local = new Set(defined); walk(b.steps, local, vars, depth + 1); local.forEach((x) => after.add(x)); }
        after.forEach((x) => defined.add(x));
      } else if (s.type === "decision") {
        for (const c of s.cases) { refs(c.when, defined, vars); walk(c.steps, defined, vars, depth + 1); }
        if (s.otherwise) walk(s.otherwise, defined, vars, depth + 1);
      } else if (STEP_KINDS.has(s.type)) {
        const v = new Set(vars); if (s.type === "loop") { refs(s.forEach, defined, vars); v.add(s.as); }
        walk(s.steps, defined, v, depth + 1);
      }
      defined.add(s.id);
    }
  };
  walk(wf.steps, new Set(), new Set(), 1);
  refs({ outputs: wf.outputs ?? {} }, seen, new Set());
  if (maxDepth > 6) add("WF013");
  if (count > 300) add("WF014");
  if (wf.triggers?.some((t) => t.type === "schedule") && !["service", "creator"].includes(wf.run.as.kind)) add("WF015");
  if (wf.run.mode === "sync" && wf.run.maxRuntimeMs > SYNC_CAP_MS) add("WF023");
  if (wf.triggers?.some((t) => t.type === "mcp" && t.approval === "never") && (hasWrite || ["service", "creator"].includes(wf.run.as.kind))) add("WF025");
  if (wf.triggers?.some((t) => t.type === "schedule" && t.everyMs && t.everyMs < 60000)) add("WF026");
  const dup = (wf.triggers ?? []).map((t) => JSON.stringify(t)); if (new Set(dup).size !== dup.length) add("WF026");
  return [...codes].sort();
}

// structural failure to rule code: top level errors come from the whole schema, each step is re-validated against the definition
// of its own type so the one-of noise of the step union never leaks into the codes
const STEP_TYPES = ["query", "transform", "write", "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render", "workflow.call", "action.call", "sequence", "parallel", "loop", "decision", "wait", "fail"];
const stepDefs = Object.fromEntries(STEP_TYPES.map((t) => [t, ajv.compile({ $ref: `${schema.$id}#/$defs/step_${t.replace(".", "_")}` })]));
function codeOf(e) {
  const path = e.instancePath, last = path.split("/").pop();
  if (e.keyword === "additionalProperties") return "WF002";
  if (e.keyword === "required" && e.params.missingProperty === "maxIterations") return "WF009";
  if (path.startsWith("/run/as")) return "WF016";
  if (/\/retry(\/|$)/.test(path)) return "WF011";
  if (last === "branches") return "WF010";
  if (last === "id") return path === "/id" ? "WF004" : "WF006";
  const m = { format: "WF003", title: "WF005", memoryMb: "WF024", maxRuntimeMs: "WF012", maxIterations: "WF009" }[last];
  return m ?? "WF001";
}
function* stepsOf(list) {
  for (const s of list ?? []) {
    yield s;
    for (const g of groups(s)) yield* stepsOf(g);
  }
}
export function structural(wf) {
  const out = new Set();
  const top = structuredClone(wf); if (Array.isArray(top.steps)) top.steps = [{ id: "stub", type: "wait", durationMs: 100 }];
  if (!validate(top)) for (const e of validate.errors) out.add(codeOf(e));
  if (!wf || typeof wf !== "object") return ["WF001"];
  for (const s of stepsOf(Array.isArray(wf.steps) ? wf.steps : [])) {
    const v = stepDefs[s?.type];
    if (!v) { out.add("WF007"); continue; }
    if (!v(s)) for (const e of v.errors) if (!/\/(steps|branches|cases|otherwise)\/\d+/.test(e.instancePath) || e.keyword === "required") out.add(codeOf(e));
  }
  return [...out].sort();
}

const check = (wf) => { const s = structural(wf); return s.length ? s : semantic(wf); };

test("the five shipped examples are valid (schema and semantic rules) and use distinct ids", () => {
  assert.deepEqual(Object.keys(examples).sort(), ["fanout-merge-write.json", "loop-services-decision.json", "refresh-dashboard-from-promql.json", "retry-timeout-demo.json", "service-identity-report.json"]);
  const ids = new Set();
  for (const [f, wf] of Object.entries(examples)) {
    assert.deepEqual(check(wf), [], f);
    assert.ok(!ids.has(wf.id), "duplicate id " + wf.id); ids.add(wf.id);
  }
});

test("the examples cover the required features", () => {
  const all = JSON.stringify(Object.values(examples));
  for (const needle of ['"type":"parallel"', '"type":"loop"', '"type":"decision"', '"type":"schedule"', '"kind":"service"', '"exponential"', '"timeoutMs"', '"type":"write"', "promql"]) assert.ok(all.includes(needle), needle);
});

test("every rule code in the doc table is stable and every x-rule in the schema is documented", () => {
  const section = docText.split("### 3.9")[1]?.split("\n## ")[0] ?? "";
  const documented = [...section.matchAll(/^\| (WF0\d\d) \|/gm)].map((m) => m[1]);
  assert.ok(documented.length >= 26, "rule table found");
  assert.deepEqual(documented, [...documented].sort(), "table is in code order");
  assert.equal(new Set(documented).size, documented.length);
  const used = new Set(); JSON.stringify(schema, (k, v) => { if (k === "x-rule") used.add(v); return v; });
  for (const c of used) assert.ok(documented.includes(c), c + " in the schema but not in the doc");
});

test("each rule can be provoked by a mutation (stable codes)", () => {
  const A = () => clone(examples["refresh-dashboard-from-promql.json"]);
  const B = () => clone(examples["fanout-merge-write.json"]);
  const L = () => clone(examples["loop-services-decision.json"]);
  const cases = {
    WF001: () => { const w = A(); delete w.run; return w; },
    WF002: () => { const w = A(); w.stpes = 1; return w; },
    WF003: () => { const w = A(); w.format = 2; return w; },
    WF004: () => { const w = A(); w.id = "Bad Id"; return w; },
    WF005: () => { const w = A(); w.title = ""; return w; },
    WF006: () => { const w = A(); w.steps[1].id = w.steps[0].id; return w; },
    WF007: () => { const w = A(); w.steps[0].type = "shell"; return w; },
    WF008: () => { const w = A(); w.steps[0].query += "${params.nope}"; return w; },
    WF009: () => { const w = L(); w.steps[0].maxIterations = 100000; return w; },
    WF010: () => { const w = B(); w.steps[0].branches = w.steps[0].branches.slice(0, 1); return w; },
    WF011: () => { const w = A(); w.steps[0].retry.attempts = 50; return w; },
    WF012: () => { const w = A(); w.steps[0].timeoutMs = 999999; return w; },
    WF013: () => { const w = A(); let s = { id: "leaf", type: "wait", durationMs: 100 }; for (let i = 0; i < 7; i++) s = { id: "n" + i, type: "sequence", steps: [s] }; w.steps = [s]; return w; },
    WF014: () => { const w = A(); w.steps = Array.from({ length: 4 }, (_, j) => ({ id: "g" + j, type: "sequence", steps: Array.from({ length: 99 }, (_, i) => ({ id: `s${j}-${i}`, type: "wait", durationMs: 100 })) })); return w; },
    WF015: () => { const w = A(); w.run.as = { kind: "user" }; return w; },
    WF016: () => { const w = A(); w.run.as = { kind: "service" }; return w; },
    WF017: () => { const w = A(); w.steps[1].args = { apiKey: "x" }; return w; },
    WF018: () => { const w = A(); delete w.steps[2].key; return w; },
    WF019: () => { const w = A(); w.steps[0].query = "up # http://127.0.0.1:9090"; return w; },
    WF020: () => { const w = A(); w.steps[0].query += "${nosuchvar}"; return w; },
    WF021: () => { const w = A(); w.steps[0].query += "${steps.refresh.output}"; return w; },
    WF023: () => { const w = A(); w.run.mode = "sync"; w.run.maxRuntimeMs = 600000; return w; },
    WF024: () => { const w = A(); w.run.memoryMb = 99999; return w; },
    WF025: () => { const w = B(); w.triggers = [{ type: "mcp", approval: "never" }]; return w; },
    WF026: () => { const w = A(); w.triggers.push(w.triggers[0]); return w; },
  };
  // engine rules need state outside one document (a registry, the operator caps): the validator reports them, the test cannot
  const engineOnly = ["WF022"];
  const section = docText.split("### 3.9")[1]?.split("\n## ")[0] ?? "";
  const documented = [...section.matchAll(/^\| (WF0\d\d) \|/gm)].map((m) => m[1]);
  for (const c of documented) assert.ok(cases[c] || engineOnly.includes(c), `${c} has no test case`);
  for (const [code, mk] of Object.entries(cases)) assert.ok(check(mk()).includes(code), `${code} not raised, got ${check(mk())}`);
});

test("a schedule may run as the creator only with a delegation reference (R54-01, R54-02)", () => {
  const ok = clone(examples["refresh-dashboard-from-promql.json"]);
  ok.run.as = { kind: "creator", delegation: "dlg-nightly" };
  assert.ok(!check(ok).includes("WF015"), "creator with delegation passes WF015");
  assert.ok(!check(ok).includes("WF016"), "creator with delegation is a valid run.as");
  const noRef = clone(ok);
  noRef.run.as = { kind: "creator" };
  assert.ok(check(noRef).includes("WF016"), "creator without a delegation reference is refused");
  const sneaky = clone(ok);
  sneaky.run.as.token = "x";
  assert.ok(check(sneaky).includes("WF016"), "a delegation is a reference, never carries a token");
  const user = clone(ok);
  user.run.as = { kind: "user" };
  assert.ok(check(user).includes("WF015"), "a schedule cannot run as the starting user");
});

test("a definition cannot carry what the design forbids", () => {
  const w = clone(examples["refresh-dashboard-from-promql.json"]);
  w.params.token = { type: "string", secret: true };
  assert.ok(check(w).includes("WF002"), "param flags like secret are not part of the format");
  const v = clone(examples["refresh-dashboard-from-promql.json"]);
  v.run.executorClass = "http://executor.internal:9000";
  assert.notDeepEqual(check(v), [], "executor class is a name, never an endpoint");
  const x = clone(examples["refresh-dashboard-from-promql.json"]);
  x.steps[0].url = "http://x";
  assert.ok(check(x).includes("WF002"));
});
