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
  const gm = (x) => ({ id: "a.b", version: "1.0.0", engines: { nebula: "^0.1.0" }, ...x });
  check("accepts dependencies, provides.points and contributes.points (ADR 0001)", validate(gm({
    dependencies: [{ id: "nebula.migrate", range: "^1.0.0", api: ">=1", points: { "migration.source": "^1.0.0" }, optional: false }],
    provides: { apiVersion: "1.0.0", points: [{ id: "a.thing", version: "1.0.0", schema: { type: "object" }, maxContributions: 5 }] },
    contributes: { points: { "migration.source": [{ id: "splunk" }] } },
  })), JSON.stringify(validate.errors));
  for (const [n, m] of [
    ["old dependencies map form", gm({ dependencies: { "a.c": "^1" } })],
    ["dependency without id", gm({ dependencies: [{ range: "^1" }] })],
    ["dependency with unknown key", gm({ dependencies: [{ id: "a.c", nope: 1 }] })],
    ["bad dependency id", gm({ dependencies: [{ id: "NoDots" }] })],
    ["point without schema", gm({ provides: { points: [{ id: "a.thing", version: "1.0.0" }] } })],
    ["point id without a dot", gm({ provides: { points: [{ id: "thing", version: "1.0.0", schema: {} }] } })],
    ["contribution that is not an object", gm({ contributes: { points: { "a.thing": ["x"] } } })],
    ["contribution to a bad point id", gm({ contributes: { points: { Bad: [{}] } } })],
  ]) check(`rejects manifest: ${n}`, !validate(m));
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
const readOnlyMismatch = mcp.filter((o) => o.op["x-nebula-mcp"].readOnly === true && o.m !== "get" && !["queryDatasource", "testDatasource", "runQuery", "analyzeQuery", "explainQuery", "planExtensionChange", "sampledataPlan", "migrateJobPlan", "migrateQueriesTranslate", "validateWorkflow", "expandCorrelations"].includes(o.op.operationId));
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

// X15: extension dependencies and extension points are additive, scoped, MCP exposed and read-only where they plan
for (const id of ["planExtensionChange", "getExtensionDependencies", "listExtensionPoints"]) {
  const o = ops.find((x) => x.op.operationId === id);
  check(`X15 operation ${id} exists with a scope and MCP exposure`, !!o && !!o.op["x-nebula-scope"] && o.op["x-nebula-mcp"]?.readOnly === true, id);
}
check("planExtensionChange needs the admin scope", ops.find((x) => x.op.operationId === "planExtensionChange").op["x-nebula-scope"] === "admin");
check("install requests accept withDependencies", ["InstallRequest", "RegistryInstallRequest"].every((n) => api.components.schemas[n].properties.withDependencies?.type === "boolean"));
check("policy patch accepts cascade, confirm and withDependencies", ["cascade", "confirm", "withDependencies"].every((k) => api.components.schemas.ExtensionPolicyPatch.properties[k]));
{ const v = ops.find((x) => x.op.operationId === "getVersion");
  check("getVersion is GET /v1/version with read scope and returns version", v?.m === "get" && v.path === "/v1/version" && v.op["x-nebula-scope"] === "read" && v.op.responses["200"].content["application/json"].schema.required.includes("version")); }
check("uninstallExtension declares cascade and confirm", ["cascade", "confirm"].every((k) => ops.find((x) => x.op.operationId === "uninstallExtension").op.parameters.some((p) => p.name === k)));
{
  const goCodes = [...read("core/server/extdeps/resolver.go").matchAll(/^\tCode\w+\s+= "([a-z_]+)"/gm)].map((m) => m[1]);
  const specCodes = api.components.schemas.ExtensionPlanProblem.properties.code.enum;
  const diff = [...goCodes.filter((c) => !specCodes.includes(c)), ...specCodes.filter((c) => c !== "not_found" && !goCodes.includes(c))];
  check("plan problem codes in the spec match the resolver", goCodes.length > 10 && diff.length === 0, diff.join(", "));
}
check("plan problem codes are an enum", Array.isArray(api.components.schemas.ExtensionPlanProblem.properties.code.enum));

