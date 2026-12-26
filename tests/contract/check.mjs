// Contract tests: the public interface files must be valid and consistent.
// Run: npm run test:contract
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { parse } from "yaml";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const read = (p) => readFileSync(join(root, p), "utf8");
let failures = 0;
const check = (name, ok, detail = "") => {
  console.log(`${ok ? "PASS" : "FAIL"}  ${name}${ok ? "" : "  -> " + detail}`);
  if (!ok) failures++;
};

// 1. Manifest schema compiles
const ajv = new Ajv2020({ allErrors: true, strict: false });
addFormats(ajv);
const schema = JSON.parse(read("schema/extension.manifest.schema.json"));
let validate;
try { validate = ajv.compile(schema); check("manifest schema compiles", true); }
catch (e) { check("manifest schema compiles", false, e.message); }

// 2. Every extension manifest validates; and bad manifests are rejected
if (validate) {
  const extDir = join(root, "extensions");
  for (const d of readdirSync(extDir)) {
    const f = join(extDir, d, "nebula.json");
    if (!existsSync(f)) continue;
    const ok = validate(JSON.parse(readFileSync(f, "utf8")));
    check(`extensions/${d}/nebula.json is valid`, ok, JSON.stringify(validate.errors));
  }
  const bad = [
    ["missing engines", { id: "a.b", version: "1.0.0" }],
    ["bad id", { id: "NoDots", version: "1.0.0", engines: { nebula: "^0.1.0" } }],
    ["unknown top-level field", { id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, nope: 1 }],
    ["bad permission", { id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["root"] }],
  ];
  for (const [n, m] of bad) check(`rejects manifest: ${n}`, !validate(m));
  check("accepts events:<topic> permission (used by SDK EventsApi)", validate({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["events:nebula.search.opened"] }), JSON.stringify(validate.errors));
  check("accepts datasource:* and kv:read:<extension id> permissions (sample extensions)", validate({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["datasource:*", "kv", "kv:read:nebula.explore"] }), JSON.stringify(validate.errors));
  check("rejects kv:read without an extension id and datasource:*x", !validate({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["kv:read:"] }) && !validate({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["datasource:*x"] }));
  const dsType = { id: "acme-db", label: "Acme", configSchema: { type: "object" }, credentialSchema: { type: "object" }, capabilities: ["logs"], queryLanguages: ["sql"] };
  const withTypes = (t) => ({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, contributes: { datasourceTypes: t } });
  check("accepts contributes.datasourceTypes with schemas, capabilities and languages", validate(withTypes([dsType])), JSON.stringify(validate.errors));
  check("rejects datasourceTypes without configSchema, with a bad id or the old string form", !validate(withTypes([{ id: "a", label: "A" }])) && !validate(withTypes([{ ...dsType, id: "A/b" }])) && !validate(withTypes(["acme-db"])));
  check("accepts manifest with agent and mcp contributions", validate({
    id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, permissions: ["datasource:prometheus", "http:api.example.com"],
    contributes: {
      mcpTools: [{ name: "t", description: "d", inputSchema: {} }],
      agentActions: [{ name: "a", description: "d", inputSchema: {} }],
      agentComponents: [{ name: "c", propsSchema: {} }],
    },
  }), JSON.stringify(validate.errors));
}

// 3. OpenAPI: valid structure, unique operationIds, resolvable refs, MCP ops have schemas, error shape
const api = parse(read("api/openapi.yaml"));
check("openapi version is 3.1.x", /^3\.1\./.test(api.openapi), api.openapi);
const methods = ["get", "post", "put", "patch", "delete"];
const ops = [];
for (const [path, item] of Object.entries(api.paths))
  for (const m of methods) if (item[m]) ops.push({ path, m, op: item[m] });