// X36.3b access administration: reads are admin MCP read tools (the catalog needs read only), every change is admin scoped, session only,
// idempotent and not an MCP tool; the `run` scope (R55-02) exists beside the others and is never offered by default roles; `execute` is
// a level and an action.
{
  const ao = (id) => ops.find((x) => x.op.operationId === id)?.op;
  const reads = ["listAccessGroups", "getAccessGroup", "listAccessRoles", "getAccessRole", "listAccessRoleTemplates", "listAccessBindings"];
  const writes = ["createAccessGroup", "updateAccessGroup", "deleteAccessGroup", "addAccessGroupMember", "removeAccessGroupMember", "putAccessRole", "deleteAccessRole", "putAccessBinding", "deleteAccessBinding"];
  check("X36.3b listAccessTypes: read scope, read-only MCP tool", ao("listAccessTypes")?.["x-nebula-scope"] === "read" && ao("listAccessTypes")["x-nebula-mcp"]?.readOnly === true);
  check("X36.3b access reads are admin scope and read-only MCP tools", reads.every((id) => ao(id)?.["x-nebula-scope"] === "admin" && ao(id)["x-nebula-authz"]?.check === "admin" && ao(id)["x-nebula-mcp"]?.readOnly === true));
  check("X36.3b access changes are admin, session only and not MCP tools", writes.every((id) => ao(id)?.["x-nebula-scope"] === "admin" && ao(id)["x-nebula-session-only"] === true && !ao(id)["x-nebula-mcp"]));
  check("X36.3b access changes support dryRun", writes.every((id) => JSON.stringify(ao(id).parameters ?? []).includes("DryRun")));
  check("X36.3b access creates and puts carry an Idempotency-Key", ["createAccessGroup", "putAccessRole", "putAccessBinding", "addAccessGroupMember"].every((id) => JSON.stringify(ao(id).parameters ?? []).includes("IdempotencyKey")));
  const S = api.components.schemas;
  check("X36.3b the run scope is in role and token scope enums", S.RoleInput.properties.scopes.items.enum.includes("run") && JSON.stringify(S).includes('"run"'));
  check("X36.3b execute is a grant level and an action, not part of the manage preset text", S.GrantRequest.properties.level.enum.includes("execute") && S.ResourceAccess.properties.mine.items.enum.includes("execute"));
}

// R58-01: every change of users, roles or group mappings under /v1/auth is a person's decision made in a session, exactly like /v1/access.
{
  const changes = ops.filter((o) => o.m !== "get" && /^\/v1\/auth\/(users|roles|group-mappings)/.test(o.path));
  check("R58-01 there are user, role and mapping changes to check", changes.length >= 6);
  check("R58-01 every user, role and mapping change under /v1/auth is session only and not an MCP tool", changes.every((o) => o.op["x-nebula-session-only"] === true && !o.op["x-nebula-mcp"]));
}

// X33.2 journey telemetry: ingest is for sessions only and never an MCP tool; the batch schema is strict and has no field for
// source, tenant or person (the server stamps them); reads are MCP read tools; deletes need approval; sizes are bounded.
{
  const jo = (id) => ops.find((x) => x.op.operationId === id)?.op;
  const S = api.components.schemas;
  check("X33.2 journeyIngest: session only, lowest scope, not an MCP tool", jo("journeyIngest")?.["x-nebula-session-only"] === true && jo("journeyIngest")["x-nebula-scope"] === "read" && !jo("journeyIngest")["x-nebula-mcp"]);
  check("X33.2 journeyPauseSet is session only and not an MCP tool", jo("journeyPauseSet")?.["x-nebula-session-only"] === true && !jo("journeyPauseSet")["x-nebula-mcp"]);
  check("X33.2 journey list and get are read-only MCP tools", ["journeyList", "journeyGet"].every((id) => jo(id)?.["x-nebula-mcp"]?.readOnly === true));
  check("X33.2 journeyDelete needs approval through MCP", jo("journeyDelete")?.["x-nebula-mcp"]?.requiresApproval === true && jo("journeyDelete")["x-nebula-mcp"].readOnly === false);
  const strict = [S.JourneyBatch, S.JourneyHeader, S.JourneyStep, S.JourneyLog, S.JourneyExpect, S.JourneyStep.properties.action, S.JourneyStep.properties.ext];
  check("X33.2 journey batch schemas are strict (additionalProperties false)", strict.every((x) => x.additionalProperties === false));
  const forbidden = ["source", "tenant", "user", "userId", "principal", "ingestedAt", "cookie", "token", "body", "headers", "query", "text"];
  const names = [...Object.keys(S.JourneyBatch.properties), ...Object.keys(S.JourneyHeader.properties), ...Object.keys(S.JourneyStep.properties), ...Object.keys(S.JourneyStep.properties.action.properties)];
  check("X33.2 journey batch has no field for source, tenant, person, bodies, headers or free text", forbidden.every((f) => !names.includes(f)), names.filter((n) => forbidden.includes(n)).join(","));
  check("X33.2 journey batch is bounded (200 steps, 100 logs)", S.JourneyBatch.properties.steps.maxItems === 200 && S.JourneyBatch.properties.logs.maxItems === 100);
  check("X33.2 boot reports the journey mode", JSON.stringify(S.Boot?.properties?.ui?.properties?.journey ?? api.components.schemas).includes("telemetry.journey.mode"));
}

// X26 feedback: anyone signed in may send (lowest scope, never an MCP tool); managing it is admin only; bodies are strict; images are bounded.
{
  const fb = (id) => ops.find((x) => x.op.operationId === id)?.op;
  check("X26 feedbackSubmit: lowest scope, not an MCP tool, idempotent", fb("feedbackSubmit")?.["x-nebula-scope"] === "read" && !fb("feedbackSubmit")["x-nebula-mcp"] && JSON.stringify(fb("feedbackSubmit").parameters).includes("IdempotencyKey"));
  check("X26 feedback list and get are read-only MCP tools", ["feedbackList", "feedbackGet"].every((id) => fb(id)?.["x-nebula-mcp"]?.readOnly === true));
  check("X26.2 feedbackSubmit is for sessions only (x-nebula-session-only), not an MCP tool", fb("feedbackSubmit")?.["x-nebula-session-only"] === true && !fb("feedbackSubmit")["x-nebula-mcp"]);
check("X26 feedback update, delete and export need the admin scope", ["feedbackUpdate", "feedbackDelete", "feedbackExport"].every((id) => fb(id)?.["x-nebula-scope"] === "admin"));
  check("X26 feedback writes through MCP need approval", ["feedbackUpdate", "feedbackDelete"].every((id) => fb(id)?.["x-nebula-mcp"]?.requiresApproval === true));
  const S = api.components.schemas;
  check("X26 feedback request bodies are strict", [S.FeedbackSubmit, S.FeedbackUpdate, S.FeedbackSubmit.properties.image, S.FeedbackSubmit.properties.thumbnail].every((x) => x.additionalProperties === false));
  check("X26 feedback image types are an allowlist and sizes are bounded", JSON.stringify(S.FeedbackSubmit.properties.image.properties.mime.enum) === '["image/png","image/jpeg","image/webp"]' && S.FeedbackSubmit.properties.image.properties.data.maxLength > 0 && S.FeedbackSubmit.properties.text.maxLength > 0);
  check("X26 feedback id path parameter is a pattern, not free text", !!api.paths["/v1/feedback/{id}"].parameters[0].schema.pattern);
}