const ids = ops.map((o) => o.op.operationId);
check("every operation has an operationId", ids.every(Boolean));
check("operationIds are unique", new Set(ids).size === ids.length);
const refs = [];
(function walk(x) {
  if (Array.isArray(x)) return x.forEach(walk);
  if (x && typeof x === "object") for (const [k, v] of Object.entries(x)) k === "$ref" ? refs.push(v) : walk(v);
})(api);
const unresolved = refs.filter((r) => !r.slice(2).split("/").reduce((a, k) => (a == null ? a : a[k]), api));
check(`all ${refs.length} $refs resolve`, unresolved.length === 0, unresolved.join(", "));
const pathParams = ops.filter(({ path, op, m }) => {
  const names = [...path.matchAll(/\{(\w+)\}/g)].map((x) => x[1]);
  const declared = [...(api.paths[path].parameters ?? []), ...(op.parameters ?? [])]
    .map((p) => (p.$ref ? api.components.parameters[p.$ref.split("/").pop()] : p))
    .filter((p) => p.in === "path").map((p) => p.name);
  return names.some((n) => !declared.includes(n));
});
check("every path template parameter is declared", pathParams.length === 0, pathParams.map((o) => o.op.operationId).join(", "));
const mcp = ops.filter((o) => o.op["x-nebula-mcp"]);
check(`MCP tools generated from ${mcp.length} operations`, mcp.length > 0);
const writesWithoutApproval = mcp.filter((o) => o.op["x-nebula-mcp"].readOnly === false && !o.op["x-nebula-mcp"].requiresApproval);
check("every non-read-only MCP tool requires approval", writesWithoutApproval.length === 0, writesWithoutApproval.map((o) => o.op.operationId).join(", "));
const readOnlyMismatch = mcp.filter((o) => o.op["x-nebula-mcp"].readOnly === true && o.m !== "get" && !["queryDatasource", "testDatasource", "runQuery", "analyzeQuery", "sampledataPlan"].includes(o.op.operationId));
check("read-only MCP tools are GET (or reviewed exceptions)", readOnlyMismatch.length === 0, readOnlyMismatch.map((o) => o.op.operationId).join(", "));
const creatorsWithoutIdem = ops.filter((o) => o.m === "post" && ["installExtension", "createDatasource"].includes(o.op.operationId))
  .filter((o) => !JSON.stringify(o.op.parameters).includes("IdempotencyKey"));
check("create operations accept Idempotency-Key", creatorsWithoutIdem.length === 0);
const errSchema = api.components.schemas.Error;
check("Error schema has code, message, hint", ["code", "message", "hint"].every((k) => errSchema.properties[k]));
const secretsLeak = JSON.stringify(api.components.schemas.Datasource).includes("secrets");
check("Datasource response schema contains no secrets", !secretsLeak);
for (const id of ["updateDatasource", "listDatasourceTypes", "runQuery", "analyzeQuery", "listQueryLanguages"]) {
  const o = ops.find((x) => x.op.operationId === id);
  check(`M8 operation ${id} exists with a scope and MCP exposure`, !!o && !!o.op["x-nebula-scope"] && !!o.op["x-nebula-mcp"], id);
}
const upd = ops.find((x) => x.op.operationId === "updateDatasource");
check("updateDatasource accepts Idempotency-Key and dryRun and requires approval", JSON.stringify(upd.op.parameters).includes("IdempotencyKey") && JSON.stringify(upd.op.parameters).includes("DryRun") && upd.op["x-nebula-mcp"].requiresApproval === true);
check("DatasourceUpdate secrets are writeOnly", api.components.schemas.DatasourceUpdate.properties.secrets.writeOnly === true);
check("Frame meta declares the three shapes", JSON.stringify(api.components.schemas.Frame.properties.meta.properties.shape.enum) === JSON.stringify(["table", "timeseries", "trace"]));
check("secrets are writeOnly on create", api.components.schemas.DatasourceCreate.properties.secrets.writeOnly === true);

console.log(failures ? `\n${failures} check(s) failed` : "\nAll contract checks passed");
process.exit(failures ? 1 : 0);