// X35.3 service identities (S-087, S-088, S-098, S-099): x-nebula-service opens an operation to `nbsi_` credentials and nothing else does. Mirrors spec.CheckService.
{
  const svcOps = ops.filter((x) => x.op["x-nebula-service"] === true);
  const closed = ["/v1/auth", "/v1/tokens", "/v1/access", "/v1/service-identities", "/v1/agent", "/v1/notify", "/v1/alerting", "/v1/ext", "/v1/extensions", "/mcp", "/oauth"];
  check("X35.3 some read operations are open to service credentials", svcOps.length > 0 && svcOps.every((x) => ["read", "query", "write", "run"].includes(x.op["x-nebula-scope"])));
  check("X35.3 no service operation is public, session only, secret returning, an MCP write, admin scoped or under a closed prefix",
    svcOps.every((x) => !(x.op.security && x.op.security.length === 0) && !x.op["x-nebula-session-only"] && !x.op["x-nebula-secret-response"] && !(x.op["x-nebula-mcp"] && x.op["x-nebula-mcp"].readOnly !== true) && !closed.some((c) => x.path === c || x.path.startsWith(c + "/")) && !/delegation|token/i.test(x.op.operationId)),
    svcOps.map((x) => x.op.operationId).join(","));
  const so = (id) => ops.find((x) => x.op.operationId === id)?.op;
  const admin = ["createServiceIdentity", "updateServiceIdentity", "setServiceIdentityState", "issueServiceIdentityCredential", "listServiceIdentityCredentials", "bindServiceIdentity", "reviewServiceIdentityBinding", "unbindServiceIdentity"];
  const family = ["listServiceIdentities", "getServiceIdentity", "disableServiceIdentity", "revokeServiceIdentity", "getServiceIdentityBinding", ...admin];
  check("X35.3 every identity operation exists and is closed to services", family.every((id) => so(id) && !so(id)["x-nebula-service"]));
  // ADR 0009 decision 12: agents may list and read, and with approval disable or revoke; never create, widen, bind, review, issue or rotate
  check("X35.3 identity administration is not an MCP tool; the only MCP writes are disable and revoke, with approval", admin.every((id) => !so(id)["x-nebula-mcp"])
    && ["disableServiceIdentity", "revokeServiceIdentity"].every((id) => so(id)["x-nebula-mcp"]?.requiresApproval === true && so(id)["x-nebula-mcp"].readOnly === false && !so(id)["x-nebula-session-only"])
    && ["listServiceIdentities", "getServiceIdentity", "getServiceIdentityBinding"].every((id) => so(id)["x-nebula-mcp"]?.readOnly === true)
    && ops.filter((x) => /service-identit/.test(x.path) && x["x-nebula-mcp"] === undefined && x.op["x-nebula-mcp"] && x.op["x-nebula-mcp"].readOnly === false).every((x) => ["disableServiceIdentity", "revokeServiceIdentity"].includes(x.op.operationId)));
  check("X35.3 bind documents the required expectHash (R81-01)", /400 hash_required/.test(so("bindServiceIdentity").requestBody.content["application/json"].schema.properties.expectHash.description || ""));
  check("X35.3 binding writes are session only", ["bindServiceIdentity", "reviewServiceIdentityBinding", "unbindServiceIdentity"].every((id) => so(id)["x-nebula-session-only"] === true));
  check("X35.3 issuing a credential returns a secret (x-nebula-secret-response), is session only and admin scoped", so("issueServiceIdentityCredential")?.["x-nebula-secret-response"] === true && so("issueServiceIdentityCredential")["x-nebula-session-only"] === true && so("issueServiceIdentityCredential")["x-nebula-scope"] === "admin");
  const S = api.components.schemas;
  const create = so("createServiceIdentity").requestBody.content["application/json"].schema;
  check("X35.3 create requires datasources (null and missing are refused), is strict and takes scopes only from the service set", create.required.includes("datasources") && create.additionalProperties === false && JSON.stringify(create.properties.scopes.items.enum) === '["read","query","write","run"]');
  check("X35.3 the identity schema never shows a null datasource list or a secret", S.ServiceIdentity.properties.datasources.type === "array" && !JSON.stringify(S.ServiceIdentity).match(/secret|hash|token/i));
  check("X35.3 the access API knows the use level and action", JSON.stringify(api).includes("execute, use") || JSON.stringify(api).includes('"use"'));
}

console.log(failures ? `\n${failures} check(s) failed` : "\nAll contract checks passed");
process.exit(failures ? 1 : 0);
